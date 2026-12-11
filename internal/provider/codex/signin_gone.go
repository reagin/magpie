package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
)

// GoneMu guards the record's file.
var GoneMu sync.Mutex

// GoneHash names a refresh token in the record without keeping it.
func GoneHash(refresh string) string {
	h := sha256.Sum256([]byte(refresh))
	return hex.EncodeToString(h[:])
}

// codexRefreshCode is the code a token endpoint's refusal carries, read as
// Codex reads it (codex-rs login/src/oauth/error.rs TokenErrorDetail::parse):
// "error" as a string, then error.code, then a top-level code.
func codexRefreshCode(b []byte) string {
	var v map[string]json.RawMessage
	if json.Unmarshal(b, &v) != nil {
		return ""
	}
	text := func(r json.RawMessage) string {
		var s string
		if json.Unmarshal(r, &s) == nil && strings.TrimSpace(s) != "" {
			return s
		}
		return ""
	}
	if s := text(v["error"]); s != "" {
		return s
	}
	var e map[string]json.RawMessage
	if json.Unmarshal(v["error"], &e) == nil {
		if s := text(e["code"]); s != "" {
			return s
		}
	}
	return text(v["code"])
}

// RefreshGone says a refresh refusal is for good, by Codex's own rule
// (codex-rs login/src/auth/manager.rs request_chatgpt_token_refresh):
// refresh_token_expired, refresh_token_reused or refresh_token_invalidated,
// a 400 invalid_grant, or a 401. A 401 counts only with the endpoint's
// error code in it: one with no code (a proxy's page) says nothing of the
// sign-in. A 5xx, a 403, a 429 or any other 400 is a hiccup, as Codex
// takes it.
func RefreshGone(status int, body []byte) bool {
	code := strings.ToLower(codexRefreshCode(body))
	switch {
	case code == "refresh_token_expired", code == "refresh_token_reused", code == "refresh_token_invalidated":
		return true
	case status == http.StatusBadRequest && code == "invalid_grant":
		return true
	}
	return status == http.StatusUnauthorized && code != ""
}

// RefreshGoneError is a refresh OpenAI refused for good
// (RefreshGone); the refusal it wraps is told as before.
type RefreshGoneError struct{ Err error }

func (e RefreshGoneError) Error() string { return e.Err.Error() }

func (e RefreshGoneError) Unwrap() error { return e.Err }

// WasGone is whether Codex's own sign-in was gone at the last look.
var WasGone atomic.Bool

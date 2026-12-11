package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

var (
	// KeepIdle is how long a kept socket waits for its next turn
	KeepIdle = 10 * time.Minute
	// KeepAge is how long a socket is used, from its handshake
	KeepAge = 55 * time.Minute
)

// KeepMax is how many sockets are kept at most.
const KeepMax = 32

// KeepKey is req's conversation's key in codexKeepPool, "" for a
// request that names none.
func KeepKey(req *http.Request, body []byte) string {
	sid, tid := req.Header.Get("Session-Id"), req.Header.Get("Thread-Id")
	if sid == "" && tid == "" {
		// a turn to OpenCode's gateway names its session in
		// x-opencode-session-id (provider.OpenCodeClient), so its next
		// turn finds the socket the last one was on (#9501); not in
		// x-opencode-session, which is a subagent's parent's, and would
		// put a parent and its subagents on one socket
		if sid = req.Header.Get("X-Opencode-Session-Id"); sid == "" {
			// Codex's prompt_cache_key is its thread's id
			if sid = fastjson.TopGet(body, "prompt_cache_key").String(); sid == "" {
				return ""
			}
		}
	}
	return KeepKeyOf(req, sid, tid)
}

// KeepKeyOf is the key of req's conversation named sid and tid.
func KeepKeyOf(req *http.Request, sid, tid string) string {
	if sid == "" && tid == "" {
		return ""
	}
	h := sha256.New()
	for _, v := range []string{
		req.URL.Scheme, req.URL.Host, req.URL.Path, req.Header.Get("Authorization"), req.Header.Get("Chatgpt-Account-Id"),
		// a Responses provider's key may be said in either (#5781)
		req.Header.Get("X-Api-Key"), req.Header.Get("Api-Key"),
		sid, tid, req.Header.Get("X-Openai-Subagent"), req.Header.Get("X-Codex-Parent-Thread-Id"),
		// Copilot Auto's session, which the handshake carries
		req.Header.Get("Copilot-Session-Token"),
	} {
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func SocketItemBare(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if k == "annotations" || k == "logprobs" || e == nil {
				delete(x, k)
				continue
			}
			if l, ok := e.([]any); ok && len(l) == 0 {
				delete(x, k)
				continue
			}
			x[k] = SocketItemBare(e)
		}
	case []any:
		for i, e := range x {
			x[i] = SocketItemBare(e)
		}
	}
	return v
}

// WithField is body, a JSON object, with key set to raw ahead of the rest.
func WithField(body []byte, key string, raw []byte) []byte {
	rest := bytes.TrimSpace(body[1:])
	out := make([]byte, 0, len(body)+len(key)+len(raw)+4)
	out = append(out, '{')
	k, _ := json.Marshal(key)
	out = append(out, k...)
	out = append(out, ':')
	out = append(out, raw...)
	if len(rest) > 0 && rest[0] != '}' {
		out = append(out, ',')
	}
	return append(out, rest...)
}

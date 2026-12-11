package codex

import (
	"bytes"
	"encoding/json"
	"strings"
)

// UsageFailed is a failed /wham/usage read: err as it was, and the
// words it is said in.
type UsageFailed struct {
	Err   error
	Words string
}

func (e *UsageFailed) Error() string { return e.Words }

func (e *UsageFailed) Unwrap() error { return e.Err }

// CloudflareChallenge says body is Cloudflare's challenge page rather
// than anything the backend wrote.
func CloudflareChallenge(body []byte) bool {
	b := bytes.ToLower(body)
	return bytes.Contains(b, []byte("<html")) && (bytes.Contains(b, []byte("just a moment")) ||
		bytes.Contains(b, []byte("challenge-platform")) || bytes.Contains(b, []byte("cf_chl")) ||
		bytes.Contains(b, []byte("cf-chl")) || bytes.Contains(b, []byte("attention required")))
}

// Said is the backend's own words in an error body: its detail, as
// a string ({"detail":"…"}) or an object ({"detail":{"message","code"}}),
// or an OpenAI-style {"error":{"message","code"}}; "" when it said none
// magpie can find. Cut to a line's length.
func Said(body []byte) string {
	var v struct {
		Detail json.RawMessage `json:"detail"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	said := ""
	for _, raw := range []json.RawMessage{v.Detail, v.Error} {
		if len(raw) == 0 || said != "" {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			said = s
			continue
		}
		var o struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		}
		if json.Unmarshal(raw, &o) == nil {
			said = o.Message
			if said == "" {
				said = o.Code
			}
		}
	}
	said = strings.Join(strings.Fields(said), " ")
	if r := []rune(said); len(r) > 200 {
		said = string(r[:199]) + "…"
	}
	return said
}

package wire

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

type UnaryCompactKey struct{}

// UnaryCompact is whether r is a /responses/compact request.
func UnaryCompact(r *http.Request) bool {
	v, _ := r.Context().Value(UnaryCompactKey{}).(bool)
	return v
}

// CompactsByTrigger is whether a /responses/compact to p is asked on
// /responses with Codex's compaction_trigger rather than relayed to
// /responses/compact: an account's, whose backend has no such route.
func CompactsByTrigger(p provider.Provider) bool {
	return p.Account != nil
}

// compactInput is a Responses body's input as items: a string input is
// one user message, as the API reads it.
func compactInput(body []byte) []json.RawMessage {
	in := fastjson.GetIn(body, "input")
	if in.Type == gjson.String {
		b, _ := json.Marshal(map[string]any{"type": "message", "role": "user",
			"content": []any{map[string]any{"type": "input_text", "text": in.Str}}})
		return []json.RawMessage{b}
	}
	var out []json.RawMessage
	for _, it := range in.Array() {
		out = append(out, json.RawMessage(it.Raw))
	}
	return out
}

// WithCompactionTrigger is a /responses/compact body made the /responses
// request Codex compacts with: its input, then {"type":"compaction_trigger"}.
func WithCompactionTrigger(body []byte) []byte {
	items := append(compactInput(body), json.RawMessage(`{"type":"compaction_trigger"}`))
	return fastjson.WithFields(body, map[string]any{"input": items})
}

// CompactKept is what of a /responses/compact input the reply keeps ahead
// of the compaction, as OpenAI's route does: the user messages.
func CompactKept(body []byte) []json.RawMessage {
	var out []json.RawMessage
	for _, it := range compactInput(body) {
		r := gjson.ParseBytes(it)
		if r.Get("role").Str == "user" && (r.Get("type").Str == "message" || !r.Get("type").Exists()) {
			out = append(out, it)
		}
	}
	return out
}

// UnaryCompactError is what a /responses/compact for model is told when
// nothing that serves it has the route.
func UnaryCompactError(model string) string {
	return fmt.Sprintf("/responses/compact is not supported for %s: it is relayed only to a provider whose own API is Responses (an API key's provider asking the model on Responses) or a ChatGPT or Copilot account asking it there, and none of those serves %s; compact on /responses instead", model, model)
}

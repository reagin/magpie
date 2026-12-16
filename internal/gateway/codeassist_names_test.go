package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// Google turns the whole request away over a function name that starts with
// a digit or a dash, and over a property with no name (fwxkogaia on X).
func TestCodeAssistToolNamesGoogleTakes(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"":{"type":"string"},"q":{"type":"string"}},"required":["","q"]}`)
	r := &Request{
		Request: ir.Request{
			Model: "gemini-4-carbon",
			Tools: []ir.Tool{{Name: "1pass_get", Schema: schema}, {Name: "-dash", Schema: schema}, {Name: "ok", Schema: schema}},
			Messages: []ir.Message{
				{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: "hi"}}},
				{Role: "assistant", Parts: []ir.Part{{Kind: ir.ToolCall, ID: "c1", Name: "1pass_get", Args: json.RawMessage(`{}`)}}},
				{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult, CallID: "c1", Text: "x"}}},
			},
		},
	}
	out := string(buildCodeAssistSent(r, "gemini-4-carbon", "antigravity"))
	for _, bad := range []string{`"name":"1pass_get"`, `"name":"-dash"`, `"":`} {
		if strings.Contains(out, bad) {
			t.Errorf("request still has %s: %s", bad, out)
		}
	}
	if n := strings.Count(out, `"name":"_x_1pass_get"`); n != 3 {
		t.Errorf("_x_1pass_get in declaration, call and result: %d, want 3: %s", n, out)
	}
	if got := wire.GeminiToolOfCall("_x_1pass_get"); got != "1pass_get" {
		t.Errorf("decoded %q", got)
	}
	if got := wire.GeminiToolOfCall("default_api:_x_-dash"); got != "-dash" {
		t.Errorf("decoded %q", got)
	}
}

// A reply that answered nothing is asked again in place, so the request
// is asked again once, not as often as an outage (fwxkogaia on X).
func TestEmptyReplyAskedAgainOnce(t *testing.T) {
	body := []byte(`{"error":{"message":"antigravity: ` + replyread.Empty + `"}}`)
	if _, ok := passing(502, nil, body, 0); !ok {
		t.Error("an empty reply is asked again once")
	}
	if _, ok := passing(502, nil, body, 1); ok {
		t.Error("an empty reply is not asked again a second time over")
	}
	if _, ok := passing(502, nil, []byte(`bad gateway`), 1); !ok {
		t.Error("a busy vendor is still asked again")
	}
}

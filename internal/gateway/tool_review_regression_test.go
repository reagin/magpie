package gateway

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

func TestToolReviewChatRequiredEmpty(t *testing.T) {
	const tools = `"tools":[{"type":"function","function":{"name":"known","parameters":{"type":"object"}}}],`
	const messages = `{"model":"fake/m1","messages":[{"role":"user","content":"Use the allowed tool"}],` + tools + `"tool_choice":`
	const anthropicReply = `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`
	const chatReply = `{"id":"chatcmpl-1","model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`
	for _, tc := range []struct{ name, allowed string }{
		{"empty", `[]`},
		{"null", `null`},
		{"unknown", `[{"type":"function","function":{"name":"missing"}}]`},
		{"unsupported", `[{"type":"custom","custom":{"name":"known"}}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			choice := `{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":` + tc.allowed + `}}`
			t.Run("translated", func(t *testing.T) {
				f := &fake{t: t, ctype: "application/json", reply: anthropicReply}
				setup(t, provider.Anthropic, f)
				code, body := post(t, "/v1/chat/completions", messages+choice+`}`)
				if code != 400 || len(f.got) != 0 || !strings.Contains(body, "callable") {
					t.Fatalf("want 400 without upstream request, got %d: %s, upstream: %s", code, body, f.got)
				}
			})
			t.Run("native", func(t *testing.T) {
				f := &fake{t: t, ctype: "application/json", reply: chatReply}
				setup(t, provider.Chat, f)
				code, body := post(t, "/v1/chat/completions", messages+choice+`}`)
				if code != 200 || gjson.GetBytes(f.got, "tool_choice").Raw != choice || gjson.GetBytes(f.got, "tools.0.function.name").String() != "known" {
					t.Fatalf("want native choice and tool unchanged, got %d: %s, upstream: %s", code, body, f.got)
				}
			})
		})
	}
	for _, tc := range []struct{ name, choice string }{
		{"auto", `{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[]}}`},
		{"none", `"none"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{t: t, ctype: "application/json", reply: anthropicReply}
			setup(t, provider.Anthropic, f)
			code, body := post(t, "/v1/chat/completions", messages+tc.choice+`}`)
			if code != 200 || len(f.got) == 0 || gjson.GetBytes(f.got, "tool_choice.type").String() == "any" {
				t.Fatalf("want translated text without a required tool, got %d: %s, upstream: %s", code, body, f.got)
			}
			if tc.name == "auto" && gjson.GetBytes(f.got, "tools.#").Int() != 0 {
				t.Fatalf("empty auto allowlist forwarded tools: %s", f.got)
			}
		})
	}
}

func TestToolReviewResponsesInterleavedText(t *testing.T) {
	fresh(t)
	responsesCallsUpstream(t, []string{
		`{"type":"response.created","response":{"id":"resp_1","model":"gpt-5.5","status":"in_progress","output":[]}}`,
		responsesCallLine("added", "fc_1", 0, ""),
		responsesCallLine("delta", "fc_1", 0, jsonStr(`{"path":`)),
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.content_part.added","item_id":"msg_1","output_index":1,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		`{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":"Reading"}`,
		responsesCallLine("delta", "fc_1", 0, jsonStr(` "a.py"}`)),
		responsesCallLine("done", "fc_1", 0, jsonStr(`{"path": "a.py"}`)),
		`{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":" the file"}`,
		responsesCallLine("itemdone", "fc_1", 0, jsonStr(`{"path": "a.py"}`)),
		`{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":"."}`,
		`{"type":"response.output_text.done","item_id":"msg_1","output_index":1,"content_index":0,"text":"Reading the file."}`,
		`{"type":"response.content_part.done","item_id":"msg_1","output_index":1,"content_index":0,"part":{"type":"output_text","text":"Reading the file.","annotations":[]}}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Reading the file.","annotations":[]}]}}`,
		`{"type":"response.completed","response":{"id":"resp_1","model":"gpt-5.5","status":"completed","output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read_file","arguments":"{\"path\": \"a.py\"}"},{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Reading the file.","annotations":[]}]}],"usage":{"input_tokens":10,"output_tokens":20}}}`,
	})
	code, body := post(t, "/v1/messages", `{"model":"up/gpt-5.5","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"Read the file."}],"tools":[{"name":"read_file","input_schema":{"type":"object"}}]}`)
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	checkAnthropicStream(t, readAnthropicSSE(t, body), []string{"tool_use", "text"}, "Reading the file.", "tool_use", []wantAnthropicCall{
		{name: "read_file", id: "call_1", args: `{"path": "a.py"}`},
	})
}

func TestToolReviewResponsesInterleavedTextLimit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		deltaBytes int
		accepted   int
	}{
		{"events", 1, 4096},
		{"bytes", 1 << 20, 3}, // the event's JSON also counts toward the limit
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d responsesDecoder
			emit := func(ev ir.Event) {
				if ev.Kind == ir.KText {
					t.Fatal("text escaped before the tool call ended")
				}
			}
			if err := d.decode(responsesCallLine("added", "fc_1", 0, ""), emit); err != nil {
				t.Fatal(err)
			}
			if err := d.decode(responsesCallLine("delta", "fc_1", 0, jsonStr(`{"path":`)), emit); err != nil {
				t.Fatal(err)
			}
			line := `{"type":"response.output_text.delta","output_index":1,"delta":"` + strings.Repeat("a", tc.deltaBytes) + `"}`
			for i := 0; i < tc.accepted; i++ {
				if err := d.decode(line, emit); err != nil {
					t.Fatalf("delta %d: %v", i, err)
				}
			}
			if err := d.decode(line, emit); err == nil {
				t.Fatal("expected interleaving limit error")
			}
		})
	}
}

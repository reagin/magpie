package wire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

func TestThinkingOnToolTurnsEncodingParity(t *testing.T) {
	body := []byte(` { "system": "<tag>&` + "\u2028\u2029" + `", "messages": [
		{"role":"assistant", "z<": "raw&", "content":[{"type":"tool_use","id":"one"}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"one"}]},
		{"role":"assistant","content":[{"type":"text","text":"after tool"}]},
		{"role":"assistant","content":[{"type":"thinking","thinking":"keep"},{"type":"redacted_thinking","data":"sealed"}]},
		{"role":"assistant","content":[{"type":"redacted_thinking","data":"sealed"}]},
		{"role":"user","content":[{"type":"tool_result"},{"type":"text","text":"mixed"}]},
		{"role":"assistant","content":[{"type":"text","text":"no change"}]}
	], "<meta>": { "n": 1234567890123456789 } } `)
	want := `{"\u003cmeta\u003e":{"n":1234567890123456789},"messages":[` +
		`{"content":[{"type":"thinking","thinking":" ","signature":""},{"type":"tool_use","id":"one"}],"role":"assistant","z\u003c":"raw\u0026"},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"one"}]},` +
		`{"content":[{"type":"thinking","thinking":" ","signature":""},{"type":"text","text":"after tool"}],"role":"assistant"},` +
		`{"content":[{"type":"thinking","thinking":"keep"}],"role":"assistant"},` +
		`{"content":[{"type":"thinking","thinking":" ","signature":""}],"role":"assistant"},` +
		`{"role":"user","content":[{"type":"tool_result"},{"type":"text","text":"mixed"}]},` +
		`{"role":"assistant","content":[{"type":"text","text":"no change"}]}],"system":"\u003ctag\u003e\u0026\u2028\u2029"}`
	if got := WithThinkingOnToolTurns(body); string(got) != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

func TestThinkingOnToolTurnsLongRequest(t *testing.T) {
	body := thinkingTurnsFixture(120)
	out := WithThinkingOnToolTurns(body)
	var req struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []AnthropicBlock `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(out, &req); err != nil {
		t.Fatal(err)
	}
	turns := 0
	for _, m := range req.Messages {
		if m.Role == "assistant" {
			turns++
			if len(m.Content) == 0 || m.Content[0].Type != "thinking" || m.Content[0].Thinking != NoReasoning {
				t.Fatalf("assistant turn %d without its thinking", turns)
			}
		}
	}
	if turns != 121 {
		t.Fatalf("%d assistant turns, want 121", turns)
	}
	if again := WithThinkingOnToolTurns(out); &again[0] != &out[0] {
		t.Fatal("the already edited request was copied")
	}
	if !bytes.Contains(body, []byte(`"redacted_thinking"`)) {
		t.Fatal("the input was modified")
	}
}

func BenchmarkThinkingOnToolTurns(b *testing.B) {
	body := thinkingTurnsFixture(120)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		WithThinkingOnToolTurns(body)
	}
}

func thinkingTurnsFixture(turns int) []byte {
	word := fastjson.Text(strings.Repeat("if a < b && c > d { return x }\u2028 ", 50))
	var body strings.Builder
	fmt.Fprintf(&body, `{"model":"deepseek-v4-flash", "system": %s, "messages":[`, word)
	body.WriteString(`{"role":"user","content":[{"type":"text","text":"start"}]}`)
	for i := range turns {
		fmt.Fprintf(&body, `, {"role":"assistant","content":[{"type":"text","text":"working"},{"type":"tool_use","id":"t%d","name":"Read","input":{}}]}`, i)
		fmt.Fprintf(&body, `, {"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":%s}]}`, i, word)
	}
	body.WriteString(`, {"role":"assistant","content":[{"type":"redacted_thinking","data":"sealed"},{"type":"text","text":"done"}]}]}`)
	return []byte(body.String())
}

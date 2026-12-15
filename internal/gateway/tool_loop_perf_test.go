package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

func TestToolLoopSumsOnlyComparedTurns(t *testing.T) {
	const size = 20 << 10
	result := strings.Repeat("x", size)
	var msgs []ir.Message
	for i := range 60 {
		args := json.RawMessage(fmt.Sprintf(`{"path":"f%d","limit":200}`, i))
		msgs = append(msgs,
			ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.ToolCall, ID: "read", Name: "Read", Args: args}}},
			ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult, CallID: "read", Text: result}}})
	}
	var ok bool
	bytes := allocatedEach(func() { _, ok = toolLoopOf(msgs) })
	if ok || bytes > size {
		t.Fatalf("different turns: loop=%v, allocated %d bytes, want at most %d", ok, bytes, size)
	}

	for i := len(msgs) - 2*toolLoopStops; i < len(msgs); i += 2 {
		msgs[i].Parts[0].Args = json.RawMessage(`{"limit":200,"path":"same"}`)
	}
	if loop, ok := toolLoopOf(msgs); !ok || loop.turns != toolLoopStops {
		t.Fatalf("same turns: loop=%v, turns=%d, want %d", ok, loop.turns, toolLoopStops)
	}
}

func TestToolLoopExchangeGrouping(t *testing.T) {
	first := ir.Part{Kind: ir.ToolCall, ID: "a", Name: "Read", Args: json.RawMessage(`{"path":"a"}`)}
	second := ir.Part{Kind: ir.ToolCall, ID: "b", Name: "Read", Args: json.RawMessage(`{"path":"b"}`)}
	calls := []ir.Part{first, second, first}
	result := func(id, text string) ir.Part { return ir.Part{Kind: ir.ToolResult, CallID: id, Text: text} }
	parts := []ir.Part{result("a", "first"), result("b", "second"), result("a", "third"), result("orphan", "fourth"), result("orphan", "fifth")}
	parts[0].Audio = []ir.Part{{MediaType: "audio/wav", Data: "sample"}}
	parts[1].Images = []ir.Part{{MediaType: "image/png", Data: "picture"}}
	sum := func(calls, results []ir.Part) uint64 {
		t.Helper()
		e, ok := exchangeOf(calls, results)
		if !ok {
			t.Fatal("no exchange")
		}
		return e.sum
	}
	want := sum(calls, parts)
	if got := sum([]ir.Part{second, first, first}, []ir.Part{parts[3], parts[1], parts[0], parts[4], parts[2]}); got != want {
		t.Fatal("reordering independent calls and results changed the exchange")
	}
	if got := sum(calls, []ir.Part{parts[2], parts[1], parts[0], parts[3], parts[4]}); got == want {
		t.Fatal("reordering results for the same call left the exchange unchanged")
	}
	changed := slices.Clone(parts)
	changed[0].Audio = []ir.Part{{MediaType: "audio/wav", Data: "different"}}
	if got := sum(calls, changed); got == want {
		t.Fatal("changing a tool result's audio left the exchange unchanged")
	}
	changed = slices.Clone(parts)
	changed[4].CallID = "other orphan"
	if got := sum(calls, changed); got == want {
		t.Fatal("splitting an orphan result group left the exchange unchanged")
	}
}

func TestToolLoopPeekKeepsSplitExchange(t *testing.T) {
	call := ir.Part{Kind: ir.ToolCall, ID: "read", Name: "Read", Args: json.RawMessage(`{"path":"file"}`)}
	result := ir.Part{Kind: ir.ToolResult, CallID: "read", Text: "same"}
	runs := []ir.Message{
		{Role: "assistant", Parts: []ir.Part{{Kind: ir.Thinking}}},
		{Role: "user", Parts: []ir.Part{result}},
		{Role: "assistant", Parts: []ir.Part{call}},
		{Role: "user", Parts: []ir.Part{result}},
	}
	if !mayRepeat(runs) {
		t.Fatal("the peek ruled out a loop using a potentially truncated run")
	}
	if mayRepeat(append([]ir.Message{{Role: "user"}}, runs...)) {
		t.Fatal("the peek treated a complete turn without a call as a possible loop")
	}
}

func toolLoopFullTail(from provider.Protocol, body []byte) (*Request, toolLoop, bool) {
	tail := tailOf(from, body)
	if (from == provider.Anthropic || from == provider.Chat) && !textToolNotes(tail) {
		return nil, toolLoop{}, false
	}
	req, err := parse(from, tail)
	if err != nil {
		return nil, toolLoop{}, false
	}
	loop, ok := toolLoopOf(req.Messages)
	return req, loop, ok
}

func assertToolLoopPeekParity(t *testing.T, from provider.Protocol, body []byte, turns int) {
	t.Helper()
	wantReq, want, wantOK := toolLoopFullTail(from, body)
	if want.turns != turns || wantOK != (turns >= toolLoopRepeats) {
		t.Fatalf("full tail returned %d turns, ok=%v, want %d turns", want.turns, wantOK, turns)
	}
	gotReq, got, gotOK := loopIn(from, body)
	if gotOK != wantOK || got.turns != want.turns || got.called() != want.called() {
		t.Fatalf("peek returned %d turns, ok=%v, full tail returned %d turns, ok=%v", got.turns, gotOK, want.turns, wantOK)
	}
	if gotOK && (gotReq.Model != wantReq.Model || gotReq.Stream != wantReq.Stream || gotReq.System != wantReq.System || !reflect.DeepEqual(gotReq.Tools, wantReq.Tools)) {
		t.Fatal("loop detection returned the request without its metadata")
	}
}

func TestToolLoopPeekMatchesFullTail(t *testing.T) {
	for _, from := range []provider.Protocol{provider.Anthropic, provider.Chat, provider.Responses, provider.Gemini} {
		for _, n := range []int{0, toolLoopRepeats - 1, toolLoopRepeats, toolLoopStops} {
			t.Run(fmt.Sprintf("%s/%d", from, n), func(t *testing.T) {
				body := []byte(toolTurns(from, 40+n, func(i int) (string, string) {
					if i < 40 {
						return pollJob(i)
					}
					return codexRead(i)
				}, true))
				turns := n
				if turns < toolLoopRepeats {
					turns = 0
				}
				assertToolLoopPeekParity(t, from, body, turns)
			})
		}
	}
}

func TestToolLoopPeekKeepsAdvisorNotes(t *testing.T) {
	body := toolNotes(t, toolTurns(provider.Anthropic, 30, codexRead, true), func(i int) []map[string]any {
		return []map[string]any{{"role": "system", "content": fmt.Sprintf("%sCall it for plan %d", advisorNote, i)}}
	})
	var req map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	req["tools"] = json.RawMessage(`[{"type":"advisor_20260301","name":"advisor"}]`)
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	assertToolLoopPeekParity(t, provider.Anthropic, raw, tailItems/3)
}

func TestToolLoopPeekKeepsCrossTurnResultFiltering(t *testing.T) {
	body := toolTurns(provider.Responses, 36, codexRead, true)
	// A nameless call outside the peek removes its results by ID, even
	// when they are interleaved with otherwise identical named exchanges.
	older := `{"type":"function_call","call_id":"discard","name":"","arguments":"{}"},`
	for i := 0; i < 12; i++ {
		marker := fmt.Sprintf(`{"type":"function_call_output","call_id":"call_%d"`, 35-i)
		orphan := fmt.Sprintf(`{"type":"function_call_output","call_id":"discard","output":"progress %d"},`, i)
		body = strings.Replace(body, marker, orphan+marker, 1)
	}
	// Use an older call within the retained 72 items.
	args, _ := codexRead(18)
	marker := fmt.Sprintf(`{"type":"function_call","name":"exec_command","arguments":%q,"call_id":"call_18"}`, args)
	if !strings.Contains(body, marker) {
		t.Fatal("missing tool call fixture")
	}
	body = strings.Replace(body, marker, older+marker, 1)
	_, want, ok := toolLoopFullTail(provider.Responses, []byte(body))
	if !ok {
		t.Fatal("full tail did not detect the loop after dropping the old call's results")
	}
	assertToolLoopPeekParity(t, provider.Responses, []byte(body), want.turns)
}

func TestToolLoopPeekKeepsGeminiPairingAcrossBoundary(t *testing.T) {
	// An outstanding call before the peek makes later results answer an
	// older call of the same name. The short parse would attach them to
	// the newest calls instead.
	body := toolTurns(provider.Gemini, 30, codexRead, false)
	marker := `{"role":"model","parts":[{"functionCall":`
	older := `{"role":"model","parts":[{"functionCall":{"name":"run_shell_command","args":{}}}]},`
	body = strings.Replace(body, marker, older+marker, 1)
	tail := readToolTail(provider.Gemini, []byte(body))
	if tail.completeGeminiPairs(0) {
		t.Fatal("the peek treated a pending Gemini call as a complete pair")
	}
	assertToolLoopPeekParity(t, provider.Gemini, []byte(body), 29)
}

func TestToolLoopPeekKeepsGeminiCasingNormalization(t *testing.T) {
	const call = `{"role":"model","parts":[{"functionCall":{"name":"Read","args":{}}}]}`
	var items []string
	for i := range 20 {
		// The full parser reserializes these raw JSON outputs when it
		// normalizes system_instruction. The bare peek keeps the spaces.
		result := fmt.Sprintf(`{"role":"user","parts":[{"functionResponse":{"name":"Read","response":{"output":{%s"text":"same"}}}}]}`, strings.Repeat(" ", i))
		items = append(items, call, result)
	}
	body := []byte(`{"system_instruction":{"parts":[{"text":"Check the file."}]},"contents":[` + strings.Join(items, ",") + `]}`)
	assertToolLoopPeekParity(t, provider.Gemini, body, 20)
}

func TestToolLoopPeekReadsConversationOnly(t *testing.T) {
	body := toolLoopPeekBenchmarkBody()
	tail := readToolTail(provider.Anthropic, body)
	peek, ok := tail.peek(conversationKey[provider.Anthropic])
	if !ok || bytes.Contains(peek, []byte(`"system"`)) || bytes.Contains(peek, []byte(`"tools"`)) {
		t.Fatalf("peek ok=%v and includes %d bytes of a %d-byte request", ok, len(peek), len(body))
	}
	var req struct{ Messages []json.RawMessage }
	if err := json.Unmarshal(peek, &req); err != nil || len(req.Messages) != peekItems {
		t.Fatalf("peek has %d messages, want %d, decode error %v", len(req.Messages), peekItems, err)
	}
	full := allocatedEach(func() { toolLoopFullTail(provider.Anthropic, body) })
	short := allocatedEach(func() { loopIn(provider.Anthropic, body) })
	if short*2 >= full {
		t.Fatalf("peek allocated %d bytes, full tail allocated %d bytes", short, full)
	}
}

func toolLoopPeekBenchmarkBody() []byte {
	result := strings.Repeat("line of output\n", 150)
	body := toolTurns(provider.Anthropic, 200, func(i int) (string, string) {
		return fmt.Sprintf(`{"command":"read file %d"}`, i), result
	}, true)
	return []byte(`{"system":"` + strings.Repeat("Use the tools carefully. ", 3000) + `",` + body[1:])
}

func BenchmarkToolLoopPeek(b *testing.B) {
	body := toolLoopPeekBenchmarkBody()
	for _, mode := range []struct {
		name string
		read func(provider.Protocol, []byte) (*Request, toolLoop, bool)
	}{{"peek", loopIn}, {"full-tail", toolLoopFullTail}} {
		b.Run(mode.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, ok := mode.read(provider.Anthropic, body); ok {
					b.Fatal("different calls taken for a loop")
				}
			}
		})
	}
}

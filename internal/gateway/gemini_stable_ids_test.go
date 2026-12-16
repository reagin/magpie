package gateway

import (
	"slices"
	"testing"

	"github.com/yetone/magpie/internal/gateway/ir"
)

func TestGeminiSynthesizedCallIDsSurviveHistoryReplay(t *testing.T) {
	const body = `{"contents":[
		{"role":"model","parts":[
			{"functionCall":{"name":"lookup","args":{"n":1}}},
			{"functionCall":{"name":"lookup","args":{"n":2}}},
			{"functionCall":{"id":"call_g_1","name":"explicit","args":{}}}]},
		{"role":"user","parts":[
			{"functionResponse":{"name":"lookup","response":{"text":"one"}}},
			{"functionResponse":{"name":"lookup","response":{"text":"two"}}},
			{"functionResponse":{"id":"call_g_1","name":"explicit","response":{"text":"three"}}}]}]}`
	ids := func() []string {
		t.Helper()
		r, err := parseGemini([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		var calls, results []string
		for _, message := range r.Messages {
			for _, part := range message.Parts {
				switch part.Kind {
				case ir.ToolCall:
					calls = append(calls, part.ID)
				case ir.ToolResult:
					results = append(results, part.CallID)
				}
			}
		}
		if !slices.Equal(calls, results) {
			t.Fatalf("call IDs %q do not match result IDs %q", calls, results)
		}
		return calls
	}
	first, replay := ids(), ids()
	if want := []string{"call_g_2", "call_g_3", "call_g_1"}; !slices.Equal(first, want) || !slices.Equal(first, replay) {
		t.Fatalf("first request IDs %q, replay %q; want %q in both", first, replay, want)
	}
}

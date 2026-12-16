package gateway

import (
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/provider"
)

func TestGeminiParallelResultsMatchCurrentCallsAfterInterruption(t *testing.T) {
	up := &fake{t: t, reply: sse(
		`data: {"id":"reply","choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`,
		`data: [DONE]`)}
	setup(t, provider.Chat, up)
	code, body := post(t, "/v1beta/models/fake/m1:streamGenerateContent?alt=sse", `{"contents":[
		{"role":"user","parts":[{"text":"read old"}]},
		{"role":"model","parts":[{"functionCall":{"name":"read","args":{"file":"old"}}}]},
		{"role":"user","parts":[{"text":"read a and b instead"}]},
		{"role":"model","parts":[{"functionCall":{"name":"read","args":{"file":"a"}}},{"functionCall":{"name":"read","args":{"file":"b"}}}]},
		{"role":"user","parts":[{"functionResponse":{"name":"read","response":{"file":"a","lines":[1,2]}}},{"functionResponse":{"name":"read","response":{"file":"b","lines":[3,4]}}}]}
	]}`)
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	calls, results := map[string]string{}, map[string]string{}
	for _, msg := range gjson.GetBytes(up.got, "messages").Array() {
		for _, call := range msg.Get("tool_calls").Array() {
			file := gjson.Get(call.Get("function.arguments").String(), "file").String()
			calls[file] = call.Get("id").String()
		}
		if id := msg.Get("tool_call_id").String(); id != "" {
			results[id] = msg.Get("content").String()
		}
	}
	for file, lines := range map[string]string{"a": `[1,2]`, "b": `[3,4]`} {
		result := gjson.Parse(results[calls[file]])
		if result.Get("file").String() != file || result.Get("lines").Raw != lines {
			t.Errorf("result for %s mismatched: calls %v, results %v", file, calls, results)
		}
	}
}

package gateway

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
)

// codexSideRequest is one of the Codex app's hidden side turns as it sends
// one beside its ChatGPT sign-in: on gpt-6-luna, its own model, whatever
// the conversation is on, with the thread's source in its turn metadata
// and the schema its answer must fill in text.format.
func codexSideRequest(t *testing.T, s *Server, source, schema string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"model":"gpt-6-luna","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Latest message: fixed the login bug"}]}],` +
		`"text":{"format":{"type":"json_schema","name":"codex_output_schema","strict":true,"schema":` + schema + `}}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", codex.Path+"/responses", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("session_id", "side-thread")
	req.Header.Set("x-codex-turn-metadata", `{"thread_source":"`+source+`"}`)
	s.Handler().ServeHTTP(rec, req)
	return rec
}

const (
	sideTitleSchema       = `{"type":"object","properties":{"title":{"type":"string","maxLength":36},"description":{"type":"string"}},"required":["title","description"],"additionalProperties":false}`
	sideDescriptionSchema = `{"type":"object","properties":{"description":{"type":"string"}},"required":["description"],"additionalProperties":false}`
	sideSummarySchema     = `{"type":"object","properties":{"summary":{"type":"string"},"compactSummary":{"type":"string","maxLength":60}},"required":["summary","compactSummary"],"additionalProperties":false}`
)

// A summary on one of magpie's models, with magpie Codex's provider, is
// handed back in the shape its schema asks for too: a model behind the
// Chat API never sees the schema, and the app drops a plain answer.
func TestCodexSummaryOnMagpieProvider(t *testing.T) {
	f := &fake{t: t, reply: sse(
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"Summary: \"Ran the tests\""}}]}`,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`,
		`data: [DONE]`)}
	setup(t, provider.Chat, f)
	s := serverOf(t)
	body := `{"model":"fake/m1","stream":true,"input":"Summarize","text":{"format":{"type":"json_schema","schema":{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}}}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	req.Header.Set("x-codex-turn-metadata", `{"thread_source":"thread_summary"}`)
	s.Handler().ServeHTTP(rec, req)
	if text, _ := outputText(t, rec.Body.String()); rec.Code != 200 || text != `{"summary":"Ran the tests"}` || f.calls != 1 {
		t.Fatalf("summary: %d %q, calls %d", rec.Code, rec.Body.String(), f.calls)
	}
}

func TestSummaryJSON(t *testing.T) {
	long := `{"type":"object","properties":{"summary":{"type":"string"},"compactSummary":{"type":"string","maxLength":10}},"required":["summary","compactSummary"]}`
	var shape codex.TitleShape
	json.Unmarshal([]byte(long), &shape)
	for in, want := range map[string]string{
		"Fixed it":                               `{"compactSummary":"Fixed it","summary":"Fixed it"}`,
		"Fixed the\nlogin bug":                   `{"compactSummary":"Fixed the","summary":"Fixed the login bug"}`,
		`{"summary":"A","compactSummary":"B"}`:   `{"compactSummary":"B","summary":"A"}`,
		"```json\n{\"summary\":\"Fenced\"}\n```": `{"compactSummary":"Fenced","summary":"Fenced"}`,
		// #2690: a label or key in the conversation's language
		"摘要：修好了":       `{"compactSummary":"修好了","summary":"修好了"}`,
		`{"要約":"直した"}`: `{"compactSummary":"直した","summary":"直した"}`,
		"总结党 也是摘要":     `{"compactSummary":"总结党 也是摘要","summary":"总结党 也是摘要"}`,
		"":             "",
		"{broken":      "",
	} {
		if got := summaryJSON(in, shape); got != want {
			t.Errorf("summaryJSON(%q) = %s, want %s", in, got, want)
		}
	}
	if got := summaryJSON("Ran the tests", codex.TitleShape{}); got != `{"summary":"Ran the tests"}` {
		t.Errorf("no shape: %s", got)
	}
}

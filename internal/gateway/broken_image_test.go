package gateway

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// TestCutPNGReachesCopilotAsText is the report through the gateway: Claude
// Code's conversation on Copilot's Gemini holds a PNG cut before its IEND,
// which Copilot answers 400 "invalid request body". The turn is answered:
// the picture goes as a line of text, the rest as it was.
func TestCutPNGReachesCopilotAsText(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	raw := pngBytes.Bytes()
	cut := base64.StdEncoding.EncodeToString(raw[:len(raw)-12])
	var sent []string
	var refused atomic.Int32
	copilotTurnFake(t, map[string]string{"gemini-3.8-flash": `["/chat/completions"]`}, nil,
		func(m string, b []byte) bool {
			if bytes.Contains(b, []byte(cut)) {
				refused.Add(1)
				return true
			}
			return false
		}, "invalid request body", http.StatusBadRequest, &sent)
	req := `{"model":"copilot/gemini-3.8-flash","max_tokens":100,"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"read the screenshot"}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/tmp/shot.png"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + cut + `"}}]},{"type":"text","text":"what does it say?"}]}]}`
	rec := httptest.NewRecorder()
	serverOf(t).Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(req)))
	if rec.Code != http.StatusOK || refused.Load() != 0 {
		t.Fatalf("%d, refused %d times: %s", rec.Code, refused.Load(), rec.Body.String())
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "[Image omitted:") || !strings.Contains(sent[0], "what does it say?") {
		t.Fatalf("sent %q", sent)
	}
}

// TestCopilotBareUnderWindowIsNoOverflowToClaudeCode: Copilot's bare 400
// for a Gemini turn under the model's window reaches Claude Code as the
// invalid request it is, not "prompt is too long", which had it compact,
// and its compaction refused the same way (yuushabu_buyinn on X).
func TestCopilotBareUnderWindowIsNoOverflowToClaudeCode(t *testing.T) {
	var sent []string
	copilotTurnFake(t, map[string]string{"gemini-3.8-flash": `["/chat/completions"]`}, nil,
		func(string, []byte) bool { return true }, "invalid request body", http.StatusBadRequest, &sent)
	var p *provider.Provider
	for _, e := range provider.Served() {
		if e.ID == "copilot/gemini-3.8-flash" {
			p = e.Provider
		}
	}
	if p == nil {
		t.Fatal("Copilot serves no gemini-3.8-flash")
	}
	if err := provider.SetContext(*p, "gemini-3.8-flash", 2000); err != nil {
		t.Fatal(err)
	}
	// about 1750 tokens of the 2000 window: past 0.8 of it, under it
	text := strings.Repeat("word ", 1400)
	req := `{"model":"copilot/gemini-3.8-flash","max_tokens":100,"messages":[{"role":"user","content":"` + text + `"}]}`
	rec := httptest.NewRecorder()
	serverOf(t).Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(req)))
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || overflowTold(body) || !strings.Contains(body, "invalid request body") || !strings.Contains(body, "invalid_request_error") {
		t.Fatalf("%d %s", rec.Code, body)
	}
}

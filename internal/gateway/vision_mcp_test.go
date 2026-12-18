package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/usage/budget"
)

// visionPost sends one JSON-RPC body to the image recognition MCP server
// through h, from addr, with hdr as name, value pairs.
func visionPost(h http.Handler, addr, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, mcpserver.VisionPath, strings.NewReader(body))
	r.RemoteAddr = addr
	r.Host = "127.0.0.1:3425"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// analyzeCall is a tools/call of analyze_image with image and, when it
// isn't "", prompt.
func analyzeCall(image, prompt string) string {
	args := map[string]string{"image": image}
	if prompt != "" {
		args["prompt"] = prompt
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "analyze_image", "arguments": args}})
	return string(b)
}

// pngFile is a file whose bytes read as a PNG, in a test's folder.
func pngFile(t *testing.T) (string, string) {
	t.Helper()
	b := append([]byte("\x89PNG\r\n\x1a\n"), "pixels"...)
	p := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p, base64.StdEncoding.EncodeToString(b)
}

// magpie's image recognition is an MCP server of its own beside the web
// search's (JonahFu on X): an agent lists one analyze_image tool and calls
// it with a file on this computer, and the model that describes images
// answers — with a full description, or what the prompt asks.
func TestVisionMCPAnalyzesImage(t *testing.T) {
	s, u := eyed(t)
	h := lanGuard(s.Handler())
	const here = "127.0.0.1:50000"

	init := readMCP(t, visionPost(h, here, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`))
	if init.Error != nil || init.Result.ProtocolVersion != "2025-06-18" || init.Result.ServerInfo.Name != "magpie-vision" {
		t.Fatalf("initialize: %+v", init)
	}
	list := readMCP(t, visionPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if len(list.Result.Tools) != 2 || list.Result.Tools[0].Name != "analyze_image" || list.Result.Tools[1].Name != mcpserver.JobResultTool || !slices.Equal(list.Result.Tools[0].InputSchema.Required, []string{"image"}) {
		t.Fatalf("tools/list: %+v", list)
	}

	file, b64 := pngFile(t)
	m := readMCP(t, visionPost(h, here, analyzeCall(file, ""), "User-Agent", "claude-code/2.1.0"))
	if m.Result.IsError || len(m.Result.Content) != 1 || m.Result.Content[0].Text != "A red square with the word HELLO in it." {
		t.Fatalf("a file: %+v", m)
	}
	sent := u.sent("eye")
	if len(sent) != 1 || !strings.Contains(sent[0], "data:image/png;base64,"+b64) || !strings.Contains(sent[0], "Describe this image.") {
		t.Fatalf("the describer was sent %q", sent)
	}
	// asked something of it: the prompt goes with the image
	if m := readMCP(t, visionPost(h, here, analyzeCall("data:image/png;base64,aGVsbG8=", "What does the dialog say?"))); m.Result.IsError {
		t.Fatalf("a data URL with a prompt: %+v", m)
	}
	sent = u.sent("eye")
	if len(sent) != 2 || !strings.Contains(sent[1], "What does the dialog say?") || !strings.Contains(sent[1], "aGVsbG8=") || !strings.Contains(sent[1], "answer what it asks") {
		t.Fatalf("asked %q", sent[1:])
	}
	var routed *Route
	for _, r := range s.Trace(context.Background(), 0, 0).Routes {
		if r.Kind == "vision" && r.For != nil && r.For.Agent == "claude-code" {
			routed = &r
		}
	}
	if routed == nil || !routed.For.MCP {
		t.Fatalf("route %+v", routed)
	}

	// what isn't an image it can read is the tool's error, the describer
	// asked nothing
	notImage := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(notImage, []byte("hello"), 0o644)
	for _, bad := range []string{"", "shot.png", notImage, filepath.Dir(notImage), filepath.Join(t.TempDir(), "gone.png"), "data:text/plain;base64,aGk="} {
		if m := readMCP(t, visionPost(h, here, analyzeCall(bad, ""))); !m.Result.IsError {
			t.Fatalf("%q: %+v", bad, m)
		}
	}
	if n := len(u.sent("eye")); n != 2 {
		t.Fatalf("the describer was asked %d times", n)
	}
	if m := readMCP(t, visionPost(h, here, analyzeCall(filepath.Join(t.TempDir(), "x"), ""))); !strings.Contains(m.Result.Content[0].Text, "couldn't read") {
		t.Fatalf("a missing file: %+v", m)
	}
}

// Image recognition off, or no model that sees: the tool's error says
// where to pick one.
func TestVisionMCPWithNoSeer(t *testing.T) {
	_, _ = eyed(t)
	noVision(t)
	m := readMCP(t, visionPost(lanGuard(serverOf(t).Handler()), "127.0.0.1:50000", analyzeCall("data:image/png;base64,aGVsbG8=", "")))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "Extensions → MCP → Built-in tools → Image recognition") {
		t.Fatalf("%+v", m)
	}
	fresh(t)
	m = readMCP(t, visionPost(lanGuard(serverOf(t).Handler()), "127.0.0.1:50000", analyzeCall("data:image/png;base64,aGVsbG8=", "")))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "no model that sees images") {
		t.Fatalf("%+v", m)
	}
}

// The server is a gateway route like the others: another computer reaches
// it only while magpie is shared and with a gateway key, a web page is
// turned away, and a file path is read only for an agent on this computer —
// a shared magpie's files aren't its callers'.
func TestVisionMCPGuarded(t *testing.T) {
	s, u := eyed(t)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	h := lanGuard(s.Handler())
	file, _ := pngFile(t)
	const there = "192.0.2.7:4000"
	if w := visionPost(h, there, analyzeCall(file, "")); w.Code != http.StatusForbidden {
		t.Fatalf("not shared: %d %s", w.Code, w.Body.String())
	}
	_, secrets := newCaller(t, "Laptop")
	if w := visionPost(h, there, analyzeCall(file, "")); w.Code != http.StatusUnauthorized {
		t.Fatalf("shared, no key: %d %s", w.Code, w.Body.String())
	}
	if w := visionPost(h, "127.0.0.1:50000", analyzeCall(file, ""), "Origin", "http://localhost:5173"); w.Code != http.StatusForbidden {
		t.Fatalf("a page on this computer: %d %s", w.Code, w.Body.String())
	}
	m := readMCP(t, visionPost(h, there, analyzeCall(file, ""), "Authorization", "Bearer "+secrets[0]))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "only for an agent on the computer magpie runs on") {
		t.Fatalf("another computer's file path: %+v", m)
	}
	// through a tunnel to this computer, too
	if m := readMCP(t, visionPost(h, "127.0.0.1:50000", analyzeCall(file, ""), "Authorization", "Bearer "+secrets[0], "X-Forwarded-For", "203.0.113.9")); !m.Result.IsError {
		t.Fatalf("a proxied file path: %+v", m)
	}
	if n := len(u.sent("eye")); n != 0 {
		t.Fatalf("the describer was asked %d times", n)
	}
	m = readMCP(t, visionPost(h, there, analyzeCall("data:image/png;base64,aGVsbG8=", ""), "Authorization", "Bearer "+secrets[0]))
	if m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "HELLO") {
		t.Fatalf("shared, a data URL with its key: %+v", m)
	}
}

// A gateway key past its limit looks at no more images through the server.
func TestVisionMCPHeldToKeyLimit(t *testing.T) {
	s, u := eyed(t)
	budget.Forget()
	pinLimitClock(t)
	calls := limitedUpstream(t, 0)
	keys, secrets := newCaller(t, "Capped")
	setLimit(t, keys[0].ID, &access.Limit{Period: "day", Tokens: 700})
	h := lanGuard(s.Handler())
	for range 2 {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatReq))
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("Authorization", "Bearer "+secrets[0])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	m := readMCP(t, visionPost(h, "127.0.0.1:5000", analyzeCall("data:image/png;base64,aGVsbG8=", ""), "Authorization", "Bearer "+secrets[0]))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, `"Capped"`) {
		t.Fatalf("a spent key: %+v", m)
	}
	if n := len(u.sent("eye")); n != 0 {
		t.Fatalf("a spent key's image was looked at %d times", n)
	}
	// without a key, from this computer, it looks
	if m := readMCP(t, visionPost(h, "127.0.0.1:5000", analyzeCall("data:image/png;base64,aGVsbG8=", ""))); m.Result.IsError {
		t.Fatalf("keyless: %+v", m)
	}
	// plugins/budget off: a key held to a limit looks at nothing, however
	// much it has left
	withoutLimits(t)
	setLimit(t, keys[0].ID, &access.Limit{Period: "day", Tokens: 100000})
	looked := len(u.sent("eye"))
	m = readMCP(t, visionPost(h, "127.0.0.1:5000", analyzeCall("data:image/png;base64,aGVsbG8=", ""), "Authorization", "Bearer "+secrets[0]))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "no limiter serves it") {
		t.Fatalf("off: %+v", m)
	}
	if n := len(u.sent("eye")); n != looked {
		t.Fatalf("off: a limited key's image was looked at")
	}
}

// A recognition that takes longer than a call should wait goes on as a job
// (a long recording took the router's whole 50 s and failed): the call
// answers with an id to wait on, and tells an agent that asked how it goes
// meanwhile; job_result gives what was found, as text and as
// structuredContent, to the key that asked and no other.
func TestVisionMCPLongCallIsAJob(t *testing.T) {
	s, u := eyed(t)
	u.hold = make(chan struct{})
	t.Cleanup(s.mediaStore.Running.Wait)
	answer := sync.OnceFunc(func() { close(u.hold) })
	t.Cleanup(answer)
	was, wasPing := mcpserver.JobWithin, mcpserver.JobPing
	t.Cleanup(func() { mcpserver.JobWithin, mcpserver.JobPing = was, wasPing })
	mcpserver.JobWithin, mcpserver.JobPing = 300*time.Millisecond, 20*time.Millisecond
	h := lanGuard(s.Handler())
	const there = "192.0.2.7:4000"
	_, secrets := newCaller(t, "Mine", "Theirs")

	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"analyze_image","arguments":{"image":"data:image/png;base64,aGVsbG8="},"_meta":{"progressToken":"p1"}}}`
	w := visionPost(h, there, call, "Authorization", "Bearer "+secrets[0])
	var notes []map[string]any
	var res struct {
		Content           []struct{ Text string }
		IsError           bool
		StructuredContent map[string]any
	}
	for _, line := range strings.Split(w.Body.String(), "\n") {
		d, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var m struct {
			Method string
			Params map[string]any
			Result json.RawMessage
		}
		json.Unmarshal([]byte(d), &m)
		if m.Method == "notifications/progress" {
			notes = append(notes, m.Params)
		} else if m.Result != nil {
			json.Unmarshal(m.Result, &res)
		}
	}
	if len(notes) < 2 || notes[0]["progressToken"] != "p1" || notes[1]["progress"].(float64) <= notes[0]["progress"].(float64) || !strings.Contains(notes[0]["message"].(string), "still being looked at") {
		t.Fatalf("progress %v in %s", notes, w.Body)
	}
	id, _ := res.StructuredContent["id"].(string)
	if res.IsError || res.StructuredContent["status"] != "running" || id == "" || !strings.Contains(res.Content[0].Text, mcpserver.JobResultTool) || !strings.Contains(res.Content[0].Text, id) {
		t.Fatalf("still looking: %+v", res)
	}

	wait := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"job_result","arguments":{"id":"` + id + `"}}}`
	if m := readMCP(t, visionPost(h, there, wait, "Authorization", "Bearer "+secrets[1])); !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "no job is") {
		t.Fatalf("another key: %+v", m)
	}
	// job_result goes with the tools whose jobs it waits on: a key held to
	// analyze_image lists it and may call it
	seer := keyHeldToMCP(t, "Seer", "magpie-vision/analyze_image")
	if got := listedNames(t, readMCP(t, visionPost(h, there, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "Authorization", "Bearer "+seer))); !slices.Equal(got, []string{mcpserver.VisionTool, mcpserver.JobResultTool, mcpserver.UploadTool}) {
		t.Fatalf("a key held to analyze_image lists %v", got)
	}
	if m := readMCP(t, visionPost(h, there, wait, "Authorization", "Bearer "+seer)); !strings.Contains(m.Result.Content[0].Text, "no job is") {
		t.Fatalf("a key held to analyze_image: %+v", m)
	}
	answer()
	mcpserver.JobWithin = 10 * time.Second
	w = visionPost(h, there, wait, "Authorization", "Bearer "+secrets[0])
	json.Unmarshal(w.Body.Bytes(), &struct{ Result any }{&res})
	if res.IsError || res.Content[0].Text != "A red square with the word HELLO in it." || res.StructuredContent["status"] != "done" || res.StructuredContent["text"] != res.Content[0].Text {
		t.Fatalf("waited on: %s", w.Body)
	}
	if n := len(u.sent("eye")); n != 1 {
		t.Fatalf("the describer was asked %d times", n)
	}
}

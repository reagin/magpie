package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// speechPost sends one JSON-RPC body to the speech to text MCP server
// through h, from addr.
func speechPost(h http.Handler, addr, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, mcpserver.SpeechPath, strings.NewReader(body))
	r.RemoteAddr = addr
	r.Host = "127.0.0.1:3425"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// transcribeCall is a tools/call of transcribe_audio with args.
func transcribeCall(args map[string]string) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": mcpserver.TranscribeTool, "arguments": args}})
	return string(b)
}

// magpie's speech to text is an MCP server of its own: an agent lists one
// transcribe_audio tool and calls it with audio as a file on this computer
// or a data URL, and the model Settings picks answers through
// /v1/audio/transcriptions, its language and prompt passed on.
func TestSpeechMCPTranscribes(t *testing.T) {
	s, sc := scribed(t)
	h := lanGuard(s.Handler())
	const here = "127.0.0.1:50000"

	init := readMCP(t, speechPost(h, here, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`))
	if init.Error != nil || init.Result.ServerInfo.Name != mcpserver.SpeechServerName {
		t.Fatalf("initialize: %+v", init)
	}
	list := readMCP(t, speechPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if len(list.Result.Tools) != 1 || list.Result.Tools[0].Name != mcpserver.TranscribeTool || !slices.Equal(list.Result.Tools[0].InputSchema.Required, []string{"audio"}) {
		t.Fatalf("tools/list: %+v", list)
	}

	m := readMCP(t, speechPost(h, here, transcribeCall(map[string]string{"audio": "data:audio/webm;base64," + base64.StdEncoding.EncodeToString(voice), "language": "zh", "prompt": "magpie"})))
	if m.Result.IsError || len(m.Result.Content) != 1 || m.Result.Content[0].Text != "Hello from the magpie." {
		t.Fatalf("a data URL: %+v", m)
	}
	file := filepath.Join(t.TempDir(), "memo.mp3")
	if err := os.WriteFile(file, voice, 0o644); err != nil {
		t.Fatal(err)
	}
	if m = readMCP(t, speechPost(h, here, transcribeCall(map[string]string{"audio": file}))); m.Result.IsError || m.Result.Content[0].Text != "Hello from the magpie." {
		t.Fatalf("a file: %+v", m)
	}
	sent, types := sc.got("/v1/audio/transcriptions")
	if len(sent) != 2 {
		t.Fatalf("vendor was sent %d forms", len(sent))
	}
	vals, audio := formOf(t, types[0], sent[0])
	if !bytes.Equal(audio, voice) || vals["file type"] != "audio/webm" || vals["model"] != "whisper-1" || vals["language"] != "zh" || vals["prompt"] != "magpie" {
		t.Fatalf("first form %v (%d bytes)", vals, len(audio))
	}
	if vals, _ = formOf(t, types[1], sent[1]); vals["filename"] != "memo.mp3" || vals["file type"] != "audio/mpeg" {
		t.Fatalf("second form %v", vals)
	}
}

// What can't be transcribed is said, and nothing is sent: a path that
// isn't absolute, a data URL that isn't audio, a URL on this computer's
// own network, a file of another kind; with speech to text off the tool
// isn't listed and a call says how to turn it on.
func TestSpeechMCPRefusals(t *testing.T) {
	s, sc := scribed(t)
	h := lanGuard(s.Handler())
	const here = "127.0.0.1:50000"
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(voice) }))
	t.Cleanup(local.Close)
	text := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(text, []byte("plain words, not audio"), 0o644)
	for audio, want := range map[string]string{
		"memo.mp3":                     "absolute file path",
		"data:image/png;base64,iVBORw": "data URL of audio",
		local.URL + "/memo.mp3":        "couldn't download",
		text:                           "isn't audio",
	} {
		m := readMCP(t, speechPost(h, here, transcribeCall(map[string]string{"audio": audio})))
		if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, want) {
			t.Fatalf("%s: %+v", audio, m)
		}
	}
	if sent, _ := sc.got("/v1/audio/transcriptions"); len(sent) != 0 {
		t.Fatalf("vendor was sent %d forms", len(sent))
	}

	pickSpeech(t, "off", "")
	if list := readMCP(t, speechPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)); len(list.Result.Tools) != 0 {
		t.Fatalf("listed while off: %+v", list)
	}
	m := readMCP(t, speechPost(h, here, transcribeCall(map[string]string{"audio": "data:audio/webm;base64," + base64.StdEncoding.EncodeToString(voice)})))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "Speech to text is off") {
		t.Fatalf("off: %+v", m)
	}
}

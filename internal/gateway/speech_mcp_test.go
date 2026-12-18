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
	"github.com/yetone/magpie/internal/settings"
)

// speechPost sends one JSON-RPC body to the speech to text MCP server
// through h, from addr.
func speechPost(h http.Handler, addr, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, mcpserver.SpeechPath, strings.NewReader(body))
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

// transcribeCall is a tools/call of speech_to_text with args.
func transcribeCall(args map[string]string) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": mcpserver.SpeechToTextTool, "arguments": args}})
	return string(b)
}

// magpie's speech to text is an MCP server of its own: an agent lists one
// speech_to_text tool and calls it with audio as a file on this computer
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
	// and job_result, to wait on a long recording with
	if len(list.Result.Tools) != 2 || list.Result.Tools[0].Name != mcpserver.SpeechToTextTool || list.Result.Tools[1].Name != mcpserver.JobResultTool || !slices.Equal(list.Result.Tools[0].InputSchema.Required, []string{"audio"}) {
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

// speakCall is a tools/call of text_to_speech with args.
func speakCall(args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": mcpserver.TextToSpeechTool, "arguments": args}})
	return string(b)
}

// text_to_speech reads text aloud with the model Settings picks, through
// /v1/audio/speech: in the voice and format the agent asks, else the
// user's defaults (alloy and mp3 when they set none), and the audio is
// kept for an hour at a URL the answer gives. Only the tool whose model
// exists is listed. What can't be read is said, and nothing is sent.
func TestSpeechMCPSpeaks(t *testing.T) {
	s, sp := speakerUp(t)
	st := settings.Load()
	st.SpeechVoice = "coral"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	h := lanGuard(s.Handler())
	const here = "127.0.0.1:50000"

	list := readMCP(t, speechPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if len(list.Result.Tools) != 2 || list.Result.Tools[0].Name != mcpserver.TextToSpeechTool || !slices.Equal(list.Result.Tools[0].InputSchema.Required, []string{"text"}) {
		t.Fatalf("tools/list with a speech model alone: %+v", list)
	}

	w := speechPost(h, here, speakCall(map[string]any{"text": "你好，我是喜鹊", "speed": 1.5, "instructions": "warm"}))
	m := readMCP(t, w)
	if m.Result.IsError || len(m.Result.Content) != 1 || !strings.Contains(m.Result.Content[0].Text, "Read aloud with voice/gpt-4o-mini-tts as mp3") {
		t.Fatalf("text_to_speech: %+v", m)
	}
	sent, _ := sp.got()
	var vendor map[string]any
	if len(sent) != 1 || json.Unmarshal(sent[0], &vendor) != nil || vendor["model"] != "gpt-4o-mini-tts" || vendor["input"] != "你好，我是喜鹊" ||
		vendor["voice"] != "coral" || vendor["response_format"] != "mp3" || vendor["speed"] != 1.5 || vendor["instructions"] != "warm" {
		t.Fatalf("vendor was sent %s", sent)
	}
	var meta struct {
		Result struct {
			Meta map[string][]mcpserver.MadeFile `json:"_meta"`
		}
	}
	json.Unmarshal(w.Body.Bytes(), &meta)
	files := meta.Result.Meta[mcpserver.FilesMeta]
	if len(files) != 1 || !strings.Contains(files[0].URL, mcpserver.FilesPath) || !strings.HasSuffix(strings.Split(files[0].URL, "?")[0], ".mp3") || !strings.Contains(m.Result.Content[0].Text, files[0].URL) {
		t.Fatalf("files %+v", files)
	}
	r := httptest.NewRequest(http.MethodGet, files[0].URL, nil)
	r.RemoteAddr = here
	got := httptest.NewRecorder()
	h.ServeHTTP(got, r)
	if got.Code != 200 || got.Header().Get("Content-Type") != "audio/mpeg" || !bytes.Equal(got.Body.Bytes(), mp3) {
		t.Fatalf("the audio's URL: %d %q, %d bytes", got.Code, got.Header().Get("Content-Type"), got.Body.Len())
	}

	// a client of a version that takes resource links is given the audio
	// as one too, and as structuredContent
	var linked struct {
		Result struct {
			Content []struct {
				Type, URI, MimeType string
			}
			StructuredContent struct {
				Status string
				Files  []struct{ URL, MimeType string }
			}
		}
	}
	json.Unmarshal(speechPost(h, here, speakCall(map[string]any{"text": "hi"}), "MCP-Protocol-Version", "2025-06-18").Body.Bytes(), &linked)
	if c := linked.Result.Content; len(c) != 2 || c[1].Type != "resource_link" || c[1].MimeType != "audio/mpeg" || !strings.Contains(c[1].URI, mcpserver.FilesPath) ||
		linked.Result.StructuredContent.Status != "done" || len(linked.Result.StructuredContent.Files) != 1 || linked.Result.StructuredContent.Files[0].URL != c[1].URI {
		t.Fatalf("a link: %+v", linked)
	}

	// the agent's own voice and format over the defaults
	readMCP(t, speechPost(h, here, speakCall(map[string]any{"text": "hi", "voice": "nova", "format": "wav"})))
	if sent, _ = sp.got(); len(sent) != 3 || !bytes.Contains(sent[2], []byte(`"voice":"nova"`)) || !bytes.Contains(sent[2], []byte(`"response_format":"wav"`)) {
		t.Fatalf("vendor was sent %s", sent[len(sent)-1])
	}

	for name, args := range map[string]map[string]any{
		"no text":      {"text": "  "},
		"too long":     {"text": strings.Repeat("长", mcpserver.SpeakTextMost+1)},
		"a format":     {"text": "hi", "format": "ogg"},
		"a fast speed": {"text": "hi", "speed": 9},
	} {
		if m := readMCP(t, speechPost(h, here, speakCall(args))); !m.Result.IsError {
			t.Errorf("%s: %+v", name, m)
		}
	}
	if sent, _ = sp.got(); len(sent) != 3 {
		t.Fatalf("refused calls reached the vendor: %d bodies", len(sent))
	}

	pickSpeech(t, "", "off")
	if list = readMCP(t, speechPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)); len(list.Result.Tools) != 0 {
		t.Fatalf("listed while off: %+v", list)
	}
	if m = readMCP(t, speechPost(h, here, speakCall(map[string]any{"text": "hi"}))); !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "Text to speech is off") {
		t.Fatalf("off: %+v", m)
	}
}

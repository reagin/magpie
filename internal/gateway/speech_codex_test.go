package gateway

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

func nativeAudioForm(t *testing.T, name, ctype string, audio []byte, fields ...string) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for i := 0; i < len(fields); i += 2 {
		if err := form.WriteField(fields[i], fields[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if name != "" {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
		h.Set("Content-Type", ctype)
		part, err := form.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(audio); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), form.FormDataContentType()
}

func codexDictationBackend(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	up := httptest.NewServer(handler)
	t.Cleanup(up.Close)
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = was })
}

func TestCodexDictationNative(t *testing.T) {
	codexSignedIn(t)
	codexDictationBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/transcribe" || r.Method != http.MethodPost {
			t.Errorf("upstream request = %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Accept") != "application/json" || r.Header.Get("chatgpt-account-id") != "acct-1" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error("dictation must ask for JSON with subscription authentication")
		}
		form, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		var names []string
		for {
			part, err := form.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Error(err)
				break
			}
			b, err := io.ReadAll(part)
			if err != nil {
				t.Error(err)
			}
			names = append(names, part.FormName())
			switch part.FormName() {
			case "file":
				if string(b) != "sample" || part.FileName() != "audio.webm" || part.Header.Get("Content-Type") != "audio/webm" {
					t.Errorf("upstream file = %s %s %q", part.FileName(), part.Header.Get("Content-Type"), b)
				}
			case "language":
				if string(b) != "zh-CN" {
					t.Errorf("upstream language = %q", b)
				}
			}
		}
		if !slices.Equal(names, []string{"file", "language"}) {
			t.Errorf("upstream fields = %v", names)
		}
		io.WriteString(w, `{"text":"你好。","asset_pointer":"opaque"}`)
	})
	s := serverOf(t)
	for _, tc := range []struct{ format, mime, response, ctype string }{
		{"", "audio/webm; codecs=opus", `{"text":"你好。"}`, "application/json"},
		{"text", "application/octet-stream", "你好。", "text/plain; charset=utf-8"},
		{"verbose_json", "audio/webm", `{"language":"zh-CN","segments":[],"task":"transcribe","text":"你好。"}`, "application/json"},
	} {
		body, ctype := nativeAudioForm(t, "clip.webm", tc.mime, []byte("sample"), "model", "codex/codex-transcribe", "language", "zh-CN", "prompt", "hint", "response_format", tc.format)
		code, h, out := postAudio(t, s, "/v1/audio/transcriptions", ctype, body)
		if code != 200 || h.Get("Content-Type") != tc.ctype || out != tc.response {
			t.Errorf("%q dictation = %d %s %s", tc.format, code, h.Get("Content-Type"), out)
		}
	}
}

func TestCodexDictationDiscovery(t *testing.T) {
	codexSignedIn(t)
	codexDictationBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/transcribe" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"text":""}`)
	})
	s := serverOf(t)
	const model = "codex/codex-transcribe"
	if first := FirstServing(catalog.ServesTranscription); first != model {
		t.Errorf("automatic transcription = %q", first)
	}
	if all := ServingAll(catalog.ServesTranscription); !slices.Equal(all, []string{model}) {
		t.Errorf("transcription models = %v", all)
	}
	check := s.CheckPipeline(context.Background(), PipelineTranscription)
	if !check.OK || check.Model != model {
		t.Errorf("transcription quick check = %+v", check)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models?kind=transcription", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"codex/codex-transcribe"`) || !strings.Contains(rec.Body.String(), `"display_name":"Dictation"`) {
		t.Errorf("transcription model list = %d %s", rec.Code, rec.Body)
	}
	if err := provider.SaveGroup(provider.Group{ID: "stt", Name: "STT", Members: []string{model}}); err != nil {
		t.Fatal(err)
	}
	if !AudioGroup(catalog.ServesTranscription, "group/stt") {
		t.Error("saved group is missing its transcription model")
	}
	body, ctype := nativeAudioForm(t, "clip.ogg", "audio/ogg", []byte("sample"), "model", "group/stt")
	if code, _, out := postAudio(t, s, "/v1/audio/transcriptions", ctype, body); code != 200 || out != `{"text":""}` {
		t.Errorf("saved group transcription = %d %s", code, out)
	}
	st := settings.Load()
	st.SpeechToText = model
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	const alias = "codex/office-dictation"
	if _, changed, err := provider.SetModelID(model, "office-dictation"); err != nil || !changed {
		t.Fatalf("rename dictation: changed=%v err=%v", changed, err)
	}
	if got := AudioMissingOf(catalog.ServesTranscription, alias); got != "" {
		t.Fatalf("renamed transcription model is missing: %q", got)
	}
	if got := settings.Load().SpeechToText; got != alias {
		t.Errorf("saved speech model = %q, want %q", got, alias)
	}
	if check := s.CheckPipeline(context.Background(), PipelineTranscription); !check.OK || check.Model != alias {
		t.Errorf("renamed transcription quick check = %+v", check)
	}
}

func TestCodexDictationAccountFailover(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	p, err := provider.Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	p.AccountModels = map[string][]string{
		"me@example.com": {"gpt-5.5"}, "spare@example.com": {"gpt-5.5"},
	}
	if err := provider.Save(*p); err != nil {
		t.Fatal(err)
	}
	var tried []string
	var mu sync.Mutex
	codexDictationBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/transcribe" {
			http.NotFound(w, r)
			return
		}
		acct := r.Header.Get("chatgpt-account-id")
		mu.Lock()
		tried = append(tried, acct)
		mu.Unlock()
		if acct == "acct-1" {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","resets_in_seconds":7200}}`)
			return
		}
		io.WriteString(w, `{"text":"spare"}`)
	})
	for _, user := range []string{"me@example.com", "spare@example.com"} {
		if err := catalog.SaveLive("codex@"+provider.KeyID(user), provider.CodexBase, []catalog.Model{{ID: "gpt-5.5"}}); err != nil {
			t.Fatal(err)
		}
	}
	body, ctype := nativeAudioForm(t, "clip.wav", "application/octet-stream", []byte("sample"), "model", "codex/codex-transcribe")
	if code, _, out := postAudio(t, serverOf(t), "/v1/audio/transcriptions", ctype, body); code != 200 || out != `{"text":"spare"}` {
		t.Errorf("account failover = %d %s", code, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(tried, []string{"acct-1", "acct-2"}) {
		t.Errorf("accounts asked = %v", tried)
	}
}

func TestCodexDictationRefusesUnsupportedRequests(t *testing.T) {
	codexSignedIn(t)
	codexDictationBackend(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid dictation reached %s", r.URL.Path)
		http.NotFound(w, r)
	})
	s := serverOf(t)
	for _, tc := range []struct{ operation, name, mime, format, want string }{
		{"translations", "clip.wav", "audio/wav", "", "no translation"},
		{"transcriptions", "clip.wav", "audio/wav", "srt", "response_format"},
		{"transcriptions", "clip.flac", "audio/flac", "", "wav, mp3, m4a, webm or ogg"},
		{"transcriptions", "", "", "", "file"},
	} {
		body, ctype := nativeAudioForm(t, tc.name, tc.mime, []byte("sample"), "model", "codex/codex-transcribe", "response_format", tc.format)
		if code, _, out := postAudio(t, s, "/v1/audio/"+tc.operation, ctype, body); code != 400 || !strings.Contains(out, tc.want) {
			t.Errorf("dictation refusal for %+v = %d %s", tc, code, out)
		}
	}
}

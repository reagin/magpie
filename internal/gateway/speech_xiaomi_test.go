package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

const mimoTranscriber = "xiaomi/mimo-v2.5-asr"

func xiaomiASRBackend(t *testing.T, preset string, handler http.HandlerFunc) {
	t.Helper()
	fresh(t)
	up := httptest.NewServer(handler)
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "xiaomi", Name: "Xiaomi MiMo", Preset: preset,
		Chat: up.URL + "/v1", Key: "test-key", Models: []string{"mimo-v2.5-asr", "mimo-v2.6-flash"}}); err != nil {
		t.Fatal(err)
	}
}

func TestXiaomiASRNative(t *testing.T) {
	var got struct {
		Model    string `json:"model"`
		Stream   *bool  `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type       string `json:"type"`
				InputAudio struct {
					Data   string `json:"data"`
					Format string `json:"format"`
				} `json:"input_audio"`
			} `json:"content"`
		} `json:"messages"`
		ASROptions struct {
			Language string `json:"language"`
		} `json:"asr_options"`
	}
	var requestBody atomic.Pointer[[]byte]
	xiaomiASRBackend(t, "xiaomi", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("upstream request = %s %s %s", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("Accept") != "application/json" {
			t.Error("MiMo requests must use the API key and ask for JSON")
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requestBody.Store(&b)
		io.WriteString(w, `{"choices":[{"message":{"content":"你好。"}}],"usage":{"prompt_tokens":120,"completion_tokens":8,"seconds":3.5}}`)
	})
	chatRate := 2.0
	if err := provider.SetEndpointPriceRate("xiaomi", provider.Chat, &chatRate); err != nil {
		t.Fatal(err)
	}
	installMediaPrices(t, `{"xiaomi":{"models":{"mimo-v2.5-asr":{"type":"transcription","canonical_id":"xiaomi/mimo-v2.5-asr","cost":{"audio":{"input":{"unit":"second","price":0.01}}}}}}}`)
	s := serverOf(t)
	if first := FirstServing(catalog.ServesTranscription); first != mimoTranscriber {
		t.Errorf("automatic transcription = %q", first)
	}
	if _, changed, err := provider.SetModelID(mimoTranscriber, "office-asr"); err != nil || !changed {
		t.Fatalf("rename MiMo ASR: changed=%v err=%v", changed, err)
	}
	for _, tc := range []struct{ format, file, mime, language, asrLang, ctype, transcript string }{
		{"", "wav", "audio/wav", "zh-CN", "zh", "application/json", `{"text":"你好。"}`},
		{"text", "mp3", "audio/mpeg", "", "", "text/plain; charset=utf-8", "你好。"},
		{"verbose_json", "wav", "audio/wav", "en-US", "en", "application/json", `{"duration":3.5,"language":"en-US","segments":[],"task":"transcribe","text":"你好。"}`},
	} {
		body, ctype := nativeAudioForm(t, "clip."+tc.file, "application/octet-stream", []byte("sample"), "model", "xiaomi/office-asr", "language", tc.language, "prompt", "ignore me", "response_format", tc.format)
		code, h, out := postAudio(t, s, "/v1/audio/transcriptions", ctype, body)
		if code != 200 || h.Get("Content-Type") != tc.ctype || out != tc.transcript {
			t.Errorf("%q transcription = %d %s %s", tc.format, code, h.Get("Content-Type"), out)
		}
		assertMediaCost(t, 0.07)
		if record := lastUsage(t); record.Model != "office-asr" || provider.EndpointCalled(record.Endpoint) != provider.Chat {
			t.Errorf("usage model = %q, endpoint = %q, want office-asr and Chat Completions upstream", record.Model, record.Endpoint)
		}
		b := requestBody.Swap(nil)
		if b == nil {
			continue
		}
		got.ASROptions.Language = ""
		if err := json.Unmarshal(*b, &got); err != nil {
			t.Fatal(err)
		}
		if got.Model != "mimo-v2.5-asr" || got.Stream == nil || *got.Stream || got.ASROptions.Language != tc.asrLang ||
			len(got.Messages) != 1 || got.Messages[0].Role != "user" || len(got.Messages[0].Content) != 1 {
			t.Fatalf("unexpected ASR request: %s", *b)
		}
		part := got.Messages[0].Content[0]
		want := "data:" + tc.mime + ";base64," + base64.StdEncoding.EncodeToString([]byte("sample"))
		if part.Type != "input_audio" || part.InputAudio.Data != want || part.InputAudio.Format != tc.file || bytes.Contains(*b, []byte("ignore me")) {
			t.Errorf("unexpected ASR audio: %s", *b)
		}
	}
}

func TestXiaomiASRRefusesUnsupportedRequests(t *testing.T) {
	xiaomiASRBackend(t, "xiaomi", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid ASR request reached %s", r.URL.Path)
		http.NotFound(w, r)
	})
	s := serverOf(t)
	for _, tc := range []struct{ operation, name, format, want string }{
		{"translations", "clip.wav", "", "no translation"},
		{"transcriptions", "clip.wav", "srt", "response_format"},
		{"transcriptions", "clip.ogg", "", "wav or mp3"},
		{"transcriptions", "", "", "file"},
	} {
		body, ctype := nativeAudioForm(t, tc.name, "application/octet-stream", []byte("sample"), "model", mimoTranscriber, "response_format", tc.format)
		if code, _, out := postAudio(t, s, "/v1/audio/"+tc.operation, ctype, body); code != 400 || !strings.Contains(out, tc.want) {
			t.Errorf("ASR refusal for %+v = %d %s", tc, code, out)
		}
	}
}

func TestXiaomiASRRelaysKeepOpenAITranscription(t *testing.T) {
	xiaomiASRBackend(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" || !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
			t.Errorf("relay request = %s %s", r.URL.Path, r.Header.Get("Content-Type"))
		}
		io.WriteString(w, `{"text":"relay"}`)
	})
	body, ctype := nativeAudioForm(t, "clip.wav", "audio/wav", []byte("sample"), "model", mimoTranscriber)
	if code, _, out := postAudio(t, serverOf(t), "/v1/audio/transcriptions", ctype, body); code != 200 || out != `{"text":"relay"}` {
		t.Errorf("relay transcription = %d %s", code, out)
	}
}

func TestXiaomiASRCancelAndSizeLimit(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	xiaomiASRBackend(t, "xiaomi", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-time.After(5 * time.Second):
			t.Error("upstream request was left running")
		}
	})
	body, ctype := nativeAudioForm(t, "clip.wav", "audio/wav", []byte("sample"), "model", mimoTranscriber)
	s := serverOf(t)
	s.requestLimits.body = int64(len(body) - 1)
	if code, _, out := postAudio(t, s, "/v1/audio/transcriptions", ctype, body); code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized request = %d %s", code, out)
	}
	s.requestLimits.body = int64(len(body))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/audio/transcriptions", bytes.NewReader(body))
	req.Header.Set("Content-Type", ctype)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Handler().ServeHTTP(rec, req)
	}()
	select {
	case <-started:
		cancel()
	case <-done:
		t.Fatalf("request ended before reaching Xiaomi ASR: %d %s", rec.Code, rec.Body)
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach Xiaomi ASR")
	}
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Error("upstream did not observe cancellation")
	}
	<-done
}

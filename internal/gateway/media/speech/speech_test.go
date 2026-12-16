package speech

import (
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/platform/testenv"
	"github.com/yetone/magpie/internal/provider"
)

func TestMain(m *testing.M) { testenv.Main(m) }

func TestHearAtNativeTranscription(t *testing.T) {
	for _, tc := range []struct {
		name       string
		p          provider.Provider
		model, url string
	}{
		{"Codex account", provider.Provider{Account: &provider.Account{Agent: "codex"}, Responses: "https://example.com/backend-api/codex"}, "codex-transcribe", "https://example.com/backend-api/transcribe"},
		{"Xiaomi Chat host", provider.Provider{Chat: "https://api.xiaomimimo.com/v1", Responses: "https://relay.example.com/v1"}, "mimo-v2.5-asr", "https://api.xiaomimimo.com/v1/chat/completions"},
		{"Xiaomi chat model", provider.Provider{Chat: "https://api.xiaomimimo.com/v1"}, "mimo-v2.6-flash", ""},
		{"relay with Xiaomi ID", provider.Provider{ID: "xiaomi", Chat: "https://relay.example.com/v1"}, "mimo-v2.5-asr", ""},
		{"relay with Xiaomi Responses host", provider.Provider{Chat: "https://relay.example.com/v1", Responses: "https://api.xiaomimimo.com/v1"}, "mimo-v2.5-asr", ""},
		{"non-subscription Codex relay", provider.Provider{ID: "codex", Chat: "https://relay.example.com/v1"}, "codex-transcribe", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := Hearing{Op: "transcriptions", File: func() ([]byte, string, string, error) {
				if tc.url == "" {
					t.Fatal("pass-through must leave the form unread")
				}
				return []byte("sample"), "test.wav", "audio/wav", nil
			}}
			ask, msg := HearAt(h, tc.p, tc.model)
			if msg != "" {
				t.Fatal(msg)
			}
			if tc.url == "" {
				if ask != nil {
					t.Errorf("rewrote a pass-through transcription to %s", ask.URL)
				}
				return
			}
			if ask == nil || ask.URL != tc.url {
				t.Fatalf("transcription did not use %s: %+v", tc.url, ask)
			}
			if !strings.Contains(string(ask.Body), "file") && !strings.Contains(string(ask.Body), "input_audio") {
				t.Error("transcription did not contain an audio part")
			}
		})
	}
}

// A native vendor answers whole; a request that asked for a stream gets
// the whole transcript as OpenAI's events, a delta and the done that ends
// it, and one that didn't gets the format it asked for.
func TestNativeTranscriptAsAsked(t *testing.T) {
	b, ctype := Hearing{Stream: true}.transcript("json", "你好，喜鹊", nil)
	if ctype != "text/event-stream" || string(b) != "data: {\"delta\":\"你好，喜鹊\",\"type\":\"transcript.text.delta\"}\n\ndata: {\"text\":\"你好，喜鹊\",\"type\":\"transcript.text.done\"}\n\n" {
		t.Fatalf("stream: %s %q", ctype, b)
	}
	if b, ctype = (Hearing{}).transcript("text", "hi", nil); ctype != "text/plain; charset=utf-8" || string(b) != "hi" {
		t.Fatalf("text: %s %q", ctype, b)
	}
	d := 1.5
	if b, _ = (Hearing{Language: "en"}).transcript("verbose_json", "hi", &d); !strings.Contains(string(b), `"duration":1.5`) || !strings.Contains(string(b), `"language":"en"`) {
		t.Fatalf("verbose_json: %s", b)
	}
}

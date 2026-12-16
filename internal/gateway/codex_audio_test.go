package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// astraBackend stands in for the ChatGPT backend serving gpt-6.3-astra as
// Codex's catalog lists it (text, image and audio; 272K of 872K; up to
// persistent; priority), and gpt-5.5 as one that hears nothing. It keeps
// each /responses body it was sent, turns away video_read with a 400 (as
// the backend would; magpie can't know which tools it takes), and
// otherwise answers with a response.completed that says the tier, the
// effort and the tools it ran with.
func astraBackend(t *testing.T) func() []string {
	t.Helper()
	codexSignedIn(t)
	var mu sync.Mutex
	var sent []string
	astra := `{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","visibility":"list","priority":1,"input_modalities":["text","image","audio"],"context_window":272000,"max_context_window":872000,"supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"},{"effort":"ultra"},{"effort":"persistent"}],"service_tiers":[{"id":"priority","name":"Fast"}]}`
	deaf := `{"slug":"gpt-5.5","display_name":"GPT-5.5","visibility":"list","priority":2,"input_modalities":["text","image"],"context_window":272000,"supported_reasoning_levels":[{"effort":"low"}]}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"models":[`+astra+`,`+deaf+`]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, string(b))
		mu.Unlock()
		var req struct {
			Model       string `json:"model"`
			ServiceTier string `json:"service_tier"`
			Reasoning   any    `json:"reasoning"`
			Tools       []struct {
				Type string `json:"type"`
			} `json:"tools"`
		}
		json.Unmarshal(b, &req)
		var tools []any
		for _, tl := range req.Tools {
			if tl.Type == "video_read" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error","param":"tools[0].type","code":null}}`)
				return
			}
			tools = append(tools, map[string]any{"type": tl.Type})
		}
		resp := map[string]any{"id": "resp_1", "model": req.Model, "reasoning": req.Reasoning, "tools": tools, "output": []any{},
			"usage": map[string]any{"input_tokens": 5, "output_tokens": 1, "total_tokens": 6}}
		if req.ServiceTier != "" {
			resp["service_tier"] = req.ServiceTier
		}
		done, _ := json.Marshal(map[string]any{"type": "response.completed", "response": resp})
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse(
			`data: {"type":"response.created","response":{"id":"resp_1","model":"`+req.Model+`","status":"in_progress"}}`,
			`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"OK","annotations":[]}]}}`,
			"data: "+string(done)))
	}))
	t.Cleanup(up.Close)
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = was })
	// the account's list, read from the backend's as the provider reads it
	p, err := provider.Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := sent
		sent = nil
		return out
	}
}

// A Codex account's Responses request asked for one body goes to the
// backend as it was sent, streamed and gathered: translated, the
// recording (in Codex's audio_url shape and in Chat's data and format)
// was dropped, the video_read tool with it, and the reply said tools []
// with no service_tier and persistent left out. The reply is the
// backend's: a tool it turns away is its 400, not a 200 without the tool.
func TestCodexAstraNonStreamedAsSent(t *testing.T) {
	taken := astraBackend(t)
	one := func(name, body string) (int, string, string) {
		t.Helper()
		code, out := post(t, "/v1/responses", body)
		got := taken()
		if len(got) != 1 {
			t.Fatalf("%s: the backend was asked %d times, want once: %d %s", name, len(got), code, out)
		}
		return code, out, got[0]
	}

	code, out, sent := one("audio_url", `{"model":"codex/gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_text","text":"What do you hear?"},{"type":"input_audio","audio_url":"data:audio/wav;base64,UklGRiQAAABXQVZF"}]}]}`)
	if code != 200 || !strings.Contains(sent, `"audio_url":"data:audio/wav;base64,UklGRiQAAABXQVZF"`) {
		t.Errorf("audio_url: %d %s\nsent %s", code, out, sent)
	}
	code, out, sent = one("data+format", `{"model":"codex/gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_text","text":"What do you hear?"},{"type":"input_audio","input_audio":{"data":"UklGRiQAAABXQVZF","format":"wav"}}]}]}`)
	if code != 200 || !strings.Contains(sent, `"audio_url":"data:audio/wav;base64,UklGRiQAAABXQVZF"`) || strings.Contains(sent, `"input_audio":{`) {
		t.Errorf("data+format, want Codex's audio_url: %d %s\nsent %s", code, out, sent)
	}

	// video_read and its reference reach the backend with the client's
	// tool_choice, and its 400 reaches the client
	code, out, sent = one("video_read", `{"model":"codex/gpt-6.3-astra","tool_choice":"required","input":[{"role":"user","content":[{"type":"input_text","text":"Watch it"},{"type":"input_video_reference","execution":"client","video_id":"clip-01"}]}],"tools":[{"type":"video_read","execution":"client"}]}`)
	for _, want := range []string{`"video_read"`, `"input_video_reference"`, `"video_id":"clip-01"`, `"tool_choice":"required"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("video_read: %s not sent: %s", want, sent)
		}
	}
	if code != 400 || !strings.Contains(out, "Unsupported tool type: video_read") {
		t.Errorf("video_read: %d %s, want the backend's 400", code, out)
	}

	// the tier and persistent are sent, and the reply, given its object
	// and status, says them and the tools it ran with
	code, out, sent = one("tier", `{"model":"codex/gpt-6.3-astra","input":"Search the news","tools":[{"type":"web_search"}],"service_tier":"priority","reasoning":{"effort":"persistent"}}`)
	var reply struct {
		Object string `json:"object"`
		Status string `json:"status"`
		Tools  []struct {
			Type string `json:"type"`
		} `json:"tools"`
		ServiceTier string `json:"service_tier"`
		Reasoning   struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Output []any `json:"output"`
	}
	json.Unmarshal([]byte(out), &reply)
	if code != 200 || !strings.Contains(sent, `"service_tier":"priority"`) || !strings.Contains(sent, `"effort":"disabled"`) ||
		reply.Object != "response" || reply.Status != "completed" || reply.ServiceTier != "priority" || reply.Reasoning.Effort != "disabled" ||
		len(reply.Tools) != 1 || reply.Tools[0].Type != "web_search" || len(reply.Output) != 1 {
		t.Errorf("tier: %d %s\nsent %s", code, out, sent)
	}
}

// A Chat client's input_audio goes to a Codex model that hears as Codex
// sends a sound; to one that doesn't it is told of in words.
func TestCodexChatAudio(t *testing.T) {
	taken := astraBackend(t)
	for _, c := range []struct {
		model string
		hears bool
	}{{"codex/gpt-6.3-astra", true}, {"codex/gpt-5.5", false}} {
		code, out := post(t, "/v1/chat/completions", `{"model":"`+c.model+`","messages":[{"role":"user","content":[{"type":"text","text":"What do you hear?"},{"type":"input_audio","input_audio":{"data":"UklGRiQAAABXQVZF","format":"wav"}}]}]}`)
		got := taken()
		if code != 200 || len(got) != 1 {
			t.Fatalf("%s: %d %s, asked %d times", c.model, code, out, len(got))
		}
		heard := strings.Contains(got[0], `"audio_url":"data:audio/wav;base64,UklGRiQAAABXQVZF"`)
		told := strings.Contains(got[0], `[attachment audio/wav]`)
		if heard != c.hears || told == c.hears {
			t.Errorf("%s: sent %s", c.model, got[0])
		}
	}
}

// /v1/models says codex/gpt-6.3-astra takes audio, as Codex's catalog
// says.
func TestCodexAstraListed(t *testing.T) {
	astraBackend(t)
	rec := httptest.NewRecorder()
	serverOf(t).Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/models", nil))
	var list struct {
		Data []struct {
			ID         string `json:"id"`
			Modalities struct {
				Input []string `json:"input"`
			} `json:"modalities"`
		} `json:"data"`
	}
	json.Unmarshal(rec.Body.Bytes(), &list)
	for _, m := range list.Data {
		if m.ID == "codex/gpt-6.3-astra" {
			if !slices.Equal(m.Modalities.Input, []string{"text", "image", "audio"}) {
				t.Fatalf("codex/gpt-6.3-astra: %+v", m)
			}
			return
		}
	}
	t.Fatalf("codex/gpt-6.3-astra not listed: %.2000s", rec.Body.String())
}

// codexAudio rewrites only Chat's shape, in a message and a tool's output,
// and leaves a body without one as it came.
func TestCodexAudioShape(t *testing.T) {
	plain := []byte(`{"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"<b>"}]}]}`)
	if got := codexAudio(plain); string(got) != string(plain) {
		t.Errorf("rewrote %s", got)
	}
	codexs := []byte(`{"input":[{"role":"user","content":[{"type":"input_audio","audio_url":"data:audio/mp3;base64,AA"},{"type":"input_audio","file_id":"file_1"}]}]}`)
	if got := codexAudio(codexs); string(got) != string(codexs) {
		t.Errorf("rewrote Codex's own shape: %s", got)
	}
	got := string(codexAudio([]byte(`{"input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AA","format":"mp3"}}]},{"type":"function_call_output","call_id":"c","output":[{"type":"input_audio","input_audio":{"data":"data:audio/flac;base64,BB"}}]}]}`)))
	for _, want := range []string{`"audio_url":"data:audio/mp3;base64,AA"`, `"audio_url":"data:audio/flac;base64,BB"`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	if strings.Contains(got, `"input_audio":{`) {
		t.Errorf("Chat's shape kept: %s", got)
	}
}

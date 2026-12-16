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
	"time"

	"github.com/yetone/magpie/internal/gateway/media/videogen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// OpenRouter's video models are listed by its /videos/models alone, never
// by /models: they are found there, and made at its videos API in its own
// shape (duration, frame_images), its pending, in_progress and completed
// answered as OpenAI's queued, in_progress and completed, its own polling
// and download URLs kept out, and the video fetched at its first output.
func TestOpenRouterMakesVideos(t *testing.T) {
	fresh(t)
	var mu sync.Mutex
	var asked []string
	var sent map[string]any
	polls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.URL.Path == "/api/v1/models":
			io.WriteString(w, `{"data":[{"id":"openai/gpt-6","architecture":{"output_modalities":["text"]}},{"id":"google/gemini-omni-1.2-flash","architecture":{"output_modalities":["text"]}}]}`)
		case r.URL.Path == "/api/v1/videos/models":
			io.WriteString(w, `{"data":[{"id":"google/veo-3.1","name":"Google: Veo 3.1","input_modalities":[{"type":"text"},{"type":"image"}],"output_modalities":[{"type":"video"}]},{"id":"google/gemini-omni-1.2-flash","name":"Google: Gemini Omni 1.2 Flash","output_modalities":[{"type":"video"}]}]}`)
		case r.Method == "POST" && r.URL.Path == "/api/v1/videos":
			json.NewDecoder(r.Body).Decode(&sent)
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"id":"job.1","polling_url":"https://openrouter.ai/api/v1/videos/job.1","status":"pending"}`)
		case r.URL.Path == "/api/v1/videos/job.1":
			polls++
			if polls == 1 {
				io.WriteString(w, `{"id":"job.1","status":"in_progress"}`)
				return
			}
			io.WriteString(w, `{"id":"job.1","status":"completed","unsigned_urls":["https://openrouter.ai/api/v1/videos/job.1/content?index=0"],"usage":{"cost":0.4}}`)
		case r.URL.Path == "/api/v1/videos/job.1/content" && r.URL.Query().Get("index") == "0":
			w.Header().Set("Content-Type", "video/mp4")
			io.WriteString(w, "fake-mp4")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(up.Close)
	// its API's host, as provider.HostOf says it (port and all); the video
	// catalog's, by hostname as catalog reads it
	hostPort := strings.TrimPrefix(up.URL, "http://")
	host := hostPort[:strings.Index(hostPort, ":")]
	was := videogen.OpenRouterHost
	videogen.OpenRouterHost = hostPort
	catalog.PublicVideoCatalogs[host] = up.URL + "/api/v1/videos/models"
	t.Cleanup(func() { videogen.OpenRouterHost = was; delete(catalog.PublicVideoCatalogs, host) })

	p := saveFetched(t, provider.Provider{ID: "openrouter", Name: "OpenRouter", Chat: up.URL + "/api/v1", Key: "sk-or"})
	// Veo makes videos alone; Gemini Omni, in both lists, talks and makes videos
	ms := Videomakers(p)
	ids := []string{}
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"google/gemini-omni-1.2-flash", "google/veo-3.1"}) || ms[1].Name != "Veo 3.1" {
		t.Fatalf("videomakers %v: /videos/models lists Gemini Omni and Veo 3.1", ids)
	}
	chat := p.Available()
	if slices.ContainsFunc(chat, func(m catalog.Model) bool { return m.ID == "google/veo-3.1" }) {
		t.Fatal("Veo 3.1 is among the chat models")
	}
	if !slices.ContainsFunc(chat, func(m catalog.Model) bool { return m.ID == "google/gemini-omni-1.2-flash" }) {
		t.Fatal("Gemini Omni, a chat model too, left the chat models")
	}

	h := serverOf(t).Handler()
	start := `{"model":"openrouter/google/veo-3.1","prompt":"a cat on a fence","seconds":8,"size":"1280x720","input_reference":"data:image/png;base64,iVBORw0KGgo=","generate_audio":true}`
	code, obj, raw := asKey(t, h, "", "POST", "/v1/videos", start)
	id, _ := obj["id"].(string)
	if code != 200 || !strings.HasPrefix(id, "video_openrouter.") || obj["status"] != "queued" || obj["model"] != "openrouter/google/veo-3.1" || obj["polling_url"] != nil {
		t.Fatalf("start: %d %s", code, raw)
	}
	frames, _ := sent["frame_images"].([]any)
	first, _ := frames[0].(map[string]any)
	if sent["model"] != "google/veo-3.1" || sent["duration"] != float64(8) || sent["seconds"] != nil || sent["size"] != "1280x720" || sent["generate_audio"] != true ||
		len(frames) != 1 || first["frame_type"] != "first_frame" || first["type"] != "image_url" {
		t.Fatalf("sent %v", sent)
	}
	for i, want := range []string{"in_progress", "completed"} {
		code, obj, raw = asKey(t, h, "", "GET", "/v1/videos/"+id, "")
		if code != 200 || obj["id"] != id || obj["status"] != want || obj["model"] != "openrouter/google/veo-3.1" || obj["unsigned_urls"] != nil {
			t.Fatalf("poll %d: %d %s", i, code, raw)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/videos/"+id+"/content", nil))
	if rec.Code != 200 || rec.Body.String() != "fake-mp4" {
		t.Fatalf("content: %d %q", rec.Code, rec.Body.String())
	}
	if !slices.Contains(asked, "GET /api/v1/videos/job.1/content?index=0") {
		t.Fatalf("asked %v", asked)
	}
}

// A job OpenRouter failed, cancelled or let expire is a failed video, its
// error said: a string, as OpenRouter gives it.
func TestOpenRouterVideoFailure(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "expired"} {
		st, err := videogen.OpenRouterState([]byte(`{"id":"j","status":"` + status + `","error":"content policy"}`))
		if err != nil {
			t.Fatal(err)
		}
		obj := videoObject("video_x", "or/m", time.Time{}, st, videogen.Filming{})
		e, _ := obj["error"].(map[string]string)
		if obj["status"] != "failed" || e == nil || (status == "failed" && e["message"] != "content policy") {
			t.Fatalf("%s: %v", status, obj)
		}
	}
	if st, _ := videogen.OpenRouterState([]byte(`{"id":"j","status":"pending"}`)); videoObject("video_x", "or/m", time.Time{}, st, videogen.Filming{})["status"] != "queued" {
		t.Fatal("pending isn't queued")
	}
}

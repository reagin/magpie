package gateway

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/videogen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// Zhipu's, SiliconFlow's and Together AI's keys make the video models
// their presets name, each at its own asynchronous API: started in its
// shape, asked after until it is made, and its bytes fetched where its
// answer says, on the key that started it.
func TestVendorKeysMakeVideos(t *testing.T) {
	for _, c := range []struct {
		name, preset, chat, model string
		isHost                    *func(string) bool
		create, created           string
		polled                    func(r *http.Request, body string) bool
		running, done             string
		ask                       string
		sent                      func(m map[string]any) bool
	}{{
		name: "zhipu", preset: "zhipu", chat: "/api/paas/v4", model: "cogvideox-3", isHost: &media.Zhipu.Is,
		create: "/api/paas/v4/videos/generations", created: `{"id":"8000-a1","model":"cogvideox-3","task_status":"PROCESSING"}`,
		polled:  func(r *http.Request, _ string) bool { return r.URL.Path == "/api/paas/v4/async-result/8000-a1" },
		running: `{"model":"cogvideox-3","task_status":"PROCESSING"}`,
		done:    `{"model":"cogvideox-3","task_status":"SUCCESS","video_result":[{"url":"CDN","cover_image_url":"x"}]}`,
		ask:     `{"model":"zhipu/cogvideox-3","prompt":"a magpie","seconds":10,"size":"1920x1080","input_reference":"data:image/png;base64,cG5n","last_frame":"data:image/png;base64,ZW5k","quality":"quality"}`,
		sent: func(m map[string]any) bool {
			urls, _ := m["image_url"].([]any)
			return m["model"] == "cogvideox-3" && m["duration"] == float64(10) && m["size"] == "1920x1080" && m["quality"] == "quality" &&
				slices.Equal(urls, []any{"cG5n", "ZW5k"})
		},
	}, {
		name: "siliconflow", preset: "siliconflow", chat: "/v1", model: "Wan-AI/Wan2.2-I2V-A14B", isHost: &media.SiliconFlow.Is,
		create: "/v1/video/submit", created: `{"requestId":"req-1"}`,
		polled: func(r *http.Request, body string) bool {
			return r.URL.Path == "/v1/video/status" && strings.Contains(body, `"req-1"`)
		},
		running: `{"status":"InProgress","reason":""}`,
		done:    `{"status":"Succeed","results":{"videos":[{"url":"CDN"}],"seed":1}}`,
		ask:     `{"model":"siliconflow/Wan-AI/Wan2.2-I2V-A14B","prompt":"a magpie","size":"9:16","input_reference":"data:image/png;base64,cG5n","seed":7}`,
		sent: func(m map[string]any) bool {
			return m["image_size"] == "720x1280" && m["image"] == "data:image/png;base64,cG5n" && m["seed"] == float64(7)
		},
	}, {
		name: "together", preset: "together", chat: "/v1", model: "google/veo-3.1", isHost: &media.Together.Is,
		create: "/v2/videos", created: `{"id":"019a-job","object":"video","status":"queued"}`,
		polled:  func(r *http.Request, _ string) bool { return r.Method == "GET" && r.URL.Path == "/v2/videos/019a-job" },
		running: `{"id":"019a-job","model":"google/veo-3.1","status":"in_progress"}`,
		done:    `{"id":"019a-job","model":"google/veo-3.1","status":"completed","outputs":{"video_url":"CDN","cost":1}}`,
		ask:     `{"model":"together/google/veo-3.1","prompt":"a magpie","seconds":8,"size":"1280x720","input_reference":"data:image/png;base64,cG5n"}`,
		sent: func(m map[string]any) bool {
			media, _ := m["media"].(map[string]any)
			frames, _ := media["frame_images"].([]any)
			first, _ := frames[0].(map[string]any)
			return m["seconds"] == "8" && m["width"] == float64(1280) && m["height"] == float64(720) && len(frames) == 1 && first["frame"] == "first"
		},
	}} {
		t.Run(c.name, func(t *testing.T) {
			fresh(t)
			var mu sync.Mutex
			var asked []string
			var sent map[string]any
			polls := 0
			var up *httptest.Server
			up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				defer mu.Unlock()
				asked = append(asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
				switch {
				case r.URL.Path == "/cdn/out.mp4":
					w.Header().Set("Content-Type", "video/mp4")
					io.WriteString(w, c.name+"-mp4")
				case r.Method == "POST" && r.URL.Path == c.create:
					json.Unmarshal(b, &sent)
					io.WriteString(w, c.created)
				case c.polled(r, string(b)):
					if polls++; polls == 1 {
						io.WriteString(w, c.running)
						return
					}
					io.WriteString(w, strings.Replace(c.done, "CDN", up.URL+"/cdn/out.mp4", 1))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(up.Close)
			host := strings.TrimPrefix(up.URL, "http://")
			was := *c.isHost
			*c.isHost = func(h string) bool { return h == host }
			t.Cleanup(func() { *c.isHost = was })

			p, err := provider.FromPreset(c.preset)
			if err != nil {
				t.Fatal(err)
			}
			p.ID, p.Key, p.Chat = c.preset, "vendor-key", up.URL+c.chat
			if err := provider.Save(p); err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(Videomakers(p), func(m catalog.Model) bool { return m.ID == c.model && m.Films }) {
				t.Fatalf("%s isn't among the video models %v", c.model, Videomakers(p))
			}
			s := serverOf(t)
			code, obj, raw, _ := request(t, s, http.MethodPost, "/v1/videos", "application/json", c.ask)
			if code != 200 || obj["status"] != "queued" || obj["model"] != c.preset+"/"+c.model {
				t.Fatalf("create: %d %s", code, raw)
			}
			if !c.sent(sent) || sent["prompt"] != "a magpie" {
				t.Fatalf("sent %v", sent)
			}
			id, _ := obj["id"].(string)
			for _, want := range []string{"in_progress", "completed"} {
				code, obj, raw, _ = request(t, s, http.MethodGet, "/v1/videos/"+id, "", "")
				if code != 200 || obj["status"] != want || obj["model"] != c.preset+"/"+c.model {
					t.Fatalf("want %s: %d %s", want, code, raw)
				}
			}
			code, _, raw, _ = request(t, s, http.MethodGet, "/v1/videos/"+id+"/content", "", "")
			if code != 200 || string(raw) != c.name+"-mp4" {
				t.Fatalf("content: %d %q", code, raw)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, a := range asked[:2] {
				if !strings.HasSuffix(a, "Bearer vendor-key") {
					t.Fatalf("asked unsigned: %v", asked)
				}
			}
		})
	}
}

// Vertex AI's Veo starts a long-running operation at the project, signed
// with its Google token, asks after it by the operation's name, and
// passes on the bytes the finished operation holds.
func TestVertexMakesVeoVideos(t *testing.T) {
	fresh(t)
	var mu sync.Mutex
	var asked []string
	var sent map[string]any
	polls := 0
	const op = "projects/proj/locations/us-central1/publishers/google/models/veo-3.1-fast-generate-001/operations/abc"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/token":
			io.WriteString(w, `{"access_token":"ya29.vertex","expires_in":3600}`)
		case strings.HasSuffix(r.URL.Path, "/veo-3.1-fast-generate-001:predictLongRunning"):
			json.Unmarshal(b, &sent)
			io.WriteString(w, `{"name":"`+op+`"}`)
		case strings.HasSuffix(r.URL.Path, "/veo-3.1-fast-generate-001:fetchPredictOperation") && strings.Contains(string(b), op):
			if polls++; polls == 1 {
				io.WriteString(w, `{"name":"`+op+`"}`)
				return
			}
			io.WriteString(w, `{"name":"`+op+`","done":true,"response":{"raiMediaFilteredCount":0,"videos":[{"bytesBase64Encoded":"`+base64.StdEncoding.EncodeToString([]byte("veo-mp4"))+`","mimeType":"video/mp4"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(up.Close)
	t.Cleanup(provider.VertexForTest(up.URL, up.URL+"/token", up.URL+"/iam"))
	creds := t.TempDir() + "/application_default_credentials.json"
	os.WriteFile(creds, []byte(`{"type":"authorized_user","client_id":"test.apps.googleusercontent.com","client_secret":"test-secret","refresh_token":"1//test-refresh"}`), 0o600)

	p, err := provider.FromPreset(provider.VertexPreset)
	if err != nil {
		t.Fatal(err)
	}
	p.ID = "vertex"
	p.Vertex = &provider.Vertex{Project: "proj", Location: "us-central1", Credentials: creds}
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	code, obj, raw, _ := request(t, s, http.MethodPost, "/v1/videos", "application/json", `{"model":"vertex/veo-3.1-fast-generate-001","prompt":"a magpie","seconds":6,"size":"1080x1920","input_reference":"data:image/png;base64,cG5n","generateAudio":false}`)
	if code != 200 || obj["status"] != "queued" {
		t.Fatalf("create: %d %s", code, raw)
	}
	inst := sent["instances"].([]any)[0].(map[string]any)
	params, _ := sent["parameters"].(map[string]any)
	img, _ := inst["image"].(map[string]any)
	if inst["prompt"] != "a magpie" || img["bytesBase64Encoded"] != "cG5n" || img["mimeType"] != "image/png" ||
		params["durationSeconds"] != float64(6) || params["aspectRatio"] != "9:16" || params["resolution"] != "1080p" || params["generateAudio"] != false || params["sampleCount"] != float64(1) {
		t.Fatalf("sent %v", sent)
	}
	id, _ := obj["id"].(string)
	for _, want := range []string{"in_progress", "completed"} {
		code, obj, raw, _ = request(t, s, http.MethodGet, "/v1/videos/"+id, "", "")
		if code != 200 || obj["status"] != want || obj["model"] != "vertex/veo-3.1-fast-generate-001" {
			t.Fatalf("want %s: %d %s", want, code, raw)
		}
	}
	code, _, raw, head := request(t, s, http.MethodGet, "/v1/videos/"+id+"/content", "", "")
	if code != 200 || string(raw) != "veo-mp4" || head.Get("Content-Type") != "video/mp4" {
		t.Fatalf("content: %d %q %v", code, raw, head)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, a := range asked {
		if strings.Contains(a, ":predictLongRunning") && !strings.HasSuffix(a, "Bearer ya29.vertex") {
			t.Fatalf("unsigned: %v", asked)
		}
	}
	// a bucket to write to isn't taken: magpie couldn't fetch the video
	code, obj, raw, _ = request(t, s, http.MethodPost, "/v1/videos", "application/json", `{"model":"vertex/veo-3.1-generate-001","prompt":"x","storageUri":"gs://b/x"}`)
	if code != 400 || !strings.Contains(errorOf(obj), "storageUri") {
		t.Fatalf("storageUri: %d %s", code, raw)
	}
}

// Each DashScope family is asked as its own API reference says: an older
// text model with a size, an older image model with img_url, first and
// last frames at kf2v's own path, and wan3.0 with media; a pay-as-you-go
// key makes them, not only a Token Plan's.
func TestDashScopeVideoFamilies(t *testing.T) {
	read := func(model string, f videogen.Filming) (map[string]any, map[string]any) {
		t.Helper()
		b, err := videogen.DashScopeBody(model, f)
		if err != nil {
			t.Fatalf("%s: %v", model, err)
		}
		var m struct {
			Input      map[string]any `json:"input"`
			Parameters map[string]any `json:"parameters"`
		}
		json.Unmarshal(b, &m)
		return m.Input, m.Parameters
	}
	png := media.Picture{Mime: "image/png", Data: []byte("png")}
	in, params := read("wan2.6-t2v", videogen.Filming{Prompt: "p", Size: "1280x720", Seconds: "10"})
	if params["size"] != "1280*720" || params["duration"] != float64(10) || in["media"] != nil {
		t.Fatalf("t2v %v %v", in, params)
	}
	in, params = read("wan2.6-i2v-flash", videogen.Filming{Prompt: "p", Size: "1920x1080", Start: &png, Extra: map[string]any{"audio": false}})
	if in["img_url"] != "data:image/png;base64,cG5n" || params["resolution"] != "1080P" || params["audio"] != false || params["ratio"] != nil {
		t.Fatalf("i2v %v %v", in, params)
	}
	in, _ = read("wan2.2-kf2v-flash", videogen.Filming{Prompt: "p", Start: &png, End: &png})
	if in["first_frame_url"] == nil || in["last_frame_url"] == nil {
		t.Fatalf("kf2v %v", in)
	}
	if !strings.HasSuffix(videogen.DashScopeURL(provider.Provider{Chat: "https://dashscope.aliyuncs.com/compatible-mode/v1"}, "wan2.2-kf2v-flash"), "/aigc/image2video/video-synthesis") {
		t.Fatal("kf2v isn't asked at its own path")
	}
	_, params = read("wan2.7-i2v", videogen.Filming{Prompt: "p", Size: "9:16", Start: &png})
	if params["ratio"] != nil {
		t.Fatalf("wan2.7's image-to-video was given a ratio: %v", params)
	}
	if _, err := videogen.DashScopeBody("wan2.6-t2v", videogen.Filming{Prompt: "p", Start: &png}); err == nil {
		t.Fatal("a text model took a frame")
	}
	if _, err := videogen.DashScopeBody("wan2.6-i2v", videogen.Filming{Prompt: "p"}); err == nil {
		t.Fatal("an image model took no frame")
	}
	for _, preset := range []string{"qwen", "qwen-cn", "qwencloud"} {
		p, err := provider.FromPreset(preset)
		if err != nil {
			t.Fatal(err)
		}
		p.ID, p.Key = preset, "sk"
		if !videogen.FilmsDashScope(p) || !videogen.MakesDashScope(p, "wan2.7-t2v") || !videogen.MakesDashScope(p, "wan3.0-video") || videogen.MakesDashScope(p, "qwen3.8-max") {
			t.Fatalf("%s's pay-as-you-go key isn't asked for videos at DashScope", preset)
		}
	}
}

// A Gemini API key's Gemini Omni answers only once the video is made:
// magpie asks in the background, answers its own caller at once, and
// passes on the bytes the answer held.
func TestGeminiOmniMakesVideosInTheBackground(t *testing.T) {
	fresh(t)
	release := make(chan struct{})
	var sent map[string]any
	var key string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1beta/interactions" {
			http.NotFound(w, r)
			return
		}
		json.NewDecoder(r.Body).Decode(&sent)
		key = r.Header.Get("x-goog-api-key")
		<-release
		io.WriteString(w, `{"id":"i1","steps":[{"type":"model_output","content":[{"type":"video","mime_type":"video/mp4","data":"`+base64.StdEncoding.EncodeToString([]byte("omni-mp4"))+`"}]}]}`)
	}))
	t.Cleanup(up.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	host := strings.TrimPrefix(up.URL, "http://")
	was := media.GeminiAPI.Is
	media.GeminiAPI.Is = func(h string) bool { return h == host }
	t.Cleanup(func() { media.GeminiAPI.Is = was })
	p, err := provider.FromPreset("google")
	if err != nil {
		t.Fatal(err)
	}
	p.ID, p.Key, p.Chat = "google", "aistudio-key", up.URL+"/v1beta/openai"
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	code, obj, raw, _ := request(t, s, http.MethodPost, "/v1/videos", "application/json", `{"model":"google/gemini-omni-1.2-flash","prompt":"a magpie","seconds":8,"size":"720x1280"}`)
	if code != 200 || obj["status"] != "queued" {
		t.Fatalf("create: %d %s", code, raw)
	}
	id, _ := obj["id"].(string)
	code, obj, raw, _ = request(t, s, http.MethodGet, "/v1/videos/"+id, "", "")
	if code != 200 || obj["status"] != "in_progress" {
		t.Fatalf("while it is made: %d %s", code, raw)
	}
	close(release)
	for range 100 {
		if code, obj, _, _ = request(t, s, http.MethodGet, "/v1/videos/"+id, "", ""); obj["status"] == "completed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if obj["status"] != "completed" || obj["model"] != "google/gemini-omni-1.2-flash" {
		t.Fatalf("made: %d %v", code, obj)
	}
	format, _ := sent["response_format"].(map[string]any)
	if key != "aistudio-key" || sent["model"] != "gemini-omni-1.2-flash" || format["type"] != "video" || format["aspect_ratio"] != "9:16" || format["duration"] != "8s" || format["resolution"] != "720p" {
		t.Fatalf("sent %v with key %q", sent, key)
	}
	code, _, raw, _ = request(t, s, http.MethodGet, "/v1/videos/"+id+"/content", "", "")
	if code != 200 || string(raw) != "omni-mp4" {
		t.Fatalf("content: %d %q", code, raw)
	}
}

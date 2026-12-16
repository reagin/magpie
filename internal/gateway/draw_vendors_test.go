package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// Each vendor's own images API is asked in its shape, at its own host:
// SiliconFlow's image_size, batch_size and images answer, an xAI key's
// Imagine body and JSON edit, Zhipu's GLM-Image with its quality, and
// Together AI's width, height and image_url.
func TestVendorImagesAPIs(t *testing.T) {
	for _, c := range []struct {
		name, preset, chat, ask, path, answer string
		sent                                  func(m map[string]any) bool
	}{{
		name: "siliconflow", preset: "siliconflow", chat: "http://api.siliconflow.cn/v1",
		ask:    `{"model":"siliconflow/Kwai-Kolors/Kolors","prompt":"a magpie","size":"1024x768","n":2,"seed":7}`,
		path:   "/v1/images/generations",
		answer: `{"images":[{"url":"https://cdn.example.com/a.png"},{"url":"https://cdn.example.com/b.png"}],"timings":{"inference":1},"seed":7}`,
		sent: func(m map[string]any) bool {
			_, size := m["size"]
			return m["image_size"] == "1024x768" && m["batch_size"] == float64(2) && m["seed"] == float64(7) && !size
		},
	}, {
		name: "xai edit", preset: "xai", chat: "http://api.x.ai/v1",
		ask:    `{"model":"xai/grok-imagine-image","prompt":"a magpie","size":"1792x1024","image":"data:image/png;base64,cG5n"}`,
		path:   "/v1/images/edits",
		answer: `{"data":[{"b64_json":"cG5n"}]}`,
		sent: func(m map[string]any) bool {
			imgs, _ := m["images"].([]any)
			first, _ := imgs[0].(map[string]any)
			_, size := m["size"]
			return m["response_format"] == "b64_json" && m["aspect_ratio"] == "16:9" && !size && first["type"] == "image_url"
		},
	}, {
		name: "zhipu", preset: "zhipu", chat: "http://open.bigmodel.cn/api/paas/v4",
		ask:    `{"model":"zhipu/glm-image","prompt":"a magpie","size":"1280x1280","quality":"high"}`,
		path:   "/api/paas/v4/images/generations",
		answer: `{"created":1,"data":[{"url":"https://cdn.example.com/z.png"}]}`,
		sent: func(m map[string]any) bool {
			return m["size"] == "1280x1280" && m["quality"] == "hd"
		},
	}, {
		name: "together", preset: "together", chat: "http://api.together.xyz/v1",
		ask:    `{"model":"together/black-forest-labs/FLUX.1-kontext-pro","prompt":"a magpie","size":"1024x768","image":"data:image/png;base64,cG5n","steps":28}`,
		path:   "/v1/images/generations",
		answer: `{"data":[{"index":0,"url":"https://cdn.example.com/t.png"}]}`,
		sent: func(m map[string]any) bool {
			return m["width"] == float64(1024) && m["height"] == float64(768) && m["image_url"] == "data:image/png;base64,cG5n" && m["steps"] == float64(28)
		},
	}} {
		t.Run(c.name, func(t *testing.T) {
			fresh(t)
			var path, auth string
			var sent map[string]any
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path, auth = r.URL.Path, r.Header.Get("Authorization")
				json.NewDecoder(r.Body).Decode(&sent)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, c.answer)
			}))
			t.Cleanup(up.Close)
			p, err := provider.FromPreset(c.preset)
			if err != nil {
				t.Fatal(err)
			}
			p.ID, p.Key, p.Chat = c.preset, "vendor-key", c.chat
			if err := provider.Save(p); err != nil {
				t.Fatal(err)
			}
			s := serverOf(t)
			// every vendor host is the fake, reached as the vendor's own
			addr := strings.TrimPrefix(up.URL, "http://")
			s.client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}}}
			code, a, raw := postImages(t, s, "/v1/images/generations", "application/json", c.ask)
			if code != 200 || len(a.Data) == 0 {
				t.Fatalf("draw: %d %s", code, raw)
			}
			if path != c.path || auth != "Bearer vendor-key" || sent["prompt"] != "a magpie" || !c.sent(sent) {
				t.Fatalf("asked %s (%s) with %v", path, auth, sent)
			}
		})
	}
}

package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// A ChatGPT account is sent the size and quality asked, and an image it
// draws at that size comes back as it came; only one drawn at another size
// (https://github.com/openai/codex/issues/28723) is fitted to it, and the
// answer says so.
func TestCodexDrawSendsSizeAndFitsOnlyWhenIgnored(t *testing.T) {
	codexSignedIn(t)
	pngOf := func(w, h int) []byte {
		var b bytes.Buffer
		png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)))
		return b.Bytes()
	}
	drawn := pngOf(1024, 1024)
	var sent map[string]any
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = nil
		json.Unmarshal(b, &sent)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"created":1,"output_format":"png","data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(drawn)+`"}]}`)
	}))
	defer up.Close()
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	defer func() { provider.CodexBase = was }()
	s := serverOf(t)
	ask := `{"model":"codex/gpt-image-2","prompt":"a magpie","size":"1024x1024","quality":"high","output_format":"png"}`

	code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", ask)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if sent["size"] != "1024x1024" || sent["quality"] != "high" {
		t.Fatalf("sent %v", sent)
	}
	if strings.Contains(raw, "fitted_from") || !strings.Contains(raw, base64.StdEncoding.EncodeToString(drawn)) {
		t.Fatalf("an image drawn as asked was changed: %.300s", raw)
	}

	drawn = pngOf(1536, 1024)
	code, _, raw = postImages(t, s, "/v1/images/generations", "application/json", ask)
	if code != 200 || !strings.Contains(raw, `"fitted_from":["1536x1024"]`) {
		t.Fatalf("an image drawn at another size wasn't fitted: %d %.300s", code, raw)
	}
}

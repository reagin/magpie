package imagegen

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/media"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A ChatGPT account's backend draws at its own size and as PNG whatever is
// asked (openai/codex#28723): what comes back is fitted to the size, tier
// and format asked.
func TestCodexFitToWhatWasAsked(t *testing.T) {
	for _, c := range []struct {
		name       string
		d          Drawing
		w, h       int
		want, mime string
		fitted     bool
	}{
		{"ratio and tier", Drawing{Size: "1:1", Tier: "1K", Format: "jpeg"}, 1536, 1024, "1024x1024", "image/jpeg", true},
		{"pixels", Drawing{Size: "1280x720"}, 1536, 1024, "1280x720", "image/png", true},
		{"tier at the drawn ratio", Drawing{Tier: "2K"}, 1536, 1024, "2048x1360", "image/png", true},
		{"ratio alone crops", Drawing{Size: "16:9"}, 1536, 1024, "1536x864", "image/png", true},
		{"format alone", Drawing{Format: "jpeg"}, 1024, 1024, "1024x1024", "image/jpeg", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := CodexFit(c.d, Drawn{Images: []media.Picture{{Mime: "image/png", Data: pngOf(t, c.w, c.h)}}})
			got := out.Images[0]
			if px := PixelsOf(got.Data); px != c.want || got.Mime != c.mime {
				t.Fatalf("got %s %s, want %s %s", px, got.Mime, c.want, c.mime)
			}
			if (len(out.FittedFrom) > 0) != c.fitted {
				t.Fatalf("FittedFrom = %v", out.FittedFrom)
			}
		})
	}
}

func TestCodexFitLeavesWhatWasNotAsked(t *testing.T) {
	data := pngOf(t, 1536, 1024)
	out := CodexFit(Drawing{}, Drawn{Images: []media.Picture{{Mime: "image/png", Data: data}}})
	if !bytes.Equal(out.Images[0].Data, data) || len(out.FittedFrom) != 0 {
		t.Fatal("an image with nothing asked of it was written again")
	}
}

func TestCodexPromptSaysTheRatio(t *testing.T) {
	if p := CodexPrompt(Drawing{Prompt: "a magpie", Size: "1:1"}); !strings.Contains(p, "square") || !strings.Contains(p, "1:1") {
		t.Fatalf("prompt = %q", p)
	}
	if p := CodexPrompt(Drawing{Prompt: "a magpie"}); p != "a magpie" {
		t.Fatalf("prompt with no shape asked = %q", p)
	}
}

package classify

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"

	"github.com/yetone/magpie/internal/gateway/picture"
	"golang.org/x/image/webp"
)

// classifyThumbSide is the long side, in pixels, of the image a classifier
// is shown, and classifyThumbQuality the JPEG quality it is written at.
const (
	classifyThumbSide    = 384
	classifyThumbQuality = 70
)

// classifyThumbLimits keys the thumbnails in fitted, apart from the images
// fitted for Codex and Claude Code.
var classifyThumbLimits = picture.Limits{Side: classifyThumbSide, Patches: -2}

// Thumb is an inline image's base64 scaled to fit classifyThumbSide
// on its long side (never up), on white where it was clear, written as a
// JPEG, as a data URL; "" when it can't be read. Kept in fitted, so a turn
// asked about again, or by the next classifier, isn't decoded again.
func Thumb(mediaType, data string) string {
	if data == "" || len(data) > picture.CodexMaxBytes {
		return ""
	}
	key := picture.FitKey(mediaType+";"+data, classifyThumbLimits)
	e, ok := picture.Fitted.Get(key)
	if !ok {
		e = classifyThumbOf(data)
		picture.Fitted.Put(key, e)
	}
	return e.URL()
}

// classifyThumbOf is the thumbnail of an image's base64, or an entry with
// no data when it can't be read.
func classifyThumbOf(b64 string) picture.FitEntry {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return picture.FitEntry{}
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return picture.FitEntry{}
	}
	// what the pixels and the bytes they came in will hold together, so
	// that a header of a few bytes can't ask for a gigabyte
	holds, ok := picture.Holds(cfg, format)
	if !ok || len(raw)+holds > picture.CodexMaxBytes {
		return picture.FitEntry{}
	}
	var src image.Image
	switch format {
	case "png":
		src, err = png.Decode(bytes.NewReader(raw))
	case "jpeg":
		src, err = jpeg.Decode(bytes.NewReader(raw))
	case "gif":
		src, err = gif.Decode(bytes.NewReader(raw))
	case "webp":
		src, err = webp.Decode(bytes.NewReader(raw))
	default:
		return picture.FitEntry{}
	}
	if err != nil {
		return picture.FitEntry{}
	}
	w, h := cfg.Width, cfg.Height
	if scale := float64(classifyThumbSide) / float64(max(w, h)); scale < 1 {
		w = max(int(math.Round(float64(w)*scale)), 1)
		h = max(int(math.Round(float64(h)*scale)), 1)
		src = picture.TriangleResize(src, w, h)
	}
	flat := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(flat, flat.Rect, image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Rect, src, src.Bounds().Min, draw.Over)
	var out bytes.Buffer
	if jpeg.Encode(&out, flat, &jpeg.Options{Quality: classifyThumbQuality}) != nil {
		return picture.FitEntry{}
	}
	return picture.FitEntry{Mime: "image/jpeg", Data: out.Bytes()}
}

// classifyContent is a classifier's question as a Chat message's content:
// the text alone, or, with a thumbnail, the text and then the image, at
// low detail (a few hundred tokens at most).
func classifyContent(text, thumb string) any {
	if thumb == "" {
		return text
	}
	return []map[string]any{
		{"type": "text", "text": text},
		{"type": "image_url", "image_url": map[string]string{"url": thumb, "detail": "low"}},
	}
}

package media

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// givenTo says how long the drawing in ctx was given, or, for a request
// that isn't one, how long it ran since start.
func GivenTo(ctx context.Context, start time.Time) time.Duration {
	if d, ok := DrawWaitOf(ctx); ok {
		return d
	}
	return time.Since(start).Round(time.Second)
}

// drawsCopilot is whether p is a GitHub Copilot account, whose image models
// (its /models entries that make images) draw at {api}/images/generations
// and /images/edits, as Copilot CLI's image_generation tool does.
func DrawsCopilot(p provider.Provider) bool {
	return p.Account != nil && p.Account.Agent == "copilot"
}

// drawsCodex is whether p is a ChatGPT account, which draws at its Codex
// backend's images API.
func DrawsCodex(p provider.Provider) bool {
	return p.Account != nil && p.Account.Agent == "codex" && p.Base(provider.Responses) != ""
}

// drawingRead are the fields of an images request magpie reads itself.
var drawingRead = []string{"model", "prompt", "size", "quality", "complexity", "background", "output_format", "response_format", "n", "image", "image[]", "images", "mask", "markup", "user", "resolution"}

func VendorSaid(text string) string {
	if text = strings.TrimSpace(text); text == "" {
		return ""
	}
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return ": " + text
}

func IsOpenRouter(p provider.Provider) bool {
	return provider.HostOf(p.Base(provider.Chat)) == "openrouter.ai"
}

// vendorMessage is the message of a vendor's error, or its body.
func VendorMessage(b []byte) string {
	var e struct {
		Error  json.RawMessage `json:"error"`
		Errors struct {
			Message string `json:"message"`
		} `json:"errors"` // ModelScope's
		Code json.RawMessage `json:"code"` // WorkBuddy's {code, msg}
		Msg  string          `json:"msg"`
	}
	if json.Unmarshal(b, &e) == nil && e.Errors.Message != "" {
		return e.Errors.Message
	}
	if json.Unmarshal(b, &e) == nil && len(e.Error) == 0 && e.Msg != "" {
		if code := strings.Trim(string(e.Code), `"`); code != "" && code != "0" && code != "null" {
			return e.Msg + " (" + code + ")"
		}
	}
	if json.Unmarshal(b, &e) == nil && len(e.Error) > 0 {
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &m) == nil && m.Message != "" {
			return m.Message
		}
		var s string
		if json.Unmarshal(e.Error, &s) == nil {
			return s
		}
	}
	// a web page is said for what it is, not as markup
	if said, ok := provider.WebPage(b); ok {
		return said
	}
	return string(b)
}

// imagesBase is the root p's images API is under: the one the user gave
// apart from chat, else its chat's, a Responses-only relay's (which serves
// it beside Responses), or a ChatGPT or Grok account's backend.
func ImagesBase(p provider.Provider) string {
	base := strings.TrimRight(p.Base(provider.Chat), "/")
	if base == "" || DrawsCodex(p) || DrawsGrok(p) {
		base = strings.TrimRight(p.Base(provider.Responses), "/")
	}
	return cmp.Or(p.MediaBase(), base)
}

// senseNovaDrawer is whether model is one of SenseNova's U1 image models
// (sensenova-u1.5-lite, sensenova-u1.5-fast), whose /images/edits takes
// JSON alone, the images as [{"image_url": "data:…"}], and whose answer
// is a link for 24 hours unless response_format asks for b64_json
// (lileo0668 on Discord).
func SenseNovaDrawer(model string) bool {
	return strings.Contains(strings.ToLower(model), "sensenova-u1")
}

// readImagesAnswer reads an images API's answer to url: its images, as bytes
// or the URLs the vendor keeps them at, and what they cost.
func ReadImagesAnswer(tr Transport, p provider.Provider, url string, b []byte, code int) (Drawn, int, error) {
	type image struct {
		B64       string `json:"b64_json"`
		URL       string `json:"url"`
		Revised   string `json:"revised_prompt"`
		MediaType string `json:"media_type"`
	}
	var res struct {
		Data []image `json:"data"`
		// SiliconFlow's, and a relay's that passes its answer on, in
		// images: [{"url"}]
		Images       []image `json:"images"`
		OutputFormat string  `json:"output_format"`
		Usage        struct {
			Input      int `json:"input_tokens"`
			Output     int `json:"output_tokens"`
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return Drawn{}, 502, fmt.Errorf("%s's answer isn't an images API's: %v", p.Name, err)
	}
	input, output := res.Usage.Input, res.Usage.Output
	if input == 0 {
		input = res.Usage.Prompt
	}
	if output == 0 {
		output = res.Usage.Completion
	}
	out := Drawn{Input: input, Output: output}
	for _, e := range append(res.Data, res.Images...) {
		if e.Revised != "" {
			out.Revised = e.Revised
		}
		if e.B64 != "" {
			data, err := base64.StdEncoding.DecodeString(e.B64)
			if err != nil {
				return Drawn{}, 502, fmt.Errorf("%s's image isn't base64: %v", p.Name, err)
			}
			mime := e.MediaType
			if mime == "" {
				mime = http.DetectContentType(data)
			}
			out.Images = append(out.Images, Picture{Mime: mime, Data: data})
		} else if e.URL != "" {
			out.Images = append(out.Images, Picture{URL: e.URL})
		}
	}
	if len(out.Images) == 0 {
		// an answer with no image says why, or is shown as it came
		return out, tr.StatusOf(VendorMessage(b)), fmt.Errorf("%s answered with no image%s", provider.HostOf(url), VendorSaid(VendorMessage(b)))
	}
	return out, code, nil
}

// inline says a response_format asks for the image itself.
func Inline(format string) bool { return strings.EqualFold(format, "b64_json") }

// aspectOf is the ratio an images API size ("1536x1024") is, as the models
// that take a ratio name it: the nearest of those they take. "" for none
// or "auto".
func AspectOf(size string) string {
	return AspectAmong(size, []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"})
}

// imageSizeOf is the Gemini imageSize bucket an images API size asks for:
// the smallest whose long side covers the size asked, and "" when there is
// nothing to ask. Only 2K and 4K go out: a size at or under the model's 1K
// default is drawn at anyway, and imageSize isn't every image model's
// (Vertex lists 1K, 2K, 4K), so the buckets under 1K aren't asked for what
// the default already gives. A ratio given as one ("16:9") says nothing in
// pixels, and is "" too.
func ImageSizeOf(size string) string {
	w, h, ok := strings.Cut(strings.ToLower(strings.TrimSpace(size)), "x")
	if !ok {
		return ""
	}
	x, err1 := strconv.ParseFloat(w, 64)
	y, err2 := strconv.ParseFloat(h, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return ""
	}
	switch m := math.Max(x, y); {
	case m > 2048:
		return "4K"
	case m > 1024:
		return "2K"
	}
	return ""
}

// takesImageSize is whether a model can be asked for an imageSize past 1K.
// A Gemini image model that draws at 1K alone refuses one: Gemini 2.x's
// (Google documents imageSize for the Gemini 3 image models only), and a
// Lite's, which answers 2K with 400 "Image size 2K is not supported for
// this model" (gemini-3.1-flash-lite-image, Nano Banana 2 Lite: Dani
// Ariyanto on Discord). Such a model is sent the ratio alone and draws at
// its own 1K, as it does with no size asked. The id is read as Google
// names it, without models/ or a relay's google/; any other model is
// asked as before.
func TakesImageSize(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	switch {
	case strings.HasPrefix(m, "gemini-2"):
		return false
	case strings.HasPrefix(m, "gemini-") || strings.HasPrefix(m, "nano-banana"):
		return !strings.Contains(m, "lite")
	}
	return true
}

// grokAspects are the aspect ratios Grok's Imagine API takes.
var GrokAspects = []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "2:1", "1:2", "19.5:9", "9:19.5", "20:9", "9:20"}

// videoBusy is whether a status check's answer means "ask later": 429, or
// 503 and any other answer with a Retry-After.
func Busy(code int, wait time.Duration) bool {
	return code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable || (code >= 400 && wait > 0)
}

// drawWaitKey marks a request's context as a drawing's (or a video's),
// given the time it holds: the vendor is waited on for that long, past the
// 10 minutes upstreamTransport gives any other request to begin answering
// (an images API answers only once it has drawn), and what ran out of time
// says how long it was given.
type drawWaitKey struct{}

// drawWithin is ctx with d to draw in: its deadline, and the mark.
func DrawWithin(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithValue(ctx, drawWaitKey{}, d), d)
}

// drawWaitOf is the time ctx was given to draw in, if it was.
func DrawWaitOf(ctx context.Context) (time.Duration, bool) {
	d, ok := ctx.Value(drawWaitKey{}).(time.Duration)
	return d, ok
}

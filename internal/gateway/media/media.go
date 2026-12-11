package media

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// filming is one videos request, whichever shape it came in.
type Filming struct {
	Model, Prompt, Seconds, Size string
	Start                        *Picture  // the first frame to animate
	End                          *Picture  // the last frame, where the video ends (MiniMax)
	References                   []Picture // images the video draws its subjects from
	// the request's other fields, which magpie doesn't read: a provider's
	// own videos API takes them as they came (Agnes's mode, aspect_ratio;
	// #1399, shen-joe: "mode 不能为空")
	Extra map[string]any
	// Form: the request was a multipart form, whose Extra are all text
	Form bool
}

// hasContent says the request sent a content of Ark's own.
func (f Filming) HasContent() bool {
	c, _ := f.Extra["content"].([]any)
	if f.Form {
		if str, ok := f.Extra["content"].(string); ok {
			c, _ = FormValue("content", str, nil).([]any)
		}
	}
	return len(c) > 0
}

// arkOnly is what f asks of Ark alone, which another vendor is told it
// can't take: "" when nothing.
func (f Filming) ArkOnly() string {
	switch {
	case f.Seconds == "-1":
		return "seconds -1 (the model picks the length) is Volcengine Ark's alone"
	case strings.TrimSpace(f.Prompt) == "":
		return "say what to film in prompt (only Volcengine Ark's Seedance films an image with no prompt)"
	}
	for _, pic := range append([]*Picture{f.Start, f.End}, ptrs(f.References)...) {
		if pic != nil && strings.HasPrefix(pic.URL, "asset://") {
			return "an asset:// image is in Volcengine Ark's asset library, which only Ark's Seedance reads"
		}
	}
	return ""
}

// parseSeconds is a duration in whole seconds, however it was written: 6,
// "6", 6.0, 6e0. What the vendor's limit makes of a length it says itself.
func ParseSeconds(v string) (int, error) {
	whole := func() (int, bool) {
		if !decimalNumber.MatchString(v) {
			return 0, false
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || n != math.Trunc(n) || n < 1 || n > math.MaxInt32 {
			return 0, false
		}
		return int(n), true
	}
	if n, ok := whole(); ok {
		return n, nil
	}
	return 0, fmt.Errorf("seconds is a whole number of at least 1, not %q", v)
}

func pixelResolution(size string) string {
	w, h, ok := strings.Cut(strings.ToLower(strings.TrimSpace(size)), "x")
	if !ok {
		return ""
	}
	x, err1 := strconv.ParseFloat(w, 64)
	y, err2 := strconv.ParseFloat(h, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return ""
	}
	switch short := math.Min(x, y); {
	case short >= 1080:
		return "1080p"
	case short >= 720:
		return "720p"
	}
	return "480p"
}

// formValue is a multipart form's field as Ark takes it: the form's
// fields are all text, so "false", "42", `[{"type":"web_search"}]` and
// `{"id":"…"}` are read as the JSON they are, except a field Ark takes as
// text. A JSON body's values are its own and are never read again.
func FormValue(k string, v any, text []string) any {
	str, ok := v.(string)
	if !ok || slices.Contains(text, k) {
		return v
	}
	var typed any
	if json.Unmarshal([]byte(str), &typed) == nil {
		switch typed.(type) {
		case bool, float64, []any, map[string]any:
			return typed
		}
	}
	return v
}

// videoState is how the vendor says a video is going.
type VideoState struct {
	Status   string `json:"status"`
	Progress int    `json:"progress"`
	Model    string `json:"model"`
	Video    struct {
		URL      string  `json:"url"`
		Duration float64 `json:"duration"`
	} `json:"video"`
	Content struct {
		VideoURL string `json:"video_url"`
	} `json:"content"`
	Duration float64 `json:"duration"`
	Error    struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	// Ark is an Ark task's whole answer, whose fields OpenAI's video
	// doesn't have are passed on as they came (videoObject)
	Ark map[string]any `json:"-"`
	// Data is the video itself when the vendor's answer holds it, of type
	// Mime (Vertex AI's Veo, with no bucket to keep it in)
	Data []byte `json:"-"`
	Mime string `json:"-"`
}

// nameOnce is msg, the provider's words, with the provider's name before
// them, unless the words already begin with that exact "<name>:": a
// plugin or relay that names itself was told "Google AI Studio: Google
// AI Studio: …" (#8184, plugins#1750). msg may be the error object a
// stream's error event held, as it was said: its message is what is
// looked at then.
func NameOnce(p provider.Provider, msg string) string {
	words := msg
	if t := strings.TrimSpace(msg); strings.HasPrefix(t, "{") && gjson.Valid(t) {
		for _, k := range []string{"message", "error.message"} {
			if m := gjson.Get(t, k); m.Type == gjson.String {
				words = m.String()
				break
			}
		}
	}
	if strings.HasPrefix(words, p.Name+":") {
		return msg
	}
	return p.Name + ": " + msg
}

// picture is an image sent along to draw from, or one drawn.
type Picture struct {
	Mime string
	Data []byte
	URL  string // an image the vendor keeps, when it gave no bytes
}

func (p Picture) DataURL() string {
	if p.URL != "" {
		return p.URL
	}
	return "data:" + p.Mime + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
}

// aspectAmong is size as the nearest of the aspect ratios in ratios: a
// ratio given as one passes through, WIDTHxHEIGHT is matched to the closest.
func AspectAmong(size string, ratios []string) string {
	w, h, ok := strings.Cut(strings.ToLower(strings.TrimSpace(size)), "x")
	if !ok {
		if strings.Contains(size, ":") {
			return strings.TrimSpace(size)
		}
		return ""
	}
	x, err1 := strconv.ParseFloat(w, 64)
	y, err2 := strconv.ParseFloat(h, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return ""
	}
	best, bestD := "", math.Inf(1)
	for _, r := range ratios {
		a, b, _ := strings.Cut(r, ":")
		ra, _ := strconv.ParseFloat(a, 64)
		rb, _ := strconv.ParseFloat(b, 64)
		if d := math.Abs(math.Log(x/y) - math.Log(ra/rb)); d < bestD {
			best, bestD = r, d
		}
	}
	return best
}

func ptrs(pics []Picture) []*Picture {
	out := make([]*Picture, len(pics))
	for i := range pics {
		out[i] = &pics[i]
	}
	return out
}

// decimalNumber is a number as JSON writes it, not as Go's ParseFloat also
// takes it (hex, inf, nan, underscores).
var decimalNumber = lazyre.New(`^[0-9]+(\.[0-9]*)?([eE][+-]?[0-9]+)?$`)

// videoResolution is the resolution Grok's video API is asked for when size
// says WIDTHxHEIGHT: by the shorter side, and no more than the model makes
// (grok-imagine-video stops at 720p, which the vendor turns 1080p away for;
// 1.5 makes 1080p). "" when size names no pixels.
func VideoResolution(model, size string) string {
	res := pixelResolution(size)
	if res == "1080p" && model == "grok-imagine-video" {
		return "720p"
	}
	return res
}

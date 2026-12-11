package videogen

// Volcengine Ark's content-generation tasks: Seedance, on the preset's
// plans and on pay-as-you-go keys.

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// arkVideos is Volcengine Ark's content-generation tasks: the preset's
// Agent Plan's Seedance, or an Ark key's (videoAPIOf picks an Ark key's
// key by key)
var arkVideos = API{
	Name:      "Volcengine Ark",
	Makes:     ArkFilms,
	ArkFields: true,
	Start: func(_ context.Context, _ media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
		return Request{At: arkTasks(p), Body: VolcengineBody(model, f), Field: "id"}, nil
	},
	Status: func(ctx context.Context, tr media.Transport, p provider.Provider, vendorID string) (State, int, error) {
		return videoStateAt(ctx, tr, p, arkTasks(p)+"/"+videoPathID(vendorID), true)
	},
}

// ArkFilms is whether p makes model at Volcengine Ark's asynchronous
// content-generation tasks (<base>/contents/generations/tasks, 火山方舟
// 视频生成 API, https://www.volcengine.com/docs/82379/1520757): the
// preset's Agent Plan's Seedance, or a Seedance model of any other Ark
// key. Ark has no OpenAI-shaped videos API, so such a key's video models
// are never asked at <base>/videos.
func ArkFilms(p provider.Provider, model string) bool {
	if p.IsRemoteMagpie() {
		return false
	}
	if p.Preset == "volcengine" && len(p.PlanVideos()) > 0 && planVideomaker(p, model) {
		return true
	}
	return media.ArkMedia(p) && FilmsCustom(p, model)
}

// arkTasks is where p, in Ark's format, starts and is asked after a video.
func arkTasks(p provider.Provider) string {
	return media.ArkRoot(p) + "/contents/generations/tasks"
}

// VolcengineBody is f as Ark's content-generation API takes it: text
// and images in content, each image's role saying what it is (the first
// frame, the last frame, a subject to draw from), duration, ratio and
// resolution as fields of their own, and the request's other fields, which
// OpenAI's API doesn't have, as the caller sent them: Ark's own
// (generate_audio, seed, watermark, return_last_frame, tools…), which a
// caller of OpenAI's shape can only send that way (axelburks on Discord).
//
// A content the caller sent is Ark's own and is kept as it is, with its
// reference videos, audio and draft_task: the prompt is put first only
// when it has no text, and the images of OpenAI's fields after it. An Ark
// field the caller names (ratio "adaptive", resolution, duration) is
// never overridden by what magpie makes of size or seconds.
func VolcengineBody(model string, f Filming) []byte {
	req := map[string]any{}
	for k, v := range f.Extra {
		if f.Form {
			v = media.FormValue(k, v, arkTextFields)
		}
		req[k] = v
	}
	content, _ := req["content"].([]any)
	content = slices.Clone(content)
	said := slices.ContainsFunc(content, func(e any) bool {
		m, _ := e.(map[string]any)
		return m["type"] == "text"
	})
	if f.Prompt != "" && !said {
		content = append([]any{map[string]any{"type": "text", "text": f.Prompt}}, content...)
	}
	frame := func(pic *media.Picture, role string) {
		content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": pic.DataURL()}, "role": role})
	}
	if f.Start != nil {
		frame(f.Start, "first_frame")
	}
	if f.End != nil {
		frame(f.End, "last_frame")
	}
	for i := range f.References {
		frame(&f.References[i], "reference_image")
	}
	req["model"], req["content"] = model, content
	set := func(k string, v any) {
		if _, named := req[k]; !named {
			req[k] = v
		}
	}
	if f.Seconds != "" {
		n, _ := strconv.Atoi(f.Seconds)
		set("duration", n) // -1: the model picks
	}
	res, ar := ArkSize(f.Size)
	if ar != "" {
		set("ratio", ar)
	}
	if res != "" {
		set("resolution", res)
	}
	b, _ := json.Marshal(req)
	return b
}

// ArkSize is the resolution and ratio Ark is asked for a size in: a
// WIDTHxHEIGHT as the nearest of its tiers by pixels and of its ratios
// (3840x2160 is 4k 16:9, 1470x630 is 720p 21:9), a ratio ("21:9") as the
// nearest of those, a tier ("4k", "720p") as itself. "" for what it
// doesn't name.
func ArkSize(size string) (resolution, ratio string) {
	size = strings.ToLower(strings.TrimSpace(size))
	for _, t := range arkVideoTiers {
		if size == t.name || t.name == "4k" && size == "2160p" {
			return t.name, ""
		}
	}
	if strings.Contains(size, ":") {
		w, h, _ := strings.Cut(size, ":")
		return "", media.AspectAmong(w+"x"+h, arkVideoRatios)
	}
	w, h, ok := strings.Cut(size, "x")
	if !ok {
		return "", ""
	}
	x, err1 := strconv.ParseFloat(w, 64)
	y, err2 := strconv.ParseFloat(h, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return "", ""
	}
	best := math.Inf(1)
	for _, t := range arkVideoTiers {
		if d := math.Abs(math.Log(x * y / t.pixels)); d < best {
			best, resolution = d, t.name
		}
	}
	return resolution, media.AspectAmong(size, arkVideoRatios)
}

// arkTextFields are Ark's create-task fields that are text, which a
// multipart form's value is kept as even when it reads as a number
// (safety_identifier "12345").
var arkTextFields = []string{"model", "ratio", "resolution", "safety_identifier", "callback_url", "service_tier", "output_format", "omni_reference_task_type"}

// arkVideoModel is whether id, a model of a Volcengine Ark key's list, is
// one of Ark's Seedance video models (doubao-seedance-1-0-pro-250528,
// doubao-seedance-2-0-260128…).
func arkVideoModel(id string) bool {
	return strings.Contains(strings.ToLower(id), "seedance")
}

// arkVideoRatios are the ratios Seedance takes (Ark's create-task doc,
// https://www.volcengine.com/docs/82379/1520757); adaptive is the model's
// own pick, which a size never means.
var arkVideoRatios = []string{"16:9", "4:3", "1:1", "3:4", "9:16", "21:9"}

// arkVideoTiers are Seedance's resolutions by the pixels a 16:9 frame of
// each has. Every ratio's frame in Ark's table is within a few percent of
// its tier's (720p 21:9 is 1470x630, 2.0's 4k 1:1 is 2880x2880), and a
// tier has about 2.2 to 4 times the one below, so the nearest by pixels
// is the tier Ark lists a size at.
var arkVideoTiers = []struct {
	name   string
	pixels float64
}{{"480p", 864 * 480}, {"720p", 1280 * 720}, {"1080p", 1920 * 1080}, {"4k", 3840 * 2160}}

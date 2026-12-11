package media

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// The videos APIs magpie speaks that have no file of their own: another
// magpie's and a relay's OpenAI-shaped one, Grok's and xAI's, and
// Volcengine Ark's tasks (videoAPI).

// openAIStart starts a video at an OpenAI-shaped videos API: OpenAI's
// body, the images as data URLs, at <base>/videos
func openAIStart(_ context.Context, _ Transport, p provider.Provider, model string, f Filming) (VideoRequest, error) {
	return VideoRequest{At: VideoBase(p) + "/videos", Body: remoteVideoBody(model, f), Field: "id"}, nil
}

// remoteVideos is another magpie's videos API, which says itself what it
// can't make, its answers OpenAI's, passed on as they came
var remoteVideos = VideoAPI{
	Name: "magpie",
	Models: func(p provider.Provider, _ func() []catalog.Model) []catalog.Model {
		out := catalog.LiveVideomakers(p.ID)
		for i := range out {
			out[i].Provider = p.ID
		}
		return out
	},
	Makes:     func(provider.Provider, string) bool { return true },
	ids:       idRemote,
	Passes:    true,
	ArkFields: true,
	Start:     openAIStart,
}

// openAIShapedVideos is a provider's OpenAI-shaped videos API (a relay's, as
// AIHubMix serves it): the models its own list marks "kind": "video", or
// the user said make videos (customVideomakers), on the key that started
// each, its answers OpenAI's, passed on as they came
var openAIShapedVideos = VideoAPI{
	Name:   "OpenAI-shaped videos API",
	Makes:  FilmsCustom,
	Pick:   PickKeys,
	Keyed:  true,
	ids:    idBase64,
	Passes: true,
	Start:  openAIStart,
}

// grokStart starts a grok-imagine-video at Grok's videos API, which
// answers with its request_id
func grokStart(_ context.Context, _ Transport, p provider.Provider, model string, f Filming) (VideoRequest, error) {
	body, err := grokVideoBody(model, f)
	return VideoRequest{At: grokVideosRoot(p) + "/videos/generations", Body: body, Field: "request_id"}, err
}

// grokStatus is how a Grok or xAI video goes, at /videos/<request_id>
func grokStatus(ctx context.Context, tr Transport, p provider.Provider, vendorID string) (VideoState, int, error) {
	return videoStateAt(ctx, tr, p, grokVideosRoot(p)+"/videos/"+videoPathID(vendorID), false)
}

// grokVideos is a Grok subscription's: any grok-imagine-video*, not only
// those listed, the vendor's newer ones working before magpie names them
var grokVideos = VideoAPI{
	Name:   "Grok",
	Makes:  func(_ provider.Provider, model string) bool { return strings.HasPrefix(model, GrokVideoFamily) },
	Start:  grokStart,
	Status: grokStatus,
	Model:  "grok-imagine-video",
	Models: func(p provider.Provider, _ func() []catalog.Model) []catalog.Model {
		out := slices.Clone(grokVideoModels)
		for i := range out {
			out[i].Provider = p.ID
		}
		return out
	},
}

// xaiVideos is an xAI key's: xAI's own API, as a Grok subscription's
// backend (filmsXAI), the video asked after on the key that started it
var xaiVideos = VideoAPI{
	Name:         "xAI",
	Makes:        filmsXAI,
	Pick:         PickKeys,
	KeysIfListed: true,
	Keyed:        true,
	Start:        grokStart,
	Status:       grokStatus,
	Model:        "grok-imagine-video",
}

// arkVideos is Volcengine Ark's content-generation tasks: the preset's
// Agent Plan's Seedance, or an Ark key's (videoAPIOf picks an Ark key's
// key by key)
var arkVideos = VideoAPI{
	Name:      "Volcengine Ark",
	Makes:     ArkFilms,
	ArkFields: true,
	Start: func(_ context.Context, _ Transport, p provider.Provider, model string, f Filming) (VideoRequest, error) {
		return VideoRequest{At: arkTasks(p), Body: VolcengineVideoBody(model, f), Field: "id"}, nil
	},
	Status: func(ctx context.Context, tr Transport, p provider.Provider, vendorID string) (VideoState, int, error) {
		return videoStateAt(ctx, tr, p, arkTasks(p)+"/"+videoPathID(vendorID), true)
	},
}

// videoStateAt reads a video's state at at: Grok's, xAI's, or an Ark
// task's (ark), whose fields OpenAI's video lacks are kept to pass on
func videoStateAt(ctx context.Context, tr Transport, p provider.Provider, at string, ark bool) (VideoState, int, error) {
	var st VideoState
	b, code, err := videoGet(ctx, tr, p, at)
	if err != nil {
		return st, code, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, 502, fmt.Errorf("%s's answer isn't a video's: %v", p.Name, err)
	}
	if ark {
		json.Unmarshal(b, &st.Ark)
		if st.Ark == nil {
			st.Ark = map[string]any{}
		}
	}
	return st, code, nil
}

// grokVideoModels are the video models a Grok subscription makes videos with.
var grokVideoModels = []catalog.Model{
	{ID: "grok-imagine-video", Name: "Grok Imagine Video"},
	{ID: "grok-imagine-video-1.5", Name: "Grok Imagine Video 1.5"},
}

// ArkFilms arkMedia=ArkMedia arkRoot=ArkRoot arkVideoSize=ArkVideoSize aspectAmong=AspectAmong codeUnlessSaid=CodeUnlessSaid customVideoID=CustomVideoID customVideomakers=CustomVideomakers customVideomakersOf=CustomVideomakersOf dashScope=DashScope dashScopeRoot=DashScopeRoot dashScopeSaid=DashScopeSaid dashScopeTask=DashScopeTask dashScopeVideoBody=DashScopeVideoBody dashScopeVideoURL=DashScopeVideoURL drawsGrok=DrawsGrok drawsWorkBuddy=DrawsWorkBuddy errUnfit=ErrUnfit filming=Filming filmsCustom=FilmsCustom filmsDashScope=FilmsDashScope filmsMiniMax=FilmsMiniMax filmsWorkBuddy=FilmsWorkBuddy formValue=FormValue grokVideoAspects=GrokVideoAspects grokVideoFamily=GrokVideoFamily isArk=IsArk isGeminiAPIHost=IsGeminiAPIHost isMiniMaxHost=IsMiniMaxHost isSiliconFlowHost=IsSiliconFlowHost isTogetherHost=IsTogetherHost isWorkBuddy=IsWorkBuddy isZhipuHost=IsZhipuHost keyMark=KeyMark kindModel=KindModel makesDashScopeVideo=MakesDashScopeVideo minimaxHost=MinimaxHost minimaxSaid=MinimaxSaid minimaxVideoBody=MinimaxVideoBody nameOnce=NameOnce openRouterState=OpenRouterState openRouterVideoHost=OpenRouterVideoHost parseSeconds=ParseSeconds pickAccounts=PickAccounts pickKeys=PickKeys picture=Picture planModels=PlanModels signer=Signer siliconFlowKey=SiliconFlowKey siliconFlowRoot=SiliconFlowRoot theirVideoID=TheirVideoID togetherKey=TogetherKey togetherRoot=TogetherRoot transport=Transport vendorVideoAPI=VideoAPIOf videoAPI=VideoAPI videoBase=VideoBase videoFail=VideoFail videoID=VideoID videoRequest=VideoRequest videoResolution=VideoResolution videoState=VideoState volcengineVideoBody=VolcengineVideoBody xaiHost=XAIHost zhipuKey=ZhipuKey zhipuRoot=ZhipuRoot is whether p makes model at Volcengine Ark's asynchronous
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
	return ArkMedia(p) && FilmsCustom(p, model)
}

// arkTasks is where p, in Ark's format, starts and is asked after a video.
func arkTasks(p provider.Provider) string {
	return ArkRoot(p) + "/contents/generations/tasks"
}

// grokVideoFamily is the family of a Grok subscription's video models.
const GrokVideoFamily = "grok-imagine-video"

// volcengineVideoBody is f as Ark's content-generation API takes it: text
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
func VolcengineVideoBody(model string, f Filming) []byte {
	req := map[string]any{}
	for k, v := range f.Extra {
		if f.Form {
			v = FormValue(k, v, arkTextFields)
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
	frame := func(pic *Picture, role string) {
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
	res, ar := ArkVideoSize(f.Size)
	if ar != "" {
		set("ratio", ar)
	}
	if res != "" {
		set("resolution", res)
	}
	b, _ := json.Marshal(req)
	return b
}

// grokVideoBody is f as Grok's video API takes it: the duration in whole
// seconds, an aspect ratio and a resolution rather than a size, the first
// frame as image and the subjects to draw from as reference_images. What
// the API turns away (a duration out of range) it says itself.
func grokVideoBody(model string, f Filming) ([]byte, error) {
	req := map[string]any{"model": model, "prompt": f.Prompt}
	if f.Seconds != "" {
		n, err := ParseSeconds(f.Seconds)
		if err != nil {
			return nil, err
		}
		req["duration"] = n
	}
	if ar := AspectAmong(f.Size, GrokVideoAspects); ar != "" {
		req["aspect_ratio"] = ar
	}
	if res := VideoResolution(model, f.Size); res != "" {
		req["resolution"] = res
	}
	if f.Start != nil {
		req["image"] = map[string]string{"url": f.Start.DataURL()}
	}
	if len(f.References) > 0 {
		var refs []map[string]string
		for _, pic := range f.References {
			refs = append(refs, map[string]string{"url": pic.DataURL()})
		}
		req["reference_images"] = refs
	}
	return json.Marshal(req)
}

// remoteVideoBody is f as another magpie's videos API takes it: OpenAI's,
// the images as data URLs.
func remoteVideoBody(model string, f Filming) []byte {
	req := map[string]any{}
	for k, v := range f.Extra {
		req[k] = v
	}
	req["model"], req["prompt"] = model, f.Prompt
	if f.Seconds != "" {
		req["seconds"] = f.Seconds
	}
	if f.Size != "" {
		req["size"] = f.Size
	}
	if f.Start != nil {
		req["input_reference"] = f.Start.DataURL()
	}
	if f.End != nil {
		req["last_frame"] = f.End.DataURL()
	}
	var refs []string
	for _, pic := range f.References {
		refs = append(refs, pic.DataURL())
	}
	if len(refs) > 0 {
		req["reference_images"] = refs
	}
	b, _ := json.Marshal(req)
	return b
}

// grokVideosRoot is the root Grok's videos API is under: a Grok
// subscription's Responses base, or an xAI key's API.
func grokVideosRoot(p provider.Provider) string {
	return strings.TrimRight(cmp.Or(p.Base(provider.Responses), VideoBase(p)), "/")
}

// grokVideoAspects are the aspect ratios Grok's video API takes.
var GrokVideoAspects = []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"}

// arkVideoSize is the resolution and ratio Ark is asked for a size in: a
// WIDTHxHEIGHT as the nearest of its tiers by pixels and of its ratios
// (3840x2160 is 4k 16:9, 1470x630 is 720p 21:9), a ratio ("21:9") as the
// nearest of those, a tier ("4k", "720p") as itself. "" for what it
// doesn't name.
func ArkVideoSize(size string) (resolution, ratio string) {
	size = strings.ToLower(strings.TrimSpace(size))
	for _, t := range arkVideoTiers {
		if size == t.name || t.name == "4k" && size == "2160p" {
			return t.name, ""
		}
	}
	if strings.Contains(size, ":") {
		w, h, _ := strings.Cut(size, ":")
		return "", AspectAmong(w+"x"+h, arkVideoRatios)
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
	return resolution, AspectAmong(size, arkVideoRatios)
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

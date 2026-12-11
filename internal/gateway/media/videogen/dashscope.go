package videogen

// Alibaba's DashScope makes videos with Wan, HappyHorse and HappyWan at its
// own asynchronous API, on a pay-as-you-go key (Qwen, Qwen (China), Qwen
// Cloud) and on the Token Plans' (the Qwen AI platform's, Bailian's, Model
// Studio's and Qwen Cloud's) alike (help.aliyun.com/zh/model-studio:
// wan3-video-generation, text-to-video, image-to-video,
// image-to-video-by-first-and-last-frame and wan-video-to-video API
// references, read 12-11). Each family takes its own request
// (dashScopeProtocolOf), all with X-DashScope-Async: enable:
//
//	POST <root>/api/v1/services/aigc/video-generation/video-synthesis
//	wan3.0, wan2.7, HappyHorse, HappyWan: {"input": {"prompt", "media":
//	  [{"type": "first_frame"|"last_frame"|"reference_image", "url"}…]},
//	  "parameters": {"resolution": "720P", "ratio": "16:9", "duration"…}}
//	wan2.6 and older, text: {"input": {"prompt"}, "parameters": {"size":
//	  "1280*720", "duration"…}}
//	wan2.6 and older, a first frame: {"input": {"prompt", "img_url"},
//	  "parameters": {"resolution", "duration"…}}
//	wan2.6, references: {"input": {"prompt", "reference_urls"}, …}
//	POST <root>/api/v1/services/aigc/image2video/video-synthesis
//	first and last frame (kf2v): {"input": {"prompt", "first_frame_url",
//	  "last_frame_url"}, "parameters": {"resolution"…}}
//
// each answers with output.task_id; GET <root>/api/v1/tasks/<task_id> with
// output.task_status (PENDING, RUNNING, SUCCEEDED, FAILED, CANCELED,
// UNKNOWN) and, once it has succeeded, output.video_url, an MP4 kept for 24
// hours. The task answer names no model, so the video's id carries it.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// FilmsDashScope is whether p is a DashScope key, pay as you go or a
// Token Plan's: not a subscription's account, another magpie or a plugin.
func FilmsDashScope(p provider.Provider) bool {
	return media.VendorKey(p) && media.DashScope(p)
}

// MakesDashScope is whether model is one of the video models p's
// preset names, or one the user said makes videos (planVideomaker).
func MakesDashScope(p provider.Provider, model string) bool {
	return FilmsDashScope(p) && planVideomaker(p, model)
}

// dashScopeVideoRatios are the ratios DashScope's video API takes, besides
// adaptive (the first frame's own, its default).
var dashScopeVideoRatios = []string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}

// dashScopeProtocol is the request a DashScope video model takes
type dashScopeProtocol int

const (
	// dsMedia: the images in input.media, each with its type (wan3.0,
	// wan2.7, HappyHorse, HappyWan)
	dsMedia dashScopeProtocol = iota
	// dsText: text alone, the size as WIDTH*HEIGHT (wan2.6-t2v and older)
	dsText
	// dsFrame: a first frame in input.img_url (wan2.6-i2v and older)
	dsFrame
	// dsFrames: a first and a last frame, at a path of their own (kf2v)
	dsFrames
	// dsRefs: references in input.reference_urls (wan2.6-r2v)
	dsRefs
)

// dashScopeProtocolOf is the request model takes, by its family: Wan 2.6
// and older (wan2.6-…, wanx2.1-…) each by its kind, the rest media[].
func dashScopeProtocolOf(model string) dashScopeProtocol {
	m := strings.ToLower(model)
	legacy := strings.HasPrefix(m, "wanx2.") || strings.HasPrefix(m, "wan2.") && !strings.HasPrefix(m, "wan2.7")
	switch {
	case strings.Contains(m, "-kf2v"):
		return dsFrames
	case !legacy:
		return dsMedia
	case strings.Contains(m, "-i2v"):
		return dsFrame
	case strings.Contains(m, "-r2v"):
		return dsRefs
	}
	return dsText
}

// dashScopeInput are the fields of the caller's own that go in input, not
// parameters.
var dashScopeInput = []string{"negative_prompt", "audio_url", "template"}

// DashScopeBody is f as DashScope's video-synthesis API takes model's
// request (dashScopeProtocolOf): the prompt and images in input, the
// resolution and ratio, or a text model's size, from size unless the caller
// named their own, the length in whole seconds, and the caller's other
// fields as they came (watermark, audio, prompt_extend, seed…), DashScope's
// own. What the model's family can't take is said here, before anything is
// spent.
func DashScopeBody(model string, f Filming) ([]byte, error) {
	proto := dashScopeProtocolOf(model)
	frames, refs := f.Start != nil || f.End != nil, len(f.References) > 0
	input := map[string]any{"prompt": f.Prompt}
	params := map[string]any{}
	for k, v := range f.Extra {
		if f.Form {
			v = media.FormValue(k, v, []string{"resolution", "ratio", "size", "negative_prompt", "audio_url", "template", "shot_type"})
		}
		if slices.Contains(dashScopeInput, k) {
			input[k] = v
		} else {
			params[k] = v
		}
	}
	switch proto {
	case dsMedia:
		if len(f.References) > 10 {
			return nil, fmt.Errorf("DashScope takes at most 10 reference images, not %d", len(f.References))
		}
		var items []map[string]string
		add := func(pic media.Picture, kind string) {
			items = append(items, map[string]string{"type": kind, "url": pic.DataURL()})
		}
		if f.Start != nil {
			add(*f.Start, "first_frame")
		}
		if f.End != nil {
			add(*f.End, "last_frame")
		}
		for _, pic := range f.References {
			add(pic, "reference_image")
		}
		if len(items) > 0 {
			input["media"] = items
		}
	case dsText:
		if frames || refs {
			return nil, fmt.Errorf("%s makes a video from text alone: its -i2v model starts from an image", model)
		}
	case dsFrame:
		if f.Start == nil || f.End != nil || refs {
			return nil, fmt.Errorf("%s makes a video from a first frame alone: send one (input_reference)", model)
		}
		input["img_url"] = f.Start.DataURL()
	case dsFrames:
		if f.Start == nil || refs {
			return nil, fmt.Errorf("%s makes a video from a first frame and, if you like, a last one: send them (input_reference, last_frame)", model)
		}
		input["first_frame_url"] = f.Start.DataURL()
		if f.End != nil {
			input["last_frame_url"] = f.End.DataURL()
		}
	case dsRefs:
		if !refs || frames {
			return nil, fmt.Errorf("%s makes a video from reference images alone: send them (reference_images)", model)
		}
		urls := make([]string, len(f.References))
		for i, pic := range f.References {
			urls[i] = pic.DataURL()
		}
		input["reference_urls"] = urls
	}
	if proto == dsText || proto == dsRefs {
		// a size, WIDTH*HEIGHT
		if _, ok := params["size"]; !ok && pixelResolution(f.Size) != "" {
			params["size"] = strings.Replace(strings.ToLower(strings.TrimSpace(f.Size)), "x", "*", 1)
		}
	} else if _, ok := params["resolution"]; !ok {
		if r := pixelResolution(f.Size); r != "" {
			params["resolution"] = strings.ToUpper(r)
		}
	} else if s, ok := params["resolution"].(string); ok {
		params["resolution"] = strings.ToUpper(strings.TrimSpace(s))
	}
	// a ratio where the family takes one: not a frame's own shape (wan2.7's
	// image-to-video, the older families)
	if _, ok := params["ratio"]; !ok && proto == dsMedia && !strings.HasPrefix(strings.ToLower(model), "wan2.7-i2v") {
		size := strings.TrimSpace(f.Size)
		if a, b, ok := strings.Cut(size, ":"); ok {
			size = a + "x" + b
		}
		if r := media.AspectAmong(size, dashScopeVideoRatios); r != "" {
			params["ratio"] = r
		}
	}
	if f.Seconds != "" {
		n, err := strconv.Atoi(strings.TrimSpace(f.Seconds))
		if err != nil {
			return nil, fmt.Errorf("seconds %q isn't a whole number of seconds, as DashScope's video models take", f.Seconds)
		}
		params["duration"] = n
	}
	if _, ok := params["watermark"]; !ok {
		params["watermark"] = false
	}
	return json.Marshal(map[string]any{"model": model, "input": input, "parameters": params})
}

// DashScopeURL is where p starts model's video: a first and last
// frame's at a path of its own.
func DashScopeURL(p provider.Provider, model string) string {
	if dashScopeProtocolOf(model) == dsFrames {
		return media.DashScopeRoot(p) + "/api/v1/services/aigc/image2video/video-synthesis"
	}
	return media.DashScopeRoot(p) + "/api/v1/services/aigc/video-generation/video-synthesis"
}

// dashScopeAsync is the header DashScope starts a task with, and without
// which its video API answers that it takes none but async calls.
var dashScopeAsync = http.Header{"X-DashScope-Async": {"enable"}}

// dashScopeStarted is the task DashScope's answer b starts, as videosCreate
// reads one: {"task_id": <the video's vendor id>}, the model put in it as
// dashScopeTask reads it back. An answer with no task says what DashScope
// said.
func dashScopeStarted(p provider.Provider, model string, b []byte) ([]byte, error) {
	var res struct {
		Output struct {
			TaskID string `json:"task_id"`
		} `json:"output"`
	}
	if json.Unmarshal(b, &res) != nil || res.Output.TaskID == "" {
		if said := media.DashScopeSaid(b); said != "" {
			return nil, errors.New(media.NameOnce(p, said))
		}
		return nil, fmt.Errorf("%s started no video: its answer had no output.task_id: %.200s", p.Name, b)
	}
	out, _ := json.Marshal(map[string]string{"task_id": base64.RawURLEncoding.EncodeToString([]byte(model + " " + res.Output.TaskID))})
	return out, nil
}

// DashScopeTask is the model and DashScope's task id a video's vendor id
// holds (dashScopeStarted).
func DashScopeTask(vendorID string) (model, task string, ok bool) {
	b, err := base64.RawURLEncoding.DecodeString(vendorID)
	if err != nil {
		return "", "", false
	}
	model, task, ok = strings.Cut(string(b), " ")
	return model, task, ok && task != "" && !strings.ContainsAny(task, "/?#")
}

// dashScopeVideoStatus asks DashScope how a video task is going, as a
// videoState.
func dashScopeVideoStatus(ctx context.Context, tr media.Transport, p provider.Provider, vendorID string) (State, int, error) {
	var st State
	model, task, ok := DashScopeTask(vendorID)
	if !ok {
		return st, 404, errors.New("this isn't the id of a video magpie started at DashScope")
	}
	at := media.DashScopeRoot(p) + "/api/v1/tasks/" + url.PathEscape(task)
	b, code, err := tr.Send(ctx, p, http.MethodGet, at, "", nil, true, nil)
	if err != nil {
		if said := media.DashScopeSaid(b); said != "" {
			err = fmt.Errorf("%s: %d %s: %s", provider.HostOf(at), code, http.StatusText(code), said)
		}
		return st, code, err
	}
	var res struct {
		Output struct {
			Status   string `json:"task_status"`
			VideoURL string `json:"video_url"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		} `json:"output"`
		Usage struct {
			Duration float64 `json:"duration"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &res); err != nil || res.Output.Status == "" {
		if said := media.DashScopeSaid(b); said != "" {
			return st, 502, errors.New(media.NameOnce(p, said))
		}
		return st, 502, fmt.Errorf("%s's answer isn't a video task's: %.200s", p.Name, b)
	}
	st.Model, st.Duration = model, res.Usage.Duration
	switch res.Output.Status {
	case "SUCCEEDED":
		st.Status, st.Video.URL = "succeeded", res.Output.VideoURL
	case "RUNNING":
		st.Status = "running"
	case "FAILED", "UNKNOWN":
		// UNKNOWN: a task DashScope no longer has, past its 24 hours
		st.Status = "failed"
		st.Error.Code, st.Error.Message = res.Output.Code, res.Output.Message
		if res.Output.Status == "UNKNOWN" && st.Error.Message == "" {
			st.Status, st.Error.Code = "expired", "expired"
		}
	case "CANCELED":
		st.Status = "cancelled"
	default: // PENDING
		st.Status = "queued"
	}
	return st, 200, nil
}

// dashScopeVideos is Alibaba DashScope's video synthesis: an asynchronous
// task of the key's account, asked after on it; a refusal says why in its
// own fields
var dashScopeVideos = API{
	Name:   "DashScope",
	Makes:  MakesDashScope,
	Models: PlanModels,
	Pick:   PickKeys,
	Keyed:  true,
	Start: func(_ context.Context, _ media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
		body, err := DashScopeBody(model, f)
		return Request{At: DashScopeURL(p, model), Body: body, Field: "task_id", Header: dashScopeAsync}, err
	},
	Accept: func(p provider.Provider, model string, b []byte, code int, err error) ([]byte, int, error) {
		if err != nil {
			if said := media.DashScopeSaid(b); said != "" {
				err = fmt.Errorf("%s: %d %s: %s", provider.HostOf(media.DashScopeRoot(p)), code, http.StatusText(code), said)
			}
			return b, code, err
		}
		if b, err = dashScopeStarted(p, model, b); err != nil {
			return b, 502, err
		}
		return b, code, nil
	},
	Status: func(ctx context.Context, tr media.Transport, p provider.Provider, vendorID string) (State, int, error) {
		return dashScopeVideoStatus(ctx, tr, p, vendorID)
	},
}

package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// MiniMax makes videos on any MiniMax API key at its own asynchronous
// APIs (platform.minimax.io/docs/api-reference, read 12-11), at the key's
// own host: api.minimax.io for the international platform,
// api.minimaxi.com (or api.minimax.cn) for the Chinese one.
//
// H3, at v2: POST <host>/v2/video_generation answers with a task_id, GET
// <host>/v2/query/video_generation/<task_id> with the task, whose
// content.url is the MP4 once it has succeeded. H3 is paid from the
// pay-as-you-go balance; a Token Plan key or a video package doesn't make
// it, which the vendor says with its own code (2061, 2068).
//
// Hailuo, at v1: POST <host>/v1/video_generation {"model", "prompt",
// "first_frame_image", "last_frame_image", "duration": 6|10, "resolution"}
// answers with a task_id, GET <host>/v1/query/video_generation?task_id=
// with its status (Preparing, Queueing, Processing, Success, Fail) and,
// once it has succeeded, a file_id, whose download_url GET
// <host>/v1/files/retrieve?file_id= gives. Its task's id here begins
// minimaxV1, so it is asked after there.

// minimaxVideoModels are the models MiniMax makes videos with, in the
// vendor's order. They make videos only: none of them is ever a chat model.
var minimaxVideoModels = []catalog.Model{
	{ID: "MiniMax-H3", Name: "MiniMax H3"},
	{ID: "MiniMax-H3-Highspeed", Name: "MiniMax H3 Highspeed"},
	{ID: "MiniMax-H3-Lite", Name: "MiniMax H3 Lite"},
	{ID: "MiniMax-H3-Max", Name: "MiniMax H3 Max"},
	{ID: "MiniMax-H3-Max-Turbo", Name: "MiniMax H3 Max Turbo"},
	{ID: "MiniMax-H3-MG", Name: "MiniMax H3 MG"},
	{ID: "MiniMax-H3-NC", Name: "MiniMax H3 NC"},
	{ID: "MiniMax-Hailuo-2.3", Name: "MiniMax Hailuo 2.3"},
	{ID: "MiniMax-Hailuo-2.3-Fast", Name: "MiniMax Hailuo 2.3 Fast"},
	{ID: "MiniMax-Hailuo-02", Name: "MiniMax Hailuo 02"},
}

// minimaxVideoLimits is what each H3 model takes: its resolutions, the
// first its default, and its shortest video in seconds. All go to 15.
var minimaxVideoLimits = map[string]struct {
	resolutions []string
	minSeconds  int
}{
	"MiniMax-H3":           {[]string{"768P", "2K", "480P"}, 4},
	"MiniMax-H3-Highspeed": {[]string{"768P", "480P"}, 4},
	"MiniMax-H3-Lite":      {[]string{"768P", "480P"}, 4},
	"MiniMax-H3-Max":       {[]string{"768P", "480P"}, 5},
	"MiniMax-H3-Max-Turbo": {[]string{"768P", "480P"}, 5},
	"MiniMax-H3-MG":        {[]string{"768P", "2K"}, 4},
	"MiniMax-H3-NC":        {[]string{"768P", "480P"}, 4},
}

// minimaxHailuo is whether model is one of the Hailuo models, made at v1.
func minimaxHailuo(model string) bool { return strings.HasPrefix(model, "MiniMax-Hailuo-") }

// minimaxV1 begins the id of a task made at v1 (Hailuo's).
const minimaxV1 = "v1-"

// minimaxVideoRatios are the aspect ratios MiniMax's video API takes, besides
// adaptive (the images' own).
var minimaxVideoRatios = []string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}

// isMiniMaxHost is whether host is MiniMax's API. A var so tests can point a
// MiniMax provider at a fake server, as isArk does.
var isMiniMaxHost = func(host string) bool {
	switch strings.ToLower(host) {
	case "api.minimax.io", "api.minimaxi.com", "api.minimax.cn":
		return true
	}
	return false
}

// minimaxHost is scheme://host of the MiniMax API p's key is for, from its
// Chat, Anthropic or Responses base: "" when p isn't MiniMax's.
func minimaxHost(p provider.Provider) string {
	return hostRoot(p, isMiniMaxHost)
}

// filmsMiniMax is whether p is a MiniMax API key, which makes videos with
// the H3 models: not a subscription's account, another magpie or a plugin.
func filmsMiniMax(p provider.Provider) bool {
	return p.Account == nil && !p.IsRemoteMagpie() && !p.IsPlugin() && minimaxHost(p) != ""
}

// minimaxVideomakers are the H3 models as p's.
func minimaxVideomakers(p provider.Provider) []catalog.Model {
	out := slices.Clone(minimaxVideoModels)
	for i := range out {
		out[i].Provider, out[i].Films = p.ID, true
	}
	return out
}

// makesMiniMaxVideo is whether model is one of p's H3 models, or one the
// user said makes videos, made at the same API (withMarkedVideos).
func makesMiniMaxVideo(p provider.Provider, model string) bool {
	return filmsMiniMax(p) && slices.ContainsFunc(withMarkedVideos(p, minimaxVideomakers(p)), func(m catalog.Model) bool { return m.ID == model })
}

// minimaxVideoBody is f as MiniMax's video API takes it: the prompt and
// images in content, the images' roles telling a first or last frame from a
// subject reference, and the duration, resolution and ratio each model
// takes. What it can't take (frames and references together) is said here,
// before the vendor is asked and nothing is spent.
func minimaxVideoBody(model string, f filming) ([]byte, error) {
	lim, ok := minimaxVideoLimits[model]
	if !ok {
		lim = minimaxVideoLimits["MiniMax-H3"]
	}
	frames := f.Start != nil || f.End != nil
	if frames && len(f.References) > 0 {
		return nil, errors.New("MiniMax makes a video from a first or last frame, or from reference images, not both: send one or the other")
	}
	if len(f.References) > 9 {
		return nil, fmt.Errorf("MiniMax takes at most 9 reference images, not %d", len(f.References))
	}
	content := []map[string]any{{"type": "text", "text": f.Prompt}}
	add := func(pic picture, role string) {
		content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": pic.dataURL()}, "role": role})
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
	// the length in whole seconds, 5 unless said, within the model's
	seconds := 5
	if f.Seconds != "" {
		seconds, _ = strconv.Atoi(f.Seconds)
	}
	seconds = min(max(seconds, lim.minSeconds), 15)
	req := map[string]any{"model": model, "content": content, "duration": seconds, "resolution": minimaxResolution(lim.resolutions, f)}
	// with a frame the video takes the image's shape (the vendor ignores
	// any other); text alone needs one, and Lite's references too
	if !frames {
		ratio := minimaxRatio(f)
		noAdaptive := model == "MiniMax-H3-Lite" || model == "MiniMax-H3-NC"
		if ratio == "" && (len(f.References) == 0 || noAdaptive) || ratio == "adaptive" && noAdaptive {
			ratio = "16:9"
		}
		if ratio != "" {
			req["ratio"] = ratio
		}
	}
	// what the caller set of MiniMax's own fields: prompt_expansion_mode
	// (H3 Max), never where the vendor would call back to
	if extra, ok := f.Extra["extra"].(map[string]any); ok && strings.HasPrefix(model, "MiniMax-H3-Max") {
		req["extra"] = extra
	}
	return json.Marshal(req)
}

// minimaxV1Body is f as MiniMax's v1 video API takes it, for a Hailuo
// model: a first frame (Hailuo 2.3 Fast's own), a last frame (Hailuo 02's
// alone), 6 or 10 seconds, and 768P, 1080P (6 seconds only) or Hailuo
// 02's 512P from an image.
func minimaxV1Body(model string, f filming) ([]byte, error) {
	if len(f.References) > 0 {
		return nil, fmt.Errorf("%s makes a video from text or a first frame, not from reference images: use MiniMax-H3", model)
	}
	if f.End != nil && model != "MiniMax-Hailuo-02" {
		return nil, fmt.Errorf("%s takes no last frame: MiniMax-Hailuo-02 makes a video between a first and a last frame", model)
	}
	if f.Start == nil && strings.HasSuffix(model, "-Fast") {
		return nil, fmt.Errorf("%s makes a video from a first frame: send one (input_reference)", model)
	}
	seconds := 6
	if n, _ := strconv.Atoi(f.Seconds); n > 8 {
		seconds = 10
	}
	allowed := []string{"768P", "1080P"}
	if model == "MiniMax-Hailuo-02" && f.Start != nil {
		allowed = append(allowed, "512P")
	}
	res := minimaxResolution(allowed, f)
	if _, own := f.Extra["resolution"]; !own && pixelResolution(f.Size) == "480p" && slices.Contains(allowed, "512P") {
		res = "512P"
	}
	if seconds == 10 && res == "1080P" {
		seconds = 6 // 1080P is made 6 seconds long alone
	}
	req := map[string]any{"model": model, "prompt": f.Prompt, "duration": seconds, "resolution": res}
	if f.Start != nil {
		req["first_frame_image"] = f.Start.dataURL()
	}
	if f.End != nil {
		req["last_frame_image"] = f.End.dataURL()
	}
	for _, k := range []string{"prompt_optimizer", "fast_pretreatment"} {
		if v, ok := f.Extra[k]; ok {
			if f.Form {
				v = formValue(k, v, nil)
			}
			req[k] = v
		}
	}
	return json.Marshal(req)
}

// minimaxResolution is the resolution a video is asked for: the caller's
// own (resolution: "480P"), else by size's shorter side, among the model's;
// the model's default when neither says.
func minimaxResolution(allowed []string, f filming) string {
	if s, ok := f.Extra["resolution"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.ToUpper(strings.TrimSpace(s)) // what the model can't make the vendor says
	}
	want := ""
	switch pixelResolution(f.Size) {
	case "1080p":
		want = "2K"
	case "720p":
		want = "768P"
	case "480p":
		want = "480P"
	}
	if slices.Contains(allowed, want) {
		return want
	}
	if want == "2K" && slices.Contains(allowed, "1080P") {
		return "1080P" // Hailuo's largest
	}
	if want == "2K" || want == "480P" {
		// the nearest it makes: 768P
		if slices.Contains(allowed, "768P") {
			return "768P"
		}
	}
	return allowed[0]
}

// minimaxRatio is the ratio size names, or the caller's ratio field, as
// one MiniMax takes: the nearest of its ratios. "" when neither says.
func minimaxRatio(f filming) string {
	size := strings.TrimSpace(f.Size)
	if r, ok := f.Extra["ratio"].(string); ok && strings.TrimSpace(r) != "" {
		size = strings.TrimSpace(r)
	}
	if strings.EqualFold(size, "adaptive") {
		return "adaptive"
	}
	if a, b, ok := strings.Cut(size, ":"); ok {
		size = a + "x" + b
	}
	return aspectAmong(size, minimaxVideoRatios)
}

// minimaxCode is the code MiniMax put at the end of its message: "insufficient
// balance (1008)" is 1008.
var minimaxCode = lazyre.New(`\((\d{3,5})\)\s*$`)

// minimaxSaid is what MiniMax's answer b says went wrong, and its code: its
// OpenAI-shaped error, or the base_resp its older APIs answer with.
func minimaxSaid(b []byte) (msg, code string) {
	var e struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		BaseResp struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if json.Unmarshal(b, &e) != nil {
		return "", ""
	}
	if msg = e.Error.Message; msg == "" && e.BaseResp.StatusCode != 0 {
		return e.BaseResp.StatusMsg, strconv.Itoa(e.BaseResp.StatusCode)
	}
	if m := minimaxCode.FindStringSubmatch(msg); m != nil {
		code = m[1]
	}
	return msg, code
}

// minimaxWhy is what a MiniMax error code (or, without one, its HTTP
// status) means for the user: the key, the balance, the content or the
// key's plan. "" when it is none of those.
func minimaxWhy(code string, status int) string {
	switch {
	case code == "1004" || code == "2049" || code == "" && status == http.StatusUnauthorized:
		return "MiniMax turned the API key away: it is wrong, or was deleted. Put a working key in the MiniMax provider"
	case code == "1008" || code == "" && status == http.StatusPaymentRequired:
		return "the MiniMax account is out of balance: H3 videos are paid from the pay-as-you-go balance. Top it up on MiniMax's platform"
	case code == "1026":
		return "MiniMax refused the prompt or images as sensitive content: change what the video asks for"
	case code == "1027":
		return "MiniMax refused the video it made as sensitive content: change what the video asks for"
	case code == "2061" || code == "2068" || code == "2057":
		return "this MiniMax key's plan doesn't make H3 videos: a Token Plan or video package doesn't cover H3; it needs a pay-as-you-go API key"
	case code == "1002" || code == "1045" || code == "" && status == http.StatusTooManyRequests:
		return "MiniMax is making as many videos as this account may at once, or was asked too often: try again shortly"
	}
	return ""
}

// minimaxLacksH3 is whether MiniMax said the key's plan doesn't make the
// model: the next key, a pay-as-you-go one, may.
func minimaxLacksH3(b []byte) bool {
	_, code := minimaxSaid(b)
	return code == "2061" || code == "2068" || code == "2057"
}

// minimaxError is err (MiniMax turning a video away with status and body
// b) with what it means first: a bad key, an empty balance and refused
// content each said for what they are.
func minimaxError(status int, b []byte, err error) error {
	_, code := minimaxSaid(b)
	if why := minimaxWhy(code, status); why != "" {
		return fmt.Errorf("%s — %w", why, err)
	}
	return err
}

// minimaxTask is a MiniMax video task as its query answers it.
type minimaxTask struct {
	Task struct {
		ID       string  `json:"id"`
		Model    string  `json:"model"`
		Status   string  `json:"status"`
		Duration float64 `json:"duration"`
		Content  struct {
			URL string `json:"url"`
		} `json:"content"`
		Error struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		} `json:"error"`
	} `json:"task"`
}

// minimaxVideoStatus asks MiniMax how a video task is going, as a videoState.
func (s *Server) minimaxVideoStatus(ctx context.Context, p provider.Provider, taskID string) (videoState, int, error) {
	var st videoState
	at := minimaxHost(p) + "/v2/query/video_generation/" + url.PathEscape(taskID)
	b, code, err := s.sendAs(ctx, p, http.MethodGet, at, "", nil, true)
	if err != nil {
		return st, code, minimaxError(code, b, err)
	}
	var t minimaxTask
	if err := json.Unmarshal(b, &t); err != nil || t.Task.Status == "" {
		if msg, mcode := minimaxSaid(b); msg != "" {
			return st, 502, minimaxError(0, b, errors.New(nameOnce(p, msg+codeUnlessSaid(msg, mcode))))
		}
		return st, 502, fmt.Errorf("%s's answer isn't a video task's: %.200s", p.Name, b)
	}
	st.Status, st.Model, st.Duration = t.Task.Status, t.Task.Model, t.Task.Duration
	st.Video.URL = t.Task.Content.URL
	if t.Task.Status == "failed" {
		st.Error.Code = strings.Trim(string(t.Task.Error.Code), `"`)
		st.Error.Message = t.Task.Error.Message
		if why := minimaxWhy(st.Error.Code, 0); why != "" {
			st.Error.Message = why + " — MiniMax: " + cmp.Or(t.Task.Error.Message, "the video failed") + " (" + st.Error.Code + ")"
		}
	}
	return st, 200, nil
}

// minimaxV1Status asks MiniMax how a v1 (Hailuo) task is going, and once
// it has succeeded where its file is.
func (s *Server) minimaxV1Status(ctx context.Context, p provider.Provider, taskID string) (videoState, int, error) {
	var st videoState
	at := minimaxHost(p) + "/v1/query/video_generation?task_id=" + url.QueryEscape(taskID)
	b, code, err := s.videoGet(ctx, p, at)
	if err != nil {
		return st, code, minimaxError(code, b, err)
	}
	var t struct {
		Status string `json:"status"`
		FileID string `json:"file_id"`
	}
	if err := json.Unmarshal(b, &t); err != nil || t.Status == "" {
		if msg, mcode := minimaxSaid(b); msg != "" {
			return st, 502, minimaxError(0, b, errors.New(nameOnce(p, msg+codeUnlessSaid(msg, mcode))))
		}
		return st, 502, fmt.Errorf("%s's answer isn't a video task's: %.200s", p.Name, b)
	}
	switch t.Status {
	case "Success":
		st.Status = "succeeded"
	case "Fail":
		st.Status = "failed"
		st.Error.Message = "MiniMax: the video failed"
		if msg, mcode := minimaxSaid(b); msg != "" {
			st.Error.Code, st.Error.Message = mcode, cmp.Or(minimaxWhy(mcode, 0), "MiniMax: "+msg)
		}
		return st, 200, nil
	case "Processing":
		st.Status = "running"
		return st, 200, nil
	default:
		return st, 200, nil // Preparing, Queueing
	}
	if t.FileID == "" {
		return st, 502, fmt.Errorf("%s made the video but named no file for it", p.Name)
	}
	b, code, err = s.videoGet(ctx, p, minimaxHost(p)+"/v1/files/retrieve?file_id="+url.QueryEscape(t.FileID))
	if err != nil {
		return st, code, minimaxError(code, b, err)
	}
	var file struct {
		File struct {
			DownloadURL string `json:"download_url"`
		} `json:"file"`
	}
	json.Unmarshal(b, &file)
	st.Video.URL = file.File.DownloadURL
	return st, 200, nil
}

// codeUnlessSaid is " (code)" when msg doesn't end with it already.
func codeUnlessSaid(msg, code string) string {
	if code == "" || strings.HasSuffix(strings.TrimSpace(msg), "("+code+")") {
		return ""
	}
	return " (" + code + ")"
}

// minimaxVideos is a MiniMax API key's: its H3 models at /v2/video_generation,
// a task of the key's account, asked after on it; a 200 can say it failed
// (base_resp), and a key whose plan makes no H3 hands it to the next
var minimaxVideos = videoAPI{
	name:  "MiniMax",
	makes: makesMiniMaxVideo,
	pick:  pickKeys,
	keyed: true,
	models: func(p provider.Provider, _ func() []catalog.Model) []catalog.Model {
		return withMarkedVideos(p, minimaxVideomakers(p))
	},
	start: func(_ context.Context, _ *Server, p provider.Provider, model string, f filming) (videoRequest, error) {
		if minimaxHailuo(model) {
			body, err := minimaxV1Body(model, f)
			return videoRequest{at: minimaxHost(p) + "/v1/video_generation", body: body, field: "task_id"}, err
		}
		body, err := minimaxVideoBody(model, f)
		return videoRequest{at: minimaxHost(p) + "/v2/video_generation", body: body, field: "task_id"}, err
	},
	accept: func(p provider.Provider, model string, b []byte, code int, err error) ([]byte, int, error) {
		if err != nil {
			return b, code, minimaxError(code, b, err)
		}
		if msg, mcode := minimaxSaid(b); msg != "" {
			// an answer of 200 that says it failed (base_resp)
			return b, 502, minimaxError(0, b, fmt.Errorf("%s: %s%s", p.Name, msg, codeUnlessSaid(msg, mcode)))
		}
		if minimaxHailuo(model) {
			// its id says it is asked after at v1
			var r struct {
				TaskID string `json:"task_id"`
			}
			if json.Unmarshal(b, &r) == nil && r.TaskID != "" {
				b, _ = json.Marshal(map[string]string{"task_id": minimaxV1 + r.TaskID})
			}
		}
		return b, code, nil
	},
	lacks: func(code int, b []byte, err error) bool { return keyLacksModel(code, err) || minimaxLacksH3(b) },
	status: func(ctx context.Context, s *Server, p provider.Provider, vendorID string) (videoState, int, error) {
		if task, ok := strings.CutPrefix(vendorID, minimaxV1); ok {
			return s.minimaxV1Status(ctx, p, task)
		}
		return s.minimaxVideoStatus(ctx, p, vendorID)
	},
}

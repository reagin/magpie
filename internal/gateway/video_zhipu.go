package gateway

// Zhipu (open.bigmodel.cn) and Z.ai make videos with CogVideoX and Vidu at
// their asynchronous API, on a pay-as-you-go key (docs.bigmodel.cn 视频生成
// (异步) and 查询异步结果, docs.z.ai generate-video and get-video-status,
// read 12-11):
//
//	POST <host>/api/paas/v4/videos/generations
//	{"model", "prompt", "image_url": <URL or base64> | [first, last] |
//	 [reference…], "size": "1920x1080", "duration": 5, "quality",
//	 "with_audio", "fps"…}
//
// answers with its id; GET <host>/api/paas/v4/async-result/<id> with
// task_status (PROCESSING, SUCCESS, FAIL) and video_result[0].url.

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/provider"
)

// isZhipuHost is whether host is Zhipu's or Z.ai's API. A var so tests can
// point a provider at a fake server.
var isZhipuHost = func(host string) bool { return host == "open.bigmodel.cn" || host == "api.z.ai" }

// zhipuRoot is where p's key makes videos and draws: its host's
// pay-as-you-go API, whatever plan's path it chats at.
func zhipuRoot(p provider.Provider) string {
	if root := hostRoot(p, isZhipuHost); root != "" {
		return root + "/api/paas/v4"
	}
	return ""
}

// zhipuKey is whether p is a Zhipu or Z.ai API key, which makes videos and
// draws at its vendor's own APIs.
func zhipuKey(p provider.Provider) bool { return apiKeyVendor(p) && zhipuRoot(p) != "" }

// zhipuImage is pic as Zhipu takes an image: its URL, or its bytes in
// base64.
func zhipuImage(pic picture) string {
	if pic.URL != "" {
		return pic.URL
	}
	return base64.StdEncoding.EncodeToString(pic.Data)
}

// zhipuVideoBody is f as Zhipu's video API takes it: the images in
// image_url, one first frame, a first and a last (cogvideox-3, the
// start-end models), or up to three references (vidu2-reference); the
// size as WIDTHxHEIGHT and the length in whole seconds; the caller's other
// fields (quality, with_audio, fps, style, movement_amplitude…) as they
// came.
func zhipuVideoBody(model string, f filming) ([]byte, error) {
	req := map[string]any{"model": model}
	if f.Prompt != "" {
		req["prompt"] = f.Prompt
	}
	switch {
	case len(f.References) > 0:
		if f.Start != nil || f.End != nil {
			return nil, errors.New("Zhipu makes a video from a first or last frame, or from reference images, not both: send one or the other")
		}
		if len(f.References) > 3 {
			return nil, fmt.Errorf("Zhipu takes at most 3 reference images, not %d", len(f.References))
		}
		refs := make([]string, len(f.References))
		for i, pic := range f.References {
			refs[i] = zhipuImage(pic)
		}
		req["image_url"] = refs
	case f.End != nil:
		if f.Start == nil {
			return nil, errors.New("Zhipu makes a video to a last frame from a first one: send both")
		}
		req["image_url"] = []string{zhipuImage(*f.Start), zhipuImage(*f.End)}
	case f.Start != nil:
		req["image_url"] = zhipuImage(*f.Start)
	}
	if size := strings.ToLower(strings.TrimSpace(f.Size)); pixelResolution(size) != "" {
		req["size"] = size
	}
	if f.Seconds != "" {
		n, err := strconv.Atoi(strings.TrimSpace(f.Seconds))
		if err != nil {
			return nil, fmt.Errorf("seconds %q isn't a whole number of seconds, as Zhipu's video models take", f.Seconds)
		}
		req["duration"] = n
	}
	for k, v := range f.Extra {
		if _, set := req[k]; !set {
			if f.Form {
				v = formValue(k, v, []string{"quality", "style", "aspect_ratio", "movement_amplitude", "request_id", "user_id"})
			}
			req[k] = v
		}
	}
	return json.Marshal(req)
}

// zhipuVideoStatus asks Zhipu how a video task is going.
func (s *Server) zhipuVideoStatus(ctx context.Context, p provider.Provider, id string) (videoState, int, error) {
	var st videoState
	b, code, err := s.videoGet(ctx, p, zhipuRoot(p)+"/async-result/"+videoPathID(id))
	if err != nil {
		return st, code, err
	}
	var r struct {
		Model       string `json:"model"`
		TaskStatus  string `json:"task_status"`
		VideoResult []struct {
			URL string `json:"url"`
		} `json:"video_result"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.TaskStatus == "" {
		return st, 502, fmt.Errorf("%s's answer isn't a video task's: %.200s", p.Name, b)
	}
	st.Model = r.Model
	switch r.TaskStatus {
	case "SUCCESS":
		st.Status = "succeeded"
		if len(r.VideoResult) > 0 {
			st.Video.URL = r.VideoResult[0].URL
		}
	case "FAIL":
		st.Status = "failed"
		st.Error.Message = "Zhipu: " + cmp.Or(r.Error.Message, r.Message, "the video failed")
	default:
		st.Status = "running"
	}
	return st, 200, nil
}

// zhipuVideos is a Zhipu or Z.ai key's videos API: the models its preset
// names for pay as you go (CogVideoX, Vidu), a task of the key's account
var zhipuVideos = videoAPI{
	name:   "Zhipu",
	makes:  planVideomaker,
	models: planModels,
	pick:   pickKeys,
	keyed:  true,
	ids:    idBase64,
	start: func(_ context.Context, _ *Server, p provider.Provider, model string, f filming) (videoRequest, error) {
		body, err := zhipuVideoBody(model, f)
		return videoRequest{at: zhipuRoot(p) + "/videos/generations", body: body, field: "id"}, err
	},
	status: func(ctx context.Context, s *Server, p provider.Provider, id string) (videoState, int, error) {
		return s.zhipuVideoStatus(ctx, p, id)
	},
}

package gateway

// SiliconFlow makes videos with Wan at its own asynchronous API, on a key
// of either of its sites (docs.siliconflow.com videos_submit and
// get_videos_status, read 12-11):
//
//	POST <host>/v1/video/submit
//	{"model", "prompt", "negative_prompt", "image_size": "1280x720"|
//	 "720x1280"|"960x960", "image": <data URL>, "seed"}
//
// answers with its requestId; POST <host>/v1/video/status {"requestId"}
// with status (InQueue, InProgress, Succeed, Failed), reason, and
// results.videos[0].url, kept an hour.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/provider"
)

// isSiliconFlowHost is whether host is SiliconFlow's API, of its Chinese or
// its international site. A var so tests can point a provider at a fake
// server.
var isSiliconFlowHost = func(host string) bool {
	return host == "api.siliconflow.cn" || host == "api.siliconflow.com"
}

// siliconFlowRoot is SiliconFlow's API p's key is for.
func siliconFlowRoot(p provider.Provider) string {
	if root := hostRoot(p, isSiliconFlowHost); root != "" {
		return root + "/v1"
	}
	return ""
}

// siliconFlowKey is whether p is a SiliconFlow API key.
func siliconFlowKey(p provider.Provider) bool { return apiKeyVendor(p) && siliconFlowRoot(p) != "" }

// siliconFlowSizes are the sizes SiliconFlow's video models make, by their
// ratios; 16:9 its default.
var siliconFlowSizes = map[string]string{"16:9": "1280x720", "9:16": "720x1280", "1:1": "960x960"}

// siliconFlowVideoBody is f as SiliconFlow's video API takes it: the
// nearest of its sizes, which it needs, the first frame as a data URL for
// an image-to-video model, and the caller's other fields (negative_prompt,
// seed) as they came.
func siliconFlowVideoBody(model string, f filming) ([]byte, error) {
	if f.End != nil || len(f.References) > 0 {
		return nil, fmt.Errorf("%s makes a video from text or a first frame alone", model)
	}
	size := strings.ToLower(strings.TrimSpace(f.Size))
	if a, b, ok := strings.Cut(size, ":"); ok {
		size = a + "x" + b
	}
	size = cmp.Or(siliconFlowSizes[aspectAmong(size, []string{"16:9", "9:16", "1:1"})], siliconFlowSizes["16:9"])
	req := map[string]any{"model": model, "prompt": f.Prompt, "image_size": size}
	if f.Start != nil {
		req["image"] = f.Start.dataURL()
	} else if strings.Contains(model, "I2V") {
		return nil, fmt.Errorf("%s makes a video from a first frame: send one (input_reference)", model)
	}
	for k, v := range f.Extra {
		if _, set := req[k]; !set {
			if f.Form {
				v = formValue(k, v, []string{"negative_prompt"})
			}
			req[k] = v
		}
	}
	return json.Marshal(req)
}

// siliconFlowVideoStatus asks SiliconFlow how a video is going.
func (s *Server) siliconFlowVideoStatus(ctx context.Context, p provider.Provider, id string) (videoState, int, error) {
	var st videoState
	body, _ := json.Marshal(map[string]string{"requestId": id})
	b, code, err := s.sendAs(ctx, p, http.MethodPost, siliconFlowRoot(p)+"/video/status", "application/json", body, true)
	if err != nil {
		return st, code, err
	}
	var r struct {
		Status  string `json:"status"`
		Reason  string `json:"reason"`
		Results struct {
			Videos []struct {
				URL string `json:"url"`
			} `json:"videos"`
		} `json:"results"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.Status == "" {
		return st, 502, fmt.Errorf("%s's answer isn't a video's: %.200s", p.Name, b)
	}
	switch r.Status {
	case "Succeed":
		st.Status = "succeeded"
		if len(r.Results.Videos) > 0 {
			st.Video.URL = r.Results.Videos[0].URL
		}
	case "Failed":
		st.Status = "failed"
		st.Error.Message = "SiliconFlow: " + cmp.Or(r.Reason, "the video failed")
	case "InProgress":
		st.Status = "running"
	}
	return st, 200, nil
}

// siliconFlowVideos is a SiliconFlow key's videos API: the Wan models its
// preset names, a request of the key's account
var siliconFlowVideos = videoAPI{
	name:   "SiliconFlow",
	makes:  planVideomaker,
	models: planModels,
	pick:   pickKeys,
	keyed:  true,
	ids:    idBase64,
	start: func(_ context.Context, _ *Server, p provider.Provider, model string, f filming) (videoRequest, error) {
		body, err := siliconFlowVideoBody(model, f)
		return videoRequest{at: siliconFlowRoot(p) + "/video/submit", body: body, field: "requestId"}, err
	},
	status: func(ctx context.Context, s *Server, p provider.Provider, id string) (videoState, int, error) {
		return s.siliconFlowVideoStatus(ctx, p, id)
	},
}

package videogen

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

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// siliconFlowSizes are the sizes SiliconFlow's video models make, by their
// ratios; 16:9 its default.
var siliconFlowSizes = map[string]string{"16:9": "1280x720", "9:16": "720x1280", "1:1": "960x960"}

// siliconFlowVideoBody is f as SiliconFlow's video API takes it: the
// nearest of its sizes, which it needs, the first frame as a data URL for
// an image-to-video model, and the caller's other fields (negative_prompt,
// seed) as they came.
func siliconFlowVideoBody(model string, f Filming) ([]byte, error) {
	if f.End != nil || len(f.References) > 0 {
		return nil, fmt.Errorf("%s makes a video from text or a first frame alone", model)
	}
	size := strings.ToLower(strings.TrimSpace(f.Size))
	if a, b, ok := strings.Cut(size, ":"); ok {
		size = a + "x" + b
	}
	size = cmp.Or(siliconFlowSizes[media.AspectAmong(size, []string{"16:9", "9:16", "1:1"})], siliconFlowSizes["16:9"])
	req := map[string]any{"model": model, "prompt": f.Prompt, "image_size": size}
	if f.Start != nil {
		req["image"] = f.Start.DataURL()
	} else if strings.Contains(model, "I2V") {
		return nil, fmt.Errorf("%s makes a video from a first frame: send one (input_reference)", model)
	}
	for k, v := range f.Extra {
		if _, set := req[k]; !set {
			if f.Form {
				v = media.FormValue(k, v, []string{"negative_prompt"})
			}
			req[k] = v
		}
	}
	return json.Marshal(req)
}

// siliconFlowVideoStatus asks SiliconFlow how a video is going.
func siliconFlowVideoStatus(ctx context.Context, tr media.Transport, p provider.Provider, id string) (State, int, error) {
	var st State
	body, _ := json.Marshal(map[string]string{"requestId": id})
	b, code, err := tr.Send(ctx, p, http.MethodPost, media.SiliconFlow.Root(p)+"/video/status", "application/json", body, true, nil)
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
var siliconFlowVideos = API{
	Name:   "SiliconFlow",
	Makes:  planVideomaker,
	Models: PlanModels,
	Pick:   PickKeys,
	Keyed:  true,
	ids:    idBase64,
	Start: func(_ context.Context, _ media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
		body, err := siliconFlowVideoBody(model, f)
		return Request{At: media.SiliconFlow.Root(p) + "/video/submit", Body: body, Field: "requestId"}, err
	},
	Status: func(ctx context.Context, tr media.Transport, p provider.Provider, id string) (State, int, error) {
		return siliconFlowVideoStatus(ctx, tr, p, id)
	},
}

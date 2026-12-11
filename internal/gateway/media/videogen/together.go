package videogen

// Together AI makes videos at its own asynchronous API (docs.together.ai
// create-videos and get-videos-id, read 12-11):
//
//	POST <host>/v2/videos
//	{"model", "prompt", "width", "height" | "resolution", "ratio",
//	 "seconds": "5", "media": {"frame_images": [{"input_image", "frame":
//	 "first"|"last"}], "reference_images": [<URL>…]}, "negative_prompt",
//	 "seed", "generate_audio"…}
//
// answers with its job's id; GET <host>/v2/videos/<id> with its status
// (queued, in_progress, completed, failed, cancelled), outputs.video_url
// once it has completed, and an error with a message when it failed.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// togetherVideoBody is f as Together's videos API takes it: the size as
// width and height, or a ratio as the ratio, the length as a string of
// seconds, the images under media, and the caller's other fields as they
// came.
func togetherVideoBody(model string, f Filming) ([]byte, error) {
	req := map[string]any{"model": model, "prompt": f.Prompt}
	size := strings.ToLower(strings.TrimSpace(f.Size))
	if w, h, ok := strings.Cut(size, "x"); ok {
		x, err1 := strconv.Atoi(w)
		y, err2 := strconv.Atoi(h)
		if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
			return nil, fmt.Errorf("size %q isn't WIDTHxHEIGHT", f.Size)
		}
		req["width"], req["height"] = x, y
	} else if strings.Contains(size, ":") {
		req["ratio"] = size
	}
	if f.Seconds != "" {
		req["seconds"] = strings.TrimSpace(f.Seconds)
	}
	items := map[string]any{}
	var frames []map[string]string
	if f.Start != nil {
		frames = append(frames, map[string]string{"input_image": f.Start.DataURL(), "frame": "first"})
	}
	if f.End != nil {
		frames = append(frames, map[string]string{"input_image": f.End.DataURL(), "frame": "last"})
	}
	if len(frames) > 0 {
		items["frame_images"] = frames
	}
	if len(f.References) > 0 {
		refs := make([]string, len(f.References))
		for i, pic := range f.References {
			refs[i] = pic.DataURL()
		}
		items["reference_images"] = refs
	}
	if len(items) > 0 {
		req["media"] = items
	}
	for k, v := range f.Extra {
		if _, set := req[k]; !set {
			if f.Form {
				v = media.FormValue(k, v, []string{"negative_prompt", "resolution", "ratio", "output_format"})
			}
			req[k] = v
		}
	}
	return json.Marshal(req)
}

// togetherState is a Together video job as GET /v2/videos/<id> answers it.
func togetherState(b []byte) (State, error) {
	var r struct {
		Model   string `json:"model"`
		Status  string `json:"status"`
		Outputs struct {
			VideoURL string `json:"video_url"`
		} `json:"outputs"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	var st State
	if err := json.Unmarshal(b, &r); err != nil || r.Status == "" {
		return st, fmt.Errorf("its answer isn't a video job's: %.200s", b)
	}
	st.Model, st.Video.URL = r.Model, r.Outputs.VideoURL
	switch r.Status {
	case "completed":
		st.Status = "succeeded"
	case "in_progress":
		st.Status = "running"
	case "failed", "cancelled":
		st.Status = r.Status
		st.Error.Code, st.Error.Message = r.Error.Code, "Together AI: "+r.Error.Message
		if r.Error.Message == "" {
			st.Error.Message = "Together AI: the video " + r.Status
		}
	}
	return st, nil
}

// togetherVideos is a Together AI key's videos API: the models its preset
// names, and those the user marks Video, a job of the key's account
var togetherVideos = API{
	Name:   "Together AI",
	Makes:  planVideomaker,
	Models: PlanModels,
	Pick:   PickKeys,
	Keyed:  true,
	ids:    idBase64,
	Start: func(_ context.Context, _ media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
		body, err := togetherVideoBody(model, f)
		return Request{At: media.Together.Root(p) + "/v2/videos", Body: body, Field: "id"}, err
	},
	Status: func(ctx context.Context, tr media.Transport, p provider.Provider, id string) (State, int, error) {
		b, code, err := videoGet(ctx, tr, p, media.Together.Root(p)+"/v2/videos/"+videoPathID(id))
		if err != nil {
			return State{}, code, err
		}
		st, err := togetherState(b)
		if err != nil {
			return st, 502, fmt.Errorf("%s: %v", p.Name, err)
		}
		return st, 200, nil
	},
}

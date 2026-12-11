package videogen

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// OpenRouter makes videos at its own videos API (openrouter.ai/docs,
// Video Generation), close to OpenAI's but not it:
//
//   - its video models are listed apart, at GET /api/v1/videos/models,
//     never in /models (catalog.OpenRouterVideomakers): magpie's editor had
//     no Video models row for it at all;
//   - POST /api/v1/videos takes duration (whole seconds), frame_images
//     (each with its frame_type) and input_references where OpenAI's takes
//     seconds, input_reference, last_frame and reference_images, and
//     answers {id, polling_url, status: "pending"};
//   - GET /api/v1/videos/<id> says pending, in_progress, completed,
//     failed, cancelled or expired, the error a string;
//   - the video is at /videos/<id>/content?index=0.
//
// Its videos are the models its /videos/models lists (customVideomakers),
// made through openRouterVideos: the body turned to OpenRouter's here, and
// its answers to OpenAI's, so a caller of magpie's /v1/videos sees one
// shape.

// OpenRouterHost is OpenRouter's API host; a var so a test's server
// can stand in for it.
var OpenRouterHost = "openrouter.ai"

// filmsOpenRouter is whether p makes videos at OpenRouter's videos API.
func filmsOpenRouter(p provider.Provider) bool {
	return p.Account == nil && !p.IsRemoteMagpie() && provider.HostOf(Base(p)) == OpenRouterHost
}

// openRouterVideoBody is f as OpenRouter's POST /videos takes it. A form's
// fields come as text: the ones OpenRouter takes as numbers or switches
// are sent as such.
func openRouterVideoBody(model string, f Filming) ([]byte, error) {
	req := map[string]any{}
	for k, v := range f.Extra {
		if s, ok := v.(string); ok && f.Form {
			v = openRouterFormValue(k, s)
		}
		req[k] = v
	}
	req["model"], req["prompt"] = model, f.Prompt
	if f.Seconds != "" {
		n, err := ParseSeconds(f.Seconds)
		if err != nil {
			return nil, err
		}
		req["duration"] = n
	}
	if f.Size != "" {
		req["size"] = f.Size
	}
	image := func(pic *media.Picture) map[string]any {
		return map[string]any{"type": "image_url", "image_url": map[string]string{"url": pic.DataURL()}}
	}
	var frames []map[string]any
	if f.Start != nil {
		fr := image(f.Start)
		fr["frame_type"] = "first_frame"
		frames = append(frames, fr)
	}
	if f.End != nil {
		fr := image(f.End)
		fr["frame_type"] = "last_frame"
		frames = append(frames, fr)
	}
	if len(frames) > 0 {
		req["frame_images"] = frames
	}
	var refs []map[string]any
	for i := range f.References {
		refs = append(refs, image(&f.References[i]))
	}
	if len(refs) > 0 {
		req["input_references"] = refs
	}
	return json.Marshal(req)
}

// openRouterFormValue is a form's text field as OpenRouter's JSON takes it
func openRouterFormValue(k, s string) any {
	switch k {
	case "duration", "seed":
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
	case "generate_audio":
		if b, err := strconv.ParseBool(s); err == nil {
			return b
		}
	}
	return s
}

// OpenRouterState is an OpenRouter job, as POST /videos or GET
// /videos/<id> answered it, as magpie reads a vendor's video: OpenAI's
// statuses through videoObject, and nothing of OpenRouter's own polling
// and download URLs, which name its API rather than magpie's.
func OpenRouterState(b []byte) (State, error) {
	var r struct {
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
	}
	var st State
	if err := json.Unmarshal(b, &r); err != nil {
		return st, err
	}
	switch r.Status {
	case "completed":
		st.Status = "succeeded"
	case "in_progress":
		st.Status = "running"
	case "failed", "cancelled", "expired":
		st.Status = r.Status
		// its error a string, or an object with a message
		var said string
		if json.Unmarshal(r.Error, &said) == nil {
			st.Error.Message = said
		} else {
			json.Unmarshal(r.Error, &st.Error)
		}
	}
	return st, nil
}

// openRouterVideos is OpenRouter's videos API: the models its
// /videos/models lists, on the key that started each
var openRouterVideos = API{
	Name:  "OpenRouter",
	Makes: FilmsCustom,
	Pick:  PickKeys,
	Keyed: true,
	ids:   idBase64,
	Start: func(_ context.Context, _ media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
		body, err := openRouterVideoBody(model, f)
		return Request{At: Base(p) + "/videos", Body: body, Field: "id"}, err
	},
	Status: func(ctx context.Context, tr media.Transport, p provider.Provider, vendorID string) (State, int, error) {
		b, code, err := videoGet(ctx, tr, p, openRouterVideoURL(p, vendorID))
		if err != nil {
			return State{}, code, err
		}
		st, err := OpenRouterState(b)
		if err != nil {
			return st, 502, fmt.Errorf("%s's answer isn't a video's: %v", p.Name, err)
		}
		return st, code, nil
	},
	Content: func(p provider.Provider, vendorID string, _ State) string {
		return openRouterContentURL(p, vendorID)
	},
}

// openRouterVideoURL is OpenRouter's job id, at its videos API.
func openRouterVideoURL(p provider.Provider, id string) string {
	return Base(p) + "/videos/" + url.PathEscape(id)
}

// openRouterContentURL is where OpenRouter sends a finished video's bytes:
// its first output, as its unsigned_urls name it.
func openRouterContentURL(p provider.Provider, id string) string {
	return openRouterVideoURL(p, id) + "/content?index=0"
}

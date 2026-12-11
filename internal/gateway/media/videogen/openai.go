package videogen

// Another magpie's videos API and a relay's OpenAI-shaped one: OpenAI's
// body at <base>/videos, the answers OpenAI's.

import (
	"context"
	"encoding/json"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// openAIStart starts a video at an OpenAI-shaped videos API: OpenAI's
// body, the images as data URLs, at <base>/videos
func openAIStart(_ context.Context, _ media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
	return Request{At: Base(p) + "/videos", Body: remoteVideoBody(model, f), Field: "id"}, nil
}

// remoteVideos is another magpie's videos API, which says itself what it
// can't make, its answers OpenAI's, passed on as they came
var remoteVideos = API{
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
var openAIShapedVideos = API{
	Name:   "OpenAI-shaped videos API",
	Makes:  FilmsCustom,
	Pick:   PickKeys,
	Keyed:  true,
	ids:    idBase64,
	Passes: true,
	Start:  openAIStart,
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

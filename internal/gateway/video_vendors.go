package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// The videos APIs magpie speaks that have no file of their own: another
// magpie's and a relay's OpenAI-shaped one, Grok's and xAI's, and
// Volcengine Ark's tasks (videoAPI).

// openAIStart starts a video at an OpenAI-shaped videos API: OpenAI's
// body, the images as data URLs, at <base>/videos
func openAIStart(_ context.Context, _ *Server, p provider.Provider, model string, f filming) (videoRequest, error) {
	return videoRequest{at: videoBase(p) + "/videos", body: remoteVideoBody(model, f), field: "id"}, nil
}

// remoteVideos is another magpie's videos API, which says itself what it
// can't make, its answers OpenAI's, passed on as they came
var remoteVideos = videoAPI{
	name: "magpie",
	models: func(p provider.Provider, _ func() []catalog.Model) []catalog.Model {
		out := catalog.LiveVideomakers(p.ID)
		for i := range out {
			out[i].Provider = p.ID
		}
		return out
	},
	makes:     func(provider.Provider, string) bool { return true },
	ids:       idRemote,
	passes:    true,
	arkFields: true,
	start:     openAIStart,
}

// openAIShapedVideos is a provider's OpenAI-shaped videos API (a relay's, as
// AIHubMix serves it): the models its own list marks "kind": "video", or
// the user said make videos (customVideomakers), on the key that started
// each, its answers OpenAI's, passed on as they came
var openAIShapedVideos = videoAPI{
	name:   "OpenAI-shaped videos API",
	makes:  filmsCustom,
	pick:   pickKeys,
	keyed:  true,
	ids:    idBase64,
	passes: true,
	start:  openAIStart,
}

// grokStart starts a grok-imagine-video at Grok's videos API, which
// answers with its request_id
func grokStart(_ context.Context, _ *Server, p provider.Provider, model string, f filming) (videoRequest, error) {
	body, err := grokVideoBody(model, f)
	return videoRequest{at: grokVideosRoot(p) + "/videos/generations", body: body, field: "request_id"}, err
}

// grokStatus is how a Grok or xAI video goes, at /videos/<request_id>
func grokStatus(ctx context.Context, s *Server, p provider.Provider, vendorID string) (videoState, int, error) {
	return s.videoStateAt(ctx, p, grokVideosRoot(p)+"/videos/"+videoPathID(vendorID), false)
}

// grokVideos is a Grok subscription's: any grok-imagine-video*, not only
// those listed, the vendor's newer ones working before magpie names them
var grokVideos = videoAPI{
	name:   "Grok",
	makes:  func(_ provider.Provider, model string) bool { return strings.HasPrefix(model, grokVideoFamily) },
	start:  grokStart,
	status: grokStatus,
	model:  "grok-imagine-video",
	models: func(p provider.Provider, _ func() []catalog.Model) []catalog.Model {
		out := slices.Clone(grokVideoModels)
		for i := range out {
			out[i].Provider = p.ID
		}
		return out
	},
}

// xaiVideos is an xAI key's: xAI's own API, as a Grok subscription's
// backend (filmsXAI), the video asked after on the key that started it
var xaiVideos = videoAPI{
	name:         "xAI",
	makes:        filmsXAI,
	pick:         pickKeys,
	keysIfListed: true,
	keyed:        true,
	start:        grokStart,
	status:       grokStatus,
	model:        "grok-imagine-video",
}

// arkVideos is Volcengine Ark's content-generation tasks: the preset's
// Agent Plan's Seedance, or an Ark key's (videoAPIOf picks an Ark key's
// key by key)
var arkVideos = videoAPI{
	name:      "Volcengine Ark",
	makes:     arkFilms,
	arkFields: true,
	start: func(_ context.Context, _ *Server, p provider.Provider, model string, f filming) (videoRequest, error) {
		return videoRequest{at: arkTasks(p), body: volcengineVideoBody(model, f), field: "id"}, nil
	},
	status: func(ctx context.Context, s *Server, p provider.Provider, vendorID string) (videoState, int, error) {
		return s.videoStateAt(ctx, p, arkTasks(p)+"/"+videoPathID(vendorID), true)
	},
}

// videoStateAt reads a video's state at at: Grok's, xAI's, or an Ark
// task's (ark), whose fields OpenAI's video lacks are kept to pass on
func (s *Server) videoStateAt(ctx context.Context, p provider.Provider, at string, ark bool) (videoState, int, error) {
	var st videoState
	b, code, err := s.videoGet(ctx, p, at)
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

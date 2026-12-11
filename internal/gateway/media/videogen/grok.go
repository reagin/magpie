package videogen

// Grok's videos: a Grok subscription's at the backend Grok Build talks
// to, and an xAI key's at xAI's own API, both at /videos/generations and
// asked after at /videos/<request_id>.

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// grokStart starts a grok-imagine-video at Grok's videos API, which
// answers with its request_id
func grokStart(_ context.Context, _ media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
	body, err := grokVideoBody(model, f)
	return Request{At: grokVideosRoot(p) + "/videos/generations", Body: body, Field: "request_id"}, err
}

// grokStatus is how a Grok or xAI video goes, at /videos/<request_id>
func grokStatus(ctx context.Context, tr media.Transport, p provider.Provider, vendorID string) (State, int, error) {
	return videoStateAt(ctx, tr, p, grokVideosRoot(p)+"/videos/"+videoPathID(vendorID), false)
}

// grokVideos is a Grok subscription's: any grok-imagine-video*, not only
// those listed, the vendor's newer ones working before magpie names them
var grokVideos = API{
	Name:   "Grok",
	Makes:  func(_ provider.Provider, model string) bool { return strings.HasPrefix(model, GrokFamily) },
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
var xaiVideos = API{
	Name:         "xAI",
	Makes:        filmsXAI,
	Pick:         PickKeys,
	KeysIfListed: true,
	Keyed:        true,
	Start:        grokStart,
	Status:       grokStatus,
	Model:        "grok-imagine-video",
}

// grokVideoModels are the video models a Grok subscription makes videos with.
var grokVideoModels = []catalog.Model{
	{ID: "grok-imagine-video", Name: "Grok Imagine Video"},
	{ID: "grok-imagine-video-1.5", Name: "Grok Imagine Video 1.5"},
}

// GrokFamily is the family of a Grok subscription's video models.
const GrokFamily = "grok-imagine-video"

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
	if ar := media.AspectAmong(f.Size, GrokAspects); ar != "" {
		req["aspect_ratio"] = ar
	}
	if res := Resolution(model, f.Size); res != "" {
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

// grokVideosRoot is the root Grok's videos API is under: a Grok
// subscription's Responses base, or an xAI key's API.
func grokVideosRoot(p provider.Provider) string {
	return strings.TrimRight(cmp.Or(p.Base(provider.Responses), Base(p)), "/")
}

// GrokAspects are the aspect ratios Grok's video API takes.
var GrokAspects = []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"}

// filmsXAI is whether p makes model's videos at xAI's own API, as a Grok
// subscription's backend does: xAI starts a grok-imagine-video* at
// /v1/videos/generations, answers with its request_id and says how it goes
// at /v1/videos/<request_id> (docs.x.ai, Video Generation). It has no
// OpenAI-shaped POST /v1/videos: that answers 404 "No handler found on
// route". Its video models were listed as image models until their ids
// were read as video ones (iceloon on X).
func filmsXAI(p provider.Provider, model string) bool {
	return media.XAIHost(p) && strings.HasPrefix(model, GrokFamily)
}

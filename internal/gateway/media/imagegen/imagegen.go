package imagegen

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// SettleTier reads a drawing's tier: resolution as given, or a tier given
// as size ("4K"; d.shape() leaves it out where the tier is sent). A
// WIDTHxHEIGHT size is the size asked, and no tier goes beside it. A
// resolution that isn't a tier (or auto) is an error.
func (d *Drawing) SettleTier(resolution string) error {
	resolution = strings.TrimSpace(resolution)
	t := tierOf(resolution)
	if t == "" && resolution != "" && !strings.EqualFold(resolution, "auto") {
		return fmt.Errorf("resolution is 1K, 2K or 4K (or auto for the model's own), not %q", resolution)
	}
	if st := tierOf(d.Size); st != "" && t == "" && !strings.EqualFold(resolution, "auto") {
		t = st
	}
	if isPixels(d.Size) {
		t = ""
	}
	d.Tier = t
	return nil
}

// Drawing is one images request, whichever shape it came in.
type Drawing struct {
	Model, Prompt, Size, Quality, Background, Format string
	// Complexity is GPT Image 2.6's complexity (low, medium, high): sent
	// as given to an images API that takes OpenAI's fields, never to a
	// ChatGPT account's, whose backend ignores it
	Complexity string
	// Want is the response_format the caller asked for: with "b64_json"
	// an image a vendor gave only a URL for is fetched (inline)
	Want   string
	N      int
	Images []media.Picture // to edit, or draw from
	Mask   *media.Picture
	// Markup is OpenAI's markup layer: a transparent PNG laid over the
	// first image to steer the edit, never beside a Mask (#5364)
	Markup *media.Picture
	// Extra are the request's fields magpie doesn't read, which a
	// vendor's own images API that takes them is sent as they came
	// (Ark's sequential_image_generation, optimize_prompt_options,
	// watermark…; drawingRead). Form: they came in a multipart form, as
	// text.
	Extra map[string]any
	Form  bool
	// Tier is the resolution asked (1K, 2K, 4K; draw_tier.go): the
	// request's resolution, or a tier given as size. "" for the model's own,
	// as with a WIDTHxHEIGHT size, which is the size asked
	Tier string
}

// Shape is d's size without a tier given as size: a ratio, WIDTHxHEIGHT,
// or "".
func (d Drawing) Shape() string {
	if tierOf(d.Size) != "" {
		return ""
	}
	return d.Size
}

// ExtraOf keeps v as one of d's Extra under k, unless magpie reads k.
func (d *Drawing) ExtraOf(k string, v any) {
	if slices.Contains(drawingRead, k) {
		return
	}
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	d.Extra[k] = v
}

// Drawn is what a vendor gave back.
type Drawn struct {
	Images  []media.Picture
	Text    string // what a chat model said besides
	Revised string // the prompt as an images API rewrote it
	Input   int
	Output  int
	// MediaTokens keeps the images API's split for per-modality pricing.
	MediaTokens map[string]float64
	// Resolution is the tier or size of the attempt that drew the images.
	Resolution string
	// SentModel is the model ID named by the successful attempt.
	SentModel string
	// FittedFrom are the sizes images were drawn at that magpie cropped
	// and scaled to the size asked (CodexFit)
	FittedFrom []string
}

// Transport is Transport with several images drawn at once.
type Transport interface {
	media.Transport
	// Each asks once for each of n images, at once, for a vendor that
	// draws one image an answer, and sums what they drew and cost, the
	// reply's headers passed on as the gateway passes on any reply's.
	Each(ctx context.Context, n int, ask func(context.Context) (Drawn, int, error)) (Drawn, int, error)
}

// DrawsCopilot is whether p is a GitHub Copilot account, whose image models
// (its /models entries that make images) draw at {api}/images/generations
// and /images/edits, as Copilot CLI's image_generation tool does.
func DrawsCopilot(p provider.Provider) bool {
	return p.Account != nil && p.Account.Agent == "copilot"
}

// DrawsCodex is whether p is a ChatGPT account, which draws at its Codex
// backend's images API.
func DrawsCodex(p provider.Provider) bool {
	return p.Account != nil && p.Account.Agent == "codex" && p.Base(provider.Responses) != ""
}

// drawingRead are the fields of an images request magpie reads itself.
var drawingRead = []string{"model", "prompt", "size", "quality", "complexity", "background", "output_format", "response_format", "n", "image", "image[]", "images", "mask", "markup", "user", "resolution"}

func IsOpenRouter(p provider.Provider) bool {
	return provider.HostOf(p.Base(provider.Chat)) == "openrouter.ai"
}

// Base is the root p's images API is under: the one the user gave
// apart from chat, else its chat's, a Responses-only relay's (which serves
// it beside Responses), or a ChatGPT or Grok account's backend.
func Base(p provider.Provider) string {
	base := strings.TrimRight(p.Base(provider.Chat), "/")
	if base == "" || DrawsCodex(p) || media.DrawsGrok(p) {
		base = strings.TrimRight(p.Base(provider.Responses), "/")
	}
	return cmp.Or(p.MediaBase(), base)
}

// SenseNovaDrawer is whether model is one of SenseNova's U1 image models
// (sensenova-u1.5-lite, sensenova-u1.5-fast), whose /images/edits takes
// JSON alone, the images as [{"image_url": "data:…"}], and whose answer
// is a link for 24 hours unless response_format asks for b64_json
// (lileo0668 on Discord).
func SenseNovaDrawer(model string) bool {
	return strings.Contains(strings.ToLower(model), "sensenova-u1")
}

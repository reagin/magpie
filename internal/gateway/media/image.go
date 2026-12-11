package media

import (
	"fmt"
	"slices"
	"strings"
)

// settleTier reads a drawing's tier: resolution as given, or a tier given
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

// drawing is one images request, whichever shape it came in.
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
	Images []Picture // to edit, or draw from
	Mask   *Picture
	// Markup is OpenAI's markup layer: a transparent PNG laid over the
	// first image to steer the edit, never beside a Mask (#5364)
	Markup *Picture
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

// shape is d's size without a tier given as size: a ratio, WIDTHxHEIGHT,
// or "".
func (d Drawing) Shape() string {
	if tierOf(d.Size) != "" {
		return ""
	}
	return d.Size
}

// extraOf keeps v as one of d's Extra under k, unless magpie reads k.
func (d *Drawing) ExtraOf(k string, v any) {
	if slices.Contains(drawingRead, k) {
		return
	}
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	d.Extra[k] = v
}

// drawn is what a vendor gave back.
type Drawn struct {
	Images  []Picture
	Text    string // what a chat model said besides
	Revised string // the prompt as an images API rewrote it
	Input   int
	Output  int
}

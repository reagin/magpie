package gateway

import (
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// drawVia is the API a model draws on at a provider.
type drawVia int

const (
	viaImages drawVia = iota // /images/generations, /images/edits
	viaChat                  // chat completions with modalities
	viaGemini                // Google's own generateContent
)

func (v drawVia) String() string {
	return [...]string{"images API", "chat completions", "generateContent"}[v]
}

// vertexGeminiDrawer is model as Vertex AI's generateContent names it,
// when p is Vertex AI and model is a Gemini model that draws there
// (gemini-3.1-flash-image, gemini-nano-banana-2.1): with no google/ or
// models/ before it, which a user who wrote the id as a relay names it
// put there (#7263). Such a model draws on
// …/publishers/google/models/<model>:generateContent at the project, or
// at the global endpoint for an express-mode key, never on the
// OpenAI-compatible chat completions Vertex AI serves its partner models
// on, which answers with no picture magpie can read. A partner model
// (publisher/model), Claude and an Imagen, which draws on :predict, are
// not such models; "" and false for every provider but Vertex AI.
func vertexGeminiDrawer(p provider.Provider, model string) (string, bool) {
	if !p.IsVertex() {
		return "", false
	}
	bare := strings.TrimPrefix(strings.TrimPrefix(model, "google/"), "models/")
	if bare == "" || provider.VertexPartner(bare) || provider.VertexClaude(bare) || catalog.ImagesAPI(bare) || !strings.Contains(strings.ToLower(bare), "gemini") {
		return "", false
	}
	return bare, true
}

// vertexDrawsGemini is whether model draws on Vertex AI's generateContent
// at p (vertexGeminiDrawer).
func vertexDrawsGemini(p provider.Provider, model string) bool {
	_, ok := vertexGeminiDrawer(p, model)
	return ok
}

// viaFor is where model is best asked to draw at p.
func viaFor(p provider.Provider, model string) drawVia {
	switch {
	case p.IsRemoteMagpie():
		// another magpie's images API asks the model's vendor the way
		// that model draws there
		return viaImages
	case imagegen.DrawsMiniMax(p, model):
		// MiniMax's image_generation, which drawImages asks (rocbomb123 on X)
		return viaImages
	case media.AIStudio(p) && strings.Contains(strings.ToLower(model), "gemini"):
		return viaGemini
	case vertexDrawsGemini(p, model):
		return viaGemini
	case p.ModelKind(model) == provider.KindImage:
		// one the user said is an image model is asked at the images API
		// first, as the editor's Makes: Image model says (a relay's
		// jimeng-4.0 isn't named for one); a provider without that API
		// (404, 405) has it drawn on chat completions, as draw falls back
		return viaImages
	case imagegen.IsOpenRouter(p):
		if catalog.ImagesAPI(model) || answersInImages(p, model) {
			return viaImages
		}
		return viaChat
	case catalog.ImagesAPI(model), p.IsPlugin() && pluginImagesOnly(p, model):
		return viaImages
	}
	return viaChat
}

// imagesOnly is whether a model's output modalities are images and no text.
func imagesOnly(out []string) bool {
	return slices.Contains(out, "image") && !slices.Contains(out, "text")
}

// pluginImagesOnly is whether p, a plugin, lists model as giving images
// alone: it draws at the images API, as one named for it does.
func pluginImagesOnly(p provider.Provider, model string) bool {
	return slices.ContainsFunc(p.Available(), func(m catalog.Model) bool { return m.ID == model && imagesOnly(m.OutputModalities) })
}

// answersInImages is whether p's fetched list says model answers with images
// and no text: OpenRouter's Recraft, Riverflow, Krea and MAI Image, whose ids
// name no images API, draw at its /images as FLUX and Seedream do, and only
// its chat image models (Nano Banana, GPT-5 Image) answer in chat.
func answersInImages(p provider.Provider, model string) bool {
	// a drawing request's look, once, through the image models alone
	for _, m := range catalog.LiveDrawersShared(p.ID) {
		if m.ID == model && slices.Contains(m.OutputModalities, "image") && !slices.Contains(m.OutputModalities, "text") {
			return true
		}
	}
	return false
}

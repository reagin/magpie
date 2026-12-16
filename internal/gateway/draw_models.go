package gateway

import (
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/gateway/media/videogen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// drawer is the model a request that names none draws with: the Settings'
// ImageGen while it resolves, else AutoDrawer's. None when it is off or no
// provider draws.
func drawer() (string, bool) {
	switch v := settings.Shared().ImageGen; v {
	case "off":
		return "", false
	case "":
	default:
		if drawerMissing(v) == "" {
			return v, true
		}
	}
	m := AutoDrawer()
	return m, m != ""
}

// Drawer is the model a request that names none draws with (drawer), as
// provider/model: "" when image generation is off or no provider draws.
func Drawer() string {
	m, _ := drawer()
	return m
}

// DrawerMissing is the model Settings › Models › Image generation names
// when magpie can't find it any more, so that AutoDrawer's draws in its
// place, as VisionMissing is Image recognition's. "" when none is named,
// it is off, or it resolves.
func DrawerMissing() string { return drawerMissing(settings.Shared().ImageGen) }

// drawerMissing is v, an Image generation pick, when magpie can't draw
// with it: pickedMissing's, and a routing group ("group/<id>", 7up6666 on
// X) none of whose members draws any more.
// DrawerMissingOf is drawerMissing: what Settings checks an Image
// generation pick with before it saves it.
func DrawerMissingOf(v string) string { return drawerMissing(v) }

func drawerMissing(v string) string {
	if !provider.IsGroupRef(v) {
		if v == "" || v == "off" {
			return ""
		}
		if _, _, ok := resolveDrawing(v); ok {
			return ""
		}
		return v
	}
	// a group of image models only is no model agents are offered, so
	// Resolve doesn't take it: it is missing when none of it draws
	if !GroupDraws(v) {
		return v
	}
	return ""
}

// GroupDraws is whether the routing group ref ("group/<id>") has a member
// that draws: a model among its provider's Drawers. Such a group may be
// picked in Settings › Models › Images, and draws on those members in its routing's
// order, moving on while one fails (drawingGroup, #2005).
func GroupDraws(ref string) bool {
	_, ms, ok := drawingMembers(ref)
	if !ok {
		return false
	}
	for _, m := range ms {
		if drawsModel(m.Provider, m.Model) {
			return true
		}
	}
	return false
}

// drawingMembers is the routing group ref with its members ready now to
// draw on: FindGroup's, and also an image model of a provider whose picks
// leave it out among them, as the group's editor offers one beside the
// chat models (jzw690 on X).
func drawingMembers(ref string) (provider.Group, []provider.Member, bool) {
	return provider.FindDrawingGroup(ref, drawsModel)
}

// drawsModel is whether model is one of p's Drawers, a ChatGPT account's
// other GPT Image names as its one (ListedDrawer).
func drawsModel(p provider.Provider, model string) bool {
	_, id, _ := strings.Cut(ListedDrawer(p.ID+"/"+model), "/")
	return slices.ContainsFunc(Drawers(p), func(m catalog.Model) bool { return m.ID == id })
}

func resolveDrawing(id string) (provider.Provider, string, bool) {
	if provider.IsGroupRef(id) {
		// its first member that draws: a group of image models only
		// isn't among the models agents are offered, which Resolve reads
		if _, ms, ok := drawingMembers(id); ok {
			for _, m := range ms {
				if drawsModel(m.Provider, m.Model) {
					return m.Provider, m.Model, true
				}
			}
		}
		return provider.Resolve(id)
	}
	if strings.Contains(id, "/") {
		if p, m, ok := provider.Resolve(id); ok {
			return p, m, true
		}
		// an image model of a key kept for them: Select none serves no
		// chat model, yet the key still draws (netube99 on X, minimax-cn)
		pid, model, _ := strings.Cut(id, "/")
		if p, err := provider.Find(pid); err == nil && p.On() && !p.DecideOnly() && drawsModel(*p, model) {
			return *p, model, true
		}
		return provider.Resolve(id)
	}
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		for _, m := range Drawers(p) {
			if m.ID == id {
				return p, m.ID, true
			}
		}
	}
	// a subscription's newer image model, named before magpie lists it
	// (grok-imagine-image-2.0, #1857): its vendor draws it, or says why not
	for _, p := range provider.All() {
		if p.On() && !p.DecideOnly() && drawsFamily(p, id) {
			return p, drawnAs(p, id), true
		}
	}
	return provider.Resolve(id)
}

// drawnAs is the id p is asked to draw id, a bare name of the family
// (drawsFamily), by: the one p's own list names it by under a namespace
// (openai/gpt-image-2 for gpt-image-2, loscoy's relay, #4432), as p
// serves it, else id as asked.
func drawnAs(p provider.Provider, id string) string {
	for _, m := range Drawers(p) {
		if m.ID != id && strings.HasSuffix(m.ID, "/"+id) {
			return m.ID
		}
	}
	return id
}

// drawsFamily is whether a subscription whose image models magpie lists
// itself (codexDrawers, grokDrawers) draws id, a model of the family those
// are of: any grok-imagine-image* on a Grok subscription, any gpt-image-*
// on a ChatGPT account, and any gpt-image-* on a keyed relay at a Responses
// base (a Codex backend relay such as sub2api) whose own list draws one of
// that family already (#4432), by the name past the namespace its list may
// carry (openai/gpt-image-2, loscoy's). The vendor's newer ones work before
// magpie names them, as grok-imagine-video* do for videos; one it doesn't
// serve is refused by the vendor, in its own words. A relay whose list
// draws no GPT Image isn't taken to: a Codex turn on it draws with the
// Settings pick, as it did (TestCodexDrawingFallsBackToImageSetting).
func drawsFamily(p provider.Provider, id string) bool {
	switch {
	case media.DrawsGrok(p):
		return strings.HasPrefix(id, grokDrawerFamily)
	case imagegen.DrawsCodex(p):
		return strings.HasPrefix(id, codexDrawerFamily)
	case drawsMuse(p):
		return strings.HasPrefix(id, "muse-image")
	case p.Account == nil && p.Base(provider.Responses) != "" && strings.HasPrefix(id, codexDrawerFamily):
		return slices.ContainsFunc(Drawers(p), func(m catalog.Model) bool {
			return strings.HasPrefix(m.ID[strings.LastIndexByte(m.ID, '/')+1:], codexDrawerFamily)
		})
	}
	return false
}

// The families of the image models a ChatGPT account and a Grok
// subscription draw with (drawsFamily).
const (
	codexDrawerFamily = "gpt-image-"
	grokDrawerFamily  = "grok-imagine-image"
)

// codexDrawers is the image model a ChatGPT account draws with, at its
// Codex backend's images API, as Codex CLI does (gpt-image-2 is the one it
// asks for). It is one: the backend picks the model itself, and answers
// gpt-image-2, gpt-image-2.5 and a made-up name alike with the same image
// (#1865), so listing 2.5 apart said there was a choice where there is
// none. A gpt-image-2.5 saved when it was listed still draws there
// (drawsFamily) and shows as this one (ListedDrawer).
var codexDrawers = []catalog.Model{
	{ID: "gpt-image-2", Name: "GPT Image", Released: "2026-01-01"},
}

// VendorPicksDrawer is whether p's vendor picks the image model itself,
// whichever is named: a ChatGPT account's images backend (#1865).
func VendorPicksDrawer(p provider.Provider) bool { return imagegen.DrawsCodex(p) }

// ListedDrawer is the listed image model a picked one (provider/model)
// stands for: a ChatGPT account's gpt-image-2.5, or any other GPT Image
// name, is its one GPT Image, as its backend draws the same for any name
// (#1865). ref itself otherwise, and when its provider isn't found. The
// pick itself is kept as it was saved, and draws as before.
func ListedDrawer(ref string) string {
	pid, id, ok := strings.Cut(ref, "/")
	if !ok || !strings.HasPrefix(id, codexDrawerFamily) || id == codexDrawer {
		return ref
	}
	p, err := provider.Find(pid)
	if err != nil || !imagegen.DrawsCodex(*p) {
		return ref
	}
	return pid + "/" + codexDrawer
}

// listsCantName is whether p's image models are ones magpie names itself
// (a ChatGPT account's GPT Image, a Grok subscription's Grok Imagine, a
// WorkBuddy plan's those its config lists), apart from its chat models:
// an account's own list of models (#474), picked in the editor from the
// chat models, can't name them, so it never bars one (heyiwei5 on X).
func listsCantName(p provider.Provider) bool {
	return imagegen.DrawsCodex(p) || media.DrawsGrok(p) || drawsMuse(p) || media.DrawsWorkBuddy(p)
}

// codexDrawer is the image model Codex CLI asks a ChatGPT account for, the
// one Automatic picks there.
const codexDrawer = "gpt-image-2"

// grokDrawers are the image models a Grok subscription (SuperGrok, X Premium+)
// draws with, at the Imagine API of the backend Grok Build's image_gen tool
// calls: cli-chat-proxy.grok.com/v1/images/generations.
var grokDrawers = []catalog.Model{
	{ID: "grok-imagine-image", Name: "Grok Imagine"},
	{ID: "grok-imagine-image-quality", Name: "Grok Imagine Quality"},
}

// museDrawer is Meta's image model (Muse Image), which the Muse Code
// subscription's plans include and which draws on the Responses API, as
// Meta's image generation page shows: model muse-image-1.0, the picture in
// the answer's image_generation_call.
const museDrawer = "muse-image-1.0"

// drawsMuse is whether p is a Muse (Meta) subscription, a plugin's. The
// plugin signs POST /responses only, so it draws on that, not on the
// images endpoints.
func drawsMuse(p provider.Provider) bool {
	return p.Account != nil && p.PluginProvider() == "muse" && p.Base(provider.Responses) != ""
}

// Drawers are the models a provider can draw with: its catalogs' models
// that make images, those its own model list names that do, those of its
// own picks named for images, and those the user said draw (#1399), less
// those they said make videos; a ChatGPT account's GPT Image, a Grok
// subscription's Grok Imagine, a WorkBuddy plan's those its config lists.
func Drawers(p provider.Provider) []catalog.Model { return DrawersOf(p, p.Available) }

// DrawersOf is Drawers with p's model list from avail, called only when
// it is wanted: the Providers page has each provider's list at hand, and
// reading it again for each was 15 MB of what twenty window polls
// allocated. What avail gives is only read.
func DrawersOf(p provider.Provider, avail func() []catalog.Model) []catalog.Model {
	if media.DrawsWorkBuddy(p) {
		return wbDrawers(p)
	}
	if drawsMuse(p) {
		return []catalog.Model{{ID: museDrawer, Name: "Muse Image", Provider: p.ID}}
	}
	if imagegen.DrawsCodex(p) || media.DrawsGrok(p) {
		out := slices.Clone(codexDrawers)
		if media.DrawsGrok(p) {
			out = slices.Clone(grokDrawers)
		}
		for i := range out {
			out[i].Provider = p.ID
		}
		return out
	}
	if imagegen.DrawsCopilot(p) {
		// the image models the account's /models lists (Copilot CLI's GPT
		// Image 2.5 Flare), drawn at its /images API
		out := catalog.LiveDrawers(p.ID)
		for i := range out {
			out[i].Provider = p.ID
		}
		return out
	}
	if googleAccount(p) {
		// the image models a Google sign-in lists (Antigravity's
		// gemini-3.1-flash-image), which draw on Code Assist (#757)
		var out []catalog.Model
		for _, m := range avail() {
			if catalog.DrawsID(m.ID) {
				m.Provider = p.ID
				out = append(out, m)
			}
		}
		return out
	}
	if p.IsPlugin() {
		// a plugin in front of an OpenAI-compatible API: the image models
		// its list names that draw on the images API, sent through its
		// fetch under the base its chat goes to (01huadalang on Discord:
		// the SenseNova plugin's sensenova-u1.5-lite)
		// A model the plugin speaks Gemini's API to (@ai-sdk/google) draws
		// as a Google sign-in's do, on generateContent asking for images,
		// when it says it gives images or is named for them (XYenon's
		// Google AI Studio plugin).
		var out []catalog.Model
		for _, m := range avail() {
			if k := p.ModelKind(m.ID); k != "" && k != provider.KindImage {
				continue
			}
			// or one the plugin says gives images alone, whatever its name
			// (maonekone on Discord)
			if (catalog.DrawsID(m.ID) && catalog.ImagesAPI(m.ID) || imagesOnly(m.OutputModalities)) && p.PluginOpenAICompatible(m.ID) ||
				pluginDrawsGemini(p, m.ID) && (catalog.DrawsID(m.ID) || slices.Contains(m.OutputModalities, "image")) {
				m.Provider = p.ID
				out = append(out, m)
			}
		}
		return out
	}
	// any other subscription is asked through its agent's own API, which
	// draws nothing magpie can ask for yet. A Responses-only relay (a Codex
	// backend such as sub2api) has no chat base but serves the images API
	// under the same root as its Responses endpoint, so it draws all the same.
	if p.Account != nil || (p.Base(provider.Chat) == "" && p.Base(provider.Responses) == "" && !p.IsVertex()) {
		return nil
	}
	if p.VertexExpress() {
		// an express-mode key is served Gemini alone, so its Gemini image
		// models alone draw (#7263)
		return slices.DeleteFunc(drawersOf(p), func(m catalog.Model) bool { return !vertexDrawsGemini(p, m.ID) })
	}
	return drawersOf(p)
}

// drawersOf is DrawersOf for a provider of keys (or Vertex AI): its plan's,
// its catalogs', the live lists', and the image models the user named.
func drawersOf(p provider.Provider) []catalog.Model {
	out := p.PlanDrawers()
	if media.MiniMax.Key(p) {
		// a MiniMax key's image-01 models, which no list names
		out = append(out, imagegen.MinimaxDrawers(p)...)
	}
	have := make(map[string]bool, len(out))
	for _, m := range out {
		have[m.ID] = true
	}
	for _, c := range p.Catalogs() {
		for _, m := range catalog.Drawers(c) {
			if !have[m.ID] {
				have[m.ID] = true
				out = append(out, m)
			}
		}
	}
	live := catalog.LiveDrawersShared(p.ID)
	out = slices.Grow(out, len(live))
	for _, m := range live {
		if !have[m.ID] {
			have[m.ID] = true
			m.Provider = p.ID
			out = append(out, m)
		}
	}
	for _, id := range p.Models {
		if !have[id] && catalog.DrawsID(id) {
			have[id] = true
			out = append(out, catalog.Model{ID: id, Provider: p.ID})
		}
	}
	// those the user said draw, whatever their list or name says, and
	// none they said makes videos or speech (#1399)
	for _, id := range p.KindModels(provider.KindImage) {
		if !have[id] {
			have[id] = true
			out = append(out, videogen.KindModel(p, id))
		}
	}
	return slices.DeleteFunc(out, func(m catalog.Model) bool {
		k := p.ModelKind(m.ID)
		return k != "" && k != provider.KindImage
	})
}

// OfferedDrawers are Drawers less those the user unticked in p's editor
// (provider.HiddenDrawers, 321sssrt on X): the image models a list offers
// to pick from and Automatic picks among. A request that names a hidden
// one still draws with it (resolveDrawing reads Drawers), as does a
// Settings › Models › Images pick of one made before it was hidden.
func OfferedDrawers(p provider.Provider) []catalog.Model {
	ms := Drawers(p)
	if len(p.HiddenDrawers) == 0 {
		return ms
	}
	return slices.DeleteFunc(slices.Clone(ms), func(m catalog.Model) bool { return p.DrawerHidden(m.ID) })
}

// DrawerHidden is whether ref (provider/model), a model Settings › Models › Images
// names, is one the user unticked in its provider's editor: it still draws,
// and the Settings row says it is hidden. A ChatGPT account's other GPT
// Image names stand for its one (ListedDrawer).
func DrawerHidden(ref string) bool {
	pid, id, ok := strings.Cut(ListedDrawer(ref), "/")
	if !ok {
		return false
	}
	p, err := provider.Find(pid)
	return err == nil && p.DrawerHidden(id)
}

// AutoDrawer is the model magpie draws with when the Settings name none:
// a ChatGPT account's, which its plan pays for, else the cheapest of the
// models the API keys set up can draw with, the newest of those whose price
// isn't known. A GPT Image that a newer one set up supersedes is never its
// choice (StarBits on X): an OpenAI key lists gpt-image-2.6-sunburst with no
// price, so cost alone left Automatic on the priced gpt-image-2. A GPT Image
// with no price is costed as the newest priced one, as OpenAI has priced each
// alike (gpt-image-2 to 2.6: $5 in, $30 out). "" when none can.
func AutoDrawer() string {
	type cand struct {
		ref, released string
		cost          float64
		priced, gen   bool
		key           gptImageGen
	}
	var cands []cand
	newest, newestPriced := gptImageGen{}, gptImageGen{}
	familyCost, haveFamilyCost := 0.0, false
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() || media.DrawsWorkBuddy(p) {
			// WorkBuddy's images cost the plan's credits: it draws only
			// with its model picked or named
			continue
		}
		// one unticked in its editor isn't Automatic's choice
		for _, m := range OfferedDrawers(p) {
			if m.PickedOnly {
				// another magpie's WorkBuddy, as its own Automatic
				// never picks one (hxy920830 on X)
				continue
			}
			if imagegen.DrawsCodex(p) && m.ID != codexDrawer {
				// Codex CLI draws with gpt-image-2 only; a plan may be
				// refused the others (chatgpt.com: 403, #545)
				continue
			}
			c := cand{ref: p.ID + "/" + m.ID, released: m.Released, cost: 1e9}
			switch {
			case imagegen.DrawsCodex(p), media.DrawsGrok(p), drawsMuse(p):
				c.cost, c.priced = 0, true // a ChatGPT, Grok or Muse plan's images come with it
			case m.Price != nil:
				c.cost, c.priced = m.Price.Input+m.Price.Output, true
			}
			// a ChatGPT account's name says nothing of the model its
			// backend draws with (#1865), so it is never one superseded
			if k, ok := gptImageGenOf(m.ID); ok && !imagegen.DrawsCodex(p) {
				c.gen, c.key = true, k
				if newest.less(k) {
					newest = k
				}
				if c.priced && (!haveFamilyCost || newestPriced.less(k)) {
					newestPriced, familyCost, haveFamilyCost = k, c.cost, true
				}
			}
			cands = append(cands, c)
		}
	}
	// the provider the pick is held to draws while it can (heldPick,
	// auto_picks.go): a ChatGPT account added later doesn't take it over
	held := heldPick(slotDrawer)
	heldDraws := held != "" && slices.ContainsFunc(cands, func(c cand) bool {
		return providerOfRef(c.ref) == held && !(c.gen && c.key.less(newest))
	})
	best, bestCost, bestDate := "", 0.0, ""
	for _, c := range cands {
		if c.gen && c.key.less(newest) || heldDraws && providerOfRef(c.ref) != held {
			continue
		}
		if c.gen && !c.priced && haveFamilyCost {
			c.cost = familyCost
		}
		if best == "" || c.cost < bestCost || c.cost == bestCost && c.released > bestDate {
			best, bestCost, bestDate = c.ref, c.cost, c.released
		}
	}
	settlePick(slotDrawer, held, heldDraws, providerOfRef(best))
	return best
}

// gptImageGen orders OpenAI's image models: by version (gpt-image-2.6 over
// 2.5 over 2 over 1.5; dall-e and chatgpt-image-latest, unversioned, under
// every gpt-image), then by variant (the base or Sunburst, the most capable,
// over Flare over mini). A dated snapshot is its model's version.
type gptImageGen struct {
	version float64
	variant int
}

func (g gptImageGen) less(o gptImageGen) bool {
	return g.version < o.version || g.version == o.version && g.variant < o.variant
}

// gptImageGenOf is id's place among OpenAI's image models, a namespace
// (openai/gpt-image-2) aside; false for any other model.
func gptImageGenOf(id string) (gptImageGen, bool) {
	id = strings.ToLower(id[strings.LastIndexByte(id, '/')+1:])
	g := gptImageGen{variant: 2}
	switch {
	case strings.Contains(id, "mini"):
		g.variant = 0
	case strings.Contains(id, "flare"):
		g.variant = 1
	}
	rest, ok := strings.CutPrefix(id, "gpt-image-")
	if !ok {
		if strings.HasPrefix(id, "dall-e") || strings.HasPrefix(id, "chatgpt-image") {
			return gptImageGen{}, true
		}
		return gptImageGen{}, false
	}
	n := 0
	for n < len(rest) && (rest[n] >= '0' && rest[n] <= '9' || rest[n] == '.') {
		n++
	}
	v, err := strconv.ParseFloat(rest[:n], 64)
	if err != nil {
		return gptImageGen{}, false
	}
	g.version = v
	return g, true
}

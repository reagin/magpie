package provider

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/cursor"
	"github.com/yetone/magpie/internal/provider/devin"
	"github.com/yetone/magpie/internal/provider/workbuddy"
)

func errorf(format string, a ...any) error { return fmt.Errorf(format, a...) }

// manyModels is where "expose everything" stops being helpful.
const manyModels = 24

// Available lists every model the vendor is known to serve: the list fetched
// from the vendor itself when there is one, over the models.dev catalog (or,
// for an account, whatever the agent's own sign-in can see).
func (p Provider) Available() []catalog.Model {
	availableBuilt.Add(1)
	if p.DecideOnly() {
		return p.decideModels()
	}
	// by the ids the user lists them by (SetModelID)
	ms := p.ids().list(p.available())
	if p.Decides() {
		// a gateway's Jev among its chat models, with its window and input,
		// in a copy made only when there is one: the whole list was
		// copied for each provider that decides, a Jev among it or not
		cloned := false
		isDecision := p.decisionTest()
		for i, m := range ms {
			if isDecision(m) && !p.ChatsToo(m.ID) {
				if !cloned {
					ms, cloned = slices.Clone(ms), true
				}
				ms[i] = withDecideFacts([]catalog.Model{m})[0]
			}
		}
	}
	return ms
}

// availableBuilt counts the lists Available built, for the test that a
// minute's looks at the catalog build each provider's once.
var availableBuilt atomic.Int64

func (p Provider) available() []catalog.Model {
	// an OpenCode Go key's list with Zen's free models, which OpenCode
	// shows beside it (opencode_go_zen.go)
	return p.withZenFree(p.withoutOpenCodeDeprecated(p.listed()))
}

// listed is available's list before what OpenCode retired leaves it.
func (p Provider) listed() []catalog.Model {
	if p.ListsOff() {
		// the ids added by hand alone (Exposed)
		return nil
	}
	signedIn := p.Account != nil && p.Account.models != nil
	var known []catalog.Model
	if signedIn {
		known = p.Account.models()
	} else {
		// read only below: every way out of here returns a new list
		// (Decorate's, or the one without previews) or none of known
		known = knownCatalogModels(p.Catalogs())
	}
	if live, _, ok := p.live(); ok && (p.Account == nil || !p.Account.magpieList) {
		if p.Account != nil && p.Account.unusable != nil {
			// a model the list offers that the account was refused
			// (Copilot's, copilot_refused.go)
			// unless another of its accounts on lists it (copilot_pool.go),
			// read only once a model was refused
			var others map[string]bool
			live = slices.DeleteFunc(slices.Clone(live), func(m catalog.Model) bool {
				if !p.Account.unusable(m.ID) {
					return false
				}
				if others == nil && p.Account.Agent == "copilot" {
					others = copilotOthersList(p.Account.User)
				}
				return !others[m.ID]
			})
		}
		switch p.ID {
		case "cursor":
			live = cursor.WithoutCapacity(cursor.CollapseModels(cursor.WithContexts(live)))
		case "devin":
			live = withDevinContexts(devin.Collapse(live, devinCached(), p.Models))
		case workbuddy.AIID:
			// a list saved before its GLM models were known to drop
			// images says they take them (wbSite.textOnly)
			live = workbuddy.AI.TextOnly(live)
		case "antigravity":
			// after its names are filled in, and so that a family's
			// levels aren't taken off by a known model of its id
			return collapseAntigravityModels(catalog.Decorate(live, known))
		}
		if p.IsAzure() {
			// a deployment is named as the user named it
			return catalog.Decorate(live, known)
		}
		// a model the provider's catalog doesn't list reads as it does
		// under the other providers serving it (GLM-5-Turbo, not
		// glm-5-turbo, beside ZCode's)
		// a relay's ids of one model at each effort as that model, with
		// those efforts (effort_variants.go)
		out := catalog.Decorate(live, known)
		if p.synthetic() {
			catalog.KeepListedLevels(out, live)
		}
		// out is Decorate's own, and foldEffortVariants gives it or a
		// list of its own back: named where it lies
		return catalog.NamedOwned(p.foldEffortVariants(out))
	}
	if p.IsAzure() {
		// an Azure resource serves its deployments alone, named as the
		// user likes: the catalog only names the ones its list gave
		return nil
	}
	if signedIn {
		if p.ID == "devin" { // with the variants the user picked
			return withDevinContexts(devin.Collapse(known, nil, p.Models))
		}
		// named as a fetched list is: Codex's "GPT-6.2-Sol" as OpenAI
		// names it, a plugin's bare ids by the model's name
		return catalog.Named(known)
	}
	if p.defaultPlanCatalog() != "" {
		if ms := p.planModels(nil); len(ms) > 0 {
			// The documented list, which the catalogs describe: they also
			// list paid-only models and ones the plan's docs no longer
			// name, which aren't the plan's (#7571).
			return catalog.Decorate(ms, known)
		}
	}
	if len(known) == 0 {
		// a plan's models, before its list was fetched
		if ms := p.planModels(nil); len(ms) > 0 {
			return ms
		}
	}
	n := 0
	for _, m := range known {
		if released(m) {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	out := make([]catalog.Model, 0, n)
	for _, m := range known {
		if released(m) {
			out = append(out, m)
		}
	}
	return out
}

// released is a catalog's model that is not an experiment or a preview.
func released(m catalog.Model) bool {
	return !strings.Contains(m.ID, "-exp") && !strings.Contains(m.ID, "preview")
}

// catalogsOf are the models of these models.dev catalogs, the first's of
// an id kept. One catalog's is its shared list, with no copy: the caller
// only reads it.
func catalogsOf(ids []string) []catalog.Model {
	if len(ids) == 1 {
		return catalog.ProviderShared(ids[0])
	}
	var known []catalog.Model
	seen := map[string]bool{}
	for _, id := range ids {
		for _, m := range catalog.ProviderShared(id) {
			if !seen[m.ID] {
				seen[m.ID] = true
				known = append(known, m)
			}
		}
	}
	return known
}

// tencentPlanCatalogAliases map models.dev's alternate China Token Plan ids
// to the first vendor ids Tencent documents.
var tencentPlanCatalogAliases = map[string]string{
	"glm-5-3":                  "glm-5.3",
	"glm-5-2":                  "glm-5.2",
	"minimax-m-3-0":            "minimax-m3",
	"hy3-202608":               "hy3",
	"deepseek/deepseek-flash":  "deepseek-v4.1-flash-1017",
	"deepseek/deepseek-v4-pro": "deepseek-v4-pro",
}

// knownCatalogModels are catalogsOf with Tencent's China plan aliases also
// exposed under the documented ids. Catalogs stay in first-match order, so
// the plan's alias precedes the paid API's spelling of the same model.
func knownCatalogModels(ids []string) []catalog.Model {
	if !slices.Contains(ids, "tencent-token-plan") {
		return catalogsOf(ids)
	}
	var out []catalog.Model
	seen := map[string]bool{}
	add := func(m catalog.Model) {
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	for _, id := range ids {
		for _, m := range catalog.ProviderShared(id) {
			add(m)
			if id == "tencent-token-plan" {
				if documented := tencentPlanCatalogAliases[m.ID]; documented != "" {
					m.ID = documented
					add(m)
				}
			}
		}
	}
	return out
}

func (p Provider) firstCatalog() string {
	if cs := p.Catalogs(); len(cs) > 0 {
		return cs[0]
	}
	return ""
}

// defaultPlanCatalog is the selected preset region's own plan catalog, only
// while the user hasn't replaced its catalog list with one of their own
func (p Provider) defaultPlanCatalog() string {
	pr := Preset(p.Preset)
	if pr == nil {
		return ""
	}
	chosen := pr.Catalog
	if r := p.regionOf(pr); r != nil {
		chosen = cmp.Or(r.Catalog, chosen)
	}
	cs := (Provider{Catalog: chosen}).Catalogs()
	if len(cs) == 0 || !strings.Contains(cs[0], "-plan") || !slices.Equal(cs, p.Catalogs()) {
		return ""
	}
	return cs[0]
}

// Fetched reports when the vendor's own list was last fetched.
func (p Provider) Fetched() (time.Time, bool) {
	_, t, ok := p.live()
	return t, ok
}

// Listed is when the models listed now were had from the vendor: fetched
// for a built-in, listed by its plugin for a plugin's.
func (p Provider) Listed() (time.Time, bool) {
	if p.IsPlugin() {
		// one look at the plugins' list a request, not one a provider
		type listed struct {
			at time.Time
			ok bool
		}
		l := heldOf("plugin-listed", func() listed { at, ok := plugin.ListedAt(); return listed{at, ok} })
		return l.at, l.ok
	}
	return p.Fetched()
}

// live is the list last fetched from the vendor. A plugin's provider has
// none: its models are what the plugin lists now, and a built-in moved
// onto it left its own last list under the same id. A preset with no list
// ignores old fetched models too, unless a region or explicit URL lists them.
func (p Provider) live() ([]catalog.Model, time.Time, bool) {
	if !p.lists() {
		return nil, time.Time{}, false
	}
	type live struct {
		ms []catalog.Model
		at time.Time
		ok bool
	}
	// the list read, not a copy: every caller only reads it, as one held
	// is shared by a request's callers anyway
	l := heldOf("fetched:"+p.ID, func() live { ms, at, ok := catalog.LiveShared(p.ID); return live{ms, at, ok} })
	return l.ms, l.at, l.ok
}

// liveByID are the models of live with this id: what a look at one
// model, asked for each of a list's, reads instead of the whole list.
// They are the list read, not a copy: a caller only reads them.
func (p Provider) liveByID(model string) []catalog.Model {
	if !p.lists() {
		return nil
	}
	// a model listed by an id the user gave it is in the vendor's list
	// under its own (SetModelID)
	own := p.OwnModelID(model)
	ms := catalog.LiveByIDShared(p.ID, own)
	if own == model {
		if len(ms) == 0 && p.foldsEfforts() {
			// a relay's effort family, whose own id it may not list:
			// its default member's (effort_variants.go)
			return p.liveFamily(model)
		}
		return ms
	}
	out := slices.Clone(ms)
	for i := range out {
		out[i].ID = model
	}
	return out
}

// lists says whether the provider's fetched list is its own to read: not
// a plugin's, nor a preset's that lists nothing (Preset.NoList).
func (p Provider) lists() bool {
	if p.IsPlugin() || p.ListsOff() {
		return false
	}
	pr := Preset(p.Preset)
	// keys on plans of their own each have a list (fetchPerKey), the
	// plans' own and the pay as you go's
	return p.Account != nil || pr == nil || !pr.NoList || strings.TrimSpace(p.ModelsURL) != "" || p.listRegion(pr) || p.plansMixed()
}

// ListsOff is ListOff on a key's provider: a subscription's account and a
// plugin's provider list their models as their sign-in does.
func (p Provider) ListsOff() bool {
	return p.ListOff && p.Account == nil && !p.IsPlugin()
}

// ErrListOff is what a Fetch of a provider whose list is off answers,
// with no request made.
var ErrListOff = errors.New("its model list is off: add each model by its id")

// listsRead counts liveAll's reads (ListsRead).
var listsRead atomic.Int64

// ListsRead is how many times a provider's saved lists have been asked
// for whole in this process: a test counts them to say a request reads
// them once, not once a key (@NetRozee on X).
func ListsRead() int64 { return listsRead.Load() }

// liveAll is live with the models that draw or make videos too
// (catalog.LiveAll): which of its keys serves one is said there alone.
func (p Provider) liveAll() ([]catalog.Model, bool) {
	listsRead.Add(1)
	if !p.lists() {
		return nil, false
	}
	type live struct {
		ms []catalog.Model
		ok bool
	}
	l := heldOf("fetched-all:"+p.ID, func() live { ms, ok := catalog.LiveAll(p.ID); return live{ms, ok} })
	return l.ms, l.ok
}

// keptAvailable is Available, kept across requests with the catalog
// (keptOf) for p as All gives it. The catalog's entries, the providers
// each model is listed by (listedBy), each model's free word (keptFree)
// and AutoVision's pick (KeptExposed) are each kept for the minute, but
// each built every provider's whole list again for itself: four builds
// of every list a minute, ~60 MB of a live magpie's 452 MB in 5 minutes.
// What it gives is shared, so read only; a provider All doesn't give (an
// editor's draft) asks Available.
func (p Provider) keptAvailable() []catalog.Model {
	return keptOf(p.keptKey("available"), func() []catalog.Model {
		return slices.Clip(p.Available())
	})
}

// keptKey is the key of what kind is kept of p (keptOf): its id, key and
// address, and an account's by who is signed in where.
func (p Provider) keptKey(kind string) string {
	key := kind + "\x00" + p.ID + "\x00" + p.Key + "\x00" + p.Chat + "\x00" + p.Responses + "\x00" + p.Anthropic + "\x00" + p.Gemini
	if a := p.Account; a != nil {
		key += "\x00" + a.Agent + "\x00" + a.User + "\x00" + a.Plan + "\x00" + a.Home + "\x00" + a.pluginKey
	}
	return key
}

// makerCatalogs are the models.dev ids of the vendors among the presets
// that make the models they serve, in the presets' order.
var makerCatalogs = sync.OnceValue(func() []string {
	var out []string
	for _, pr := range presets {
		if pr.Kind != KindVendor || pr.Hosts {
			continue
		}
		for _, c := range (Provider{Catalog: pr.Catalog}).Catalogs() {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
})

// synthetic says p is Synthetic's own API, whose list's levels are kept
// over the catalog's (catalog.KeepListedLevels, #7430).
func (p Provider) synthetic() bool {
	return catalog.SyntheticAPI(p.Chat) || catalog.SyntheticAPI(p.Responses) || catalog.SyntheticAPI(p.Anthropic)
}

package provider

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// ---- the magpie catalog ------------------------------------------------------
//
// Agents see one flat list of models across every provider, each spelled
// "provider/model" so nothing ever clashes. The bare model id works too
// when only one provider serves it.

// Entry is one model as the agents see it.
type Entry struct {
	ID      string `json:"id"`                // what the agent sends magpie
	Model   string `json:"model"`             // what magpie sends the vendor
	Name    string `json:"name"`              // the user's name for it, when they gave one (SetModelName)
	Default string `json:"default,omitempty"` // the model's own name, when the user gave it another
	// Plain is a remote magpie's model's name there alone, when Name is
	// its label there with that magpie's provider after it (catalog.Model's)
	Plain string `json:"-"`
	// By is the provider a remote magpie's list names as serving the
	// model there, the first in a chain of magpies (catalog.Model's)
	By string `json:"-"`
	// Local is the logo of the server on one of the user's computers
	// that runs a remote magpie's model there, as its list said
	// (catalog.Model's; LocalServer)
	Local string `json:"-"`
	// Cards and CardsTold are, for one of a remote magpie's routing
	// groups, the provider paths there of its members' quota cards, as
	// its list said them (catalog.Model's)
	Cards      []string  `json:"-"`
	CardsTold  bool      `json:"-"`
	Efforts    []string  `json:"efforts,omitempty"`
	Provider   *Provider `json:"-"`                // a group's: its first member's; shared, read only
	Group      string    `json:"group,omitempty"`  // set on a routing group (group.go)
	Named      bool      `json:"-"`                // a routing group the user made or changed: its name is theirs (Labels)
	Icons      []string  `json:"-"`                // a group's: its providers' icons, one per provider
	Images     bool      `json:"images,omitempty"` // takes images as input (a group's: a member does)
	ImageInput *bool     `json:"-"`                // explicit answer, nil when unknown
	// Inputs and Outputs are what the model's source listed it takes and
	// gives (catalog.Model's InputModalities, OutputModalities); see
	// Modalities
	Inputs, Outputs []string `json:"-"`
	// Context is the tokens a prompt may hold, when known (a group's: the
	// least of its members')
	Context int `json:"context,omitempty"`
	// WindowSet is set when Context is a window the user typed: on the
	// provider for the model or for all of its models (ContextOf), or on
	// the group (Group.Context, a size). Codex and Claude Code are then
	// told it whole rather than magpie's default working window
	// (CompactFor, #1809).
	WindowSet bool `json:"-"`
	// MaxContext is the most a prompt may hold when asked for, above
	// Context, as the provider's list says it (catalog.Model's: a Codex
	// entry's max_context_window, which Codex is handed and may work to)
	MaxContext int `json:"-"`
	// Output is the most tokens a reply may hold, when known (a group's:
	// the least of its members')
	Output int `json:"output,omitempty"`
	// OutputSet is set when Output is a Max output the user typed on the
	// provider, for the model or for all of its models (outputOf), or on
	// the routing group (Group.Output). An
	// agent's own cap on a vendor's figure gives way to it (#2064).
	OutputSet bool `json:"-"`
	// Family is the provider's or group's tag (see Visible).
	Family string `json:"family,omitempty"`
	// Free is set on a model its subscription serves at no cost to it.
	Free bool `json:"free,omitempty"`
	// Rate and RateWas are the credits a request costs its subscription,
	// as a multiple, and before a discount running now (catalog.Model's).
	Rate    float64 `json:"rate,omitempty"`
	RateWas float64 `json:"rateWas,omitempty"`
	// Tag is its plugin's own few words on it (catalog.Model's).
	Tag string `json:"tag,omitempty"`
	// Shared are a group's levels its members have in common: its Efforts,
	// unless the group names its own (Group.Levels).
	Shared []string `json:"-"`
	// Reasoning is set on a model that thinks, levels or not: one with a
	// thinking switch alone has it and no Efforts (a group's: a member
	// thinks).
	Reasoning bool `json:"reasoning,omitempty"`
	// Reasonless is set on a model the user said takes no reasoning ask
	// (SetModelReasonless): it is sent none, and as a group's member it
	// leaves the group the levels the others have
	Reasonless bool `json:"-"`
	// AgentsV2 is set on a model offering Codex's Ultra that no ChatGPT
	// account answers for (a group's: none of its members): Codex is told
	// multi-agent V2 for it, so Ultra hands work to its agents, whose
	// tasks a magpie-served lead writes as text.
	AgentsV2 bool `json:"-"`
	// Tiers are the service tiers its list offers Codex on the model:
	// another magpie's, those it offers its own Codex (#1234); a provider
	// plugin's, those it says its vendor serves the model at (#2514)
	Tiers []string `json:"-"`
	// Released is the model's release day (YYYY-MM-DD) as its list or
	// models.dev says it, "" when neither does: what a group's template
	// weighs a newer model by (grouptemplate.go)
	Released string `json:"-"`
	// Codex is the entry the provider's own list gives the model in
	// Codex's shape (catalog.Model's), handed to Codex as it is
	Codex json.RawMessage `json:"-"`
	// AlwaysThinks, DynamicTools and DefaultEffort are what the provider's
	// own list says of the model (catalog.Model's): it always thinks, it
	// loads tools mid-conversation, it thinks at this effort unasked.
	// Kimi Code's list says them, and Kimi Code is told them. A group
	// has each one its members all share (groupSharedKimi)
	AlwaysThinks  bool   `json:"-"`
	DynamicTools  bool   `json:"-"`
	DefaultEffort string `json:"-"`
}

// Catalog lists the routing groups, then every exposed model of every ready
// provider not kept unlisted. A provider switched off has none in it.
func Catalog() []Entry { return catalogKeeping(nil) }

// catalogOf is the catalog agent's lists start from: Catalog, and for
// Codex the ChatGPT accounts' own models as well when they are kept out
// of the lists, the codex provider used only through routing groups
// (Provider.Unlisted) or a group listing alone (Group.Unlists). Codex
// reaches those on its own sign-in, its app lists them from the ChatGPT
// backend, and keeping them for routing groups is about magpie's offer to
// the other agents and /v1/models: Codex's list kept no Codex section, so
// the app lost GPT while Codex's picker still offered it (士奇 on
// Discord). The user takes them out of Codex's list there (HiddenModels,
// PickedModels), which the gateway follows (CodexNativeHidden).
//
// Every other agent is given Catalog: a group listing alone keeps a
// signed-in subscription's models out of its list too, as the option
// says. 88e6fb9cf kept them for every agent, so for a group made of
// subscription models, as most are, listing the group alone changed nothing
// an agent was listed (shaoyang. on Discord, 11-03).
func catalogOf(agent string) []Entry {
	if !strings.EqualFold(agent, "codex") {
		return Catalog()
	}
	return catalogKeeping(CodexOwn)
}

// CatalogOf is the catalog agent's lists start from, before its
// visibility and picks narrow it (CatalogFor): every model that agent may
// be given by name.
func CatalogOf(agent string) []Entry { return catalogOf(agent) }

// catalogKeeping is Catalog with the unlisted models keep says, too.
func catalogKeeping(keep func(Entry) bool) []Entry {
	entries := providerEntries()
	groups := groupEntries(entries) // held: copied into the caller's own
	// made once with room for every entry: cloned at the groups' size and
	// grown by append for the providers' models, it was 29 MB of what forty
	// polls of the Providers page allocated with real accounts
	out := append(make([]Entry, 0, len(groups)+len(entries)), groups...)
	kept := unlistedByGroups(entries)
	for _, e := range entries {
		if !e.Provider.Unlisted && len(kept[e.ID]) == 0 || keep != nil && keep(e) {
			out = append(out, e)
		}
	}
	return out
}

// CatalogGroups is Catalog's routing groups, the caller's own, and how
// many entries Catalog has, without copying the providers' models: the
// Providers page reads only these, on every poll, and a whole Catalog
// was ~0.3 MB of each poll's garbage with real accounts.
func CatalogGroups() ([]Entry, int) {
	entries := providerEntries()
	groups := slices.Clone(groupEntries(entries))
	n := len(groups)
	kept := unlistedByGroups(entries)
	for _, e := range entries {
		if !e.Provider.Unlisted && len(kept[e.ID]) == 0 {
			n++
		}
	}
	return groups, n
}

// unlistedByGroups are the models, by "provider/model", that a group
// keeps out of the lists (Group.Unlists), with the names of the groups
// that do: those it names, a member fixed at an effort counting as its
// model, and those its patterns match.
func unlistedByGroups(entries []Entry) map[string][]string {
	by := groupsKeeping(entries)
	if by == nil {
		return nil
	}
	out := make(map[string][]string, len(by))
	for id, gs := range by {
		for _, g := range gs {
			if n := cmp.Or(g.Name, g.ID); !slices.Contains(out[id], n) {
				out[id] = append(out[id], n)
			}
		}
	}
	return out
}

// groupsKeeping is unlistedByGroups with the groups themselves, by the
// models, "provider/model", they keep out of the lists.
func groupsKeeping(entries []Entry) map[string][]Group {
	// read only: the file parsed once until it changes (storedFile)
	if !slices.ContainsFunc(storedFile().Groups, func(g Group) bool { return g.Unlists }) {
		return nil
	}
	out := map[string][]Group{}
	find := entriesBy(entries)
	for _, g := range groupsIn(entries) {
		if !g.Unlists || g.Hidden || g.Disabled {
			continue
		}
		for _, id := range g.Members {
			if strings.HasPrefix(id, GroupPrefix) {
				continue
			}
			model, _ := memberEffortIn(entries, id)
			var key string
			var ok bool
			if pid, mod, hasSlash := strings.Cut(model, "/"); hasSlash {
				if j := find(pid, mod); j >= 0 && entries[j].ID == model {
					key, ok = entries[j].ID, true
				}
			}
			if !ok {
				if p, m, rok := resolveIn(entries, model); rok {
					key, ok = p.ID+"/"+m, true
				}
			}
			if ok && !slices.ContainsFunc(out[key], func(o Group) bool { return o.ID == g.ID }) {
				out[key] = append(out[key], g)
			}
		}
	}
	return out
}

// GroupStandIn is a model a routing group listing alone (Group.Unlists)
// keeps out of the lists, with the catalog ids ("group/<id>") of the
// groups that stand in for it there.
type GroupStandIn struct {
	Entry  Entry
	Groups []string
}

// GroupStandIns are the models groups listing alone keep out of the
// lists, in the catalog's order: a caller the groups are not given (a
// gateway key that doesn't name them) is listed these in their place,
// those it may use, as no group stands in for them for it (luckymanjc on
// Discord: a key held to every Codex model was listed only the one no
// group of his listed alone). A provider kept for routing groups alone
// (Provider.Unlisted) is not among them: the user kept all of it out.
func GroupStandIns() []GroupStandIn {
	entries := providerEntries()
	by := groupsKeeping(entries)
	if len(by) == 0 {
		return nil
	}
	var out []GroupStandIn
	for _, e := range entries {
		gs := by[e.ID]
		if len(gs) == 0 || e.Provider.Unlisted {
			continue
		}
		ids := make([]string, len(gs))
		for i, g := range gs {
			ids[i] = GroupPrefix + g.ID
		}
		out = append(out, GroupStandIn{Entry: e, Groups: ids})
	}
	return out
}

// GroupKept is the models, by "provider/model", that a group listing
// alone (Group.Unlists) keeps out of agents' lists, with those groups'
// names: a provider's editor names them, as a model its own switch put
// back for agents is still left out by them.
// Held as MemberGroups is: shared, only for reading.
func GroupKept() map[string][]string {
	return heldFrom("group-kept", providerEntries(), groupKeptIn)
}

func groupKeptIn(entries []Entry) map[string][]string {
	kept := unlistedByGroups(entries)
	if len(kept) == 0 {
		return nil
	}
	out := map[string][]string{}
	for _, e := range entries {
		if gs := kept[e.ID]; len(gs) > 0 {
			out[e.ID] = slices.Clone(gs)
		}
	}
	return out
}

// Served is the catalog with the unlisted providers' models as well: every
// model a routing group can be made of, or a request can name. Like
// providerEntries it is shared, only for reading: a request asks it for
// each model it may go to, and a copy each time was ~380KB with 12
// providers of 20 models (#3725).
func Served() []Entry {
	return heldFrom("served", providerEntries(), func(entries []Entry) []Entry {
		return slices.Clip(append(slices.Clone(groupEntries(entries)), entries...))
	})
}

// Unlisted are the models Served has and agents aren't offered: those of
// the providers kept for routing groups (Provider.Unlisted), and those a
// group keeps out of the lists (Group.Unlists).
func Unlisted() []Entry {
	var out []Entry
	entries := providerEntries()
	kept := unlistedByGroups(entries)
	for _, e := range entries {
		if e.Provider.Unlisted || len(kept[e.ID]) > 0 {
			out = append(out, e)
		}
	}
	return out
}

// KeptToAgent are the models of the providers kept to their agent's own
// sign-in (Provider.KeptToAgent), which Served leaves out: a model picker
// whose filter finds one says why it isn't offered (Zaneyunlive on X:
// Antigravity CLI's models were missing from a routing group's picker
// without a word).
func KeptToAgent() []Entry {
	var out []Entry
	for _, e := range heldOffEntries() {
		if e.Provider.KeptToAgent() {
			out = append(out, e)
		}
	}
	return out
}

// ShownNames are the names the Providers page shows models by, keyed
// "provider/model": the name the provider's list gives one, or the one the
// user gave it (SetModelName), for the models of every provider ready to
// serve, switched off ones too. A model called by its id alone isn't in
// it. The usage log keeps ids, and the Usage page names them by this when
// it is read (lcy257 on X: Qoder's jmodel is Step-5 on the Providers
// page). Under Model IDs as names the Providers page names a model by its
// id, so only the names the user gave are in it (ShownName, #8645).
// Shared, only for reading.
func ShownNames() map[string]string {
	names := listedNames()
	s := HeldSettings()
	if !s.IDNames {
		return names
	}
	out := map[string]string{}
	for ref := range names {
		if pid, model, ok := strings.Cut(ref, "/"); ok {
			if n, ok := modelNameIn(s.ModelNames, pid, model); ok {
				out[ref] = n
			}
		}
	}
	return out
}

// listedNames is ShownNames with Model IDs as names off.
func listedNames() map[string]string {
	return heldOf("shown names", func() map[string]string {
		return keptOf("shown names", func() map[string]string {
			out := map[string]string{}
			for _, es := range [][]Entry{Served(), heldOffEntries()} {
				for _, e := range es {
					if e.Group != "" || e.Provider == nil {
						continue
					}
					if name := cmp.Or(e.Plain, e.Name); name != "" && name != e.Model {
						out[e.ID] = name
					}
				}
			}
			return out
		})
	})
}

// providerEntries is the catalog without its groups.
func providerEntries() []Entry {
	return heldEntries(buildEntries)
}

func buildEntries() []Entry { return entriesOff(disabledNow()) }

// entriesOff is the providers' catalog less the models off reports.
func entriesOff(off func(pid, model string) bool) []Entry {
	return entriesOf(Provider.On, off)
}

// heldOffEntries are the models of the providers the user switched off,
// which the groups magpie finds keep (foundFrom). One without a key, a
// plugin not signed in, finds no group.
func heldOffEntries() []Entry {
	return heldOf("off entries", func() []Entry {
		return keptOf("off entries", func() []Entry {
			return slices.Clip(entriesOf(func(p Provider) bool { return p.Ready() && (p.Off || p.KeptToAgent()) }, disabledNow()))
		})
	})
}

// entriesOf is the catalog of the providers of, less the models off reports.
func entriesOf(of func(Provider) bool, off func(pid, model string) bool) []Entry {
	var out []Entry
	s := settings.Shared()
	gone := retiredNow() // its vendor said it is retired (retired.go)
	for _, p := range All() {
		if !of(p) || p.DecideOnly() { // a dedicated decision API only routes
			continue
		}
		isDecision := p.decisionTest()
		for _, m := range p.KeptExposed() {
			if off(p.ID, m.ID) { // the user turned it off (#1867)
				continue
			}
			if (!isDecision(m) || p.ChatsToo(m.ID)) && !gone[p.ID+"/"+m.ID] {
				out = append(out, sharedEntry(&p, m, s))
			}
		}
	}
	return out
}

// InputsOf is what a model takes: what its source listed, else, when its
// source said nothing of its input, what models.dev says the model takes
// wherever it is served, as images are read (catalog.SeesImages). A Gemini
// model a list gave bare (Vertex AI's, a relay's) was said to take text
// and image alone, never its audio (Parlevent_ on X). The list may be
// shared: the caller only reads it.
func InputsOf(m catalog.Model) []string {
	if m.InputModalities != nil || m.ImageInput != nil {
		return m.InputModalities
	}
	return catalog.InputsOf(m.ID)
}

// bridgeCarries are the kinds of input a subscription that magpie reaches
// through a client of its own carries to the model, by the account's
// agent, where that is fewer than its models' lists say: Cursor's Run is
// sent text and images alone (gateway/backend/cursor), so a video sent to
// Gemini on it was left out, and the model described a video it never saw.
var bridgeCarries = map[string][]string{"cursor": {"text", "image"}}

// inputsVia is ins, what p's model takes, as far as p carries it to the
// model: a video p can't carry is turned away, not dropped.
func inputsVia(p *Provider, ins []string) []string {
	if p.Account == nil {
		return ins
	}
	carries, ok := bridgeCarries[p.Account.Agent]
	if !ok {
		return ins
	}
	if ins == nil {
		return carries
	}
	return slices.DeleteFunc(slices.Clone(ins), func(k string) bool { return !slices.Contains(carries, k) })
}

// imagesIn is whether p's model m takes images, and the explicit answer
// behind it (nil when unknown): the source's word, else the catalog's,
// with the user's own setting over both.
func imagesIn(p *Provider, m catalog.Model, s settings.Settings) (bool, *bool) {
	images := m.Images || catalog.SeesImages(m.ID)
	if m.ImageInput != nil {
		images = *m.ImageInput
	}
	imageInput := m.ImageInput
	if override, ok := s.ModelImages[p.ID+"/"+m.ID]; ok {
		images, imageInput = override, &override
	}
	return images, imageInput
}

// entryFor is one of a provider's models as the catalog carries it: the
// window and the reply limit a request on it is routed and metered against,
// with what the user set taken over the vendor's list and models.dev.
func entryFor(p Provider, m catalog.Model, s settings.Settings) Entry {
	return sharedEntry(&p, m, s)
}

// EntriesOf is each of ms, models of p, as the catalog carries a model it
// lists (sharedEntry): its name, levels, window and reply limit with the
// user's settings over the vendor's list, the settings read once for them
// all. ms may go past what agents are offered: the gateway's account list
// tells every model of p's Available() in /v1/models' shape.
func EntriesOf(p Provider, ms []catalog.Model) []Entry {
	s := settings.Load()
	out := make([]Entry, 0, len(ms))
	for _, m := range ms {
		out = append(out, sharedEntry(&p, m, s))
	}
	return out
}

// sharedEntry is entryFor that keeps p itself in the entry, so every model of
// one provider shares one Provider (1.3KB each) instead of a copy a model.
func sharedEntry(p *Provider, m catalog.Model, s settings.Settings) Entry {
	ctx := p.windowIn(m, s)
	output := p.replyLimit(m, s)
	images, imageInput := imagesIn(p, m, s)
	// a model its vendor lists with no name is called by its id: unnamed,
	// an agent's list showed the whole magpie/<provider>/<model> (#955)
	name := cmp.Or(m.Name, m.ID)
	e := Entry{ID: p.ID + "/" + m.ID, Model: m.ID, Family: p.Family, Name: name, Efforts: effortsOf(m), Provider: p,
		Images: images, ImageInput: imageInput, Context: ctx, WindowSet: p.ContextOf(m.ID) > 0, MaxContext: m.MaxContext, Output: output, OutputSet: outputOf(s, p.ID, m.ID) > 0, Free: m.Free, Rate: m.Rate, RateWas: m.RateWas, Tag: m.Tag, Tiers: m.Tiers, Released: m.Released,
		Inputs: inputsVia(p, InputsOf(m)), Outputs: m.OutputModalities, Codex: m.Codex,
		AlwaysThinks: m.AlwaysThinks, DynamicTools: m.DynamicTools, DefaultEffort: m.DefaultEffort}
	if lv, ok := catalog.CodexLevels(m.Codex); ok {
		// the levels the vendor lists the model at in Codex's shape are
		// its word, over models.dev's for the same id (Decorate)
		e.Efforts = lv
	}
	if n, ok := modelNameIn(s.ModelNames, p.ID, m.ID); ok {
		e.Name, e.Default = n, name
	} else {
		e.Plain = m.Plain
	}
	if p.IsRemoteMagpie() {
		e.By, e.Local, e.Cards, e.CardsTold = m.By, m.Local, m.Cards, m.CardsTold
	}
	// a model that thinks still does with the levels the user kept or
	// none at all; one its source says nothing of thinks as most of the
	// providers serving it say (#402)
	e.Reasoning = m.Reasoning || m.AlwaysThinks || len(e.Efforts) > 0 || catalog.Thinks(m.ID)
	override := s.ModelEffortOverrides[e.ID]
	if len(override) > 0 {
		e.Efforts = slices.Clone(override)
		e.AlwaysThinks = e.AlwaysThinks && !slices.Contains(override, "none")
		if !slices.Contains(override, e.DefaultEffort) {
			e.DefaultEffort = ""
		}
	}
	e.Efforts = effortsKept(e.Efforts, s.ModelEfforts[e.ID])
	// levels the user gave a model with none known say it thinks too, so
	// an agent told its levels isn't told it doesn't reason
	e.Reasoning = e.Reasoning || len(e.Efforts) > 0
	// Codex's Ultra on a model OpenAI offers it on, served by another
	// vendor (Copilot's gpt-6.1-sol, #656): a ChatGPT account's list says it
	// already. Its subagents take their tasks as text from a magpie-served
	// lead, so Codex is told V2 for it, where Ultra hands work to them
	// (codexcat.Entries).
	if len(override) == 0 && (p.Account == nil || p.Account.Agent != "codex") && len(m.Codex) == 0 {
		e.Efforts = withUltra(m.ID, e.Efforts)
		e.AgentsV2 = slices.Contains(e.Efforts, "ultra")
	}
	// Codex's Persistent on GPT-6.3 Astra at OpenAI's own API, which a
	// ChatGPT account's list says already (persistent.go); the id is read
	// first, so every other model skips the provider's host
	if len(override) == 0 && OffersPersistent(m.ID) && p.TakesPersistent() {
		e.Efforts = withPersistent(m.ID, e.Efforts)
	}
	// one the user said takes no reasoning ask offers none and is sent
	// none (SetModelReasonless), whatever its list says
	if s.ModelReasonless[e.ID] {
		e.Efforts, e.Reasoning, e.AgentsV2, e.Reasonless = nil, false, false, true
		e.AlwaysThinks, e.DefaultEffort = false, ""
	}
	return e
}

// Modalities are what the model takes and gives, as an agent's model list
// says them: every kind its source listed (a plugin's audio, video and pdf
// too, #1595), with image as Images has it, the user's say included. With
// no list, the input is text and image or text alone when whether it
// takes images is known, and nil when it isn't; output is nil unless said.
func (e Entry) Modalities() (in, out []string) {
	if e.Inputs != nil {
		in = slices.DeleteFunc(slices.Clone(e.Inputs), func(k string) bool { return k == "image" })
		if e.Images {
			at := 0
			if len(in) > 0 && in[0] == "text" {
				at = 1
			}
			in = slices.Insert(in, at, "image")
		}
	} else if e.Images {
		in = []string{"text", "image"}
	} else if e.ImageInput != nil {
		in = []string{"text"}
	}
	return in, slices.Clone(e.Outputs)
}

// Package catalog knows which models exist. It reads the models.dev catalog
// (from magpie's own cache or OpenCode's), Codex's model cache, and falls back
// to a small built-in list so the picker is never empty.
package catalog

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
)

// Model is one entry the picker can offer.
type Model struct {
	ID          string // e.g. "claude-sonnet-5"
	Name        string // display name
	Provider    string // models.dev provider id
	Released    string // YYYY-MM-DD, used for ordering
	Efforts     []string
	Temperature *bool  // false when the model refuses temperature/top_p
	Price       *Price // USD per million tokens, when models.dev lists it
	// Keys, for a vendor whose keys each see models of their own, are the
	// keys (by fingerprint) whose list has this one; empty is every key.
	Keys []string `json:",omitempty"`
	// EffortsBorrowed is set when Efforts are not the source's word but
	// borrowed for its id (a plugin's model that thinks with no variants):
	// a model listed by another id (provider's localIDs) borrows them for
	// that id again.
	EffortsBorrowed bool `json:"-"`
	// APIs, when the vendor says, are the APIs the model is served on
	// ("chat", "responses", "anthropic"); empty is not known.
	APIs []string `json:",omitempty"`
	// Prefers, on a model of another magpie's list, is the API that magpie
	// asks it on best (magpie_prefers): "responses" for a GPT its OpenAI
	// key or ChatGPT sign-in is best asked on there, or a routing group
	// whose members are; "" when it didn't say.
	Prefers string `json:",omitempty"`
	// Endpoints, in magpie's own models for an agent, are the gateway
	// paths a request for it is relayed on as it is
	// (provider.NativeEndpoints, /v1/models' native_endpoints); a group's
	// are those every member relays (provider.GroupEndpoints), which
	// /v1/models leaves out; none for a model translated anyway.
	Endpoints []string `json:"-"`
	// Images is set on a model that takes images as input.
	Images bool `json:",omitempty"`
	// ImageInput is the source's explicit answer; nil means it did not say.
	ImageInput *bool `json:",omitempty"`
	// ImageCountBudget is the least number of images one request may carry,
	// from the user's provider limits: a model's own provider limit, or the
	// least known limit among a group's current members. 0 is not known.
	ImageCountBudget int `json:"-"`
	// InputModalities and OutputModalities are what the model takes and
	// gives (text, image, audio, video, pdf) as its source listed them;
	// nil is not said. Images (and the user's override of it) still
	// decides "image" (provider.Entry.Modalities).
	InputModalities  []string `json:",omitempty"`
	OutputModalities []string `json:",omitempty"`
	// Context is how many tokens a prompt may hold, when known: models.dev's
	// input limit, else its context window.
	Context int `json:",omitempty"`
	// MaxContext is the most a prompt may hold when asked for, above
	// Context: Codex's max_context_window (872k on GPT-6, 272k by default).
	MaxContext int `json:",omitempty"`
	// Output is the most tokens a reply may hold, when known.
	Output int `json:",omitempty"`
	// OutputSet is set when Output is a Max output the user typed for the
	// model or its provider (provider.Entry.OutputSet): an agent that trims
	// a vendor's figure for its own reasons hands this one on as it is.
	OutputSet bool `json:"-"`
	// Compact is where the user has Codex compact a conversation on this
	// model (#876), its own or its provider's (settings.ModelCompacts), or
	// Context itself when that is a window the user typed (#1809,
	// provider.CompactFor): the window it is told when Context is longer.
	// 0 is none set, for the one for every model (settings.Compact).
	Compact int `json:",omitempty"`
	// Plain, on a model of another magpie's list, is its name there alone
	// (display_name), when Name is its label there, with that magpie's
	// provider after it (magpie_label): the name Provider in model names
	// Off has here (ARNO on Discord).
	Plain string `json:",omitempty"`
	// By, on a model of another magpie's list, is the provider that
	// magpie names as serving it (magpie_by): its own provider's name, or,
	// for a model it has from a magpie further on, the one there, the
	// first in the chain. Its Remote magpie's upstream names (Provider's
	// UpstreamProviders) say it after the model (lcc580 on X). ByGroup
	// for one of its routing groups (RoutingGroup).
	By string `json:",omitempty"`
	// Local, on a model of another magpie's list, is the logo of the
	// server on a computer of that magpie's user that runs it there, as
	// its list said (magpie_local): Ollama's, LM Studio's. "" for a
	// vendor's or a relay's model, and from a magpie before the field.
	// Its models are drawn as a group of their own, as the user's own
	// Ollama's are (maohy915 on X: 远程magpie中Ollama的还没有单独列出).
	Local string `json:",omitempty"`
	// Via, on a model of another magpie's list, is the magpies it passes
	// through to its vendor, that one last (magpie_via.go)
	Via []string `json:",omitempty"`
	// Cards, on a routing group of another magpie's list, are the
	// provider paths there of the group's members (magpie_cards): the ids
	// that magpie's quota cards of them go by ("codex", "office/codex"),
	// so a Remote magpie ticked for the group alone still shows the
	// quotas behind it (huige545 on X). CardsTold says that magpie told
	// them, none found included; a magpie before the field tells nothing,
	// and the group's providers are unknown there.
	Cards     []string `json:",omitempty"`
	CardsTold bool     `json:",omitempty"`
	// Apart, in a list magpie hands Codex, is what tells the model from
	// another entry Codex's picker would call the same (two providers
	// named Codex each serving GPT-6.1-Sol, nb5p on Discord): its
	// provider's id. Said in the entry's display_name alone
	// (codexcat.Entries), which stays in Codex's picker; never in its
	// description or Name, which go upstream in spawn_agent's list of
	// models. Kept in the list's tag, so a change has Codex ask again.
	Apart string `json:",omitempty"`
	// Fast is set on a model Codex may ask for priority processing (its
	// Fast mode): one a ChatGPT account serves.
	Fast bool `json:",omitempty"`
	// Seals is set on a model whose provider seals a multi-agent V2
	// lead's subagent tasks as the ChatGPT backend does: one of no sign-in
	// on the Responses API (a relay of that backend, Sub2API or CPA,
	// #1109; OpenAI's own API), or a group with such a member. With
	// "subagents on any model" (settings.CodexAgentsV1) its Codex entry
	// says V1 as the ChatGPT account's do (codexcat.Entries; brethhbbm on
	// X: relay/gpt-6-astra kept its subagents).
	Seals bool `json:",omitempty"`
	// Tiers, in one ChatGPT account's own model list, are the service
	// tiers its plan offers on the model ("priority", "ultrafast"); in
	// another magpie's, the tiers it offers its Codex on the model
	// (#1234); in a provider plugin's, the tiers it says its vendor serves
	// the model at (#2514).
	Tiers []string `json:",omitempty"`
	// OwnTier is set on a model of a provider the user added by its
	// address, which the gateway sends the tier Codex asks for as it is
	// (gateway Request.Tier): Codex offers it the tiers of its own entry
	// for the same model, Fast on another GPT model.
	OwnTier bool `json:",omitempty"`
	// FastOffered is set on a model the user said serves Fast though its
	// vendor's list offers no tier (provider.FastOffered, #8107): Codex is
	// offered Fast on the entry the vendor lists it under too. Not kept
	// with a list: it is the user's, worked out each time.
	FastOffered bool `json:"-"`
	// CodexFast is set on a GPT model a ChatGPT account serves itself, not
	// through a routing group: one Codex's /fast (service_tier "priority")
	// is asked of, which OpenCode is offered as fast variants (#2379).
	// Not kept with a list: it is the provider's, worked out each time.
	CodexFast bool `json:"-"`
	// AgentsV2 is set on a model Codex is told multi-agent V2 for, so its
	// Ultra hands work to Codex's agents: one offering Ultra that no
	// ChatGPT account answers for (provider.Entry's).
	AgentsV2 bool `json:",omitempty"`
	// Draws is set on a vendor-listed model that makes images (gpt-image-1,
	// a relay's flux): kept with the list for Settings → Models → Images, never
	// offered to agents as a model to talk to.
	Draws bool `json:",omitempty"`
	// Films is set on a model another magpie lists as one it makes videos
	// with (a Remote magpie's Grok Imagine Video): kept with the list for
	// its videos API, never offered as a model to talk to or draw with.
	Films bool `json:",omitempty"`
	// FilmsToo is set on a model to talk to that also makes videos at its
	// vendor's videos API: OpenRouter's Gemini Omni, in its /models as a
	// chat model and in its /videos/models as a video one. It stays among
	// the models to talk to, and is one of the provider's video models
	// besides (LiveVideomakers), where Films would have taken it out.
	FilmsToo bool `json:",omitempty"`
	// PickedOnly is set on another magpie's image or video model that its
	// Automatic never picks, as it said (magpie_picked_only): a WorkBuddy
	// plan's, each of whose images costs the plan's credits. It draws or
	// films here only when picked or named, as it does there.
	PickedOnly bool `json:",omitempty"`
	// Serves is set on a vendor-listed model made for an API other than
	// chat, images or video (ServesEmbedding, ServesRerank, ServesSpeech,
	// ServesTranscription): kept with the list for that API's routes and
	// their groups of one kind (provider.KindGroup), never offered to
	// agents as a model to talk to (#5339, XYenon on Discord).
	Serves string `json:",omitempty"`
	// Decides marks a decision model another magpie explicitly lists,
	// including models whose ids don't name Jev.
	Decides bool `json:",omitempty"`
	// Free is set on a model a subscription serves at no cost to its
	// allowance: WorkBuddy's "credits": "x0.00", OpenCode Go's
	// "monthly_usage": null.
	Free bool `json:",omitempty"`
	// Rate is what a request costs of a subscription's credits, as a
	// multiple, when its vendor lists it: Qoder's price_factor (0.5),
	// WorkBuddy's "credits": "x0.03". 0 is not listed, or Free.
	Rate float64 `json:",omitempty"`
	// RateWas is the rate before a discount running now, when the vendor
	// says it: Qoder's Qwen3.8-Flash at 0× with 0.1× struck through.
	RateWas float64 `json:",omitempty"`
	// Tag is a plugin's own few words on the model (plugin.Model's Tag),
	// shown beside it as written; "" is none.
	Tag string `json:",omitempty"`
	// Reasoning is set on a model that thinks, whether or not it takes
	// levels: mimo-v2.6-flash thinks with a switch alone (#402).
	Reasoning bool `json:",omitempty"`
	// AlwaysThinks is set on a model its vendor's list says always thinks,
	// with no way to turn it off: Kimi Code's supports_thinking_type
	// "only" (reasoning.type). Kimi Code is told always_thinking for it.
	AlwaysThinks bool `json:",omitempty"`
	// AsksAdaptively is set on a routing group dsh asks on Messages whose
	// every member is asked adaptively there (gateway.AsksAdaptively,
	// which a group's own id doesn't answer): dsh gives it pi-ai's
	// forceAdaptiveThinking, as it does such a member alone, so its xhigh
	// and max aren't clamped to a high budget (#6778).
	AsksAdaptively bool `json:",omitempty"`
	// Heading and HeadingKey, in dsh's list with Provider before model
	// names (provider.SuffixFirst), are the provider its picker heads the
	// model with, and that provider's id: dsh draws a heading per route,
	// so magpie writes a route per provider (Kanade_01022 on X). "Routing
	// groups" and "" for a routing group; both empty in every other list.
	Heading    string `json:"-"`
	HeadingKey string `json:"-"`
	// DynamicTools is set on a model its vendor's list says loads tools
	// mid-conversation: Kimi Code's supports_dynamic_tools
	// (tools.dynamic_load). Kimi Code is told dynamically_loaded_tools.
	DynamicTools bool `json:",omitempty"`
	// DefaultEffort is the effort the vendor's list says the model thinks
	// at when none is asked: Kimi Code's think_efforts.default_effort
	// (reasoning.effort.default). "" is not said.
	DefaultEffort string `json:",omitempty"`
	// WebSearch is how another magpie (a Remote magpie) searches the web
	// for the model when a web search tool is offered: "native", its own
	// provider by itself, or "magpie", with that magpie's searcher; "" it
	// doesn't, or didn't say. A plugin's model it says searches by itself
	// (m.searches) is "native" too.
	WebSearch string `json:",omitempty"`
	// Codex, on a model a vendor lists the way Codex's own catalog does
	// (a sub2api asked with Codex's client_version), is that entry as the
	// vendor gave it (CodexEntry): Codex is handed it as it is, its
	// instructions and window and all, rather than an entry magpie made up
	// from models.dev (ctopsc on Discord). Its context_window,
	// max_context_window, input_modalities and reasoning levels are read
	// into the fields above too, so the rest of magpie says what it says.
	Codex json.RawMessage `json:",omitempty"`
}

// CodexLevels are the efforts of a Codex catalog entry's
// supported_reasoning_levels; false when raw is no such entry.
func CodexLevels(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || !CodexEntry(raw) {
		return nil, false
	}
	var e struct {
		Levels any `json:"supported_reasoning_levels"`
	}
	json.Unmarshal(raw, &e)
	return levelsOf(e.Levels), true
}

// CodexEntry reports whether raw, one row of a model list, is a model as
// Codex's own catalog lists it (/backend-api/codex/models, codex-rs's
// ModelInfo): a slug, its reasoning levels, its shell and its
// instructions. A plain OpenAI list's row has none of them.
func CodexEntry(raw json.RawMessage) bool {
	var e struct {
		Slug         string          `json:"slug"`
		Levels       json.RawMessage `json:"supported_reasoning_levels"`
		Shell        json.RawMessage `json:"shell_type"`
		Instructions json.RawMessage `json:"base_instructions"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return false
	}
	return e.Slug != "" && len(e.Levels) > 0 && len(e.Shell) > 0 && len(e.Instructions) > 0
}

type mdProvider struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Env  []string `json:"env"`
	// API is the base URL models.dev says the provider serves its models
	// at (AMD's https://developer.amd.com.cn/radeon/api/v1)
	API    string             `json:"api"`
	Models map[string]mdModel `json:"models"`
}

type mdModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ReleaseDate string `json:"release_date"`
	// Status is models.dev's word on the model at this provider: "alpha",
	// "beta", or "deprecated" for one the vendor has stopped serving
	// (Deprecated)
	Status string `json:"status"`
	// Family is the line models.dev puts the model in (gpt-sol, mimo):
	// the levels a new one it lists without any most likely takes
	Family      string `json:"family"`
	Temperature *bool  `json:"temperature"` // false: rejects temperature/top_p
	Thinks      bool   `json:"reasoning"`
	Reasoning   []struct {
		Type   string   `json:"type"`
		Values []string `json:"values"`
	} `json:"reasoning_options"`
	Modalities struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Cost *Price `json:"cost"`
	// Experimental's modes are the other ways the vendor serves the model
	// and what each costs: OpenAI's "fast" is service_tier "priority",
	// its "ultrafast" and "flex" those tiers, Anthropic's "fast" speed
	// "fast" (TierPrice)
	Experimental struct {
		Modes map[string]struct {
			Cost     *Price `json:"cost"`
			Provider struct {
				Body struct {
					ServiceTier string `json:"service_tier"`
					Speed       string `json:"speed"`
				} `json:"body"`
			} `json:"provider"`
		} `json:"modes"`
	} `json:"experimental"`
	// Canonical is the model models.dev says this entry is, as
	// "maker/model": DeepSeek lists V4.1 Flash as deepseek-flash, its
	// canonical deepseek/deepseek-v4.1-flash, the id everyone else serves
	// it under (#1520)
	Canonical string `json:"canonical_model_id"`
	// Provider, on a model its vendor serves another way than the rest,
	// names the SDK that talks to it ("@ai-sdk/openai": the Responses API)
	Provider *struct {
		NPM string `json:"npm"`
	} `json:"provider"`
	Limit struct {
		Context int `json:"context"`
		Input   int `json:"input"`
		Output  int `json:"output"`
	} `json:"limit"`
}

// Deprecated says models.dev marks the model deprecated at the provider:
// OpenCode Go's hungerg-free, which Go answers 410 "Model hungerg-free has
// been deprecated. Use step-5 instead." (plugins#1818). OpenCode's own
// client leaves such a model out of its lists (models-dev.ts, status !==
// "deprecated").
func Deprecated(providerID, modelID string) bool {
	m, ok := load()[providerID].Models[modelID]
	return ok && m.Status == "deprecated"
}

// Provider returns the text models of one models.dev provider, newest first.
// The list comes from the synced models.dev catalog; nothing is compiled in.
// A vendor's own /models answer, once fetched, is layered over it by the
// provider package (see provider.Provider.Available).
func Provider(id string) []Model {
	return slices.Clone(ProviderShared(id))
}

// ProviderShared is Provider without the copy, for a caller that only
// reads it: every provider's model list is built from it on each look at
// the catalog, and the copies were a third of what building them took.
func ProviderShared(id string) []Model {
	loadMu.Lock()
	out, ok := built[id]
	at := gen
	loadMu.Unlock()
	if ok {
		return out
	}
	out = slices.Clip(provider(load(), id))
	loadMu.Lock()
	if at == gen {
		if built == nil {
			built = map[string][]Model{}
		}
		built[id] = out
	}
	loadMu.Unlock()
	return out
}

func provider(all map[string]mdProvider, id string) []Model {
	p, ok := all[id]
	if !ok {
		return nil
	}
	var out []Model
	for _, m := range p.Models {
		if !textModel(m) {
			continue
		}
		mm := Model{ID: m.ID, Name: m.Name, Provider: id, Released: m.ReleaseDate, Price: m.Cost, Temperature: m.Temperature,
			Images: slices.Contains(m.Modalities.Input, "image"), ImageInput: imageInput(m.Modalities.Input), Context: m.window(), Output: m.Limit.Output,
			InputModalities: m.Modalities.Input, OutputModalities: m.Modalities.Output}
		mm.Efforts = p.levels(m, id)
		mm.Reasoning = m.Thinks || len(mm.Efforts) > 0
		mistralSeesImages(&mm)
		out = append(out, mm)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Released != out[j].Released {
			return out[i].Released > out[j].Released
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// mistralSeesImages is Mistral's own word over models.dev's for its
// DeepSeek V4.1 Flash (deepseek-v4-1-flash-1017): models.dev lists it
// text-only, Mistral's models page says "text and image inputs" (regain4125
// on X: images off by default). Only that model on Mistral's own entry;
// the same model at another vendor keeps that vendor's row.
func mistralSeesImages(m *Model) {
	if m.Provider != "mistral" || !strings.HasPrefix(m.ID, "deepseek-v4-1-flash") {
		return
	}
	yes := true
	m.Images, m.ImageInput = true, &yes
	if m.InputModalities != nil && !slices.Contains(m.InputModalities, "image") {
		m.InputModalities = append(slices.Clone(m.InputModalities), "image")
	}
}

// ProviderName is a models.dev provider's display name ("GitHub Copilot"
// for "github-copilot"), or "" when the catalog doesn't know it.
func ProviderName(id string) string {
	return load()[id].Name
}

// Drawers are the models of one models.dev provider that make images,
// newest first.
func Drawers(id string) []Model {
	p, ok := load()[id]
	if !ok {
		return nil
	}
	var out []Model
	for _, m := range p.Models {
		if !draws(m) {
			continue
		}
		out = append(out, Model{ID: m.ID, Name: m.Name, Provider: id, Released: m.ReleaseDate, Price: m.Cost,
			Images: slices.Contains(m.Modalities.Input, "image"), ImageInput: imageInput(m.Modalities.Input)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Released != out[j].Released {
			return out[i].Released > out[j].Released
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// AtEndpoint are the models.dev providers whose models are served at base
// (their "api"), in order: the catalog of a provider the user added by its
// endpoint alone. A trailing slash and the case of the address don't count.
func AtEndpoint(base string) []string {
	want := endpointKey(base)
	if want == "" {
		return nil
	}
	all, at := loadGen()
	endpoints.Lock()
	defer endpoints.Unlock()
	if endpoints.by == nil || endpoints.gen != at {
		// every provider's API, keyed once a load rather than each
		// look-up: a provider's price asks for it, and a model list
		// priced row by row asked it once a model (/v1/models' pricing)
		endpoints.gen, endpoints.by = at, map[string][]string{}
		for id, p := range all {
			if k := endpointKey(p.API); k != "" {
				endpoints.by[k] = append(endpoints.by[k], id)
			}
		}
		for _, ids := range endpoints.by {
			slices.Sort(ids)
		}
	}
	return slices.Clone(endpoints.by[want])
}

// endpoints are the models.dev providers by the API they serve at
// (endpointKey), for the load of Reset count gen.
var endpoints struct {
	sync.Mutex
	gen int
	by  map[string][]string
}

func endpointKey(u string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
}

// Providers returns models.dev provider ids known to the catalog.
func Providers() []string {
	var ids []string
	for id := range load() {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// CodexHome is where Codex CLI keeps its state: $CODEX_HOME, else ~/.codex.
func CodexHome() string { return appdir.CodexHome() }

// CodexModelsCache is the model list Codex CLI keeps, under CodexHome.
func CodexModelsCache() string { return filepath.Join(CodexHome(), "models_cache.json") }

// Codex returns the models Codex itself lists, straight from the cache the
// Codex CLI writes; there is no compiled-in list to fall back to.
func Codex() []Model { return slices.Clone(CodexShared()) }

// CodexShared is Codex's list without a copy, for a caller that only
// reads it: the effort field asks for it on every poll.
func CodexShared() []Model {
	out, _ := filememo.Read("codex models", CodexModelsCache(), parseCodex)
	return out
}

func parseCodex(b []byte) ([]Model, error) {
	var cache struct {
		ETag   string `json:"etag"`
		Models []struct {
			Slug        string   `json:"slug"`
			DisplayName string   `json:"display_name"`
			Description string   `json:"description"`
			Visibility  string   `json:"visibility"`
			Priority    int      `json:"priority"`
			Input       []string `json:"input_modalities"`
			Levels      []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
			Context int `json:"context_window"`
			Max     int `json:"max_context_window"`
		} `json:"models"`
	}
	if err := json.Unmarshal(b, &cache); err != nil || len(cache.Models) == 0 {
		return nil, err
	}
	sort.SliceStable(cache.Models, func(i, j int) bool { return cache.Models[i].Priority < cache.Models[j].Priority })
	var out []Model
	for _, m := range cache.Models {
		if m.Visibility == "hide" || MagpieAdded(cache.ETag, m.Slug, m.Description) {
			continue
		}
		// the window Codex holds a conversation to (272K on a ChatGPT
		// plan), which models.dev's input limit for the id, OpenAI's
		// API's (gpt-5.5's 922K), would otherwise stand in for
		mm := Model{ID: m.Slug, Name: m.DisplayName, Provider: "openai", ImageInput: imageInput(m.Input), Context: Window(m.Context),
			InputModalities: Kinds(m.Input)}
		if m.Max > m.Context && m.Context > 0 {
			mm.MaxContext = m.Max
		}
		if mm.ImageInput != nil {
			mm.Images = *mm.ImageInput
		}
		for _, l := range m.Levels {
			mm.Efforts = append(mm.Efforts, l.Effort)
		}
		out = append(out, mm)
	}
	return out, nil
}

// MagpieAdded reports whether an entry of Codex's models_cache.json is one
// of magpie's, not Codex's own: the list Codex keeps is the one it was last
// handed, and handed through the gateway it has magpie's models in it too
// ("group/semantic", "deepseek/deepseek-v4", "codex/gpt-5.5" — magpie's ids,
// which Codex's slugs never look like). Read back as Codex's own, they were
// listed under OpenAI, and kept there after Codex was routed elsewhere.
func MagpieAdded(etag, slug, description string) bool {
	return strings.HasSuffix(description, " via magpie") ||
		strings.Contains(etag, "+magpie-") && strings.Contains(slug, "/")
}

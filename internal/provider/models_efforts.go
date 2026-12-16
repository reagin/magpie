package provider

import (
	"slices"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/devin"
	"github.com/yetone/magpie/internal/settings"
)

// RejectsTemperature reports whether the model is known to refuse
// temperature and top_p. The answer comes from the catalog — models.dev
// plus the vendor's own list — so a model released after this binary was
// built is handled without a code change.
func (p Provider) RejectsTemperature(model string) bool {
	for _, m := range p.Available() {
		if m.ID == model && m.Temperature != nil {
			return !*m.Temperature
		}
	}
	return false
}

// Efforts are the reasoning levels the model takes, when known: its own,
// or those the user gave it when it has none known (magpie model spec
// --reasoning on a custom provider's model). The gateway fits a request
// to these. Levels the user kept of a model's own only narrow what is
// offered (#92): the vendor is still asked at any level it has.
func (p Provider) Efforts(model string) []string {
	if Reasonless(p.ID, model) {
		return nil
	}
	if all := p.Known(model); len(all) > 0 {
		return all
	}
	return effortsKept(nil, settings.Shared().ModelEfforts[p.ID+"/"+model])
}

// Thinks reports whether the model reasons: it has levels, its list says
// it thinks, or models.dev says most of those serving it do (Entry's
// Reasoning).
func (p Provider) Thinks(model string) bool {
	if Reasonless(p.ID, model) {
		return false
	}
	if len(p.Efforts(model)) > 0 {
		return true
	}
	for _, m := range p.Available() {
		if m.ID == model && m.Reasoning {
			return true
		}
	}
	return catalog.Thinks(model)
}

// Known are the model's own reasoning levels, when known.
func (p Provider) Known(model string) []string {
	if levels := heldSettings().ModelEffortOverrides[p.ID+"/"+model]; len(levels) > 0 {
		return slices.Clone(levels)
	}
	for _, m := range p.Available() {
		if m.ID == model {
			return effortsOf(m)
		}
	}
	// one of Devin's variants an agent was set to, which the list offers as
	// its family: the one effort its id runs at, whatever effort is asked
	if p.ID == "devin" {
		if l := devin.EffortOf(model); l != "" {
			return []string{l}
		}
	}
	return p.knownElsewhere(model)
}

// KnownBorrowed reports whether the model's levels (Known) are not its
// provider's word but borrowed for its id (borrowedEfforts): its list
// names none for it — a relay's /v1/models with reasoning_levels: [] or
// no levels at all — and models.dev has none for that vendor, so it is
// asked at the levels its maker, or the others serving it, give it
// (@czhhcz on X: `magpie model efforts` listed five for a relay's Claude
// model whose list said none, and didn't say where they came from).
func (p Provider) KnownBorrowed(model string) bool {
	if len(heldSettings().ModelEffortOverrides[p.ID+"/"+model]) > 0 {
		return false
	}
	for _, m := range p.Available() {
		if m.ID == model {
			if m.EffortsBorrowed {
				return len(m.Efforts) > 0
			}
			return len(m.Efforts) == 0 && m.Provider == "" && len(borrowedEfforts(m.ID)) > 0
		}
	}
	if p.ID == "devin" && devin.EffortOf(model) != "" {
		return false
	}
	if _, ok := catalog.ListedBy(p.Catalogs(), model); ok {
		return false
	}
	return len(borrowedEfforts(model)) > 0
}

// knownElsewhere are the reasoning levels of a model the provider's list
// doesn't have — one of the vendor's own its list leaves out (a preview),
// or typed in: the vendor's word on it, before the others'.
func (p Provider) knownElsewhere(model string) []string {
	if e, ok := catalog.ListedBy(p.Catalogs(), model); ok {
		return e
	}
	return borrowedEfforts(model)
}

// Levelless reports whether the model is known to have no reasoning levels
// to pick from, as against not known to have any: its vendor or its maker
// lists it with a thinking switch alone, or nothing (Xiaomi's
// mimo-v2.6-flash), and the user gave it none.
func (p Provider) Levelless(model string) bool {
	if Reasonless(p.ID, model) {
		return true
	}
	if len(p.Efforts(model)) > 0 {
		return false
	}
	if e, ok := catalog.ListedBy(p.Catalogs(), model); ok {
		return len(e) == 0
	}
	e, ok := catalog.ListedBy(makerCatalogs(), model)
	return ok && len(e) == 0
}

// effortsOf is a model's reasoning levels: its vendor's, as models.dev
// lists them, or — for a vendor models.dev doesn't list the model under (a
// custom provider, a proxy) — its maker's, else the ones the others serving
// it give. A model models.dev lists for this vendor without levels takes
// none: the vendor says it has none to pick from — unless it says the
// model thinks and lists its family with levels (catalog's levels: a model
// just added, gpt-6.1-sol).
func effortsOf(m catalog.Model) []string {
	if len(m.Efforts) > 0 || m.Provider != "" {
		return m.Efforts
	}
	return borrowedEfforts(m.ID)
}

// borrowedEfforts are the reasoning levels of a model its provider has no
// word on: its maker's, when a vendor of magpie's presets makes it — none
// for Xiaomi's mimo-v2.6-flash, which takes a thinking switch alone and
// turns away the max resellers list for it (#214) — else those most of the
// providers giving any give it (a Volcengine endpoint's glm-5.3-flash),
// else, for one newer than the catalog, its maker's line's
// (catalog.KinEfforts).
func borrowedEfforts(id string) []string {
	if e, ok := catalog.ListedByBorrowed(makerCatalogs(), id); ok {
		return e
	}
	if e := catalog.EffortsOf(id); len(e) > 0 {
		return e
	}
	// one newer than this machine's catalog: its maker's line's levels
	// (gpt-6.1-sol, NextCommit on Discord)
	if e, ok := catalog.KinEfforts(makerCatalogs(), id); ok {
		return e
	}
	// a proxy's variant of a known model, named for the level or speed
	// it is served at (CLIProxyAPI's gemini-3.8-flash-high,
	// claude-opus-5-5-high, grok-3-mini-fast; nianshou5 on Discord): the
	// model's own levels, which the proxy fits a request's effort to
	if base, ok := catalog.Unsuffixed(id); ok {
		return borrowedEfforts(base)
	}
	// a dated snapshot of a known model, as OpenAI's own list names them
	// and a relay passing it on does (gpt-6.1-sol-2026-09-29): the model's
	// levels. Codex offered it low, medium and high alone, no xhigh, max
	// or Ultra (maomao_00001 on Discord)
	if base := datedSuffix.ReplaceAllString(id, ""); base != id && base != "" {
		return borrowedEfforts(base)
	}
	return nil
}

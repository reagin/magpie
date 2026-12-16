package catalog

import (
	"maps"
	"slices"
	"strings"
	"sync"
)

// reasoningOffProviders are models.dev providers whose APIs have verified
// that their toggled models accept the off effort (#1098).
var reasoningOffProviders = map[string]struct{}{
	"deepseek":              {},
	"kimi-code-plan-cn":     {},
	"kimi-code-plan-global": {},
}

// efforts are the reasoning levels models.dev says the model takes. A
// toggle adds the off level only for providers whose APIs verified it;
// other providers keep their listed levels because they may reject "none".
func (m mdModel) efforts(providerID string) []string {
	var out []string
	toggle := false
	for _, r := range m.Reasoning {
		switch r.Type {
		case "toggle":
			toggle = true
		case "effort":
			out = r.Values
		}
	}
	if _, ok := reasoningOffProviders[providerID]; ok && toggle && len(out) > 0 && !slices.Contains(out, "none") {
		return append([]string{"none"}, out...)
	}
	return out
}

// levels are the reasoning levels p gives m: its own, else, for one it
// says thinks but lists without levels — a model just added, as OpenAI's
// gpt-6.1-sol was (NextCommit on Discord) — those of the newest of p's
// thinking models of its family released by then (gpt-6-sol's). A family
// whose models all take a thinking switch alone (Xiaomi's mimo) gives
// none, as before (#214).
func (p mdProvider) levels(m mdModel, providerID string) []string {
	if e := m.efforts(providerID); len(e) > 0 || !m.Thinks || m.Family == "" || m.budgeted() {
		return e
	}
	// the kin is kept by its id, date and levels, not as &x: a pointer to
	// the loop's copy put every model of p on the heap, for every model
	// asked (~6 GB in 48 minutes of a user's magpie, #1956)
	var kinID, kinDate string
	var kin []string
	for id := range p.Models {
		x := p.Models[id]
		if x.Family != m.Family || !x.Thinks || x.ID == m.ID {
			continue
		}
		if m.ReleaseDate != "" && x.ReleaseDate > m.ReleaseDate {
			continue
		}
		if kin != nil && (x.ReleaseDate < kinDate || x.ReleaseDate == kinDate && x.ID <= kinID) {
			continue
		}
		if e := x.efforts(providerID); len(e) > 0 {
			kinID, kinDate, kin = x.ID, x.ReleaseDate, e
		}
	}
	return kin
}

// EffortsOf is the reasoning levels models.dev gives a model of this id, as
// most of the providers giving any for it do, or nil when none does. Like
// ContextOf it reaches a vendor models.dev doesn't list: a custom provider
// serving "glm-5.3-flash" takes the levels Z.ai and the others serving it
// say it does, where it would otherwise be taken for a model that doesn't
// reason, and an agent offer no levels for it.
func EffortsOf(id string) []string {
	load()
	e, _ := lookup(id, efforts)
	return slices.Clone(e)
}

// ListedBy is the reasoning levels the first of providers (models.dev
// ids) listing a model of this id gives it — none, for one listed with a
// thinking switch alone or nothing at all — and whether any of them says.
// One listed with a thinking budget and no levels says nothing of them
// (Anthropic's claude-sonnet-4-5, whose budget an effort is sent as). The
// id is matched as EffortsOf matches it: without a vendor's prefix, in any
// case. It is how a model's maker is heard before its resellers: Xiaomi
// lists mimo-v2.6-flash with a switch alone, where gateways reselling it
// give levels up to max, which Xiaomi turns away (#214).
func ListedBy(providers []string, id string) ([]string, bool) {
	return listedBy(providers, id, true)
}

// ListedByBorrowed is ListedBy for levels borrowed from another provider:
// it uses the levels the catalog lists, without adding a verified provider's
// toggle-only off level. A provider's API accepting "none" does not verify
// that a relay, reseller, or another provider does too.
func ListedByBorrowed(providers []string, id string) ([]string, bool) {
	return listedBy(providers, id, false)
}

func listedBy(providers []string, id string, providerOverrides bool) ([]string, bool) {
	all, at := loadGen()
	b := bareID(id)
	if r, _, ok := renamed(b); ok {
		b = r
	}
	if r, ok := unprofiled(b); ok {
		b = r
	}
	pick := func(pid string, m mdModel) ([]string, bool) {
		providerID := ""
		if providerOverrides {
			providerID = pid
		}
		if e := all[pid].levels(m, providerID); len(e) > 0 || !m.budgeted() {
			return slices.Clone(e), true
		}
		return nil, false
	}
	for _, want := range []string{b, cutAt(b, '('), cutAt(b, ':')} {
		for _, pid := range providers {
			for _, key := range levelIndexOf(all, at, pid).bare[want] {
				if e, ok := pick(pid, all[pid].Models[key]); ok {
					return e, true
				}
			}
		}
	}
	// and last under another spelling (SameModel), only where no provider
	// lists it as given, and only for a name models.dev knows (normal): Ark
	// lists glm-5.3 on its plan, glm-5-3-flash-260828 pay-as-you-go. Of a
	// provider's several such entries, the first in key order.
	n := SameModel(b)
	if _, ok := normal[n]; !ok {
		return nil, false
	}
	for _, pid := range providers {
		for _, key := range levelIndexOf(all, at, pid).same[n] {
			if e, ok := pick(pid, all[pid].Models[key]); ok {
				return e, true
			}
		}
	}
	return nil, false
}

// levelIndex is a provider's model keys by what listedBy looks them up
// by, each in key order: their id without a path or case (bare), and
// SameModel's spelling of it (same). listedBy, asked for every model's
// levels on each look at the providers, read every vendor's every model
// through SameModel's regexp each time: 0.28 GB of the 2.6 GB a real
// config allocated over 20 polls. KinEfforts looks its thinking models up
// by their versionless shape (kin), where it split and joined every key
// on each ask: 66 MB of 1.4 GB.
type levelIndex struct {
	bare, same, kin map[string][]string
}

var levelIndexes struct {
	sync.Mutex
	gen int
	by  map[string]*levelIndex
}

// levelIndexOf is pid's levelIndex in all, the catalog loaded at Reset
// count at.
func levelIndexOf(all map[string]mdProvider, at int, pid string) *levelIndex {
	levelIndexes.Lock()
	defer levelIndexes.Unlock()
	if levelIndexes.by == nil || levelIndexes.gen != at {
		levelIndexes.gen, levelIndexes.by = at, map[string]*levelIndex{}
	}
	if x, ok := levelIndexes.by[pid]; ok {
		return x
	}
	x := &levelIndex{bare: map[string][]string{}, same: map[string][]string{}, kin: map[string][]string{}}
	for _, key := range slices.Sorted(maps.Keys(all[pid].Models)) {
		b := bareID(key)
		x.bare[b] = append(x.bare[b], key)
		n := SameModel(b)
		x.same[n] = append(x.same[n], key)
		if m := all[pid].Models[key]; (m.Thinks || len(m.efforts("")) > 0) && !m.budgeted() {
			if s, ok := versionless(b); ok {
				x.kin[s] = append(x.kin[s], key)
			}
		}
	}
	levelIndexes.by[pid] = x
	return x
}

// KinEfforts are the reasoning levels of a model none of the providers
// named lists, taken from the newest of their thinking models of the same
// name but for its version (gpt-6.1-sol's from gpt-6-sol, mimo-v2.7-flash's
// from mimo-v2.6-flash): a model newer than the catalog on this machine
// offers its line's levels, not none. False when none of them has one.
func KinEfforts(providers []string, id string) ([]string, bool) {
	all, at := loadGen()
	shape, ok := versionless(bareID(id))
	if !ok {
		return nil, false
	}
	var (
		levels             []string
		newest, from, name string
		found              bool
	)
	for _, pid := range providers {
		for _, key := range levelIndexOf(all, at, pid).kin[shape] {
			m := all[pid].Models[key]
			// the newest; of two the same day, the first provider's, then
			// the greater id, whatever order the map gives
			if !found || m.ReleaseDate > newest || m.ReleaseDate == newest && pid == from && key > name {
				levels, newest, from, name, found = all[pid].levels(m, ""), m.ReleaseDate, pid, key, true
			}
		}
	}
	return slices.Clone(levels), found
}

// versionless is a model id with each of its version parts (6.1, v2.6) as
// "#", and whether it has one beside a name: gpt-#-sol.
func versionless(b string) (string, bool) {
	parts := strings.Split(b, "-")
	versioned, named := false, false
	for i, s := range parts {
		v := strings.TrimPrefix(s, "v")
		if v != "" && strings.Trim(v, "0123456789.") == "" && v[0] != '.' {
			parts[i], versioned = "#", true
		} else {
			named = true
		}
	}
	return strings.Join(parts, "-"), versioned && named
}

// budgeted reports whether models.dev says the model takes a thinking
// budget.
func (m mdModel) budgeted() bool {
	for _, r := range m.Reasoning {
		if r.Type == "budget_tokens" {
			return true
		}
	}
	return false
}

// EffortRank orders the reasoning levels agents and vendors name, weakest
// first.
var EffortRank = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

// EffortAliases are levels some vendors name in words of their own, each
// with the level of EffortRank's it is: Trae's light and extra_high (its 轻
// and 极高), which a plugin serving Trae's models (Our Free Model's) lists
// as they are (nianshou5 on Discord).
var EffortAliases = map[string]string{"light": "low", "extra_high": "xhigh"}

// EffortLevel is the level of EffortRank's that e names: e itself, or the
// one a vendor's word for it is (EffortAliases).
func EffortLevel(e string) string {
	if l, ok := EffortAliases[strings.ToLower(e)]; ok {
		return l
	}
	return e
}

// NearestEffort is the level of levels nearest want in EffortRank's order,
// a tie going up, never "none" unless it is want; want itself when levels
// are none, hold it, or want is no level EffortRank knows. The gateway
// fits an effort to a model's levels by it on the way out (fitEffort), and
// Codex's catalog gives a model the effort set for new sessions by it
// (codexcat.ModelDefault), so the level a model starts at is the one it
// would be sent at. A level is placed by the one it names (EffortLevel),
// so low is a model's light, and a model's levels go in its own words.
func NearestEffort(want string, levels []string) string {
	at := slices.Index(EffortRank, EffortLevel(want))
	if len(levels) == 0 || at < 0 || slices.Contains(levels, want) {
		return want
	}
	best, dist := want, len(EffortRank)
	for _, l := range levels {
		i := slices.Index(EffortRank, EffortLevel(l))
		if i < 0 || l == "none" {
			continue
		}
		d := i - at
		if d < 0 {
			d = -d
		}
		if d < dist || d == dist && i > at {
			best, dist = l, d
		}
	}
	return best
}

// Efforts returns the reasoning levels a model supports, if known.
func Efforts(models []Model, id string) []string {
	for _, m := range models {
		if m.ID == id && len(m.Efforts) > 0 {
			return m.Efforts
		}
	}
	return nil
}

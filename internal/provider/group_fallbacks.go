package provider

import (
	"slices"
	"strings"
	"sync/atomic"

	"github.com/yetone/magpie/internal/settings"
)

// FallbackGroup is the routing group a provider's fallback entry names
// ("group/<id>", 01huadalang on Discord), as the gateway routes it (Live),
// with its members ready now. ok is false for an entry naming a model,
// and for a group removed or switched off: such an entry is passed over.
func FallbackGroup(id string) (Group, []Member, bool) {
	if _, ok := GroupIDOf(id); !ok {
		return Group{}, nil, false
	}
	g, ms, ok := FindGroup(id)
	return g.Live(), ms, ok
}

// Fallbacks are the entries p falls back to, in order: its own Fallback,
// then the ones every provider falls back to (settings' Fallback,
// GoldenLoaf12h on X) that its own doesn't name already. The user's own
// list for p goes first; the shared one is where a request goes on to
// after it, so a task has somewhere left to go whichever provider fails.
// A copy made Alone has none.
func Fallbacks(p Provider) []string {
	if p.alone {
		return nil
	}
	every := settings.Shared().Fallback
	if len(every) == 0 {
		return p.Fallback
	}
	out := slices.Clone(p.Fallback)
	for _, id := range every {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// Alone is p for a request that stays on its own keys and accounts: a
// token count (another model may count otherwise), a decision, a drawing
// or a check of the models its keys serve. Neither its fallbacks nor the
// ones every provider falls back to are tried for it.
func (p Provider) Alone() Provider {
	p.Fallback, p.alone = nil, true
	return p
}

// FallbackModels are the models p's fallbacks reach, in order: an entry
// naming a model, that model as routing reaches it (ResolveRoute); one
// naming a routing group, the group's members. An entry that reaches
// nothing is left out, as the gateway passes it over, and a model met
// again is listed where it was met first.
func FallbackModels(p Provider) []Member {
	var out []Member
	seen := map[string]bool{}
	add := func(m Member) {
		if k := m.Provider.ID + "/" + m.Model; !seen[k] {
			seen[k] = true
			out = append(out, m)
		}
	}
	for _, id := range Fallbacks(p) {
		if _, ms, ok := FallbackGroup(id); ok {
			for _, m := range ms {
				add(m)
			}
			continue
		}
		if fp, fm, ok := ResolveRoute(id); ok {
			add(Member{ID: id, Path: []string{id}, Provider: fp, Model: fm})
		}
	}
	return out
}

// GroupsAfter are the routing groups the user built that have id
// ("provider/model") in them as a member and another member to go on to,
// as "group/<id>", in the user's order; one magpie found (Auto), hidden
// or switched off is none. A request for the model that its own accounts
// can't take (every one held at its usage cap, or Codex's own sign-in out
// of its allowance) goes on to these when nothing set as its fallback
// takes it (adorable_piglet on Discord, v0.1.3354): the Codex app asks
// Codex's own model, never the group built around it. A request that
// named the provider itself ("claude/…") is not sent on to these
// (gateway's namedProvider, Anotiaww on X).
func GroupsAfter(id string) []string {
	var out []string
	EachGroupAfter(id, func(gid string, _ []Member) { out = append(out, gid) })
	return out
}

// GroupProviders is a group GroupsAfter has, and the provider of each of
// its members, in the members' order.
type GroupProviders struct {
	ID        string
	Providers []string
}

// GroupsAfterProviders is EachGroupAfter's groups for id with their
// members' providers, kept across requests while the files stay the same
// (keptOf, a minute at most), as GroupHasNative is. A masked request's
// route wants only these ids, and finding every member of each group
// (each a whole Provider) was ~60 KB of every request to a model in
// groups of 20 members between them. Shared: only for reading.
func GroupsAfterProviders(id string) []GroupProviders {
	return keptOf("groups after providers "+id, func() []GroupProviders {
		var out []GroupProviders
		EachGroupAfter(id, func(gid string, ms []Member) {
			ps := make([]string, len(ms))
			for i, m := range ms {
				ps[i] = m.Provider.ID
			}
			out = append(out, GroupProviders{gid, ps})
		})
		return out
	})
}

// EachGroupAfter calls each with every group GroupsAfter has for id, in
// its order, and the members FallbackGroup found it: a caller that wants
// the members too asked FallbackGroup for each group a second time, a
// whole walk of its members on every request.
func EachGroupAfter(id string, each func(gid string, ms []Member)) {
	for _, gid := range MemberGroups()[id] {
		g, ms, ok := FallbackGroup(gid)
		if ok && !g.Auto && slices.ContainsFunc(ms, func(m Member) bool { return m.Provider.ID+"/"+m.Model != id }) {
			each(gid, ms)
		}
	}
}

// MemberGroups are the routing groups each model is in, as "group/<id>",
// by the model's "provider/model" id; a member fixed at an effort counts as
// its model, and a group removed is none. A provider kept for routing
// groups (Provider.Unlisted) reaches agents through these alone: a model
// of it in none of them is used by nothing. Held while a request holds the
// catalog, so it is shared, only for reading: the providers' page asked
// for it once for each provider, 11.6 MB of what twenty polls allocated.
func MemberGroups() map[string][]string {
	return heldFrom("member-groups", providerEntries(), memberGroupsIn)
}

// memberGroupsBuilt counts MemberGroups built, for a test.
var memberGroupsBuilt atomic.Int64

func memberGroupsIn(entries []Entry) map[string][]string {
	memberGroupsBuilt.Add(1)
	out := map[string][]string{}
	for _, g := range groupsIn(entries) {
		if g.Hidden {
			continue
		}
		for _, id := range g.Members {
			if strings.HasPrefix(id, GroupPrefix) {
				continue
			}
			m, _ := memberEffortIn(entries, id)
			if !slices.Contains(out[m], GroupPrefix+g.ID) {
				out[m] = append(out[m], GroupPrefix+g.ID)
			}
		}
	}
	return out
}

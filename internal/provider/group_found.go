package provider

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// withoutRemoved is a found group the user changed (an "auto-…" id kept
// in providers.json) without the members of providers magpie no longer
// has (have): a provider removed leaves the group as it leaves one magpie
// finds, where they had stayed for the user to take out by hand (Discord).
// It is how the group is read, not stored, so a provider back under its
// id (an account shown again) is back in it. A member the user picked a
// manual group's requests to, or a rule sends to, stays: taken out, the
// group would send elsewhere unasked, or not save. So does every member
// when none would be left. A provider switched off keeps its members: the
// gateway skips them (membersIn) and they are sent to again once it is on.
func withoutRemoved(g Group, have map[string]bool) Group {
	gone := func(m string) bool {
		if strings.HasPrefix(m, GroupPrefix) || IsPattern(m) {
			return false
		}
		pid, _, ok := strings.Cut(m, "/")
		if !ok || have[pid] || (g.Routing == Manual && m == g.Picked()) {
			return false
		}
		return !slices.ContainsFunc(g.Rules, func(r Rule) bool { return r.Names(m) })
	}
	if !slices.ContainsFunc(g.Members, gone) {
		return g
	}
	kept := slices.DeleteFunc(slices.Clone(g.Members), gone)
	if len(kept) == 0 && len(g.Match) == 0 {
		return g
	}
	g.Members = kept
	g.Off = slices.DeleteFunc(slices.Clone(g.Off), gone)
	g.Fast = slices.DeleteFunc(slices.Clone(g.Fast), gone)
	g.Ultra = slices.DeleteFunc(slices.Clone(g.Ultra), gone)
	g.Standard = slices.DeleteFunc(slices.Clone(g.Standard), gone)
	if gone(g.Review) || len(kept) < 2 {
		g.Review = ""
	}
	g.Weights = renamedWeights(g.Weights, func(m string) string {
		if gone(m) {
			return ""
		}
		return m
	})
	g.EffortMaps = renamedEffortMaps(g.EffortMaps, func(m string) string {
		if gone(m) {
			return ""
		}
		return m
	})
	return g
}

// joined is a found group the user changed (an "auto-…" id kept in
// providers.json) with the providers that serve its model since the
// user's last save: found's members it neither names nor has seen
// (Group.Seen), after its own. A third provider with the model, a
// plugin's among them, joins it as it joins one magpie finds
// (Kxsg79bEYFP4 on X: changed, the group had stayed at the two it was
// found with). One the user took out was seen, and stays out; so does
// every provider of a group changed before Seen was kept, as nothing
// says which of its models the user took out. It is how the group is
// read, not stored: a save names the joined, and sees them.
func joined(g Group, found []Group, entries []Entry) Group {
	if len(g.Seen) == 0 {
		return g
	}
	i := slices.IndexFunc(found, func(o Group) bool { return o.ID == g.ID })
	if i < 0 {
		return g
	}
	names := make(map[string]bool, len(g.Members))
	for _, m := range g.Members {
		base, _ := memberEffortIn(entries, m)
		names[base] = true
	}
	var add []string
	for _, m := range found[i].Members {
		if !names[m] && !slices.Contains(g.Seen, m) {
			add = append(add, m)
		}
	}
	if len(add) == 0 {
		return g
	}
	g.Members = slices.Concat(g.Members, add)
	return g
}

// seenIn is the Seen a found group the user changed is saved with: what
// it had seen (was), the models magpie finds in it now, and those the
// user names (own), each "provider/model" once.
func seenIn(id string, was, own []string, entries []Entry) []string {
	seen := slices.Clone(was)
	see := func(m string) {
		if m != "" && !strings.HasPrefix(m, GroupPrefix) && !IsPattern(m) && !slices.Contains(seen, m) {
			seen = append(seen, m)
		}
	}
	for _, g := range foundGroups(entries) {
		if g.ID == id {
			for _, m := range g.Members {
				see(m)
			}
		}
	}
	for _, m := range own {
		base, _ := memberEffortIn(entries, m)
		see(base)
	}
	return seen
}

// AutoGroupsOn reports whether magpie finds groups on its own: a model
// more than one provider serves is a group of them (autoGroups), and one
// provider alone too while AutoGroupsOfOneOn. It is on until the user
// turns it off.
func AutoGroupsOn() bool { return !storedFile().NoAutoGroups }

// SetAutoGroups turns the groups magpie finds on its own on or off, all of
// them at once (蓝猫 on Discord: they could only be removed one by one).
// Off, none is listed or served; the groups the user made or changed, one
// found included, stay, and so do the records of those removed, so that
// on again brings back the found groups as they were. A found group one
// of the user's has in it, or classifies with, keeps them on until it is
// taken out, as DeleteGroup keeps it: the user's group would lose it
// unsaid.
func SetAutoGroups(on bool) error {
	f, err := read()
	if err != nil {
		return err
	}
	if f.NoAutoGroups == !on {
		return nil
	}
	if !on {
		if err := foundHeld(groupsIn(providerEntries()), func(Group) bool { return true }); err != nil {
			return err
		}
	}
	f.NoAutoGroups = !on
	return store(f)
}

// foundHeld is the error for the found groups going (those of all gone
// says) that a group of the user's has in it, or classifies with: it
// would lose them unsaid, so they are taken out first, as DeleteGroup
// keeps one. nil when none of the user's holds one.
func foundHeld(all []Group, gone func(Group) bool) error {
	found := func(ref string) bool {
		gid, ok := strings.CutPrefix(ref, GroupPrefix)
		return ok && slices.ContainsFunc(all, func(o Group) bool { return o.ID == gid && o.Auto && !o.Hidden && gone(o) })
	}
	var held []string
	for _, g := range all {
		if g.Auto || g.Hidden {
			continue
		}
		for _, m := range g.Members {
			if found(m) {
				held = append(held, fmt.Sprintf("%s is in %s", strings.TrimPrefix(m, GroupPrefix), g.Name))
			}
		}
		for _, c := range g.Classifiers() {
			if found(c) {
				held = append(held, fmt.Sprintf("%s is %s's classifier", strings.TrimPrefix(c, GroupPrefix), g.Name))
			}
		}
	}
	if len(held) > 0 {
		return fmt.Errorf("%s: take it out, or change it to make it yours, first", strings.Join(held, ", "))
	}
	return nil
}

// AutoGroupsOfOneOn reports whether magpie finds a group for a model only
// one provider serves too (SetAutoGroupsOfOne). It is off until the user
// turns it on.
func AutoGroupsOfOneOn() bool { return storedFile().AutoGroupsOfOne }

// SetAutoGroupsOfOne makes a model only one provider serves a group magpie
// finds too, or no longer (realLemonawa on X). On, auto/<model> is there
// before a second provider lists the model, and stays when a provider
// goes (#5799): an agent set to it keeps its name, and takes in each
// provider that comes to serve it. Only the groups magpie finds change:
// the groups the user made or changed, a found one included, and the
// records of those removed stay as they are. Off, a group of one that
// one of the user's has in it, or classifies with, holds it on until it
// is taken out, as turning found groups off does.
func SetAutoGroupsOfOne(on bool) error {
	f, err := read()
	if err != nil {
		return err
	}
	if f.AutoGroupsOfOne == on {
		return nil
	}
	if !on {
		entries := providerEntries()
		two := foundGroupsOf(entries, 2)
		if err := foundHeld(groupsIn(entries), func(g Group) bool {
			return !slices.ContainsFunc(two, func(o Group) bool { return o.ID == g.ID })
		}); err != nil {
			return err
		}
	}
	f.AutoGroupsOfOne = on
	return store(f)
}

// AutoGroupID is the id of the group magpie finds for a model, however a
// vendor spells it: "auto-claude-opus-5-5" for claude-opus-5.5.
func AutoGroupID(model string) string { return "auto-" + Slug(sameModel(model)) }

var groupDots = lazyre.New(`\.{2,}`)

// GroupSlug derives a group's own id from a name as Slug does, the dots
// kept: "GPT 6.1 Sol" → "gpt-6.1-sol", so an agent sending group/<id> sends
// the model's name as harnesses that price or tune by it read it (#968). A
// run of dots is one, and none starts or ends it. The ids magpie finds
// (auto-…) stay Slug's, so no id saved before changes.
func GroupSlug(name string) string {
	s := strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.'
	}), "-")
	return strings.Trim(groupDots.ReplaceAllString(s, "."), "-.")
}

// AutoGroupOf is the id of the group magpie finds for a provider's model:
// AutoGroupID of the model the user said it is the same as (settings'
// ModelSameAs), else of its own id.
func AutoGroupOf(pid, model string) string {
	return "auto-" + Slug(mergeKey(pid, model, settings.Shared().ModelSameAs))
}

// MergeName is the name the groups magpie finds merge p's model by, when
// the user said nothing of it: its id as vendors agree on it (sameModel),
// with the maker's name its vendor left off put back (unprefixed), without
// a context window it is offered at (mergeName).
func MergeName(p Provider, model string) string {
	return mergeKeyIn(p.Catalogs(), p.ID, model, nil)
}

// mergeKey is mergeKeyIn with pid's catalogs, as the providers list it.
func mergeKey(pid, model string, same map[string]string) string {
	return mergeKeyIn(catalogsOfProvider(pid), pid, model, same)
}

// catalogsOfProvider is the provider pid's Catalogs, none for a provider there
// isn't.
func catalogsOfProvider(pid string) []string {
	if p := lookIn(sharedAll(), pid); p != nil && p.ID == pid {
		return p.Catalogs()
	}
	return nil
}

// unprefixedOf is the model pid's catalogs say its model is, listed with
// the maker's name left off (catalog.Unprefixed), "" for none.
func unprefixedOf(pid, model string) string {
	return catalog.Unprefixed(catalogsOfProvider(pid), model)
}

// mergeKeyIn is what the groups magpie finds merge pid's model by: the
// model the user said it is the same as (same, by "<provider>/<model>"),
// spelt as vendors agree on it, else the model pid's catalogs (cs) say an
// id it lists with the maker's name left off is (catalog.Unprefixed: Kimi
// Code's k3.1-pro is kimi-k3.1-pro), else its own id so spelt.
func mergeKeyIn(cs []string, pid, model string, same map[string]string) string {
	if v := same[pid+"/"+model]; v != "" {
		return mergeName(v)
	}
	if v := editionTwins[pid+"/"+model]; v != "" {
		return mergeName(v)
	}
	if v := catalog.Unprefixed(cs, model); v != "" {
		return mergeName(v)
	}
	return mergeName(model)
}

// mergeName is id as vendors agree on it (sameModel), without the context
// window a plugin offers the model at (windowless): the Cursor plugin's
// claude-haiku-5-5@1m and claude-opus-5-5@300k, the grok plugin's
// grok-4.7@500k are each the same model, at the same price per token,
// asked for at a window of its own (modelWindow), so they join the group
// of claude-haiku-5-5 another provider serves (Will on Discord: ticking
// claude-haiku-5-5@1m in Cursor left auto/claude-haiku-5-5 without it).
// A group's members already differ in window by provider.
func mergeName(id string) string { return sameModel(windowless(id)) }

// windowless is id without the context window it names after an "@"
// (modelWindow, and a Grok one without its k: grokWindow); any other id,
// a Vertex snapshot's @20260801 included, as it is.
func windowless(id string) string {
	if !strings.Contains(id, "@") {
		return id
	}
	t := strings.TrimSpace(id)
	l := strings.ToLower(t)
	m := modelWindow.FindStringSubmatch(l)
	if m == nil {
		m = grokWindow.FindStringSubmatch(l)
	}
	if m == nil {
		return id
	}
	if len(l) == len(t) {
		return t[:len(m[1])] // as the vendor spells it
	}
	return m[1]
}

// windowTokens is the context window, in tokens, an id offers its model at
// after an "@" (windowless): 300000 for claude-opus-5-5@300k, 1000000 for
// @1m, 131072 for grok-4.7@131072; 0 for an id at no window.
func windowTokens(id string) int64 {
	w := windowless(id)
	if w == id {
		return 0
	}
	n := strings.ToLower(strings.TrimSpace(id))
	n = n[strings.LastIndexByte(n, '@')+1:]
	mul := int64(1)
	switch {
	case strings.HasSuffix(n, "k"):
		mul, n = 1000, n[:len(n)-1]
	case strings.HasSuffix(n, "m"):
		mul, n = 1000000, n[:len(n)-1]
	}
	v, err := strconv.ParseInt(n, 10, 64)
	if err != nil {
		return 0
	}
	return v * mul
}

// editionTwins are the models a vendor's international edition lists
// under another id than its China edition does, which are the same model:
// the found groups merge each with its twin, as they merge Qoder's and
// Trae's two editions by their one id (Kts6M2fwWN43967 on X: WorkBuddy and
// WorkBuddy AI stayed two rows). The user's own "same as" (ModelSameAs)
// is read first. WorkBuddy AI lists deepseek-v4.1-flash under its paid
// id, -sg, which the product config names as the free id's paid id
// (allowPaidSwitch), so a signed-in account may list that one alone.
var editionTwins = map[string]string{
	"workbuddy-ai/deepseek-v4.1-flash-sg": "deepseek-v4.1-flash",
}

// AutoStandIn is the model a request for a group magpie found goes to
// when there is no such group now: while such groups are off
// (SetAutoGroups), once the providers the user keeps out of them
// (SetAutoGroupSkip) took it away, once fewer than two providers serve
// its model (a provider removed, or its list without the model: canlee886
// on X, a Codex thread saved on group/auto-gpt-6-1-sol failed every turn
// with 404) while groups of one are off, or once those are turned off
// (SetAutoGroupsOfOne). It is its model, from the first provider that serves it, one
// not kept out first, as "provider/model": the same model, never another.
// An agent set to the group, or a session begun on it, keeps working, on
// one provider. ok is false for any other id, a group there is, a group
// the user has of that id, one they removed, and a model no provider
// serves now (GoneGroupModel).
func AutoStandIn(id string) (string, bool) { return AutoStandInFor("", id) }

// AutoStandInFor is AutoStandIn for a request of agent's: the agent's own
// subscription first when it serves the model (freefcw on X: off, Codex's
// gpt-6-astra went to Devin, the first provider in the order), then the
// first provider as AutoStandIn picks.
func AutoStandInFor(agent, id string) (string, bool) {
	gid, ok := GroupIDOf(id)
	if !ok || !strings.HasPrefix(gid, "auto-") {
		return "", false
	}
	f := load()
	entries := providerEntries()
	if _, ok := groupOf(groupsIn(entries), gid); ok {
		return "", false
	}
	if !f.NoAutoGroups && slices.ContainsFunc(f.Groups, func(g Group) bool { return g.ID == gid }) {
		return "", false // removed, or the user's
	}
	var first, kept string
	for _, e := range entries {
		if AutoGroupOf(e.Provider.ID, e.Model) != gid {
			continue
		}
		if ownAgent(*e.Provider, agent) {
			return e.ID, true
		}
		if kept == "" && !slices.Contains(f.AutoGroupSkip, e.Provider.ID) {
			kept = e.ID
		}
		if first == "" {
			first = e.ID
		}
	}
	if kept != "" {
		return kept, true
	}
	return first, first != ""
}

// GoneAutoGroup reports whether ref names a group magpie found that is
// gone with its model: no group of that id now, none the user has or
// removed, and no provider serving its model (AutoStandIn has none). An
// agent's conversation saved on it (canlee886 on X: a Codex thread on
// group/auto-gpt-6-1-sol) is told the model is gone and to pick another,
// rather than every id magpie has.
func GoneAutoGroup(ref string) bool {
	gid, ok := GroupIDOf(ref)
	if i := strings.LastIndex(gid, ":"); i > 0 && slices.Contains(MemberEfforts, gid[i+1:]) {
		gid = gid[:i]
	}
	if !ok || !strings.HasPrefix(gid, "auto-") || gid == "auto-" {
		return false
	}
	if _, ok := groupOf(groupsIn(providerEntries()), gid); ok {
		return false
	}
	if slices.ContainsFunc(storedFile().Groups, func(g Group) bool { return g.ID == gid }) {
		return false
	}
	_, ok = AutoStandIn(GroupPrefix + gid)
	return !ok
}

// foundGroups are the groups magpie finds (autoGroups) among entries and
// the models of the providers switched off: one switched off for a while
// stays in the group, a member the gateway skips (membersIn), rather than
// taking a group of two away with every agent, rule and group set to it.
// A model only one provider serves is a group too while the user has
// asked for that (AutoGroupsOfOne).
func foundGroups(entries []Entry) []Group {
	least := 2
	if heldOf("file", load).AutoGroupsOfOne {
		least = 1
	}
	return foundGroupsOf(entries, least)
}

// foundGroupsOf is foundGroups of the models at least that many providers
// serve.
func foundGroupsOf(entries []Entry, least int) []Group {
	return autoGroupsOf(unskipped(foundFrom(entries, heldOffEntries()), heldOf("file", load).AutoGroupSkip), heldSettings().ModelSameAs, least)
}

// unskipped is entries without the models of the providers skip names:
// those the user keeps out of found groups (AutoGroupSkip).
func unskipped(entries []Entry, skip []string) []Entry {
	if len(skip) == 0 {
		return entries
	}
	return slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return slices.Contains(skip, e.Provider.ID) })
}

// AutoGroupSkip are the providers the user keeps out of the groups magpie
// finds (SetAutoGroupSkip).
func AutoGroupSkip() []string { return slices.Clone(storedFile().AutoGroupSkip) }

// SetAutoGroupSkip keeps the providers ids names out of the groups magpie
// finds, and every other back in: none of their models is in a found
// group, so a model one other provider serves is no group of them. The
// groups the user made or changed, a found one included, keep them: they
// are the user's. A request still naming a found group skipping took away
// goes to its model from one provider (AutoStandIn).
func SetAutoGroupSkip(ids []string) error {
	f, err := read()
	if err != nil {
		return err
	}
	var skip []string
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if id != "" && !slices.Contains(skip, id) {
			skip = append(skip, id)
		}
	}
	if slices.Equal(skip, f.AutoGroupSkip) {
		return nil
	}
	f.AutoGroupSkip = skip
	return store(f)
}

// foundFrom is entries with idle's models it lacks, each provider's in
// the Providers order, so a provider on again is back in its place.
func foundFrom(entries, idle []Entry) []Entry {
	have := make(map[string]bool, len(entries))
	for _, e := range entries {
		have[e.ID] = true
	}
	// idle's models entries lacks, in a list of their own only when there
	// are any: most often there are none
	var lack []Entry
	for _, e := range idle {
		if !have[e.ID] {
			lack = append(lack, e)
		}
	}
	idle = lack
	if len(idle) == 0 {
		return entries
	}
	at := map[string]int{}
	for i, p := range All() {
		at[p.ID] = i
	}
	pos := func(e Entry) int {
		if i, ok := at[e.Provider.ID]; ok {
			return i
		}
		return len(at)
	}
	out := append(append(make([]Entry, 0, len(entries)+len(idle)), entries...), idle...)
	slices.SortStableFunc(out, func(a, b Entry) int { return cmp.Compare(pos(a), pos(b)) })
	return out
}

// autoGroups are the models more than one provider serves under the
// same name — however each vendor spells it (see sameModel), or as the
// user said one is the same as another (same: settings' ModelSameAs) — in
// the order the providers were added.
func autoGroups(entries []Entry, same map[string]string) []Group {
	return autoGroupsOf(entries, same, 2)
}

// autoGroupsOf is autoGroups of the models at least that many providers
// serve: 1 makes a group of a model one provider alone serves too
// (AutoGroupsOfOne).
func autoGroupsOf(entries []Entry, same map[string]string, least int) []Group {
	var order []string
	by := map[string][]Entry{}
	for _, e := range entries {
		k := mergeKeyIn(e.Provider.Catalogs(), e.Provider.ID, e.Model, same)
		i := slices.IndexFunc(by[k], func(o Entry) bool { return o.Provider.ID == e.Provider.ID })
		if i < 0 {
			if by[k] == nil {
				order = append(order, k)
			}
			by[k] = append(by[k], e)
		} else if o := by[k][i]; windowless(o.Model) != o.Model && (windowless(e.Model) == e.Model || windowTokens(e.Model) > windowTokens(o.Model)) {
			// a provider that serves the model unsized and at a window
			// (grok-4.7 and grok-4.7@500k) is in the group by the model;
			// one that serves it at windows only, by the longest, at the
			// same price per token (the owner, 11-29: Cursor's
			// gemini-4-neon@300k was in auto/gemini-4-neon over its @1m)
			by[k][i] = e
		}
	}
	var out []Group
	for _, k := range order {
		es := by[k]
		if len(es) < max(least, 1) {
			continue
		}
		// the model's own name: one a user gave it is that provider's alone
		own := func(e Entry) string {
			if e.Default != "" {
				return e.Default
			}
			return e.Name
		}
		g := Group{ID: "auto-" + Slug(k), Name: own(es[0]), Auto: true}
		for _, e := range es {
			g.Members = append(g.Members, e.ID)
			// one merged by the maker's name its vendor left off had a group
			// of its own id before (auto-k3-1-pro, Kimi Code's and Kimi Code
			// China's k3.1-pro): an agent still set to that id is this group
			if was := "auto-" + Slug(sameModel(e.Model)); was != g.ID && !slices.Contains(g.Former, was) &&
				same[e.Provider.ID+"/"+e.Model] == "" && editionTwins[e.Provider.ID+"/"+e.Model] == "" {
				g.Former = append(g.Former, was)
			}
			if g.Name == es[0].Model && own(e) != e.Model {
				g.Name = own(e) // a vendor that names it, over one that only lists its id
			}
		}
		// the name goes with the id agents are given (auto/<Spelled>): the
		// one models.dev gives that spelling, else, where no vendor names
		// it, that spelling itself, not the first provider's (XYenon on
		// Discord: glm-5-3-flash beside auto/glm-5.3-flash). A group the
		// user changed is stored with their name, never this one.
		g.Spelled = spelledIn(g, same)
		if n := catalog.NameOf(g.Spelled); g.Spelled != "" && n != "" {
			g.Name = n
		} else if g.Spelled != "" && g.Name == es[0].Model {
			g.Name = g.Spelled
		}
		out = append(out, g)
	}
	return out
}

// sameModel is a model's name as vendors agree on it: catalog.SameModel,
// which says what it keeps and what it folds.
func sameModel(id string) string { return catalog.SameModel(id) }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

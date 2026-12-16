package provider

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// DeleteGroup removes a group of the user's; one magpie found is hidden,
// to come back with ShowGroup. A group another has in it, or classifies
// with, stays until it is taken out of that one.
func DeleteGroup(id string) error {
	f, err := read()
	if err != nil {
		return err
	}
	if in := GroupsWith(id); len(in) > 0 {
		var names []string
		for _, g := range in {
			names = append(names, g.Name)
		}
		return fmt.Errorf("%s is in %s: take it out first", id, strings.Join(names, ", "))
	}
	for _, g := range groupsIn(providerEntries()) {
		if !g.Hidden && g.ClassifiesWith(GroupPrefix+id) {
			return fmt.Errorf("%s is %s's classifier: choose another first", id, g.Name)
		}
	}
	found := false
	f.Groups = slices.DeleteFunc(f.Groups, func(g Group) bool {
		if g.ID == id {
			found = true
			return true
		}
		return false
	})
	if slices.ContainsFunc(foundGroups(providerEntries()), func(g Group) bool { return g.ID == id }) {
		f.Groups = append(f.Groups, Group{ID: id, Hidden: true})
		found = true
	}
	if !found {
		return fmt.Errorf("no group %q", id)
	}
	if err := store(f); err != nil {
		return err
	}
	groupsGone([]string{id})
	return nil
}

// GroupsGone, when set, is told the ids of the user's groups that were
// removed, once the removal is stored: by DeleteGroup (and so
// DeleteGroups) and by a sync that mirrors another computer's groups.
// groupshare sets it, so a group made later under the same id is not
// taken as the one that was shared or imported (#7883).
var GroupsGone func(ids []string)

func groupsGone(ids []string) {
	if f := GroupsGone; f != nil && len(ids) > 0 {
		f(ids)
	}
}

// DeleteGroups removes several groups at once, as DeleteGroup does each
// (lc on Discord: they could only be removed one at a time). It is all or
// none: refused, before any is removed, when one isn't there or a group
// left holds one as a member or classifier; one held only by another of
// them goes after it.
func DeleteGroups(ids []string) error {
	in := map[string]bool{}
	var left []string
	for _, id := range ids {
		if !in[id] {
			in[id] = true
			left = append(left, id)
		}
	}
	all := groupsIn(providerEntries())
	for _, id := range left {
		if !slices.ContainsFunc(all, func(g Group) bool { return g.ID == id && !g.Hidden }) {
			return fmt.Errorf("no group %q", id)
		}
	}
	removedFound := slices.ContainsFunc(all, func(g Group) bool { return g.Auto && !g.Hidden && in[g.ID] })
	for _, g := range all {
		if g.Hidden || in[g.ID] {
			continue
		}
		for _, id := range left {
			if slices.Contains(g.Members, GroupPrefix+id) {
				return fmt.Errorf("%s is in %s: take it out first", id, g.Name)
			}
			if g.ClassifiesWith(GroupPrefix + id) {
				return fmt.Errorf("%s is %s's classifier: choose another first", id, g.Name)
			}
		}
	}
	for len(left) > 0 {
		var next []string
		var last error
		for _, id := range left {
			if err := DeleteGroup(id); err != nil {
				next, last = append(next, id), err
			}
		}
		if len(next) == len(left) {
			return last
		}
		left = next
	}
	// Removing every group magpie found says the user wants none: a model
	// a provider serves later, or one it lists after a refresh, must not
	// bring a new one back (xwang_sh on X). The removed ones stay recorded;
	// found groups on again (SetAutoGroups) brings them as they were.
	if removedFound && AutoGroupsOn() && !slices.ContainsFunc(groupsIn(providerEntries()), func(g Group) bool { return g.Auto && !g.Hidden }) {
		return SetAutoGroups(false)
	}
	return nil
}

// SwitchGroup switches a group of the user's on or off (Group.Disabled).
// A group magpie found is the catalog's, so it is removed rather than
// switched off; and one that classifies for another stays on, or that
// group's rules would have no one to ask.
func SwitchGroup(id string, on bool) error {
	f, err := read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(f.Groups, func(g Group) bool { return g.ID == id && !g.Hidden })
	if i < 0 {
		if g, ok := groupOf(groupsIn(providerEntries()), id); ok && g.Auto {
			return fmt.Errorf("%s was found by magpie: remove it, or change it to make it yours, to switch it off", g.Name)
		}
		return fmt.Errorf("magpie has no group %q", id)
	}
	if f.Groups[i].Disabled == !on {
		return nil
	}
	if !on {
		for _, o := range f.Groups {
			if !o.Hidden && !o.Disabled && o.ID != id && o.ClassifiesWith(GroupPrefix+id) {
				return fmt.Errorf("%s classifies %s's requests: pick another classifier there first", f.Groups[i].Name, o.Name)
			}
		}
	}
	f.Groups[i].Disabled = !on
	return store(f)
}

// PickGroup sends every request to a Manual group of the user's to its
// member pick from the next request on (#317), as its card's radios do,
// from wherever the user switches it: the tray panel (#2489) too. Nothing
// else of the group changes, and only a Manual group can be switched so.
func PickGroup(id, pick string) error {
	f, err := read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(f.Groups, func(g Group) bool { return g.ID == id && !g.Hidden })
	if i < 0 {
		return fmt.Errorf("magpie has no group %q", id)
	}
	g := &f.Groups[i]
	if g.Routing != Manual {
		return fmt.Errorf("%s doesn't route by hand: its card picks a model only in Manual routing", g.Name)
	}
	if !slices.Contains(g.Members, pick) {
		return fmt.Errorf("%s is not in %s", pick, g.Name)
	}
	if g.Pick == pick {
		return nil
	}
	g.Pick = pick
	return store(f)
}

// DisabledGroup is the group of the user's a model id names ("group/<id>",
// or a model's as GroupFor takes it) when it is switched off.
func DisabledGroup(id string) (Group, bool) {
	gid, ok := GroupIDOf(id)
	if !ok {
		if gid, ok = GroupFor(id); !ok {
			return Group{}, false
		}
		gid = strings.TrimPrefix(gid, GroupPrefix)
	}
	if g, ok := groupOf(sharedGroups(), gid); ok && g.Disabled {
		return cloneGroups([]Group{g})[0], true
	}
	return Group{}, false
}

// RemovedGroups are the found groups the user removed, whether or not
// magpie finds them now: each is a record in providers.json ({"id", "hidden":
// true}) that keeps it removed when two providers serve its model again.
func RemovedGroups() []string {
	var out []string
	for _, g := range storedFile().Groups {
		if g.Hidden {
			out = append(out, g.ID)
		}
	}
	return out
}

// ShowGroup brings back a group magpie found that the user had removed.
func ShowGroup(id string) error {
	f, err := read()
	if err != nil {
		return err
	}
	f.Groups = slices.DeleteFunc(f.Groups, func(g Group) bool { return g.ID == id && g.Hidden })
	return store(f)
}

// RenameGroup gives a group another id, the one agents pick it by
// (group/<id>). A group magpie found becomes the user's under the new id,
// the found one kept removed so it doesn't come back beside it. The
// groups that have it in them, and their rules, name it by the new id.
func RenameGroup(from, to string) error {
	from = strings.ToLower(strings.TrimSpace(from))
	to = strings.ToLower(strings.TrimSpace(to))
	if to == "" || to != GroupSlug(to) {
		return fmt.Errorf("a group's id must be lowercase letters, digits, dots and dashes, not %q", to)
	}
	if to == from {
		return nil
	}
	f, err := read()
	if err != nil {
		return err
	}
	all := groupsIn(providerEntries())
	g, ok := groupOf(all, from)
	if !ok {
		return fmt.Errorf("no group %q", from)
	}
	if slices.ContainsFunc(all, func(o Group) bool { return o.ID == to }) ||
		slices.ContainsFunc(f.Groups, func(o Group) bool { return o.ID == to }) {
		return fmt.Errorf("there is a group %q already", to)
	}
	found := slices.ContainsFunc(foundGroups(providerEntries()), func(o Group) bool { return o.ID == from })
	// what agents' lists know it by before: a found group's auto/<model>
	// too, which the renamed group no longer answers to
	refs := groupRefs(g)
	g.ID, g.Auto, g.Hidden = to, false, false
	g.Former = append(slices.DeleteFunc(slices.Clone(g.Former), func(id string) bool { return id == from || id == to }), from)
	f.Groups = slices.DeleteFunc(f.Groups, func(o Group) bool { return o.ID == from })
	dropFormer(f.Groups, to)
	if found {
		f.Groups = append(f.Groups, Group{ID: from, Hidden: true})
	}
	f.Groups = append(f.Groups, g)
	// renamed, it keeps its place in the order the user put the groups in
	if i := slices.Index(f.GroupOrder, from); i >= 0 {
		f.GroupOrder = slices.Clone(f.GroupOrder)
		f.GroupOrder[i] = to
	}
	old, now := GroupPrefix+from, GroupPrefix+to
	for i := range f.Groups {
		for j, m := range f.Groups[i].Members {
			if m == old {
				f.Groups[i].Members[j] = now
			}
		}
		for j, m := range f.Groups[i].Placed {
			if m == old {
				f.Groups[i].Placed[j] = now
			}
		}
		for j := range f.Groups[i].Rules {
			f.Groups[i].Rules[j].MapUses(func(u string) string {
				if u == old {
					return now
				}
				return u
			})
		}
		if f.Groups[i].Pick == old {
			f.Groups[i].Pick = now
		}
		if f.Groups[i].Review == old {
			f.Groups[i].Review = now
		}
		for j, m := range f.Groups[i].Off {
			if m == old {
				f.Groups[i].Off[j] = now
			}
		}
		f.Groups[i].Weights = renamedWeights(f.Groups[i].Weights, func(m string) string {
			if m == old {
				return now
			}
			return m
		})
		f.Groups[i].EffortMaps = renamedEffortMaps(f.Groups[i].EffortMaps, func(m string) string {
			if m == old {
				return now
			}
			return m
		})
		f.Groups[i].MapClassifiers(func(c string) string {
			if c == old {
				return now
			}
			return c
		})
	}
	if err := store(f); err != nil {
		return err
	}
	return renameGroupPicks(from, refs, now)
}

// groupRefs are the refs an agent's list names g by: group/<id>, and a
// found group's auto/<model> (Group.Ref) besides.
func groupRefs(g Group) []string {
	out := []string{GroupPrefix + g.ID}
	if r := g.Ref(); r != out[0] {
		out = append(out, r)
	}
	return out
}

// GroupRefs are the refs an agent's list names the group id by now:
// group/<id>, and a found group's auto/<model> besides. None for no such
// group.
func GroupRefs(id string) []string {
	g, ok := groupOf(groupsIn(providerEntries()), strings.ToLower(strings.TrimSpace(id)))
	if !ok {
		return nil
	}
	return groupRefs(g)
}

// renameGroupPicks moves what each agent's list says of a group to its new
// id, as renameModelPrefs does a provider's models: picked for an agent
// shown only its picks, taken out, put in an order, sent fast, and the
// names an agent's list is narrowed to (Visible), as Rename does a
// provider's. Left under the old id, a group picked for Pi was off in
// Pi's list after its rename (#2289, eachann1024), the id it was picked
// by no longer in the catalog. old are every ref the lists knew the group
// by (groupRefs): a found group is picked by its auto/<model>, and one
// made the user's under another id was gone from Codex's list
// (@CHENGJIAHEGOXIS on X), picked by a ref nothing answered to.
func renameGroupPicks(from string, old []string, now string) error {
	s := settings.Load()
	moved := false
	was := func(id string) bool { return slices.Contains(old, id) }
	// the hidden and the picked are kept sorted (sortedIDs); an order is
	// the user's own
	for i, m := range []map[string][]string{s.HiddenModels, s.PickedModels, s.OrderedModels, s.FastPicks} {
		for agent, ids := range m {
			if !slices.ContainsFunc(ids, was) {
				continue
			}
			var out []string
			for _, id := range ids {
				if was(id) {
					id = now
				}
				if !slices.Contains(out, id) {
					out = append(out, id)
				}
			}
			if i < 2 {
				out = sortedIDs(out)
			}
			m[agent], moved = out, true
		}
	}
	// and the fallbacks every provider goes on to, as a provider's own
	// fallbacks name it (mapModelRefs)
	if slices.ContainsFunc(s.Fallback, was) {
		var out []string
		for _, id := range s.Fallback {
			if was(id) {
				id = now
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		s.Fallback, moved = out, true
	}
	// a visibility names a group by its id, group/<id> or auto/<model>
	// (Entry.Names), in any case
	to := strings.TrimPrefix(now, GroupPrefix)
	for agent, names := range s.Visible {
		var out []string
		changed := false
		for _, n := range names {
			switch {
			case strings.EqualFold(n, from):
				n, changed = to, true
			case slices.ContainsFunc(old, func(r string) bool { return strings.EqualFold(n, r) }):
				n, changed = now, true
			}
			if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, n) }) {
				out = append(out, n)
			}
		}
		if changed {
			s.Visible[agent], moved = out, true
		}
	}
	// a group that picks a model's reasoning (ModelEffortBy)
	if mapEffortDeciders(&s, func(id string) string {
		if was(id) {
			return now
		}
		return id
	}) {
		moved = true
	}
	if !moved {
		return nil
	}
	if err := settings.Save(s); err != nil {
		return err
	}
	catalog.Touched()
	return nil
}

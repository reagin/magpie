package provider

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// FindGroup looks a group up by its catalog id ("group/<id>") and resolves
// its members; one not ready now is left out.
func FindGroup(id string) (Group, []Member, bool) {
	return GroupFinder()(id)
}

// MembersOf are the members a group that may not be saved yet has now (a
// draft the routing groups page shows, or a saved group as a change to it
// would be), found as a saved one's are (FindGroup): the groups in it from
// those saved, the group itself in place of its saved self.
func MembersOf(g Group) []Member {
	entries := providerEntries()
	all := slices.DeleteFunc(slices.Clone(sharedGroupsIn(entries)), func(x Group) bool { return x.ID == g.ID })
	return membersIn(entries, append(all, cloneGroup(g)), cloneGroup(g))
}

// GroupHasNative says whether the group id has a member found now that
// speaks api natively, kept across requests while the files stay the same
// (keptOf, a minute at most). Pi's Drift asks it of the model an agent is
// set to on every /api/drift poll, and finding the members was ~3.4 MB a
// poll with real accounts, four of five bytes the window allocated a minute.
func GroupHasNative(id string, api Protocol) bool {
	return keptOf("group native "+string(api)+" "+id, func() bool {
		_, ms, ok := GroupFinder()(id)
		if !ok {
			return false
		}
		for _, m := range ms {
			if m.Provider.Native(m.Model) == api {
				return true
			}
		}
		return false
	})
}

// GroupDropsOutputCap says whether a member found now drops the reply
// limit the client named (Provider.DropsOutputCap), kept as
// GroupHasNative's answer is.
func GroupDropsOutputCap(id string) bool {
	return keptOf("group uncapped "+id, func() bool {
		_, ms, ok := GroupFinder()(id)
		if !ok {
			return false
		}
		for _, m := range ms {
			if m.Provider.DropsOutputCap() {
				return true
			}
		}
		return false
	})
}

// GroupHasPlugin says whether a ready member is served by the plugin's
// provider, whatever magpie names it. Like GroupHasNative, the answer is
// kept while the files stay the same, so agent drift polls find no members
// again for each entry.
func GroupHasPlugin(id, pluginID string) bool {
	return keptOf("group plugin "+pluginID+" "+id, func() bool {
		_, ms, ok := GroupFinder()(id)
		if !ok {
			return false
		}
		for _, m := range ms {
			if m.Provider.PluginProvider() == pluginID {
				return true
			}
		}
		return false
	})
}

// GroupFor is the group a model's id without a provider in it names, as
// "group/<id>": the group of that id, else the group of that model however
// a vendor spells it ("grok-4.7" is the group grok-4-7 or auto-grok-4-7).
// A request for the model is the group's then, as it would be for the
// group's own id; failing those, the group whose name it is (groupNamed);
// ok is false when no group has it. An id with a provider
// in it ("a/m") names that provider's model, never a group.
func GroupFor(id string) (string, bool) {
	id = strings.TrimSuffix(strings.TrimSpace(id), "[1m]")
	if id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return groupForIn(Groups(), id)
}

// groupForIn is GroupFor over the groups all, read once for many ids.
func groupForIn(all []Group, id string) (string, bool) {
	k := Slug(sameModel(id))
	for _, gid := range []string{strings.ToLower(id), k, "auto-" + k} {
		if g, ok := groupOf(all, gid); ok {
			return GroupPrefix + g.ID, true
		}
	}
	return groupNamed(all, id)
}

// groupNamed is the group whose name, not its id, the request gave: a
// client the user typed the group's name into (ZCode's own model field)
// asks for it so, and a group renamed keeps its id (MOMO on Discord: "DS
// Flash" was 404 once group set name= gave it that name). The name is
// matched as the id is, by its slug; only one group may have it, and a
// model a provider serves by that id is the provider's, not the group's.
func groupNamed(all []Group, id string) (string, bool) {
	k := Slug(sameModel(id))
	if k == "" {
		return "", false
	}
	var hit *Group
	for i, g := range all {
		if g.Hidden || strings.TrimSpace(g.Name) == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(g.Name), id) || Slug(sameModel(g.Name)) == k {
			if hit != nil {
				return "", false // two groups go by it: neither is meant
			}
			hit = &all[i]
		}
	}
	if hit == nil {
		return "", false
	}
	for _, e := range providerEntries() {
		if e.Model == id || e.ID == id {
			return "", false
		}
	}
	return GroupPrefix + hit.ID, true
}

// GroupFinder is FindGroup for looking up many: every provider's models
// are read once, when the first group is looked up, not again for each.
func GroupFinder() func(id string) (Group, []Member, bool) {
	var (
		entries []Entry
		all     []Group
		find    entryOf
		read    bool
	)
	return func(id string) (Group, []Member, bool) {
		// the mark Claude Code puts on a 1M window rides on the group's
		// id, as it does on a model's: GroupFor takes it off for the
		// gateway, and a ref the gateway routes is a group here too
		gid, ok := GroupIDOf(id)
		if !ok {
			return Group{}, nil, false
		}
		if !read {
			entries, read = providerEntries(), true
			all, find = sharedGroupsIn(entries), heldFrom("entries by", entries, entriesBy)
		}
		if g, ok := routedGroupOf(all, gid); ok && !g.Disabled {
			groupsFound.Add(1)
			g = cloneGroup(g)
			return g, membersFound(entries, find, all, g, disabledNow(), nil), true
		}
		return Group{}, nil, false
	}
}

// groupsFound counts the groups GroupFinder found members for, for a test
// that counts them.
var groupsFound atomic.Int64

// GroupsFound is how many times a group's members were found, for another
// package's test that counts them.
func GroupsFound() int64 { return groupsFound.Load() }

// FindDrawingGroup is FindGroup for a drawing (the gateway's images API):
// a member that is one of its provider's image models, as draws says, is
// the group's even where the provider's picks leave it out (unpicked).
// Picks are of chat models, and an image model is offered to a group
// beside them (jzw690 on X), so a group of image models draws on its
// members without any of them being a model agents are offered.
func FindDrawingGroup(id string, draws func(p Provider, model string) bool) (Group, []Member, bool) {
	return FindGroupAlso(id, draws)
}

// FindGroupAlso is FindGroup with a member also says is the group's kept
// where its provider's picks leave it out: picks are of chat models, so a
// group of models made for another API (images, embeddings, speech,
// video) keeps those of a provider with picks only so (FindDrawingGroup,
// the gateway's media groups).
func FindGroupAlso(id string, also func(p Provider, model string) bool) (Group, []Member, bool) {
	gid, ok := GroupIDOf(id)
	if !ok {
		return Group{}, nil, false
	}
	entries := providerEntries()
	all := sharedGroupsIn(entries)
	if g, ok := routedGroupOf(all, gid); ok && !g.Disabled {
		g = cloneGroup(g)
		return g, membersFound(entries, heldFrom("entries by", entries, entriesBy), all, g, disabledNow(), also), true
	}
	return Group{}, nil, false
}

// groupOf is the group of an id among all, unless it was removed.
// GroupRoutedAt is when the user last changed group id's routing
// (Group.RoutedAt); the zero time when never, or no such group. It reads
// the groups held for the catalog, no copy made: the gateway asks it once
// a request to a group.
func GroupRoutedAt(id string) time.Time {
	for _, g := range sharedGroups() {
		if g.ID == id && !g.Hidden {
			return g.RoutedAt
		}
	}
	return time.Time{}
}

func groupOf(all []Group, id string) (Group, bool) {
	for _, g := range all {
		if g.ID == id && !g.Hidden {
			return g, true
		}
	}
	return Group{}, false
}

// routedGroupOf is the group a request for group/<id> goes to: the group
// of that id, or else the one renamed from it (Former), so an agent or a
// script still on the old id keeps working after a rename. A group of
// that id, switched off too, holds the id; one magpie found that is
// removed (Hidden, as a rename leaves a found group's old id) does not.
func routedGroupOf(all []Group, id string) (Group, bool) {
	if g, ok := groupOf(all, id); ok {
		return g, true
	}
	for _, g := range all {
		if !g.Hidden && slices.Contains(g.Former, id) {
			return g, true
		}
	}
	return Group{}, false
}

// dropFormer takes id out of every group's Former: a group took it for
// its own, and group/<id> is that group's now.
func dropFormer(gs []Group, id string) {
	for i := range gs {
		if slices.Contains(gs[i].Former, id) {
			gs[i].Former = slices.DeleteFunc(slices.Clone(gs[i].Former), func(x string) bool { return x == id })
		}
	}
}

// membersIn are a group's models, ready now, in its order: a group in it
// gives its own there, as deep as they go. A model met again is left
// where it was first — the same model at another effort is another
// member — and a group that would be in itself is cut there. A manual
// group has only the member picked (see Manual), however deep.
func membersIn(entries []Entry, all []Group, g Group) []Member {
	return membersOff(entries, all, g, disabledNow())
}

// membersOff is membersIn less the models off reports.
func membersOff(entries []Entry, all []Group, g Group, off func(pid, model string) bool) []Member {
	return membersFound(entries, entriesBy(entries), all, g, off, nil)
}

// membersFound is membersOff with entries' index made already: GroupFinder
// looks up every group in one list, and indexing it again for each was
// most of what the Providers page spent on groups. A model also says is
// the group's whatever p's picks are (FindDrawingGroup); nil for none.
func membersFound(entries []Entry, find entryOf, all []Group, g Group, off func(pid, model string) bool, also func(p Provider, model string) bool) []Member {
	// made at the group's own count: a Member is large, and growing out
	// by append was 9 MB of what forty polls of the Providers page
	// allocated with real accounts. A group in it can add more.
	n := len(g.Members)
	if g.Routing == Manual {
		n = 1
	}
	out := make([]Member, 0, n)
	seen := make(map[string]int, n) // where in out
	at := 0
	// the models Codex's accounts offer Ultrafast on, read only for a
	// group sent Ultrafast (MemberSpeed) and once however many it has
	var ultra map[string]bool
	read := false
	ultraOf := func() map[string]bool {
		if !read {
			ultra, read = UltraModels(), true
		}
		return ultra
	}
	var walk func(g Group, path []string, via []Group, in []string, redact string)
	walk = func(g Group, path []string, via []Group, in []string, redact string) {
		redact = RedactWith(redact, g.Redact)
		for _, id := range g.routes() {
			if gid, ok := strings.CutPrefix(id, GroupPrefix); ok {
				sub, ok := groupOf(all, gid)
				if !ok || sub.Disabled || slices.Contains(in, gid) || len(via) >= maxNest {
					continue // gone, switched off, a loop, or deeper than anyone nests
				}
				// its own copy: all may be the groups held (sharedGroupsIn),
				// and a member's Via and EffortMap are its caller's
				sub = cloneGroup(sub).Within(g)
				walk(sub, append(slices.Clone(path), id), append(slices.Clone(via), sub.Live()), append(slices.Clone(in), gid), redact)
				continue
			}
			model, effort := memberEffortIn(entries, id)
			var p Provider
			var m, entryID string
			var ok bool
			if pid, mod, hasSlash := strings.Cut(model, "/"); hasSlash {
				if j := find(pid, mod); j >= 0 && entries[j].ID == model {
					e := &entries[j]
					p, m, entryID, ok = *e.Provider, e.Model, e.ID, true
				}
			}
			if !ok {
				p, m, ok = resolveAlso(entries, model, also)
			}
			if ok && unpicked(find, p, m) {
				m = listedSpelling(entries, p.ID, m)
				entryID = ""
			}
			if !ok || unpicked(find, p, m) && (also == nil || !also(p, m)) {
				continue // none serves it, or the user unchecked it (#3911)
			}
			if also == nil && makesOnlyIn(entries, find, p, m) != "" {
				continue // an image or video model: no chat goes to it (Sun QAQ on Discord)
			}
			// on one account of its own (EastonXvii on X): the same model
			// on another account is another member, asked in its own place
			_, acct := MemberAccount(id)
			if acct != "" {
				acct = p.ID + "/" + acct
			}
			if entryID == "" {
				entryID = p.ID + "/" + m
			}
			key := entryID
			if effort != "" {
				key = WithMemberEffort(key, effort)
			}
			if acct != "" {
				key = WithMemberAccount(key, acct)
			}
			var here []string
			if len(path) == 0 {
				here = []string{id}
			} else {
				here = append(slices.Clone(path), id)
			}
			fixed, levels := MemberLevels(effort)
			fast, ultrafast := g.MemberSpeed(id, p, m, ultraOf)
			mem := Member{ID: here[0], Path: here, Via: via, Redact: redact, Provider: p, Model: m, Effort: fixed, Levels: levels, Fast: fast, Ultra: ultrafast, Account: acct, At: at}
			if fixed == "" && levels == nil {
				mem.EffortMap = g.MemberEffortMap(id)
			}
			at++
			if i, ok := seen[key]; ok {
				// asked once, where it was met first; a rule naming this
				// group still finds it here (#2361)
				out[i].Also = append(out[i].Also, mem)
				continue
			}
			if off(p.ID, m) {
				continue // the user turned it off (#1867): a group never reaches it
			}
			seen[key] = len(out)
			out = append(out, mem)
		}
	}
	walk(g, nil, nil, []string{g.ID}, "")
	if len(out) == 0 {
		return nil // none, as before it was made at its size
	}
	return out
}

// resolveAlso resolves a group member that a media route says belongs to p
// even though Select none keeps p out of resolveIn: its own id still serves
// the embedding, rerank, speech, transcription, image or video model. also
// is the route's check for that kind, and a chat group passes nil, so Select
// none still stays out of chat groups.
func resolveAlso(entries []Entry, id string, also func(p Provider, model string) bool) (Provider, string, bool) {
	if p, model, ok := resolveIn(entries, id); ok || also == nil {
		return p, model, ok
	}
	pid, model, ok := strings.Cut(id, "/")
	if !ok {
		return Provider{}, "", false
	}
	p := lookIn(sharedAll(), pid)
	if p == nil || !p.On() || !also(*p, model) {
		return Provider{}, "", false
	}
	return p.clone(), model, true
}

// unpicked reports whether p's model m is one the user unchecked in p's
// model list since a group took it (timonwong, #3911): p has picks and
// its served models (entries, as find has them) lack m. resolveIn takes
// any "provider/model" of a provider that is on, so that a request can
// name a model its list lacks; a group's member is the user's pick of a
// model they now said not to serve, and the Routing page strikes it.
// A provider with no picks still routes a model its list lacks (#2642),
// and a decision model, never in the catalog, is still a decision
// group's.
func unpicked(find entryOf, p Provider, m string) bool {
	if len(p.Models) == 0 || find(p.ID, m) >= 0 || p.DecidesModel(m) {
		return false
	}
	// an id a plugin's model was listed by before is that model's
	// (plugin_former.go)
	now := p.nowListedAs(m)
	return now == m || find(p.ID, now) < 0
}

// listedSpelling is provider pid's model m as its list spells it, where
// the two differ only in case (DeepSeek-V4-Pro for deepseek-v4-pro), else
// m. A member saved in another case than the provider lists its model by
// (a model typed in, a list fetched again in the vendor's own case) was
// taken for one the user unticked, and a group of only such members
// left every agent's picker with no word of why (@CHENGJIAHEGOXIS on X).
// Asked only once the exact one is missing.
func listedSpelling(entries []Entry, pid, m string) string {
	for i := range entries {
		if e := &entries[i]; e.Provider.ID == pid && e.Model != m && strings.EqualFold(e.Model, m) {
			return e.Model
		}
	}
	return m
}

// ResolveRoute is Resolve for a model a route names, a routing group's
// member or a provider's fallback, as routing reaches it: not one the
// user unchecked (unpicked). A request naming the model itself goes by
// Resolve, which still takes it.
func ResolveRoute(id string) (Provider, string, bool) {
	entries := providerEntries()
	p, m, ok := resolveIn(entries, ThroughSelf(strings.TrimSuffix(strings.TrimSpace(id), "[1m]")))
	// one pass for the one model, not a map of every entry (entriesBy):
	// a request asks it for each fallback it may go to
	find := func(pid, model string) int {
		for i := range entries {
			if entries[i].Provider.ID == pid && entries[i].Model == model {
				return i
			}
		}
		return -1
	}
	if ok && unpicked(find, p, m) {
		m = listedSpelling(entries, p.ID, m)
	}
	if !ok || unpicked(find, p, m) {
		return Provider{}, "", false
	}
	return p, m, true
}

// Unpicked reports whether id, "provider/model", names a model the user
// has since unchecked in that provider's list (unpicked), and which
// provider: Resolve still takes it, so an agent left on it goes on asking
// the vendor for the old model, while the user picked the provider's
// others (JNDliuliuM on X: Codex CLI still on it after a restart).
func Unpicked(id string) (pid string, ok bool) {
	entries := providerEntries()
	p, m, found := resolveIn(entries, ThroughSelf(strings.TrimSuffix(strings.TrimSpace(id), "[1m]")))
	if !found {
		return "", false
	}
	find := func(pid, model string) int {
		for i := range entries {
			if entries[i].Provider.ID == pid && entries[i].Model == model {
				return i
			}
		}
		return -1
	}
	if !unpicked(find, p, m) {
		return "", false
	}
	return p.ID, true
}

// Unticked reports whether id, a model as a request names it
// ("provider/model" or a bare id), is one its provider lists and the user
// left unticked in that provider's model list, and which provider and
// model: the provider has picks (Models), its list has the model, and the
// catalog doesn't serve it (unpicked). The gateway refuses such a request
// on every route that holds a conversation, as it leaves the model out of
// groups and fallbacks (ResolveRoute). JackyFill on X: a Claude account
// with four models ticked, a remote magpie shown those four, and a request
// from Claude Code for a fifth was sent to the account all the same.
//
// Not unticked: a routing group; a provider with no picks, whose list is
// the vendor's (Best in family and Free only are filters, not the user's
// boxes, and a request may name a model they leave out); a model the
// provider's list doesn't have, which the user never had a box for
// (#2642); a decision model; and one of another kind than chat (an image,
// video, embedding, speech or transcription model), whose picks are kept
// apart from the chat models'.
func Unticked(id string) (Provider, string, bool) {
	id = ThroughSelf(strings.TrimSuffix(strings.TrimSpace(id), "[1m]"))
	if id == "" || IsGroupRef(id) {
		return Provider{}, "", false
	}
	if _, ok := GroupFor(id); ok {
		return Provider{}, "", false
	}
	entries := providerEntries()
	p, m, ok := resolveIn(entries, id)
	if !ok || len(p.Models) == 0 {
		return Provider{}, "", false
	}
	find := func(pid, model string) int {
		for i := range entries {
			if entries[i].Provider.ID == pid && entries[i].Model == model {
				return i
			}
		}
		return -1
	}
	if unpicked(find, p, m) {
		m = listedSpelling(entries, p.ID, m)
	}
	if !unpicked(find, p, m) {
		return Provider{}, "", false
	}
	if !slices.ContainsFunc(p.Available(), func(l catalog.Model) bool { return strings.EqualFold(l.ID, m) }) {
		return Provider{}, "", false // no box for it in the editor
	}
	if p.ModelKind(m) != "" || MakesOnly(p, m, nil) != "" {
		return Provider{}, "", false // picked apart from the chat models
	}
	return p, m, true
}

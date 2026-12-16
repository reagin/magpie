package provider

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// NoteLongest is how many characters a group's note keeps.
const NoteLongest = 200

// CleanNote is a group's note as stored: one line, its spaces and line
// breaks run together, at most NoteLongest characters.
func CleanNote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > NoteLongest {
		s = strings.TrimSpace(string(r[:NoteLongest]))
	}
	return s
}

// SaveGroup adds or replaces a group of the user's. Changing one magpie
// found makes it the user's.
func SaveGroup(g Group) error { return saveGroup(g, false) }

// saveGroup is SaveGroup; whole is a caller that sends every field of the
// group (RestoreGroup's version), so what it leaves unset is unset: no
// masking word follows Settings, no Keys binds it to no gateway key and
// no Placed keeps its members' own order, rather than each kept from the
// group saved.
func saveGroup(g Group, whole bool) error {
	f, err := read()
	if err != nil {
		return err
	}
	if g, err = cleanGroup(g, f, whole); err != nil {
		return err
	}
	g.Disabled = false
	dropFormer(f.Groups, g.ID)
	for i := range f.Groups {
		if f.Groups[i].ID == g.ID {
			g.Disabled = f.Groups[i].Disabled && !f.Groups[i].Hidden
			if g.RoutedAt = f.Groups[i].RoutedAt; g.Routing != f.Groups[i].Routing {
				g.RoutedAt = time.Now().UTC()
			}
			f.Groups[i] = g
			return store(f)
		}
	}
	f.Groups = append(f.Groups, g)
	return store(f)
}

// CheckGroup is g as SaveGroup would keep it, or the error SaveGroup
// would give, with nothing saved: a group drafted from the user's words
// (groupdraft.go) is checked by the rules a saved one is, before the
// user is shown it.
func CheckGroup(g Group) (Group, error) {
	f, err := read()
	if err != nil {
		return Group{}, err
	}
	return cleanGroup(g, f, false)
}

// cleanGroup is g as it is kept beside f's groups: its lists cleaned, its
// members, rules and classifier checked. f is read, not changed. whole
// is saveGroup's: nothing g leaves unset is filled in from f's.
func cleanGroup(g Group, f file, whole bool) (Group, error) {
	g = g.own() // cleaned below in place: the caller's lists stay as they were
	g.canonicalRefs()
	g.ID = strings.ToLower(strings.TrimSpace(g.ID))
	g.Name = strings.TrimSpace(g.Name)
	if g.ID == "" {
		g.ID = GroupSlug(g.Name)
	}
	if g.ID == "" || g.ID != GroupSlug(g.ID) {
		return Group{}, fmt.Errorf("a group's id must be lowercase letters, digits, dots and dashes, not %q", g.ID)
	}
	if g.Name == "" {
		g.Name = g.ID
	}
	g.Note = CleanNote(g.Note)
	g.FirstToken = max(g.FirstToken, FirstTokenWait)
	if g.Sink {
		g.NoSink = false
	}
	if g.Patience < 0 {
		g.Patience = PatienceOff
	}
	g.Patience = min(g.Patience, PatienceLongest)
	if g.Context < 0 {
		g.Context = ContextSmallest
	}
	g.Compact = max(g.Compact, 0)
	g.Output = max(g.Output, 0)
	// the members it names and its patterns, without what the patterns
	// matched when it was read: those are found again below, and stored
	// never
	members, match := ownMembers(g)
	g.Members, g.Matched = cleanList(members), nil
	var err error
	if g.Match, err = CleanPatterns(match); err != nil {
		return Group{}, err
	}
	if len(g.Members) == 0 && len(g.Match) == 0 {
		return Group{}, errors.New("a group needs a model in it, or a pattern its models match")
	}
	entries := providerEntries()
	// checked with what its patterns match now, so that a rule, a pick, a
	// fast or an off member may name one of those
	named := len(g.Members)
	g.Members = append(g.Members, matchesIn(entries, g)...)
	if err := cleanFast(entries, &g); err != nil {
		return Group{}, err
	}
	if err := checkMemberAccounts(g.Members, wasMembers(f.Groups, g.ID)); err != nil {
		return Group{}, err
	}
	for i, m := range g.Members {
		if model, effort := memberEffortIn(entries, m); effort != "" && IsGroupRef(model) {
			return Group{}, fmt.Errorf("%s is a group: its models reason as it says, so it takes no effort of its own (:%s)", model, effort)
		}
		g.Members[i] = cleanMember(entries, m)
	}
	own := cleanList(g.Members[:named])
	g.Members = append(slices.Clone(own), slices.DeleteFunc(cleanList(g.Members[named:]), func(m string) bool { return slices.Contains(own, m) })...)
	// the order the user put them in, a pattern's members among them: as
	// the caller sends it (the Routing page's editor), or as it was. The
	// models named go in the order the caller names them, so one added
	// to a group as read (models+=, the TUI) goes after those named
	before := g.Placed
	if len(before) == 0 && !whole {
		if i := slices.IndexFunc(f.Groups, func(x Group) bool { return x.ID == g.ID }); i >= 0 {
			before = f.Groups[i].Placed
		}
	}
	key := func(m string) string {
		id, _ := memberFastIn(entries, strings.TrimSpace(m))
		return cleanMember(entries, id)
	}
	if g.Placed = placedOver(g.Members, mapEach(before, key), mapEach(members, key)); g.Placed != nil {
		own = slices.DeleteFunc(slices.Clone(g.Placed), func(m string) bool { return !slices.Contains(own, m) })
	}
	var off []string
	for _, m := range cleanList(g.Off) {
		if m = cleanMember(entries, m); slices.Contains(g.Members, m) && !slices.Contains(off, m) {
			off = append(off, m)
		}
	}
	g.Off = off
	if err := cleanWeights(entries, &g); err != nil {
		return Group{}, err
	}
	if err := cleanEffortMaps(entries, &g); err != nil {
		return Group{}, err
	}
	var was, keysWas, formerWas []string
	var redactWas string
	if i := slices.IndexFunc(f.Groups, func(x Group) bool { return x.ID == g.ID }); i >= 0 {
		was, keysWas, formerWas, redactWas = f.Groups[i].Accounts, f.Groups[i].Keys, f.Groups[i].Former, f.Groups[i].Redact
	}
	switch g.Redact {
	case "":
		if !whole {
			g.Redact = redactWas // a caller that doesn't know of it
		}
	case RedactOn, RedactOff:
	default:
		g.Redact = "" // RedactFollow, or a word it doesn't know
	}
	if g.Former == nil {
		g.Former = slices.Clone(formerWas) // a caller that doesn't know of them
	}
	g.Former = slices.DeleteFunc(cleanList(g.Former), func(id string) bool { return id == g.ID })
	if g.Keys == nil && !whole {
		g.Keys = slices.Clone(keysWas) // a caller that doesn't know of them
	} else if g.Keys, err = cleanGroupKeys(g.Keys); err != nil {
		return Group{}, err
	}
	if g.Accounts, err = cleanGroupAccounts(g.Accounts, was); err != nil {
		return Group{}, err
	}
	if g.Routing != Manual && len(g.Members) > 0 && len(g.Off) == len(g.Members) {
		return Group{}, fmt.Errorf("every model in %s is switched off: switch one on, or it has nothing to send to", g.Name)
	}
	for i := range g.Rules {
		g.Rules[i].MapUses(func(u string) string { return cleanMember(entries, strings.TrimSpace(u)) })
	}
	if err := groupsInGroup(g, groupsIn(entries)); err != nil {
		return Group{}, err
	}
	// decision models make a group of their own, asked at /v1/systemone,
	// never one with models that hold conversations (decide_group.go)
	if err := cleanDecisionGroup(&g, groupsIn(entries)); err != nil {
		return Group{}, err
	}
	if !GroupRouting(g.Routing) {
		g.Routing = ""
	}
	if !slices.Contains(Affinities, g.Affinity) {
		g.Affinity = ""
	}
	if g.Affinity != AffinityStrict {
		g.NoReroute = false
	}
	if g.Pick = strings.TrimPrefix(strings.TrimSpace(g.Pick), "magpie/"); g.Pick != "" {
		g.Pick = cleanMember(entries, g.Pick)
	}
	if !slices.Contains(g.Members, g.Pick) {
		g.Pick = "" // taken out of the group: its first, when manual
	}
	if g.Routing == Manual && g.Pick == "" && len(g.Members) > 0 {
		g.Pick = g.Members[0]
	}
	if g.Review = strings.TrimPrefix(strings.TrimSpace(g.Review), "magpie/"); g.Review != "" {
		g.Review = cleanMember(entries, g.Review)
	}
	if !slices.Contains(g.Members, g.Review) || len(g.Members) < 2 {
		g.Review = "" // taken out of the group, or nobody left for it to review
	}
	rules, err := cleanRules(g.Rules, g.Members)
	if err != nil {
		return Group{}, err
	}
	g.Rules = rules
	if g.Levels, err = CleanLevels(g.Levels); err != nil {
		return Group{}, err
	}
	g.MapClassifiers(cleanClassifier)
	g.Effort = strings.ToLower(strings.TrimSpace(g.Effort))
	intents := slices.ContainsFunc(g.Rules, func(r Rule) bool { return r.Intent != "" })
	switch {
	case g.Effort != "" && g.Effort != EffortAuto:
		return Group{}, fmt.Errorf("a group's effort is %q or left to the agent, not %q", EffortAuto, g.Effort)
	case g.ClassifiesWith(GroupPrefix + g.ID):
		return Group{}, fmt.Errorf("%s can't be its own classifier: asking it would ask it again", g.Name)
	case intents && g.Classifier == "":
		return Group{}, errors.New("a rule with an intent needs the group's classifier: the model that tells which intent a message is")
	case g.Effort == EffortAuto && g.Classifier == "":
		return Group{}, errors.New("effort picked per turn needs the group's classifier: the model that rates how hard a turn is")
	case !intents && g.Effort == "":
		g.SetClassifiers(nil) // nothing to ask them
	}
	kept := wasClassifiers(f.Groups, g.ID)
	for _, cl := range g.Classifiers() {
		if slices.Contains(kept, cl) {
			continue
		}
		if err := classifierWhy(cl); err != nil {
			return Group{}, err
		}
	}
	g.ClassifyPrompt = strings.TrimSpace(g.ClassifyPrompt)
	if n := utf8.RuneCountInString(g.ClassifyPrompt); n > MaxClassifyPrompt {
		return Group{}, fmt.Errorf("a group's classifier prompt is at most %d characters, not %d", MaxClassifyPrompt, n)
	}
	if g.IntentSure != nil && !(*g.IntentSure >= 0 && *g.IntentSure <= 1) { // NaN too
		return Group{}, fmt.Errorf("a group's intent sure is from 0 to 1, not %g", *g.IntentSure)
	}
	g.Template = followsAfter(g, own, f.Groups, entries)
	g.Auto, g.Hidden = false, false
	g.Members = own // what the patterns match is found again as it is read
	// a found group changed keeps following its model: what magpie had
	// found in it is seen, so a model taken out stays out and one a new
	// provider serves joins it (joined)
	g.Seen = nil
	if strings.HasPrefix(g.ID, "auto-") {
		var was []string
		if i := slices.IndexFunc(f.Groups, func(x Group) bool { return x.ID == g.ID }); i >= 0 {
			was = f.Groups[i].Seen
		}
		g.Seen = seenIn(g.ID, was, own, entries)
	}
	return g, nil
}

// cleanGroupAccounts is a group's account list as kept: each entry
// "<provider>/<account>", resolved as a gateway key's are (ResolveAccount)
// — an account by its stable id or the name it is shown by, a key by its
// fingerprint — trimmed, each once, in the order given. One the group
// held already and its provider has no more (an account signed out, a key
// rotated) is kept as it was, matching nothing, so the group stays held
// rather than let off to every account; a new one must be one magpie has.
// cleanGroupKeys is a group's Keys trimmed, each once: nil for none.
func cleanGroupKeys(in []string) ([]string, error) {
	var out []string
	for _, k := range in {
		if k = strings.TrimSpace(k); k == "" || slices.Contains(out, k) {
			continue
		}
		if len(k) > 200 {
			return nil, errors.New("a group's gateway key is its id, at most 200 characters")
		}
		out = append(out, k)
	}
	if len(out) > 500 {
		return nil, errors.New("a group can be bound to at most 500 gateway keys")
	}
	return out, nil
}

func cleanGroupAccounts(in, was []string) ([]string, error) {
	var out []string
	for _, a := range in {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		pid, ref, ok := strings.Cut(a, "/")
		if !ok || pid == "" || ref == "" {
			return nil, errors.New("a group's account is <provider>/<account> or <provider>/<key id>, like codex/me@example.com: " + a)
		}
		if len(a) > 300 {
			return nil, errors.New("a group's account is at most 300 characters")
		}
		kept, err := ResolveAccount(pid, ref)
		if err != nil {
			if !slices.ContainsFunc(was, func(w string) bool { return strings.EqualFold(strings.TrimSpace(w), a) }) {
				return nil, err
			}
			kept = a
		}
		if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, kept) }) {
			out = append(out, kept)
		}
	}
	if len(out) > 500 {
		return nil, errors.New("a group can list at most 500 accounts")
	}
	return out, nil
}

// groupsInGroup checks the groups a group has in it: each one magpie has,
// and none that has the group in it, however deep — the group would be
// in itself, and a request to it would go round for ever.
func groupsInGroup(g Group, all []Group) error {
	for _, id := range g.Members {
		gid, ok := strings.CutPrefix(id, GroupPrefix)
		if !ok {
			continue
		}
		if gid == g.ID {
			return fmt.Errorf("%s can't be in itself", g.Name)
		}
		sub, ok := groupOf(all, gid)
		if !ok {
			return fmt.Errorf("magpie has no group %q to put in %s", gid, g.Name)
		}
		if way := wayTo(all, sub, g.ID, nil); way != nil {
			return fmt.Errorf("%s can't be in %s: %s is in it already (%s), so %s would be in itself",
				sub.Name, g.Name, g.Name, strings.Join(append(append([]string{sub.ID}, way...), g.ID), " ⊃ "), g.Name)
		}
		if d := depthOf(all, sub, nil); d+1 > maxNest {
			return fmt.Errorf("%s has groups in it %d deep; a group in a group goes at most %d deep", sub.Name, d, maxNest)
		}
	}
	return nil
}

// wayTo is the groups from g down to the group id, when g has it in it
// however deep (its first step first, the id itself left out); nil when
// it hasn't.
func wayTo(all []Group, g Group, id string, in []string) []string {
	for _, m := range g.Members {
		gid, ok := strings.CutPrefix(m, GroupPrefix)
		if !ok || slices.Contains(in, gid) {
			continue
		}
		if gid == id {
			return []string{}
		}
		if sub, ok := groupOf(all, gid); ok {
			if way := wayTo(all, sub, id, append(slices.Clone(in), g.ID)); way != nil {
				return append([]string{gid}, way...)
			}
		}
	}
	return nil
}

// depthOf is how deep the groups in g go: 0 when it has none.
func depthOf(all []Group, g Group, in []string) int {
	d := 0
	for _, m := range g.Members {
		gid, ok := strings.CutPrefix(m, GroupPrefix)
		if !ok || slices.Contains(in, gid) {
			continue
		}
		if sub, ok := groupOf(all, gid); ok {
			d = max(d, 1+depthOf(all, sub, append(slices.Clone(in), g.ID)))
		}
	}
	return d
}

// GroupsWith are the groups that have the group id in them as a member.
func GroupsWith(id string) []Group {
	var out []Group
	for _, g := range groupsIn(providerEntries()) {
		if !g.Hidden && slices.Contains(g.Members, GroupPrefix+id) {
			out = append(out, g)
		}
	}
	return out
}

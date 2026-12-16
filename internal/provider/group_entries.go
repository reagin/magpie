package provider

import (
	"slices"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// groupEntries are the catalog's groups: each with a member ready, named
// as the user named it, answering for its first member when an agent asks
// what the model can do, and reasoning when any member does — a member
// that doesn't think doesn't take reasoning from the others, as a
// text-only member doesn't take images (#756) — offering the reasoning
// levels the members have in common, as before, but for those fixed at
// an effort of their own, which take whatever the agent asks, and those
// whose levels nothing magpie reads knows (levelsUnknown), which are
// sent it as asked, those that think with no levels to pick from,
// which are sent it as asked up to high (the gateway's fitFor), and those
// known not to think, which are sent no reasoning ask (Quiet). With
// every member fixed, the group offers the levels they are fixed at, so
// that an agent still asks it to reason. A group that names its own
// levels (Group.Levels) offers those, and so does a group in it for its
// models. Held while a request holds the catalog (heldFrom).
func groupEntries(entries []Entry) []Entry {
	return heldFrom("group entries", entries, buildGroupEntries)
}

// entryOf is where in entries the last entry of provider pid's model is,
// -1 when none is.
type entryOf func(pid, model string) int

// entriesBy is entryOf for entries, looked up in a map built once rather
// than by a pass over every entry for each member of each group.
func entriesBy(entries []Entry) entryOf {
	at := make(map[[2]string]int, len(entries))
	for i := range entries {
		at[[2]string{entries[i].Provider.ID, entries[i].Model}] = i
	}
	return func(pid, model string) int {
		if i, ok := at[[2]string{pid, model}]; ok {
			return i
		}
		return -1
	}
}

// groupSharedKimi gives a group what the providers' lists say of a model
// (AlwaysThinks, DynamicTools, DefaultEffort) when every member's entry
// says the same: a group of Kimi Code's models keeps always_thinking and
// dynamically_loaded_tools in Kimi Code (jiabubu on Discord: one Kimi
// model put in a group to list it first lost both). One member without it,
// or one magpie has no entry for, and the group has none: Kimi Code would
// send a member that can't the request shaped for one that can
func groupSharedKimi(e *Entry, ms []Member, entries []Entry, find entryOf) {
	for i, m := range ms {
		j := find(m.Provider.ID, m.Model)
		if j < 0 {
			e.AlwaysThinks, e.DynamicTools, e.DefaultEffort = false, false, ""
			return
		}
		x := &entries[j]
		if i == 0 {
			e.AlwaysThinks, e.DynamicTools, e.DefaultEffort = x.AlwaysThinks, x.DynamicTools, x.DefaultEffort
			continue
		}
		e.AlwaysThinks = e.AlwaysThinks && x.AlwaysThinks
		e.DynamicTools = e.DynamicTools && x.DynamicTools
		if e.DefaultEffort != x.DefaultEffort {
			e.DefaultEffort = ""
		}
	}
}

func buildGroupEntries(entries []Entry) []Entry {
	var out []Entry
	all := groupsIn(entries)
	find := entriesBy(entries)
	off := disabledNow()
	var makers []string
	makersReady := false
	var knownGlobal map[string]bool
	isLevelsUnknown := func(x *Entry) bool {
		if len(x.Efforts) > 0 || x.Provider.Account != nil && x.Provider.Account.models != nil {
			return false
		}
		if _, ok := catalog.ListedBy(x.Provider.Catalogs(), x.Model); ok {
			return false
		}
		if known, ok := knownGlobal[x.Model]; ok {
			return !known
		}
		if !makersReady {
			makers = makerCatalogs()
			makersReady = true
		}
		_, listed := catalog.ListedBy(makers, x.Model)
		known := listed || catalog.Knows(x.Model)
		if knownGlobal == nil {
			knownGlobal = make(map[string]bool)
		}
		knownGlobal[x.Model] = known
		return !known
	}
	for _, g := range all {
		if g.Hidden || g.Disabled {
			continue
		}
		ms := membersFound(entries, find, all, g, off, nil)
		if len(ms) == 0 || DecisionGroup(ms) {
			continue // a decision group answers System One, no agent's conversation
		}
		e := Entry{ID: g.Ref(), Model: ms[0].Model, Name: g.Name, Provider: &ms[0].Provider, Group: g.ID, Named: !g.Auto}
		var fixed []string // the efforts members are fixed at
		levelled := false  // a member that follows the agent's effort was met
		// Codex's ultra (max, with Codex handing parts of the task to agents
		// of its own) is a level of OpenAI's models that offer it (a ChatGPT
		// account's, or one served elsewhere: OffersUltra); a group with one
		// of them in it, every member at max, offers it too, and the
		// gateway sends max to the members that have no ultra
		ultra := false
		// Codex's Persistent mode (持续模式: keep working on a long task)
		// is a level of the models whose vendor lists it, GPT-6.3 Astra on
		// a ChatGPT account; a group with one in it offers it too, as it
		// does Ultra, and the gateway sends the members that have none
		// their top level (persistentFor). Left to the members' common
		// levels, an auto group of a ChatGPT account's and Copilot's
		// gpt-6.3-astra had no Persistent in Codex (YUZZ, caowuli on
		// Discord)
		persistent := false
		chatgpt := false // a ChatGPT account answers for a member
		for i, m := range ms {
			chatgpt = chatgpt || m.Provider.Account != nil && m.Provider.Account.Agent == "codex"
			if !slices.ContainsFunc(ms[:i], func(o Member) bool { return o.Provider.ID == m.Provider.ID }) {
				e.Icons = append(e.Icons, m.Provider.Icon) // each provider once, "" for one without
			}
			var efforts []string
			images, thinks, ctx, output := false, false, 0, 0
			var imageInput *bool
			// the kinds of input and output the member's source listed
			// (video, audio and pdf beside image, #1595)
			var inputs, outputs []string
			unknown, reasonless, typed := false, false, false
			if j := find(m.Provider.ID, m.Model); j >= 0 {
				x := &entries[j]
				efforts, images, thinks, ctx, output, imageInput = x.Efforts, x.Images, x.Reasoning, x.Context, x.Output, x.ImageInput
				inputs, outputs = x.Inputs, x.Outputs
				typed = x.WindowSet
				unknown, reasonless = isLevelsUnknown(x), x.Reasonless
			}
			// it reasons when a member does: the gateway sends the
			// effort to the members that take it, and a member known not
			// to think is sent none of it, as a text-only member is sent
			// no image (#756's rule for images, applied to reasoning).
			// One that doesn't think is no reason to tell the agent the
			// group can't, nor does it take the others' levels away
			// (below)
			e.Reasoning = e.Reasoning || thinks
			// the reply agents are told is the longest a member gives: the
			// gateway asks each member for no more than its own
			// (withMaxOutput), so the members that write long replies aren't
			// cut at the shortest one's (ARNO on Discord: a group's
			// maxTokens was its smallest member's, and agents' replies were
			// "truncated before completion")
			if output > e.Output {
				e.Output = output
			}
			// it takes images when a member does: the gateway sends a
			// request with an image to the members that see it, and the
			// rest are given it described or without it (#756: an auto
			// group of DeepSeek V4.1 Flash with a text-only member in it
			// turned every image away, though its other members see)
			e.Images = e.Images || images
			// and every other kind a member takes or gives, a video among
			// them: the gateway sends a request with a video only to the
			// members that take one (videoInput in the gateway), as it does
			// an image. Left nil, Modalities fell back to text and image,
			// and a group of MiniMax M3.1 Flash, which takes video, was
			// listed as not taking it (#2898, #6135)
			e.Inputs = unionKinds(e.Inputs, inputs)
			e.Outputs = unionKinds(e.Outputs, outputs)
			// the window agents are told is the largest a member has:
			// a conversation too long for one member goes on to a member
			// with room for it (#700, withRoom in the gateway), so the
			// agent compacts only when none has. The shortest member's,
			// as it was, had Pi compact a group of 1M DeepSeeks at 200k
			// for the one free model among them that holds 200k (#712).
			// It is one the user typed when they typed that member's, as
			// smallestWindow says it for a group following its smallest
			// (Osal on Discord: an Ultra group of a ChatGPT account's
			// GPT-6 Astra, set to its 872K on the codex provider, was
			// handed to Codex as magpie's default 272K, ~258K at 95%)
			if ctx > e.Context {
				e.Context, e.WindowSet = ctx, typed
			} else if ctx > 0 && ctx == e.Context {
				e.WindowSet = e.WindowSet || typed
			}
			if i == 0 {
				e.ImageInput = imageInput
			} else {
				e.ImageInput = anyImageInput(e.ImageInput, imageInput)
			}
			// a member that sends other levels than the ones asked
			// (EffortMaps) takes the levels its map is asked for too: the
			// gateway sends them at the level they map to
			if len(m.EffortMap) > 0 && !reasonless && !unknown && len(efforts) > 0 {
				efforts = mappedLevels(efforts, m.EffortMap)
			}
			// a member the user gave several levels of its own offers them
			// (Garydesu on X: one model at a few efforts, the agent picking);
			// a group in the group that names its own levels offers them for
			// its models (the outermost that does)
			if len(m.Levels) > 0 && !reasonless {
				efforts = m.Levels
			} else if i := slices.IndexFunc(m.Via, func(v Group) bool { return len(v.Levels) > 0 }); i >= 0 {
				efforts = m.Via[i].Levels
			} else if reasonless {
				// the user said it takes no reasoning ask: the gateway sends
				// it none, whatever the agent asks, so it doesn't take the
				// others' levels away (yuexian7 on Discord: a group of
				// Opus and a model that answers reasoning_effort with 422)
				continue
			} else if m.Effort != "" {
				if !slices.Contains(fixed, m.Effort) {
					fixed = append(fixed, m.Effort)
				}
				continue
			} else if unknown {
				// nothing magpie reads says which levels it takes, or that
				// it takes none: the gateway sends it the effort asked as
				// it is (fitEffort), so it doesn't take the others' away —
				// a Token Plan's deepseek-v4-pro-202606 beside a TokenHub
				// deepseek-v4-pro left the group none, and Pi only off
				// (#597)
				continue
			} else if len(efforts) == 0 && thinks {
				// it thinks with no levels to pick from (a thinking switch
				// alone, or levels its list doesn't give): the gateway
				// sends it the effort asked, no more than high (fitFor),
				// so it doesn't take the others' away — an auto group of
				// deepseek-v4.1-flash with a Volcengine endpoint's in it
				// had none, and dsh offered no thinking for it (ARNO on
				// Discord: routing group 在接入 harness 的时候，没有设置
				// reasoning_efforts)
				continue
			} else if len(efforts) == 0 {
				// it is known not to think (Quiet): the gateway sends it no
				// reasoning ask (quiet.go, #950), so it doesn't take the
				// others' levels away either. It left the group none, and a
				// group that reasons with none to pick from is a model Codex
				// offers no effort control for, at its own medium (#2127:
				// a 高性能 group's sessions and subagents ran at medium)
				continue
			}
			ultra = ultra || slices.Contains(efforts, "ultra")
			persistent = persistent || slices.Contains(efforts, PersistentEffort)
			if !levelled {
				e.Efforts, levelled = efforts, true
				continue
			}
			e.Efforts = slices.DeleteFunc(slices.Clone(e.Efforts), func(v string) bool { return !slices.Contains(efforts, v) })
		}
		if !levelled {
			e.Efforts = fixedLevels(fixed)
		}
		e.Shared = e.Efforts
		if len(g.Levels) > 0 {
			e.Efforts = slices.Clone(g.Levels)
		}
		if ultra && slices.Contains(e.Efforts, "max") && !slices.Contains(e.Efforts, "ultra") {
			e.Efforts = append(e.Efforts, "ultra")
		}
		// not over levels the user gave the group
		if persistent && len(g.Levels) == 0 && len(e.Efforts) > 0 && !slices.Contains(e.Efforts, PersistentEffort) {
			e.Efforts = append(e.Efforts, PersistentEffort)
		}
		// V2 for Ultra only when no member is a ChatGPT account's: a lead
		// it answers seals its subagents' tasks (#141)
		e.AgentsV2 = !chatgpt && slices.Contains(e.Efforts, "ultra")
		groupSharedKimi(&e, ms, entries, find)
		e.Reasoning = e.Reasoning || len(e.Efforts) > 0
		if e.ImageInput != nil && !*e.ImageInput {
			e.Images = false
		}
		largest := e.Context
		ruledEntry(&e, g.Live(), ms, entries)
		if e.Context != largest {
			// lifted by a rule of length to what its members fit, which
			// is no member's typed window
			e.WindowSet = false
		}
		if g.Context > 0 {
			e.Context, e.WindowSet = g.Context, true
		} else if g.Context == ContextSmallest {
			// only for a group that follows its smallest member: run for
			// every group, it was another pass over the catalog for each
			// member of each (8f4d091c6)
			if smallest, typed := smallestWindowBy(entries, find, ms); smallest > 0 {
				e.Context, e.WindowSet = smallest, typed
			}
		}
		if g.Output > 0 {
			e.Output, e.OutputSet = g.Output, true
		}
		e.Family = g.Family
		out = append(out, e)
	}
	return out
}

// unionKinds is every kind a or b lists, in the order given; nil when
// neither lists any, which is not an empty list: Modalities falls back to
// text and image on nil (an entry whose source said nothing), and reads a
// list as it is.
func unionKinds(a, b []string) []string {
	if a == nil && b == nil {
		return nil
	}
	out := slices.Clone(a)
	if out == nil {
		out = []string{}
	}
	for _, k := range b {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// smallestWindow is the smallest window a member of ms is known to have
// (0 when none is), and whether the user typed it, on the member's
// provider for its model or all of its models. A group told its
// smallest member's window is then told one the user typed (#2224: a
// group following its smallest member, a 500K the user set on it, was
// handed to Claude Desktop and Codex as magpie's default 272K, which a
// group set to 500K itself wasn't). A tie counts as typed: the window is
// the user's either way.
func smallestWindow(entries []Entry, ms []Member) (n int, typed bool) {
	return smallestWindowBy(entries, entriesBy(entries), ms)
}

// largestWindow is the window a group that names no size of its own is
// told, its largest member's, and whether the user typed it, as
// buildGroupEntries says it (Entry.WindowSet).
func largestWindow(entries []Entry, g Group) (typed bool) {
	for _, e := range groupEntries(entries) {
		if e.Group == g.ID {
			return e.WindowSet
		}
	}
	return false
}

// MemberWindows are the context windows of ms, each once and smallest
// first, as smallestWindowBy reads each: the first is the window a group
// of them that follows its smallest member is told. A member whose window
// isn't known adds none. ms are a group's members as membersIn has them,
// so one switched off in the group, a model turned off and a provider off
// are none of them: the Routing page's group editor reads a group's for
// a group in another (GokoShiki on Discord: a 128K member switched off
// was still the smallest it said, where the gateway told agents 256K).
func MemberWindows(ms []Member) []int {
	entries := providerEntries()
	find := heldFrom("entries by", entries, entriesBy)
	var out []int
	for _, m := range ms {
		if j := find(m.Provider.ID, m.Model); j >= 0 && entries[j].Context > 0 && !slices.Contains(out, entries[j].Context) {
			out = append(out, entries[j].Context)
		}
	}
	slices.Sort(out)
	return out
}

func smallestWindowBy(entries []Entry, find entryOf, ms []Member) (n int, typed bool) {
	for _, m := range ms {
		ctx, set := 0, false
		if j := find(m.Provider.ID, m.Model); j >= 0 {
			ctx, set = entries[j].Context, entries[j].WindowSet
		}
		switch {
		case ctx <= 0:
		case n == 0 || ctx < n:
			n, typed = ctx, set
		case ctx == n:
			typed = typed || set
		}
	}
	return n, typed
}

// levelsUnknown reports whether nothing magpie reads says which reasoning
// levels the model of x takes, or that it takes none: it has none in the
// catalog, no account's list gives it, its vendor and its maker don't list
// it, and models.dev lists no model of its id at all.
func levelsUnknown(x Entry) bool {
	if len(x.Efforts) > 0 || x.Provider.Account != nil && x.Provider.Account.models != nil {
		return false
	}
	if _, ok := catalog.ListedBy(x.Provider.Catalogs(), x.Model); ok {
		return false
	}
	if _, ok := catalog.ListedBy(makerCatalogs(), x.Model); ok {
		return false
	}
	return !catalog.Knows(x.Model)
}

// Quiet reports whether the model is known not to think: magpie has a
// word on it — its vendor's or its maker's list, or its provider's own
// account list — and that word says no reasoning. A model nothing speaks
// for isn't quiet: the gateway sends it the effort the agent asked for,
// as #597 leaves it. Nor is one that takes levels — a model that thinks,
// or one the user gave levels of their own, which the gateway fits an
// effort to. A group's member that is quiet is sent no reasoning ask,
// which some vendors turn away with a 400 on a model that can't think,
// but for one the user fixed at an effort (Group's member syntax, #189):
// the gateway leaves that alone, the user's word over magpie's.
func (e Entry) Quiet() bool {
	return e.Reasonless || !e.Reasoning && len(e.Efforts) == 0 && !levelsUnknown(e)
}

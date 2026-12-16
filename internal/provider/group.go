package provider

// Routing groups: several models, from one provider or many, that an agent
// picks as one. The gateway serves a group's id like any model's and
// routes each request over every member's keys or accounts together — a
// subscription whose allowance renews soonest first across providers, one
// resting after a failure last — rather than over one provider's.
//
// The user makes groups, in the Routing view. magpie also finds some on
// its own: a model more than one provider serves under the same name is a
// group of those, derived each time and never stored until the user
// changes one; a model one provider serves is one too while the user asks
// for that (AutoGroupsOfOne). Models of different names are only ever grouped by the
// user — in a group of their own, or by saying in a provider's Names &
// levels that one is the same as another (settings' ModelSameAs): nothing
// here guesses which models are alike beyond how vendors spell one id.
//
// A group's member may be another group ("group/<id>"): to the group it is
// one member, which a rule can put first like a model; its models are its
// own group's, ordered by its own routing, rules and Sink. A group can't
// be in itself, however deep: SaveGroup refuses the loop, and one written
// into providers.json by hand is cut where it closes.

import (
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// GroupPrefix starts a group's id in the catalog: "group/<id>".
const GroupPrefix = "group/"

// GroupIDOf is the group id a ref names ("group/<id>", or a found group's
// "auto/<model>": CanonicalRef), with spaces and the [1m] mark Claude Code
// puts on a 1M window taken off, as an agent's own settings carry it. ok is
// false for a ref that isn't a group's.
func GroupIDOf(ref string) (string, bool) {
	return strings.CutPrefix(CanonicalRef(strings.TrimSuffix(strings.TrimSpace(ref), "[1m]")), GroupPrefix)
}

// Affinities are how long a conversation stays with the key or account that
// answered it: "" auto, as long as what the vendor cached of it is worth
// keeping; for the whole session; within a turn only, free to move when
// the user speaks again; never; or strictly: for the whole session, never
// moved to another key or account however it answers (#1797).
var Affinities = []string{"", AffinitySession, AffinityTurn, AffinityOff, AffinityStrict}

const (
	AffinitySession = "session"
	AffinityTurn    = "turn"
	AffinityOff     = "off"
	// AffinityStrict keeps a conversation on the key or account that
	// answered it whatever happens: resting, all but used up or past the
	// usage cap set on it, it is still the one asked, and its error goes
	// to the agent rather than the conversation to another. A usage cap
	// still keeps new conversations off it. A refusal by the vendor's
	// safety filter is the exception: it is about the words, which that
	// account refuses every time, so the others are asked after it, and
	// the one that answers keeps the conversation.
	AffinityStrict = "strict"
)

// EffortAuto is a group whose classifier picks each turn's reasoning
// effort (Group.Effort).
const EffortAuto = "auto"

// Ruled reports whether the group decides anything as a user's turn
// begins: a rule to put a member first, or the turn's effort. A pause
// rule decides nothing then (PausedOut is looked at on every request).
func (g Group) Ruled() bool {
	return slices.ContainsFunc(g.Rules, func(r Rule) bool { return !r.Pause }) || g.Effort == EffortAuto
}

// Manual is a group's routing when the user picks which member it uses,
// as CC Switch has one provider on at a time (#317): every request goes to
// the member picked (Group.Pick), over its own keys or accounts; the
// others, and the rules, wait until another is picked or the group is
// routed otherwise. The pick is changed on the group's card, in a click.
const Manual = "manual"

// Picked is the member a manual group sends to: the one the user picked
// while it is in the group, else its first.
func (g Group) Picked() string {
	if slices.Contains(g.Members, g.Pick) {
		return g.Pick
	}
	if len(g.Members) > 0 {
		return g.Members[0]
	}
	return ""
}

// routes are the members requests to the group may go to now: a manual
// group's pick alone, else every one not switched off.
func (g Group) routes() []string {
	if g.Routing == Manual {
		if p := g.Picked(); p != "" {
			return []string{p}
		}
		return nil
	}
	return slices.DeleteFunc(slices.Clone(g.Members), g.IsOff)
}

// IsOff is whether the group's member id is switched off.
func (g Group) IsOff(id string) bool { return slices.Contains(g.Off, id) }

// Live is the group as the gateway routes it: a manual group's rules
// wait (the member picked is all it sends to), though they are kept.
func (g Group) Live() Group {
	if g.Routing == Manual {
		g.Rules = nil
	}
	return g
}

// Within is g, a group in the group in, as in routes it: one left on the
// default (Smart) is routed as in is, as a provider left on the default
// is weighed with the group it is in (ownRouting, #3847, mycf_711) —
// Free first on the outer group reaches the seats of a group in it that
// says nothing of its own. One that sets a routing keeps it (#576), and
// so does every one in a group In order, By weight or Manual: those try
// each member whole, by its own routing, as they do a provider's keys.
func (g Group) Within(in Group) Group {
	if g.Routing == "" && pools(in.Routing) {
		g.Routing = in.Routing
	}
	return g
}

// pools: a group routed so weighs its members' keys and accounts as one
// pool, a provider left on the default among them.
func pools(routing string) bool {
	return routing != "" && routing != Ordered && routing != Weighted && routing != Manual
}

// PatienceOff, PatienceDefault and PatienceLongest are a group's
// Patience: none, the seconds a group waits that hasn't set it, and the
// most it may.
const (
	PatienceOff     = -1
	PatienceDefault = 60
	PatienceLongest = 240
)

// Waits is how long a request to the group may be kept for its members to
// come back (Patience), 0 for not at all. A group that sets none follows
// the default for every group (settings' GroupPatience, jiezhengj on
// Discord), PatienceDefault while that is unset too.
func (g Group) Waits() time.Duration {
	n := g.Patience
	if n == 0 {
		n = settings.Shared().GroupPatience
	}
	switch {
	case n < 0:
		return 0
	case n == 0:
		return PatienceDefault * time.Second
	}
	return time.Duration(min(n, PatienceLongest)) * time.Second
}

// FirstTokenWait is a group's FirstToken when the user picked Wait for it
// itself: every member waited for, whatever the default for every group.
// 0 is a group that sets nothing, which follows that default.
const FirstTokenWait = -1

// FirstTokenLongest is the most seconds a provider's own FirstToken may
// give a reply to begin: the gateway gives a vendor 10 minutes to send
// its headers (upstreamHeaderWait).
const FirstTokenLongest = 600

// FirstTokenOr is the seconds the group lets a member take to its first
// content: its own FirstToken, else the default for every group
// (settings' GroupFirstToken); 0 or less waits as long as it takes.
func (g Group) FirstTokenOr() int {
	if g.FirstToken != 0 {
		return g.FirstToken
	}
	return settings.Shared().GroupFirstToken
}

// Sinks is whether one of the group's accounts or keys rate limited with
// quota left goes to the back (Sink): the group's own word, Sink or
// NoSink, else the default for every group (settings' GroupSink). Whether
// its routing can sink at all is the gateway's to say.
func (g Group) Sinks() bool {
	return g.Sink || !g.NoSink && settings.Shared().GroupSink
}

// ContextSmallest is a group's Context when agents are told the window of
// its smallest member.
const ContextSmallest = -1

// Group is a routing group.
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Note is the user's own word on the group (ConatusMoon2222 on X:
	// which key it is for, why it is ordered so): one line, shown under
	// its name on the Routing page and by magpie group, never sent to an
	// agent or a vendor. Empty shows nothing (CleanNote).
	Note    string   `json:"note,omitempty"`
	Members []string `json:"members"` // "provider/model[:effort]" or "group/<id>", in order (see MemberEffort)
	// Former are the ids it had before a rename (RenameGroup), newest
	// last: a request still asking group/<old> is routed to it, until a
	// group takes that id for its own (xinvxueyuan on Discord).
	Former []string `json:"former,omitempty"`
	// Match are patterns its models are found by as well (#766): a glob
	// over the "provider/model" id with * in it ("openrouter/*:free"), or
	// a regular expression after "re:". Kept apart from Members, so the
	// group follows the catalog: read, it has the models they match now
	// after those it names (see withMatches).
	Match []string `json:"match,omitempty"`
	// Matched are the members the patterns match now, as Members has them
	// after its own. Derived each time the group is read, never stored.
	Matched []string `json:"matched,omitempty"`
	// Placed is the order the user put the members in, those the
	// patterns match among those it names (usrname1833 on Discord), as
	// Members spells them. Read, the members follow it: a model matched
	// since comes after them in the catalog's order, and one no longer
	// matched drops out (placedIn). Empty when it is the order the group
	// has unasked, its own members first, then the matched. Saved, it
	// places the matched; the named go in Members' order (placedOver).
	Placed   []string `json:"placed,omitempty"`
	Routing  string   `json:"routing,omitempty"`  // as Provider.Routing, over all the members' keys and accounts; or Manual
	Affinity string   `json:"affinity,omitempty"` // as Provider.Affinity
	// NoReroute is, under Stays: Strict, that a conversation whose key or
	// account is gone (switched off, removed, taken out of the group, or,
	// for a member that pins one account on another magpie by its own
	// X-Magpie-Account header, pinned to another) is refused rather than
	// routed anew: the agent is told to start a new conversation, which
	// is routed as usual (Anifalak on Discord). Unset under any other
	// Stays.
	NoReroute bool `json:"noReroute,omitempty"`
	// RoutedAt is when the user last changed Routing (SaveGroup): a
	// conversation the group last answered before it is routed the new
	// way at its next turn under Stays: Auto, whatever its old member
	// cached, as a reorder of a provider's accounts is (NoteReordered;
	// #6708: picked by hand to A, then Use before expiry, the
	// conversation stayed on A by a 2.8k-token cache)
	RoutedAt time.Time `json:"routedAt,omitzero"`
	// Sink is Provider.Sink over the group's members' accounts and keys
	// together: one rate limited with quota left goes behind every other
	// member's. Not for "rotate" or Manual.
	Sink bool `json:"sink,omitempty"`
	// NoSink is the user's Keeps its place for the group itself: none
	// sinks, whatever the default for every group says (Sinks). Neither
	// set, the group follows that default.
	NoSink bool `json:"noSink,omitempty"`
	// FirstToken is how many seconds a member's streamed reply may take to
	// its first content — text, reasoning or a tool call — before the next
	// member is asked instead, nothing of it having reached the agent;
	// FirstTokenWait waits as long as it takes, and 0 follows the default
	// for every group (FirstTokenOr). The last one left is let go once and
	// asked again on a new connection, then waited for; the slow one
	// doesn't rest.
	FirstToken int `json:"firstToken,omitempty"`
	// Patience is how many seconds more a request may be kept, once every
	// member has failed and nothing of a reply has been sent, for the
	// members that failed in a way that passes —
	// busy, overloaded, rate limited for a moment — to be asked again
	// after a pause, in turn, until one answers (#1418). 0 follows the
	// default for every group, PatienceDefault while that is unset (Waits);
	// PatienceOff gives the agent the last one's error once each has been
	// asked.
	Patience int `json:"patience,omitempty"`
	// Off are the members switched off: kept where they are in the
	// order, with their rules, but sent nothing until switched on again,
	// so trying a group without one doesn't mean taking it out.
	Off []string `json:"off,omitempty"`
	// Pick is the member a Manual group sends every request to, as the
	// user picked it on the group's card; "" is its first. It is kept
	// while the group routes otherwise, for when it is manual again.
	Pick string `json:"pick,omitempty"`
	// Review is the member that reviews the group's final answers (an
	// Advisor Gate, as Switchyard calls it): a reply of any other member
	// that ends its turn with no tool call is held whole and shown to it
	// with the conversation, and one it judges wrong or unfinished is
	// answered again by it, which keeps the rest of the turn. "" reviews
	// nothing. Holding a reply whole means it doesn't stream, so it is for
	// a group of weak models, never on by default.
	Review string `json:"review,omitempty"`
	// Rules send the requests they match to one member first, in order:
	// the first that matches decides (see Rule).
	Rules []Rule `json:"rules,omitempty"`
	// Classifier is the model ("provider/model") asked which of the rules'
	// intents a user's message is, or a group ("group/<id>", never this
	// one) whose models are asked in turn, failing over as for any request.
	// Rules with an intent need one; a small, fast model without reasoning
	// does.
	Classifier string `json:"classifier,omitempty"`
	// ClassifierMore are the classifiers asked after Classifier, in order,
	// each only when the one before it couldn't answer (a refusal, a
	// vendor's 5xx or 429, a dropped connection, no answer in its wait;
	// qinzhidaoa on X: the one classifier answered 502, and every
	// turn lost its intent). Classifier stays the first, so a magpie from
	// before it still asks that one, and a group of one classifier writes
	// none (Classifiers, SetClassifiers).
	ClassifierMore []string `json:"classifierMore,omitempty"`
	// IntentSure is how confident a decision model (Jev, from TypeSafe's
	// decision API) must be of an intent of this group's for it to count:
	// from 0, its likeliest intent taken however unsure it is ("none of
	// these" never counting), to 1, certain. nil asks 0.4, as groups have
	// always asked (#5101).
	IntentSure *float64 `json:"intentSure,omitempty"`
	// ClassifyPrompt is the user's own instructions to the classifier on
	// telling the rules' intents apart, in place of magpie's (sloceanxc
	// on X: magpie's, written for coding, misled the classifier on theirs).
	// The intents are still listed by number and the answer asked for as
	// a number, which is how it is read; "" keeps magpie's. At most
	// MaxClassifyPrompt characters.
	ClassifyPrompt string `json:"classifyPrompt,omitempty"`
	// ClassifyImage shows the classifier the first image a turn's
	// message sends, made small (384 px on its long side), when the
	// classifier is a model that takes images: "what's wrong in this
	// screenshot" says little by its words. Off, it is told how many
	// images there are and shown none, at no image tokens, and no image
	// of the user's goes to the classifier's provider. A decision model
	// (Jev) is told the count either way.
	ClassifyImage bool `json:"classifyImage,omitempty"`
	// Effort "auto" has the classifier — Jev, from TypeSafe's decision API,
	// or any model, asked in words — judge how hard each turn is to think
	// about as it begins, and the turn asks its model for that much
	// reasoning, where the agent asked for some (see EffortAuto).
	Effort string `json:"effort,omitempty"`
	// Context is how long a request the user says the group takes, in
	// tokens: agents are told it rather than its largest member's.
	// ContextSmallest tells them its smallest member's, whichever that is
	// as the members change (Mikan on Discord), so the agent compacts
	// before any member would turn the conversation away.
	Context int `json:"context,omitempty"`
	// Compact is where Codex and Claude Code compact a conversation on the
	// group, in tokens (NovaStudiosss on X): over what its members' own
	// thresholds (settings.ModelCompacts) and Long conversations say, so a
	// group carries both its window (Context) and its compaction and no
	// provider needs either set for it. 0 leaves it to those.
	Compact int `json:"compact,omitempty"`
	// Output is the reply limit agents are told for the group, in tokens,
	// when the user names one: rather than its members' longest, read
	// beside the group's window (OutputWithin). It is told as typed,
	// within the window, and asks no member for more than its own (the
	// gateway lowers each, withMaxOutput). 0 is its members'.
	Output int `json:"output,omitempty"`
	// Levels are the reasoning levels agents are offered for the group,
	// lowest first, when the user names them (#295): rather than those
	// every member has, so that a member with few doesn't take the rest
	// from the others. A member without the level a request asks for is
	// sent the one it has nearest, as ever. Empty offers the members'
	// shared levels.
	Levels []string `json:"levels,omitempty"`
	// Fast are the members (as Members spells them) sent in their
	// vendor's fast mode, where the model has one (see CanFast). Kept
	// beside Members, not in their ids, so a version before it still
	// routes to them, only not fast.
	Fast []string `json:"fast,omitempty"`
	// Ultra are the members of Fast sent in the vendor's faster mode
	// still (Codex's Ultra Fast, kdajenks on X), where the account
	// offers it and priority where not. Always a part of Fast.
	Ultra []string `json:"ultra,omitempty"`
	// Speed is the group's own: every member with a fast mode (CanFast)
	// and no speed of its own is sent at it, as a member with no effort
	// of its own reasons as the group says (connor_yang on Discord: a
	// group of GPT models from several providers had its speed set one
	// member at a time). SpeedFast is the vendor's fast mode, SpeedUltra
	// Ultrafast where an account offers it (UltraOn) and fast where not;
	// "" sends each as the agent asks. A member in Fast keeps its own, and
	// one in Standard goes as the agent asks whatever this says.
	Speed string `json:"speed,omitempty"`
	// Standard are the members (as Members spells them) held at the
	// usual speed, as the agent asks, while the group's Speed is set.
	Standard []string `json:"standard,omitempty"`
	// Weights are the members' shares (as Members spells them) when the
	// group routes by weight (Weighted, #1910): one weighing 3 takes three
	// requests for every one a member weighing 1 takes. One not in it
	// weighs 1. Kept while the group routes otherwise, for when it is by
	// weight again.
	Weights map[string]int `json:"weights,omitempty"`
	// EffortMaps are, for the members (as Members spells them) that
	// follow the group's effort, the level each sends in place of the one
	// asked for ("high" → "xhigh"): see groupeffortmap.go. A level not in
	// a member's map is sent as asked.
	EffortMaps map[string]map[string]string `json:"effortMaps,omitempty"`
	// Family is a tag the group goes by in which agents are shown it
	// (settings' Visible), with its id.
	Family string `json:"family,omitempty"`
	// Unlists keeps the models the group names, or its patterns match,
	// out of the lists agents and the gateway's model list show (#1783):
	// they are offered through the group alone, as a provider kept for
	// routing groups offers its own (Provider.Unlisted), and a request
	// naming one is still served. A group in it keeps its own, as it
	// says. Not while the group is switched off.
	Unlists bool `json:"unlists,omitempty"`
	// Accounts hold the group to some accounts or keys of the providers
	// they name (duanckham on X: a personal and a company GPT account,
	// each group's tasks on its own), as a gateway key's account list
	// does (#905) and in its form, "<provider>/<account stable id or key
	// fingerprint>": a request through the group is sent only on those
	// of a provider it names, a provider it names none of on every
	// account it has. Empty, every account of every member serves.
	Accounts []string `json:"accounts,omitempty"`
	// Keys bind the group to some gateway keys (access.Key.ID; Xerxes754
	// on X: a group for one or two keys alone). Set, a request with
	// another key may neither use the group nor see it in a model list,
	// whatever models that key may use; a key issued under one of them
	// may, as it may what its issuer may. A request with no key (this
	// computer's own) is held by no key and passes. Empty, every key the
	// group is given passes, as before. Saved, nil keeps the group's
	// (SaveGroup), so a caller that doesn't know of them leaves them be;
	// empty clears them.
	Keys []string `json:"keys,omitempty"`
	// Redact is whether a request through the group is masked (1dwsdqwd2
	// on X: some groups masked, some not): "" follows each member's
	// provider ("Send requests unmasked") and Settings, RedactOn masks it
	// as Settings say whichever provider, RedactOff sends it as written.
	// It is the user's alone: Settings with masking off mask nothing, a
	// shared group carries none, and in a group inside a group any RedactOn
	// among them wins over RedactOff. Saved, "" keeps the group's
	// (SaveGroup) and RedactFollow clears it, so a caller that doesn't
	// know of it leaves it be.
	Redact string `json:"redact,omitempty"`
	// Auto is set on a group magpie found: one model served by several
	// providers. It is derived, never stored.
	Auto bool `json:"auto,omitempty"`
	// Spelled is how a vendor spells the model of a group magpie found
	// (auto-…), which agents are given it by: auto/<Spelled> (Ref). It is
	// derived from the members each time the groups are read, never stored.
	Spelled string `json:"-"`
	// Hidden is stored for a found group the user removed.
	Hidden bool `json:"hidden,omitempty"`
	// Seen is stored for a found group the user changed (an auto-… id):
	// the models, as "provider/model", magpie had found in it by the
	// user's last save, and those the user named. A provider that serves
	// the model since joins the group as it is read (joined), as it joins
	// one magpie finds; one seen and not a member is one the user took
	// out, and stays out. Empty, the group was changed before magpie
	// kept this, and gets no member it doesn't name (Kxsg79bEYFP4 on X).
	Seen []string `json:"seen,omitempty"`
	// Template is the template (TemplateSmart, …) a group added from one
	// follows (AlanWang1027713 on X: the models picked for the user, not by
	// hand): read, its members, routing, rules and classifier are the
	// template as the user's models make it now (followTemplate), so a
	// model added, retired or newly released is picked up without a visit
	// to the editor. A save that changes any of them makes the picks the
	// user's (followsAfter); one that doesn't, a rename, keeps following.
	// Empty is a group whose picks are the user's.
	Template string `json:"template,omitempty"`
	// Disabled is a group of the user's switched off (PAMI on Discord):
	// kept on the Routing page as it is, but not offered to agents, a
	// request to it turned away with a word of why, and skipped where
	// another group has it in it, until switched on again (SwitchGroup).
	// Only SwitchGroup changes it: a save keeps it as it was.
	Disabled bool `json:"disabled,omitempty"`
}

// Member is one of a group's models as it resolves now.
type Member struct {
	ID string // the group's member it is: the model, or the group in the group it is of
	// Path is the members from the group's own down to the model: [ID] for
	// a model the group names itself, ["group/fast", "a/m"] for one of
	// its group fast, and so on down.
	Path []string
	// Via are the groups in the group it is of, the outermost first: the
	// group each of Path's members but the last names.
	Via []Group
	// Redact is what the groups it is reached through say of masking, the
	// group itself and each in Via (Group.Redact): RedactOn if any says so,
	// else RedactOff if any does, else "".
	Redact   string
	Provider Provider
	Model    string // what the vendor is asked for
	// Effort is the reasoning the member is fixed at ("provider/model:low"),
	// asked of the model whatever the agent or the group's classifier
	// asked; "" follows the group.
	Effort string
	// Levels are the reasoning levels the member follows the agent among
	// ("provider/model:low+high"), lowest first: the agent's effort is
	// sent at the nearest of them. nil for a member fixed at one (Effort)
	// or following the group.
	Levels []string
	// EffortMap is, for a member following the group's effort, the level
	// it sends in place of the one asked for (Group.EffortMaps); nil
	// sends it as asked.
	EffortMap map[string]string
	// Fast is set on a member the group sends in its vendor's fast mode
	// (Group.Fast), where its model has one.
	Fast bool
	// Ultra is set on a Fast member the group sends in the faster mode.
	Ultra bool
	// Account is the one account or key of Provider the member is sent
	// on, "<provider>/<stable id>", as Group.Accounts has them
	// ("provider/model#<id>", groupaccount.go); "" for every one the
	// groups it is in allow.
	Account string
	// At is where the walk down the group met it, counting every model of
	// every group in it, the same model's later places too: a group's own
	// models are met in its own order.
	At int
	// Also are the other places further down the walk that have the same
	// model at the same effort, which the group asks once, where it was
	// met first: a rule naming a later group in the group still has it,
	// in that group's own order (#2361).
	Also []Member
}

// In is the member as the group's member id has it: itself, where it was
// met further down the walk (Also), or, for a model, where a group in the
// group ahead of it has it too (#625). ok is false when id isn't one of
// its places.
func (m Member) In(id string) (Member, bool) {
	if m.ID == id {
		return m, true
	}
	for _, o := range m.Also {
		if o.ID == id {
			return o, true
		}
	}
	if !strings.HasPrefix(id, GroupPrefix) && len(m.Path) > 1 && m.Path[len(m.Path)-1] == id {
		return m, true
	}
	return Member{}, false
}

// Homed is the member as the place under the members path names (the
// group's member ids from the top) has it, its others in Also; ok is
// false when none of its places is there.
func (m Member) Homed(path []string) (Member, bool) {
	under := func(o Member) bool { return len(o.Path) > len(path) && slices.Equal(o.Path[:len(path)], path) }
	if under(m) {
		return m, true
	}
	for i, o := range m.Also {
		if under(o) {
			o.Also = append(append([]Member{m.only()}, m.Also[:i]...), m.Also[i+1:]...)
			return o, true
		}
	}
	return Member{}, false
}

// only is the member without its other places.
func (m Member) only() Member {
	m.Also = nil
	return m
}

// Groups are the ids of the groups in the group the model is of, the
// outermost first.
func (m Member) Groups() []string {
	out := make([]string, len(m.Via))
	for i, g := range m.Via {
		out[i] = g.ID
	}
	return out
}

// Below is the member as the group at depth (0 the group itself, 1 the
// group in it Path[0] names, …) has it.
func (m Member) Below(depth int) Member {
	out := Member{ID: m.Path[depth], Path: m.Path[depth:], Via: m.Via[depth:], Redact: m.Redact, Provider: m.Provider, Model: m.Model, Effort: m.Effort, Levels: m.Levels, EffortMap: m.EffortMap, Fast: m.Fast, Ultra: m.Ultra, Account: m.Account, At: m.At}
	// its other places in the same group at depth
	for _, o := range m.Also {
		if len(o.Path) > depth && slices.Equal(o.Path[:depth], m.Path[:depth]) {
			out.Also = append(out.Also, o.Below(depth))
		}
	}
	return out
}

// maxNest is how deep groups in groups may go.
const maxNest = 8

// Groups lists the user's groups, then those magpie found, hidden ones
// too (marked so), in the order the user put them in (SetGroupOrder) where
// they did: the Routing page, the gateway's model list, the CLI and the
// TUI all list them so.
func Groups() []Group {
	return groupsIn(providerEntries())
}

// groupsIn is the groups among entries (Groups), built once while a
// request holds the catalog: a request looked its group up by building
// every group again, matching each pattern and finding the automatic
// groups over every model (FindGroup, then the groups' entries). Each
// caller gets a copy of its own to change.
func groupsIn(entries []Entry) []Group {
	return cloneGroups(heldFrom("groups", entries, buildGroupsIn))
}

// sharedGroups is Groups for a caller that only reads them: no copy, so
// nothing it is given may be changed. PublicRef, asked for every model a
// page lists, copied every group and its rules each time (115 MB of a live
// magpie's 2.6 GB in a minute and a half).
func sharedGroups() []Group {
	return heldFrom("groups", providerEntries(), buildGroupsIn)
}

// sharedGroupsIn is groupsIn without the copy, for a caller that only
// reads them: a group found in it is copied alone (cloneGroup). A routing
// group's lookup (FindGroup, GroupFinder) copied every group and its
// rules for the one it wanted, each time: 4 MB of the window's 15-second
// drift poll, and once per request on a group.
func sharedGroupsIn(entries []Entry) []Group {
	return heldFrom("groups", entries, buildGroupsIn)
}

// cloneGroup is g with nothing shared with it (cloneGroups).
func cloneGroup(g Group) Group { return cloneGroups([]Group{g})[0] }

// GroupsBound says some routing group is bound to gateway keys
// (Group.Keys), read from the groups held for the catalog, no copy made:
// a model list for a key no group binds needs no other look.
func GroupsBound() bool {
	return slices.ContainsFunc(sharedGroups(), func(g Group) bool { return len(g.Keys) > 0 })
}

// cloneGroups is gs with nothing shared with it: no slice, map or pointer
// of a group or its rules.
func cloneGroups(gs []Group) []Group {
	if gs == nil {
		return nil
	}
	out := make([]Group, len(gs))
	for i, g := range gs {
		g.Members, g.Match, g.Matched, g.Placed = slices.Clone(g.Members), slices.Clone(g.Match), slices.Clone(g.Matched), slices.Clone(g.Placed)
		g.Off, g.Levels, g.Fast, g.Ultra, g.Standard = slices.Clone(g.Off), slices.Clone(g.Levels), slices.Clone(g.Fast), slices.Clone(g.Ultra), slices.Clone(g.Standard)
		g.Accounts, g.Seen, g.Keys = slices.Clone(g.Accounts), slices.Clone(g.Seen), slices.Clone(g.Keys)
		g.Former, g.ClassifierMore = slices.Clone(g.Former), slices.Clone(g.ClassifierMore)
		g.Weights = maps.Clone(g.Weights)
		g.EffortMaps = renamedEffortMaps(g.EffortMaps, func(m string) string { return m })
		if g.IntentSure != nil {
			v := *g.IntentSure
			g.IntentSure = &v
		}
		if g.Rules != nil {
			rs := make([]Rule, len(g.Rules))
			for j, r := range g.Rules {
				r.Agents, r.Folders, r.ExceptFolders, r.More = slices.Clone(r.Agents), slices.Clone(r.Folders), slices.Clone(r.ExceptFolders), slices.Clone(r.More)
				r.Where = slices.Clone(r.Where)
				if r.Time != nil {
					t := *r.Time
					t.Days = slices.Clone(t.Days)
					r.Time = &t
				}
				rs[j] = r
			}
			g.Rules = rs
		}
		out[i] = g
	}
	return out
}

// groupsBuilt counts buildGroupsIn, for the test that a held request
// builds the groups once.
var groupsBuilt atomic.Int64

func buildGroupsIn(entries []Entry) []Group {
	groupsBuilt.Add(1)
	f := heldOf("file", load)
	var out []Group
	hidden := map[string]bool{}
	var have map[string]bool // the providers magpie has, switched off or not
	var found []Group        // the groups magpie finds, for a changed one to follow
	if !f.NoAutoGroups {
		found = foundGroups(entries)
	}
	// the models a template weighs, rated once and only when a group
	// follows one: rating reads every model's price
	var follow func(Group) Group
	for _, g := range f.Groups {
		if g.Hidden {
			hidden[g.ID] = true
			continue
		}
		if g.Template != "" {
			if follow == nil {
				ms, ds := ratedIn(entries), OfferedDeciders(nil)
				follow = func(g Group) Group { return followTemplate(g, ms, ds) }
			}
			g = follow(g)
		}
		if strings.HasPrefix(g.ID, "auto-") {
			if have == nil {
				have = map[string]bool{}
				for _, p := range All() {
					have[p.ID] = true
				}
			}
			g = joined(withoutRemoved(g, have), found, entries)
		}
		out = append(out, withMatches(entries, g.own()))
	}
	if !f.NoAutoGroups {
		for _, g := range found {
			if slices.ContainsFunc(out, func(o Group) bool { return o.ID == g.ID }) {
				continue // the user changed it: theirs now
			}
			g.Hidden = hidden[g.ID]
			out = append(out, g)
		}
	}
	same := heldSettings().ModelSameAs
	for i := range out {
		out[i].Spelled = spelledIn(out[i], same)
	}
	return orderedGroups(out, f.GroupOrder)
}

// own is the group with lists of its own. f.Groups is the providers.json
// every look-up shares while a request holds the catalog (heldOf), so a
// caller changing its group in place — the TUI deleting a rule, SaveGroup
// cleaning one — would change it for every reader in that while, and keep
// the change there when the save failed.
func (g Group) own() Group {
	g.Members = slices.Clone(g.Members)
	g.Match = slices.Clone(g.Match)
	g.Matched = slices.Clone(g.Matched)
	g.Placed = slices.Clone(g.Placed)
	g.Off = slices.Clone(g.Off)
	g.Levels = slices.Clone(g.Levels)
	g.Fast = slices.Clone(g.Fast)
	g.Ultra = slices.Clone(g.Ultra)
	g.Standard = slices.Clone(g.Standard)
	g.Accounts = slices.Clone(g.Accounts)
	g.Keys = slices.Clone(g.Keys)
	g.Seen = slices.Clone(g.Seen)
	g.Former = slices.Clone(g.Former)
	g.Weights = maps.Clone(g.Weights)
	g.EffortMaps = renamedEffortMaps(g.EffortMaps, func(m string) string { return m })
	g.Rules = slices.Clone(g.Rules)
	for i, r := range g.Rules {
		g.Rules[i].Agents = slices.Clone(r.Agents)
		g.Rules[i].Folders = slices.Clone(r.Folders)
		g.Rules[i].ExceptFolders = slices.Clone(r.ExceptFolders)
		g.Rules[i].More = slices.Clone(r.More)
		g.Rules[i].Where = slices.Clone(r.Where)
		if r.Time != nil {
			w := *r.Time
			w.Days = slices.Clone(w.Days)
			g.Rules[i].Time = &w
		}
	}
	return g
}

// A Group's Redact: what a request through it is masked by.
const (
	RedactOn     = "on"     // masked as Settings say, whatever its provider says
	RedactOff    = "off"    // sent as written
	RedactFollow = "follow" // saved: clears it, the providers' own say
)

// RedactWith is what two say of masking together: on wins over off, and
// either over nothing.
func RedactWith(a, b string) string {
	if a == RedactOn || b == RedactOn {
		return RedactOn
	}
	if a == RedactOff || b == RedactOff {
		return RedactOff
	}
	return ""
}

// Masking is what the groups the member is reached through say of
// masking, all its places counted (Also, the same model met again in
// another group): RedactOn if any says so, RedactOff only if all do, else
// "". The model's provider is the same in each place.
func (m Member) Masking() string {
	out := m.Redact
	for _, o := range m.Also {
		switch o := o.Masking(); {
		case o == RedactOn || out == RedactOn:
			out = RedactOn
		case o != out:
			out = ""
		}
	}
	return out
}

// Unmasked says a request to the member goes as written: its groups say
// so (Masking), or none says otherwise and its provider is set to send
// unmasked (Provider.SkipsRedaction).
func (m Member) Unmasked() bool { return UnmaskedBy(m.Masking(), m.Provider) }

// UnmaskedBy says a request to p goes as written under what groups say of
// masking (Group.Redact, Member.Masking): RedactOn never, RedactOff
// always, else as p is set.
func UnmaskedBy(redact string, p Provider) bool {
	switch redact {
	case RedactOn:
		return false
	case RedactOff:
		return true
	}
	return p.SkipsRedaction()
}

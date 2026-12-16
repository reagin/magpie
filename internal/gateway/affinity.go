package gateway

// Affinity: a conversation stays with the key or account that answered it,
// so that what the vendor cached of it — the whole conversation so far, on
// every request — is read again rather than sent afresh to someone else
// and paid for in full. Routing still decides who goes first when nobody
// has answered yet, and whenever the one that did is resting or all but
// used up.
//
// How long it stays is the provider's or group's affinity: for the whole
// session; within a turn only — while the agent sends tool results back,
// until the user speaks again; never; or, by default, worked out from the
// conversation itself: within a turn always, and across turns while what
// the vendor said it read from its cache the last time, or wrote to it, is
// worth keeping and not yet gone cold. Written counts as read: a first
// turn reads nothing and writes the whole prompt, which the next turn
// reads if it stays (vilicvane on Discord: the second turn moved, and the
// cache just built was thrown away). A vendor that keeps a prompt cached
// without reporting it — OpenAI's automatic prefix cache, Gemini — says
// neither of a turn that read nothing, and what its cache holds then is
// the prompt that turn was sent: that counts as written too, so its next
// turn stays rather than building the cache afresh elsewhere.
//
// Who answered is kept on disk as well (affinity.json, next to the
// providers), so a restart — an update's included — doesn't hand a
// conversation to whoever routing puts first while the vendor still has
// it cached at the one before (vincentzhang on Discord).

import (
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

const (
	// cacheWorth is how many tokens read from the vendor's cache, or
	// written to it — or, from a vendor that reports neither, sent — make
	// a conversation worth keeping where it is across turns.
	cacheWorth = 1024
	// cacheCold is how long a vendor keeps a prompt cached without it being
	// read: five minutes at Anthropic and at OpenAI, the shortest there is.
	cacheCold = 5 * time.Minute
	// chatGPTCold is how long the ChatGPT backend keeps a Codex
	// conversation's prompt cached without it being read. Measured on a
	// real account (10-27, gpt-5.6-terra), a Codex thread left 7, 12, 25,
	// 45 and 60 minutes read back from cache all it had sent before (79–99%
	// of each request), so it is
	// held for the hour measured, not cacheCold's five minutes.
	// Moving a conversation between two ChatGPT accounts after five
	// minutes sent its whole context to the other uncached, and the
	// reasoning the first had sealed was refused there (leelantao on X:
	// two Plus accounts' allowance spent 90% in a day).
	chatGPTCold = time.Hour
	// deepseekCold is how long DeepSeek's own API keeps a conversation's
	// prefix cached without it being read. Its context caching guide
	// (api-docs.deepseek.com/guides/kv_cache, read 10-31) says an unused
	// cache is cleared "usually within a few hours to a few days", and a
	// real Claude Code conversation on deepseek-v4-pro (10-31) read back
	// 98–99% of its prompt after 7 and 26 minutes idle. Moving it to
	// another DeepSeek key after five minutes sent it all again uncached.
	deepseekCold = time.Hour
	// cacheHour is how long Anthropic keeps what was written with
	// cache_control's ttl "1h" (cache_creation's ephemeral_1h_input_tokens)
	// without it being read, as Claude Code asks of a subscription (#2302)
	cacheHour = time.Hour
	// stickKeep is how long a conversation's last answerer is remembered,
	// counted from its last answer: a binding in use is renewed by every
	// answer. A long task is often picked up again after a weekend or a
	// week, and a binding gone by then moves it to another provider, which
	// refuses the reasoning the first sealed (invalid_encrypted_content;
	// npikng161274 on X).
	stickKeep = 30 * 24 * time.Hour
	// sticksKept is how many conversations, the latest, are kept on disk.
	sticksKept = 4096
)

// coldAfter is how long p's vendor keeps a prompt cached without it being
// read: cacheCold, chatGPTCold for a ChatGPT account, or deepseekCold on
// DeepSeek's own API.
func coldAfter(p provider.Provider) time.Duration {
	if p.Account != nil && p.Account.Agent == "codex" {
		return chatGPTCold
	}
	if p.VendorHost() == wire.DeepSeekHost {
		return deepseekCold
	}
	return cacheCold
}

// Affinity is what the trace tells of a request's conversation and whether
// it stayed with who answered it last.
type Affinity struct {
	Mode       string    `json:"mode"`             // the provider's or group's: "", session, turn, off
	Turn       int       `json:"turn"`             // the user's turns in the conversation so far
	Within     bool      `json:"within,omitempty"` // the agent sending tool results back: mid-turn
	Last       string    `json:"last,omitempty"`   // who answered the conversation last
	LastTurn   int       `json:"lastTurn,omitempty"`
	At         time.Time `json:"at,omitempty"`         // when
	CacheRead  int       `json:"cacheRead,omitempty"`  // tokens that answer read from the vendor's cache
	CacheWrite int       `json:"cacheWrite,omitempty"` // and wrote to it, or was sent where none is
	Kept       bool      `json:"kept,omitempty"`       // Last was put first for it
	// Why it was kept — "session", "turn", "cache" — or not: "off", "first"
	// (nobody has answered it yet), "new-turn", "no-cache" (the vendor
	// read and wrote too little of its cache to keep, or was sent too
	// little for a cache it keeps without saying so), "cold" (too long
	// ago), "resting", "spent", "gone" (no longer one to route to),
	// "main" (a provider's fallback answered it, and the provider's own
	// model is ready again: backToMain), "order" (a later member of a
	// group routed In order answered it, and a member ahead is ready
	// again at a new turn: backToFirst), "back" (a member of a group
	// routed any other way stood in for one listed ahead of it that
	// couldn't take the conversation, and a member ahead is ready first
	// at a new turn: backFromStandIn), "hours" (a group's rule by hours
	// sent its last turn there and they are over: RuleHit.Ended),
	// "credits" (a Codex account gone
	// onto its credits answered it, set to spend them only after
	// everything else, and one not on its credits leads: lastBehind),
	// "busy" (its plugin says the model is busier than settings.BusyLoad
	// and one that isn't leads, at a new turn: busyBehind),
	// "strict" (Stays: Strict, kept whatever it is), "lead" (put with the
	// key or account its session's main conversation is on: withSession),
	// "probe" (a group or keys routed Speed first gave its turn to one not
	// measured lately, at a new turn: probeLead), "measured" (that probe
	// answered the last turn, and routing puts another first now).
	Why string `json:"why"`
	// pin is the account the gone one named by X-Magpie-Account, for the
	// refusal of a strict group set to refuse it (goneError)
	pin string
	// Spread is, for a new conversation ("first") a session kept whole put
	// on the key or account the fewest others are on (leastHeld), how many
	// were ahead of it: the order's next Spread, passed over for the
	// conversations they hold, which the Routing page says on their rows.
	Spread int `json:"spread,omitempty"`
	// Main is, for a conversation kept strictly on a provider's fallback,
	// the provider's own key or account that is ready again: it would have
	// gone back to it ("main") but for Stays: Strict, which the Routing
	// page says.
	Main *Weighed `json:"main,omitempty"`
	// LeadModel is, for Why "lead", the model of the session's main
	// conversation, whose key or account this call went to (withSession).
	LeadModel string `json:"leadModel,omitempty"`
	// Forked is, for Why "strict", that the conversation is a fork of
	// another nobody had answered under its own id yet, kept on the
	// account the one it branched from is on (forkOf)
	Forked bool `json:"forked,omitempty"`
}

type stick struct {
	rest       string
	who        string // the key or account, however many were on
	model      string // the model it answered as: a group may have several on one account
	effort     string // the effort the group's member it answered as is fixed at
	turn       int
	at         time.Time
	cacheRead  int
	cacheWrite int
	hour       hourCache
	// stoodIn: it answered while a member the group lists ahead of its
	// own couldn't take the conversation (standsInFor), or answered it
	// on after one that had: a stand-in, given back at a new turn once a
	// member ahead is ready (backFromStandIn). Kept on disk too
	stoodIn bool
	// probed: it answered as a Speed first probe put it first, to be
	// measured (probeLead), or answered on within that turn: at the next
	// turn the conversation goes where routing puts first, whatever it
	// cached ("measured"). Kept on disk too
	probed bool
	// pin is the account its member named on another magpie by its own
	// X-Magpie-Account header when it answered (pinOf): under Stays:
	// Strict the member pinned to another since is that account gone,
	// not the same one (Anifalak on Discord). Kept on disk too
	pin string
}

// hourCache is the part of a conversation's prompt the vendor said it keeps
// for an hour: Anthropic's ephemeral_1h_input_tokens, with what was read
// before them, since its 1-hour breakpoints come before any 5-minute one.
// It stays warm past cacheCold, until an hour after it was last written or
// read (#2302: Stays: Auto moved a conversation as "cold" 5 minutes after
// a 1-hour write). Vendors that report no 1-hour write never have one.
type hourCache struct {
	tokens int
	at     time.Time
}

// after is what is kept for an hour once a reply with usage u came at now.
// A reply that wrote for an hour keeps all it read and that; one that read
// the whole of what was kept refreshes it; one that read less no longer
// starts with it (moved, compacted), and it is gone.
func (h hourCache) after(u ir.Usage, now time.Time) hourCache {
	switch {
	case u.CacheWrite1h > 0:
		return hourCache{tokens: u.CacheRead + u.CacheWrite1h, at: now}
	case h.tokens > 0 && now.Sub(h.at) <= cacheHour && u.CacheRead >= h.tokens:
		return hourCache{tokens: h.tokens, at: now}
	}
	return hourCache{}
}

// warm is whether enough is still kept at now to stay for.
func (h hourCache) warm(now time.Time) bool {
	return h.tokens >= cacheWorth && now.Sub(h.at) <= cacheHour
}

// affine puts first whoever answered the conversation last, while its
// affinity says to keep it there. Its turn is counted in written, the body
// as the agent wrote it, which the turn's folder is read from too
// (dirOf): one parse of a held body serves both (factsOf), where counting
// it in the masked body parsed the conversation a second time, ~27 MB
// more for each 4 MB Codex request in flight. inOrder: the request is to
// a routing group, or a provider's keys or accounts, set to In order,
// whose order the user chose (backToFirst).
func (s *Server) affine(scope, mode string, rotate, spread, inOrder, hoursOver bool, in http.Header, from provider.Protocol, body, written []byte, cs []candidate, pl planned) ([]candidate, planned, *Affinity, string) {
	return s.affineAt(stickKey(scope, in, body), scope, mode, rotate, spread, inOrder, hoursOver, in, from, written, cs, pl)
}

// affineAt is affine of the conversation stickKey names key.
func (s *Server) affineAt(key, scope, mode string, rotate, spread, inOrder, hoursOver bool, in http.Header, from provider.Protocol, written []byte, cs []candidate, pl planned) ([]candidate, planned, *Affinity, string) {
	a := &Affinity{Mode: mode}
	a.Turn, a.Within = turnOf(from, written)
	var st stick
	var had bool
	if mode == provider.AffinityStrict {
		st, had, a.Forked = s.strictStick(scope, in, key, written)
	} else {
		s.sticks.Lock()
		st, had = s.stickOf(key)
		s.sticks.Unlock()
	}
	if had && time.Since(st.at) > stickKeep {
		had = false
	}
	if had && mode == "" && !a.Within && (reorderedSince(st, cs) || reroutedSince(scope, st)) {
		// the user put the accounts in another order after this
		// conversation was last answered: the order they chose counts at
		// its next turn, whatever the old answerer cached (Richyisaflower
		// on X: B moved above A, the conversation went on to A); or
		// changed the group's routing (#6708). Session and Strict, the
		// user's own, and a turn under way keep it
		had = false
	}
	if had {
		a.Last, a.LastTurn, a.At, a.CacheRead, a.CacheWrite = st.rest, st.turn, st.at, st.cacheRead, st.cacheWrite
	}
	// the account and the model that answered: a group with Opus and
	// Sonnet both on one Claude account, a rule sending the turn to Opus,
	// had the turn's next request kept to the account and so to Sonnet,
	// its first member there; the account alone when the model is gone,
	// and behind a remote magpie the provider there alone (sameVendor)
	at := -1
	for _, same := range []func(candidate) bool{
		func(c candidate) bool { return c.who() == st.who && c.model == st.model && c.effort == st.effort },
		func(c candidate) bool { return c.who() == st.who && c.model == st.model },
		func(c candidate) bool { return c.sameVendor(st.who, st.model) },
	} {
		for i, c := range cs {
			if had && at < 0 && same(c) && (mode != provider.AffinityStrict || st.pinned(c)) {
				at, a.Last = i, c.rest // as it goes by now
			}
		}
	}
	switch {
	case mode == provider.AffinityOff:
		a.Why = "off"
	case !had:
		a.Why = "first"
	case at < 0:
		a.Why, a.pin = "gone", st.pin
	case mode == provider.AffinityStrict:
		// whatever it is — resting, all but used up, past its cap
		// (strictKeep) — it is the one asked (#1797)
		a.Why = "strict"
		if !a.Within && backToMain(pl.order, at) {
			// a fallback the user's own Strict keeps the conversation on,
			// the provider ready again: said, not overridden
			m := pl.order[0]
			a.Main = &m
		}
	case pl.order[at].Rest != nil:
		// before "reserve": a kept account that rests is made a reserve
		// for it (keepAtOnce), and the conversation it answered, going
		// to the reserve now, read "reserve", as if the reserve kept it
		// (NiroD721 on X)
		a.Why = "resting"
	case at < len(pl.order) && pl.order[at].Reserve > 0:
		// held back, its provider's accounts at once taken by those
		// before it (keepAtOnce): asked when they all failed, it keeps no
		// conversation, which goes back to them whatever it cached
		// (01huadalang on Discord: a third ZCode account in use at once
		// had the address banned). Strict, the user's own, keeps it
		a.Why = "reserve"
	case lastBehind(pl.order, at):
		// a Codex account gone onto its credits, which the user set to
		// spend only after everything else (creditsLast): whatever it
		// has cached, the conversation goes to one not on its credits,
		// within a turn too, as that is what the credits would pay for
		a.Why = "credits"
	case !a.Within && busyBehind(pl.order, at):
		// its plugin says the model is busy past the user's BusyLoad,
		// and one that isn't leads: the next turn goes there rather than
		// wait in the vendor's queue (axelburks on Discord). Within a
		// turn it stays, on the reasoning it sealed for the tool loop
		a.Why = "busy"
	case !a.Within && backToMain(pl.order, at):
		// a provider's fallback is its emergency path, not a place a
		// conversation stays: once one of the provider's own keys or
		// accounts is ready again (its rest over, its quota back) the
		// user's next turn goes to it, whatever the fallback has cached
		// (01huadalang on Discord). Within a turn it stays where it is:
		// the turn's tool loop runs on the reasoning the fallback sealed
		// for it, which the provider can't read, and the whole prompt is
		// sent afresh to the provider at the next turn all the same
		a.Why = "main"
	case !a.Within && inOrder && mode == "" && pl.order[at].PlanPeak == nil && backToFirst(cs, pl.order, at, !strings.HasPrefix(scope, provider.GroupPrefix)) && (strings.HasPrefix(scope, provider.GroupPrefix) || cacheHolds(st, cs[at].p)):
		// a group set to In order tries its members in the order the user
		// put them in: a conversation that went to a later member while
		// the first couldn't take it (a 429, a 5xx, a rest) goes back to
		// the first at its next turn once that one is ready, whatever the
		// later one cached, as a provider's fallback gives it back (main).
		// Kept by its cache, a Claude Code session stayed on the later
		// member for good after one failure of the first (yyhhyyyyyy on
		// Discord: an API key first, a Claude subscription second, 8 of 10
		// requests on the subscription). Within a turn it stays, on the
		// reasoning the later member sealed; Stays: Session or Strict,
		// the user's own, keep it where it is. A provider's own keys or
		// accounts routed In order do the same (CryptoSarom on X); only
		// a cache that would keep it is overridden, so one gone cold or
		// never written is still told as that. One the first is ahead of
		// only for its plan's peak hours (peak.go) isn't moved off its
		// cache: sending the whole prompt again to the other plan costs
		// more than the hours save
		a.Why = "order"
	case !a.Within && !inOrder && !rotate && mode == "" && st.stoodIn && backFromStandIn(cs, pl.order, at):
		// a member listed after another, in a group routed Smart or any
		// way but In order (whose order is the list's: backToFirst) or
		// In turn (whose next turn goes round), that took the
		// conversation only as the ones ahead couldn't (a 429, a rest,
		// an allowance used up: standsInFor) gives it back at its next
		// turn once routing puts a member ahead of it first again,
		// whatever it cached: kept by its cache, a Codex session that
		// fell over to the group's backup in an outage stayed on the
		// backup after Codex was back (01huadalang on Discord). One
		// routing put first on its own merits, not standing in, keeps
		// its cache as before; within a turn it stays, and Stays:
		// Session or Strict, the user's own, keep it where it is
		a.Why = "back"
	case !a.Within && hoursOver && !rotate && mode == "" && at > 0:
		// a rule's hours sent the conversation's last turn here, and they
		// are over (RuleHit.Ended; MinglunZhu on X: a cheaper provider at
		// night, the usual one by day): the new turn goes where the group
		// routes it, whatever this one cached, or a conversation begun at
		// night stayed on the night's provider all day by its cache.
		// Within a turn it stays; Stays: Session and Strict, the user's
		// own, keep it where it is
		a.Why = "hours"
	case !a.Within && !rotate && mode == "" && at > 0 && probeLead(cs[0]) && pl.order[0].Rest == nil:
		// Speed first gives one request in routes.ProbeEvery of those it
		// decides to one not measured lately, and a new turn is one: kept
		// for its cache, an agent's session never had another tried at
		// all, every request after its first kept for its cache or its
		// turn (lileo on Discord, twice). The turn goes to the probe's,
		// sent the conversation afresh; its tool rounds stay on it, and
		// the next turn goes where routing puts first ("measured").
		// Within a turn it stays, and the probe's turn goes to the next
		// request (speedKept); Stays: Session or Strict, the user's own,
		// keep it where it is
		a.Why = "probe"
	case !a.Within && !rotate && mode == "" && at > 0 && st.probed && pl.order[0].Rest == nil && !pl.order[0].Aside:
		// a probe's turn answered it, so its member is measured now: the
		// turn after goes where routing puts first by speed, as it would
		// have gone but for the probe, not kept on the probe's cache
		a.Why = "measured"
	case at > 0 && pl.order[at].Known && pl.order[at].Used >= provider.SpentShareOf(cs[at].p.Routing) && !pl.order[at].CreditsFirst:
		// all but used up, and put behind another: first still — the
		// one key or account it has (#1016), or every one used up — it
		// doesn't move
		a.Why = "spent"
	case mode == provider.AffinitySession:
		a.Why = "session"
	case a.Within:
		a.Why = "turn"
	case mode == provider.AffinityTurn, rotate:
		a.Why = "new-turn"
	case st.cacheRead+st.cacheWrite < cacheWorth:
		// what it wrote counts with what it read: the cache a first turn
		// built is there for the next to read
		a.Why = "no-cache"
	case time.Since(st.at) > coldAfter(cs[at].p) && !st.hour.warm(time.Now()):
		// past what the vendor keeps unread (five minutes, longer at
		// the ChatGPT backend), kept still where the vendor said it
		// keeps enough for an hour (#2302)
		a.Why = "cold"
	default:
		a.Why = "cache"
	}
	switch a.Why {
	case "session", "turn", "cache":
		a.Kept = true
		if a.Why != "cache" || probedOrder(cs) {
			// a new turn kept for its cache is a request Speed first
			// counts, as it may move one ("probe"); a probe's turn that
			// falls on one kept all the same goes to the next
			speedKept(cs)
		}
		if at > 0 {
			weightedKept(cs[0], cs[at])
			cs = append(append([]candidate{cs[at]}, cs[:at]...), cs[at+1:]...)
			order := append(append([]Weighed{pl.order[at]}, pl.order[:at]...), pl.order[at+1:]...)
			pl.order = order
		}
		for j := range pl.order {
			pl.order[j].Turn = false // kept, whoever's turn it was
		}
	case "strict":
		a.Kept = true
		speedKept(cs)
		if at > 0 {
			weightedKept(cs[0], cs[at])
		}
		cs, pl = strictOnly(cs, pl, at)
	case "new-turn":
		if rotate {
			cs, pl = after(cs, pl, at)
		}
	case "first":
		switch {
		case rotate:
			cs, pl = s.leastHeld(scope, key, cs, pl, false)
		case (spread || mode == provider.AffinityStrict) && strings.Contains(key, "|agent:"):
			// a subagent goes with its session's account, not to another
			// as a session of its own: under Strict whatever the routing,
			// its compaction included (Claude Code compacts a subagent's
			// conversation under its agent id)
			cs, pl = s.withLead(key, cs, pl)
		case spread:
			cs, pl, a.Spread = s.leastHeldAt(scope, key, cs, pl, true)
		}
	}
	if !rotate {
		cs, pl = s.withSession(scope, key, sessionNamed(in), a, st, had, cs, pl)
	}
	return cs, pl, a, key
}

// backToMain says whether the one that answered last, order[at], is a
// provider's fallback while the provider's own model stands first, ready:
// restLast puts a resting one behind every ready one, so the first is the
// provider's own only when it can take the request. A routing group's
// members are never fallbacks, so its own affinity is as it was.
func backToMain(order []Weighed, at int) bool {
	return at > 0 && at < len(order) && order[at].Fallback && !order[0].Fallback && order[0].Rest == nil
}

// backToFirst says whether, in a group routed In order, the one ready
// first, order[0], is a member of the group ahead of the member that
// answered last, cs[at]: another member, not another key or account of
// the same one (a provider's keys, a group in the group, keep their own
// affinity). accounts: a provider's own keys or accounts routed In order,
// where the first is another key or account of the provider's own, not a
// fallback. restLast puts a resting one behind every ready one, so the
// first is ready only when it isn't resting.
func backToFirst(cs []candidate, order []Weighed, at int, accounts bool) bool {
	if at <= 0 || at >= len(order) || at >= len(cs) || order[0].Rest != nil || order[0].Aside {
		return false
	}
	if accounts {
		return !order[0].Fallback && !order[at].Fallback && cs[0].who() != cs[at].who()
	}
	member := func(i int) string {
		if len(order[i].Via) > 0 {
			return provider.GroupPrefix + order[i].Via[0]
		}
		return cs[i].p.ID + "/" + provider.WithMemberEffort(cs[i].model, cs[i].effort)
	}
	return member(0) != member(at)
}

// backFromStandIn says whether, in a group, the one ready first,
// order[0], is of a member the group lists ahead of the member of the
// one that answered last, cs[at]: not another key or account of the same
// member, nor of one listed after it. restLast puts a resting one behind
// every ready one, so the first is ready only when it isn't resting.
func backFromStandIn(cs []candidate, order []Weighed, at int) bool {
	if at <= 0 || at >= len(order) || at >= len(cs) || order[0].Rest != nil || order[0].Aside {
		return false
	}
	return cs[0].place > 0 && cs[0].place < cs[at].place
}

// standsInFor says whether c, which answered, did so standing in for a
// member of its group listed ahead of its own: one of the plan's (cs and
// order, as planned for the request) was resting, or all but used up, as
// it answered. A failure that has a try go on to the next rests the one
// that failed (restAfter), so a member ahead that failed this request is
// resting by then. A member routing put first while the ones ahead of it
// were ready and had room is no stand-in, whatever the order.
func standsInFor(c candidate, cs []candidate, order []Weighed) bool {
	if c.place <= 1 {
		return false
	}
	for _, o := range cs {
		if o.place <= 0 || o.place >= c.place {
			continue
		}
		if _, resting := restingOf(o); resting {
			return true
		}
		for _, w := range order {
			if w.ID == o.rest && w.Model == o.model && w.Fixed == o.effort {
				if w.Rest != nil || w.Known && w.Used >= provider.SpentShareOf(o.p.Routing) && !w.CreditsFirst {
					return true
				}
				break
			}
		}
	}
	return false
}

// after puts first the one after cs[at], round from the end, that isn't
// resting, nor a fallback while the provider's own leads (standsIn).
func after(cs []candidate, pl planned, at int) ([]candidate, planned) {
	for d := 1; d < len(cs); d++ {
		i := (at + d) % len(cs)
		if pl.order[i].Rest != nil || pl.order[i].Aside || standsIn(pl.order, i) || lastBehind(pl.order, i) || busyBehind(pl.order, i) {
			continue // a turn goes round the keys routed over only
		}
		if i > 0 {
			cs = append(append([]candidate{cs[i]}, cs[:i]...), cs[i+1:]...)
			pl.order = append(append([]Weighed{pl.order[i]}, pl.order[:i]...), pl.order[i+1:]...)
		}
		for j := range pl.order {
			pl.order[j].Turn = j == 0 // its turn after the last's, not by the count
		}
		break
	}
	return cs, pl
}

// answered remembers who answered a conversation, and what it read from
// the vendor's cache and wrote to it doing so — u. A vendor that keeps a
// prompt cached without reporting it — OpenAI's automatic prefix cache,
// Gemini — says neither of a turn that read none: what its cache holds
// then is the prompt that turn was sent, and that stands for the write, so
// the next turn stays to read it rather than moving as no-cache and
// building it afresh elsewhere. A reply that reports no usage at all
// (Input 0) counts as no cache, as it did.
func (s *Server) answered(key string, c candidate, turn int, u ir.Usage) {
	s.answeredStanding(key, c, turn, u, false, false)
}

// answeredStanding is answered, with whether c stood in for a member
// listed ahead of its own (standsInFor), and whether the request was
// within a turn (Affinity.Within), which a probe's mark lasts through.
func (s *Server) answeredStanding(key string, c candidate, turn int, u ir.Usage, stoodIn, within bool) {
	probed := probeLead(c)
	cacheRead, cacheWrite := u.CacheRead, u.CacheWrite
	if cacheRead == 0 && cacheWrite == 0 {
		cacheWrite = u.Input
	}
	now := time.Now()
	s.sticks.Lock()
	var hour hourCache
	if st, ok := s.sticks.m[key]; ok && st.who == c.who() && st.model == c.model {
		hour = st.hour // a cache is the account's, of the model
		// a stand-in that answers the conversation on is a stand-in
		// still: the member it stood in for, back and put behind it
		// meanwhile by routing, is given it once routing puts it first
		stoodIn = stoodIn || st.stoodIn
		// a probe's turn's tool rounds are the probe's still
		probed = probed || within && st.probed
	}
	hour = hour.after(u, now)
	s.sticks.m[key] = stick{rest: c.rest, who: c.who(), model: c.model, effort: c.effort, turn: turn, at: now, cacheRead: cacheRead, cacheWrite: cacheWrite, hour: hour, stoodIn: stoodIn, probed: probed, pin: pinOf(c.p)}
	delete(s.sticks.opening, key)
	if len(s.sticks.m) > 4096 {
		for k, st := range s.sticks.m {
			if now.Sub(st.at) > stickKeep {
				delete(s.sticks.m, k)
			}
		}
	}
	s.sticks.Unlock()
	s.noteSticks()
}

// unanswered forgets that c answered a conversation, when its reply to it
// broke off (#733): the agent's retry goes by routing again, not back to
// the one that just failed it. The account alone is enough: affine's
// widest match keeps a conversation on an account whose answerer's model
// has since left the group, so a stick that only matched by its model
// would leave the next request kept on the account that just broke off.
// opened ends a request's part in leastHeld's count of conversations being
// opened, however it ended.
func (s *Server) opened(key string) {
	s.sticks.Lock()
	delete(s.sticks.opening, key)
	s.sticks.Unlock()
}

func (s *Server) unanswered(key string, c candidate) {
	s.sticks.Lock()
	st, ok := s.stickOf(key)
	ok = ok && c.sameVendor(st.who, st.model)
	if ok {
		delete(s.sticks.m, key)
	}
	s.sticks.Unlock()
	if ok {
		s.noteSticks()
	}
}

// keptAgain says whether c, having failed through hw, is asked once more
// after a moment before the request moves on, and how long that moment is:
// c is the key or account (and model) the conversation was kept on for
// what its vendor cached of it (aff.Kept: Stays Auto with a warm cache,
// Session, or within a turn), not asked again so already (asked), and the
// failure is one that may be gone a moment later (busy: overloaded, a 5xx
// that says nothing of quota, timed out) and not a rate limit, which rests
// and moves as before. Moved at once, the next one is sent the whole
// conversation uncached, and within a turn may refuse the reasoning the
// first sealed; a moment's wait costs far less. Strict needs none of it:
// its one is the last left, asked again as the last one is.
func keptAgain(aff *Affinity, c candidate, hw *holdWriter, asked bool) (time.Duration, bool) {
	if asked || aff == nil || !aff.Kept || aff.Why == "strict" || c.rest != aff.Last || c.p.RetryInPlaceOff {
		return 0, false
	}
	if !hw.failed() || hw.turnedAway || hw.refused || hw.code() == http.StatusTooManyRequests || !busy(hw.code(), hw.errBody()) {
		return 0, false
	}
	return passing(hw.code(), hw.header, hw.errBody(), 0)
}

// staysWithin keeps a tool-result request on the account holding its turn
// while its lane is full (#9058). QueueWait still bounds that wait; a new
// turn or a candidate reached after a failure gives way as before.
func staysWithin(aff *Affinity, c candidate) bool {
	return aff != nil && aff.Kept && aff.Within && c.rest == aff.Last
}

// cacheHolds says whether what the conversation has cached would keep it
// where it is: enough written or read (cacheWorth), and not gone cold
// (coldAfter, or kept for an hour: #2302). The "no-cache" and "cold"
// cases of affine read the same.
func cacheHolds(st stick, p provider.Provider) bool {
	return st.cacheRead+st.cacheWrite >= cacheWorth && (time.Since(st.at) <= coldAfter(p) || st.hour.warm(time.Now()))
}

// reorderedSince: the user changed the order of the accounts of the
// provider that last answered st after it did. Only that provider's
// reorder counts: one of another provider's moves no conversation here.
// reroutedSince says whether the user changed the routing of the group
// scope is (Group.RoutedAt) after the conversation was last answered: the
// new routing counts at its next turn, as a reorder does (#6708).
func reroutedSince(scope string, st stick) bool {
	gid, ok := strings.CutPrefix(scope, provider.GroupPrefix)
	return ok && st.at.Before(provider.GroupRoutedAt(gid))
}

func reorderedSince(st stick, cs []candidate) bool {
	for _, c := range cs {
		if c.who() == st.who {
			return st.at.Before(provider.ReorderedAt(c.p.ID))
		}
	}
	return false
}

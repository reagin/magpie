package gateway

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// heldFor is how long after its last answer a conversation still counts as
// holding the one that answered it: a session whose user is reading or
// typing is still going.
const heldFor = 30 * time.Minute

// leastHeld puts first, for a conversation nobody has answered yet, the
// one in turn that the fewest other conversations in scope are held on
// (#946): in turn counts requests, not conversations, so a second session
// started after the first had sent an even number of them went to the
// model the first was kept on. Of those held on as few, routing's order
// stands. A conversation whose first request is still out counts where it
// was sent (sticks.opening, under key until opened ends it): many started
// at once all went to the one holding the fewest before any of them was
// answered (#1342: 24 requests at once over 5 accounts). A fallback is
// none of those while the provider's own leads (standsIn): held by nobody,
// it was the one held on fewest.
//
// ready is for a conversation kept for the whole session (spreadsSessions):
// it goes only to one routing would put a new conversation on as well —
// not a fallback while the provider's own model leads, nor one used past
// lowShare, which Smart puts behind for new conversations — and routing's
// order is otherwise as it was, its turn marks too.
func (s *Server) leastHeld(scope, key string, cs []candidate, pl planned, ready bool) ([]candidate, planned) {
	cs, pl, _ = s.leastHeldAt(scope, key, cs, pl, ready)
	return cs, pl
}

// leastHeldAt is leastHeld, which also says how many were ahead of the
// one it put first (0 when it moved none): order[1:n+1] after it, the
// ones a new conversation passed over for the others they are on.
func (s *Server) leastHeldAt(scope, key string, cs []candidate, pl planned, ready bool) ([]candidate, planned, int) {
	if len(cs) < 2 || len(pl.order) < len(cs) {
		return cs, pl, 0
	}
	if strings.HasPrefix(scope, provider.GroupPrefix) {
		if g, ms, ok := provider.FindGroup(scope); ok {
			if pl.grouped { // as it was planned: by the calling key's routing, it may be
				g.Routing = pl.routing
			}
			for _, m := range ms {
				// a group in the group, or a provider routed its own way:
				// its own routing orders its models or keys (#576)
				if len(m.Path) > 1 || ownRouting(m.Provider, g) {
					return cs, pl, 0
				}
			}
		}
	}
	now := time.Now()
	// in turn spreads over the members, each model its own (#946); a
	// session kept whole spreads over what is spent: members on one key
	// or account, drawing on one allowance, are one, and a new
	// conversation stays on the first of them (Dazzle_sys on X: GPT-6.2
	// Sol and GPT-6 Luna on one Codex account, a second session went to
	// Luna)
	member := func(who, model, effort string) string { return who + "/" + provider.WithMemberEffort(model, effort) }
	spent := map[string]string{}
	if ready {
		for _, c := range cs {
			spent[c.who()+"/"+c.model] = c.who() + "/" + spendsOn(c)
		}
	}
	seatOf := func(who, model, effort string) string {
		if seat, ok := spent[who+"/"+model]; ok {
			return seat
		}
		return member(who, model, effort)
	}
	held := map[string]int{}
	s.sticks.Lock()
	defer s.sticks.Unlock()
	for _, m := range []map[string]stick{s.sticks.m, s.sticks.opening} {
		for k, st := range m {
			if strings.HasPrefix(k, scope+"|") && now.Sub(st.at) <= heldFor && !(ready && strings.Contains(k, "|agent:")) {
				held[seatOf(st.who, st.model, st.effort)]++
			}
		}
	}
	defer func() {
		// counted from now until it is answered or ends
		s.sticks.opening[key] = stick{rest: cs[0].rest, who: cs[0].who(), model: cs[0].model, effort: cs[0].effort, at: now, pin: pinOf(cs[0].p)}
	}()
	if len(held) == 0 {
		return cs, pl, 0
	}
	seat := func(c candidate) string { return seatOf(c.who(), c.model, c.effort) }
	best := -1
	for i, c := range cs {
		if pl.order[i].Rest != nil || pl.order[i].Aside || standsIn(pl.order, i) || lastBehind(pl.order, i) || busyBehind(pl.order, i) || ready && i > 0 && !readyForNew(pl.order, i) {
			continue
		}
		if best < 0 || held[seat(c)] < held[seat(cs[best])] {
			best = i
		}
	}
	if best <= 0 {
		return cs, pl, 0
	}
	cs = append(append([]candidate{cs[best]}, cs[:best]...), cs[best+1:]...)
	pl.order = append(append([]Weighed{pl.order[best]}, pl.order[:best]...), pl.order[best+1:]...)
	if !ready {
		for j := range pl.order {
			pl.order[j].Turn = j == 0
		}
	}
	return cs, pl, best
}

// spendsOn names the part of its key's or account's allowance a
// candidate's model draws on: "" for the whole of it, the model's own
// windows when the account counts the model apart (Opus's own week,
// Antigravity's per-model quota), and the model itself for a free
// OpenRouter model, rate limited on its own.
func spendsOn(c candidate) string {
	if c.isOpenRouterFree() {
		return c.model
	}
	if c.p.Account == nil {
		return ""
	}
	return allowances(c.p.Account.UsageAgent())[c.p.Account.User].PoolOf(c.windowsModel())
}

// readyForNew says whether order[i], behind order[0], is one routing would
// put a new conversation on: not resting, nor a key for another protocol,
// nor a fallback while the provider's own model leads, nor used past
// lowShare unless it spends its credits first (Weighed.CreditsFirst) or
// is that low on its week alone, which Smart and Use before expiry keep
// with those that have room (Weighed.WeekLow), nor a key nothing is read
// of while one whose allowance is known leads (unreadBehind).
func readyForNew(order []Weighed, i int) bool {
	w := order[i]
	return w.Rest == nil && !w.Aside && !standsIn(order, i) && !(w.Known && w.Used >= lowShare && !w.CreditsFirst && !(w.WeekLow && w.Used < usedShare)) && !lastBehind(order, i) && !busyBehind(order, i) && !unreadBehind(order, i)
}

// unreadBehind says whether order[i] is a key (a relay, an API key: no
// account) that tells nothing of what it has left, while order[0] is one
// whose allowance is known: routing put it behind (Smart and Use before
// expiry keep one not known after those known, Least used first one with
// no share after those with room), as what a subscription has left is
// lost at its reset and a pay-as-you-go key's balance keeps. Spreading
// sessions (leastHeld) took it as one more seat, the one nobody was on, so
// under Stays: Session every other new conversation went to a relay while
// a Codex account had its week to spend (wangtufly on X). Keys alike, none
// read, still spread among themselves, as connor_yang's did.
func unreadBehind(order []Weighed, i int) bool {
	return i > 0 && i < len(order) && order[i].Kind != "account" && !order[i].Known && order[0].Known
}

// standsIn says whether order[i] is a provider's fallback while one of the
// provider's own keys or accounts leads, ready: restLast puts a resting
// one behind every ready one, so a fallback leads only when none of the
// provider's own can take the request. A fallback is the provider's
// emergency path, never a seat a round or a spread goes to: In turn's
// next turn (after) and its new conversation (leastHeld) took it for one
// more key, and sent every other turn to it, with the provider ready
// (01huadalang on Discord, 10-31).
func standsIn(order []Weighed, i int) bool {
	return i < len(order) && order[i].Fallback && !order[0].Fallback
}

// busyBehind says whether order[i] is a model its plugin says is busy
// (Weighed.Busy) while one that isn't leads: restLast put it behind the
// ready ones, and spreading conversations or taking turns never brings
// it forward past them.
func busyBehind(order []Weighed, i int) bool {
	return i > 0 && i < len(order) && order[i].Busy > 0 && order[0].Busy == 0
}

// lastBehind says whether order[i] is a Codex account on its credits set
// to spend them last (Weighed.CreditsLast) while one that isn't leads:
// restLast put it behind every such one, and spreading a conversation or
// taking a turn never brings it forward past them.
func lastBehind(order []Weighed, i int) bool {
	return i > 0 && i < len(order) && order[i].CreditsLast && !order[0].CreditsLast
}

// withLead puts first, for a subagent's conversation nobody has answered
// yet (a key stickKey gave "|agent:"), the key or account its session's
// lead is on, while that one is readyForNew: under spreadsSessions the
// session keeps its account, subagents included, rather than a subagent
// counted as a session of its own and sent to another.
func (s *Server) withLead(key string, cs []candidate, pl planned) ([]candidate, planned) {
	lead, _, _ := strings.Cut(key, "|agent:")
	s.sticks.Lock()
	st, ok := s.stickOf(lead)
	s.sticks.Unlock()
	if !ok || time.Since(st.at) > heldFor || len(pl.order) < len(cs) {
		return cs, pl
	}
	for i := 1; i < len(cs); i++ {
		if cs[i].who() == st.who && cs[i].model == st.model && cs[i].effort == st.effort && readyForNew(pl.order, i) {
			cs = append(append([]candidate{cs[i]}, cs[:i]...), cs[i+1:]...)
			pl.order = append(append([]Weighed{pl.order[i]}, pl.order[:i]...), pl.order[i+1:]...)
			break
		}
	}
	return cs, pl
}

// withSession puts first, for a conversation of a session whose main
// conversation is with another model, the key or account that main
// conversation is on (#5655, jerrychoi; iamnil on Discord): Claude
// Desktop's own Sonnet calls beside an Opus chat (desktop-beside), Claude
// Code's auto mode classifier, a title. A model's conversation is kept
// apart from the session's other models' (scope), so such a call was
// routed as a session of its own: put by leastHeld, or by Smart's order
// once its cache was cold, on the account the fewest others were on, it
// ran the session on two accounts at once, and the second one's 5 hours
// drained on calls the user never made there. One session is billed to
// one account, as a user who picked one in the menu expects, and as the
// vendor sees one client.
//
// The session's main conversation is its largest under another model's
// scope (what its vendor read and wrote of it), answered within heldFor,
// by the session's own id: a subagent (withLead) and a conversation known
// only by its body's hash have none (sessionNamed), since two unrelated
// conversations that open alike share a hash. A main conversation with
// less than cacheWorth kept has no cache to stay for, and goes where its
// own next turn is sent: it leads nothing. It leads only while larger than this
// one's, so the two never take turns following each other. It is
// followed while this conversation isn't held where it is otherwise:
// Stays: Strict, mid-turn on the reasoning one account sealed, or a
// rest, a reserve, credits a fallback routing put first for its own
// reason; and only to one routing would put a new conversation on
// (readyForNew), as the model routing put first. A conversation it moves
// off its own cache writes that once, where the session goes on reading
// it.
func (s *Server) withSession(scope, key string, named bool, a *Affinity, own stick, had bool, cs []candidate, pl planned) ([]candidate, planned) {
	switch a.Why {
	case "first", "gone", "cold", "no-cache", "cache", "session":
	default:
		return cs, pl
	}
	if !named || a.Within && a.Kept || len(cs) < 2 || len(pl.order) < len(cs) || strings.Contains(key, "|agent:") {
		return cs, pl
	}
	id := strings.TrimPrefix(key, scope+"|")
	if id == key || id == "" {
		return cs, pl
	}
	size := 0
	if had {
		size = own.cacheRead + own.cacheWrite
	}
	now := time.Now()
	s.sticks.Lock()
	defer s.sticks.Unlock()
	var lead stick
	found := false
	for k, st := range s.sticks.m {
		if k == key || !strings.HasSuffix(k, "|"+id) || strings.Contains(k, "|agent:") || now.Sub(st.at) > heldFor {
			continue
		}
		if n := st.cacheRead + st.cacheWrite; n >= cacheWorth && n > size && (!found || n > lead.cacheRead+lead.cacheWrite) {
			lead, found = st, true
		}
	}
	if !found {
		return cs, pl
	}
	// of the model routing put first: in a group, another member on the
	// lead's account is another model, which following never picks
	i := slices.IndexFunc(cs, func(c candidate) bool {
		return c.who() == lead.who && c.model == cs[0].model && c.effort == cs[0].effort
	})
	if i < 0 || i > 0 && !readyForNew(pl.order, i) {
		return cs, pl
	}
	if i > 0 {
		cs = append(append([]candidate{cs[i]}, cs[:i]...), cs[i+1:]...)
		pl.order = append(append([]Weighed{pl.order[i]}, pl.order[:i]...), pl.order[i+1:]...)
		for j := range pl.order {
			pl.order[j].Turn = false
		}
		if _, opening := s.sticks.opening[key]; opening {
			s.sticks.opening[key] = stick{rest: cs[0].rest, who: cs[0].who(), model: cs[0].model, effort: cs[0].effort, at: now, pin: pinOf(cs[0].p)}
		}
	}
	if a.Kept && i == 0 || !a.Kept && i == 0 && pl.order[0].Rest != nil {
		return cs, pl // where it is already
	}
	a.Kept, a.Why, a.LeadModel, a.Spread = false, "lead", lead.model, 0
	return cs, pl
}

// sessionNamed reports whether the request names its session in a header
// (sessionHeaders or X-Magpie-Session), where affinityID would otherwise
// be the hash of how the conversation opens.
func sessionNamed(in http.Header) bool {
	for _, h := range sessionHeaders {
		if sessionIn(in, h) != "" {
			return true
		}
	}
	return strings.TrimSpace(in.Get(SessionHeader)) != ""
}

// spreadsSessions says whether new conversations kept for the whole
// session (Stays: Session or Strict) go to the key, account or member the
// fewest others are on (leastHeld), under a routing that picks by what
// each has left: Smart, Least used first, Use before expiry. Several sessions
// started side by side then each keep an account of their own until its
// allowance runs out, as a user picking the mode with several accounts
// expects (connor_yang on Discord: three sessions on two of three
// accounts). In order, By weight, Free first, Speed first, Cheapest,
// Free, then cheapest, Small context first, Manual and a plugin's routing
// pick for their own reasons, and keep their order; In turn spreads on
// its own.
func spreadsSessions(mode, routing string) bool {
	if mode != provider.AffinitySession && mode != provider.AffinityStrict {
		return false
	}
	switch routingOf(routing) {
	case "", provider.LeastUsed, provider.Pace:
		return true
	}
	return false
}

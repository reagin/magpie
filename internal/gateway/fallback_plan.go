package gateway

import (
	"cmp"
	"slices"

	"github.com/yetone/magpie/internal/provider"
)

// candidates is the primary and then its fallbacks, each provider's keys
// or accounts as its routing orders them, those resting after a recent
// failure moved behind the rest.
func (s *Server) candidates(p provider.Provider, model string, from provider.Protocol) []candidate {
	out, _ := s.plan(p, model, from)
	return out
}

// plan is candidates, and for the routing trace what each stood where it
// did by, and those left out.
func (s *Server) plan(p provider.Provider, model string, from provider.Protocol) ([]candidate, planned) {
	return s.planPaused(p, model, from, nil)
}

// planPaused is plan, a routing group among the fallbacks (01huadalang on
// Discord) less the models paused leaves out of it: its pause rules, as
// a request to the group would have them; nil pauses none.
func (s *Server) planPaused(p provider.Provider, model string, from provider.Protocol, paused func(provider.Group, []provider.Member) []provider.Member) ([]candidate, planned) {
	var pl planned
	add := func(q provider.Provider, m string, fallback bool) []candidate {
		cs, aside, left, barred := perKeyBarred(q, m, from)
		pl.left = append(pl.left, barredOf(barred, q, fallback, from, nil)...)
		pl.held = append(pl.held, creditsHeld(barred)...)
		pl.capped = append(pl.capped, capHeldOnly(barred)...)
		cs, wg := s.weigh(q, cs, m, from)
		for i, c := range cs {
			w := weighed(c, q, wg, fallback, from)
			w.Turn = i == 0 && goesRound(q.Routing) && len(cs) > 1
			pl.order = append(pl.order, w)
		}
		pl.order = append(pl.order, asideOf(aside, q, fallback, from)...)
		cs = append(cs, aside...)
		for _, c := range left {
			if fallback && q.NoStandIn && !p.NoStandIn {
				continue // no last resort for another's request either
			}
			w := weighed(c, q, weighing{}, fallback, from)
			w.Unlisted = true
			pl.left = append(pl.left, w)
			pl.unlisted = append(pl.unlisted, c)
			pl.unlistedW = append(pl.unlistedW, w)
		}
		return cs
	}
	out := add(p, model, false)
	if p.CapStop && len(out) == 0 && len(pl.capped)+len(pl.held) > 0 {
		// every account held at its cap: the user set the provider to end
		// there (plugins#349), answered 429 rather than sent on
		return restLast(out, pl)
	}
	seen := map[string]bool{p.ID + "/" + model: true}
	// its own fallbacks, then those every provider goes on to; a
	// fallback's own fallbacks are never followed, so neither list can
	// lead back to one tried already
	everyAt := -1
	for n, id := range provider.Fallbacks(p) {
		if n == len(p.Fallback) {
			everyAt = len(out)
		}
		if g, ms, ok := provider.FallbackGroup(id); ok {
			// a routing group: its members as a request to it has them,
			// in its order, routing and sink, less any model tried
			// already (this provider's own, another fallback's); a
			// member's fallbacks are not followed, so nothing leads back
			if paused != nil {
				ms = paused(g, ms)
			}
			if p.CapsPassed {
				ms = capsPassing(ms)
			}
			ms = slices.DeleteFunc(ms, func(m provider.Member) bool {
				k := m.Provider.ID + "/" + m.Model
				if seen[k] {
					return true
				}
				seen[k] = true
				return false
			})
			out = append(out, s.planFallbackGroup(g, ms, from, &pl)...)
			continue
		}
		fp, fm, ok := provider.ResolveRoute(id)
		if !ok || seen[fp.ID+"/"+fm] {
			continue
		}
		seen[fp.ID+"/"+fm] = true
		fp.CapsPassed = p.CapsPassed
		out = append(out, add(fp, fm, true)...)
	}
	if everyAt >= 0 {
		for i := range out[everyAt:] {
			out[everyAt+i].everyOne = true
		}
	}
	out, pl.order, pl.left, _ = standInsOut(out, pl.order, pl.left, !p.NoStandIn)
	return restLast(out, pl)
}

// standInsOut leaves out, of cs in the order planned (before a failure
// rests one or a rate limit sinks it, so a local model that is down still
// counts as first), each key or account of a provider set never to take
// another model's request (provider.NoStandIn) that comes after one of a
// provider not so set, and says so on left (sonnnnnnnnnnnna on X: a local
// uncensored model that fails must not hand its request to a vendor that
// bans for it). other is true when the request went first to a provider
// not so set, which may have nothing planned (its model off, its accounts
// at their caps), and comes back true once one such was seen. order is
// cs's rows, as restLast takes them.
func standInsOut(cs []candidate, order, left []Weighed, other bool) ([]candidate, []Weighed, []Weighed, bool) {
	keep := cs[:0:0]
	kept := order[:0:0]
	for i, c := range cs {
		if !c.p.NoStandIn {
			other = true
		} else if other {
			w := order[i]
			w.StandIn, w.Unlisted = true, true
			left = append(left, w)
			continue
		}
		keep, kept = append(keep, c), append(kept, order[i])
	}
	return keep, append(kept, order[len(cs):]...), left, other
}

// groupsAfter is p with the routing groups the user built that have p's
// model in them (provider.GroupsAfter), then also, added after its own
// fallbacks, those it has already left out; ok is false when there are
// none to add.
func groupsAfter(p provider.Provider, model string, also ...string) (provider.Provider, bool) {
	var add []string
	for _, id := range append(provider.GroupsAfter(p.ID+"/"+model), also...) {
		if !slices.Contains(p.Fallback, id) && !slices.Contains(add, id) {
			add = append(add, id)
		}
	}
	if len(add) == 0 {
		return p, false
	}
	p.Fallback = append(slices.Clone(p.Fallback), add...)
	return p, true
}

// planFallbackGroup is planGroup for a routing group a provider falls back
// to, its rows added to pl as fallbacks reached through g: the group's
// keys and accounts in its own order, sunk by its own Sink, those set
// aside after them.
func (s *Server) planFallbackGroup(g provider.Group, ms []provider.Member, from provider.Protocol, pl *planned) []candidate {
	if len(ms) == 0 {
		return nil
	}
	at, leftAt, unlistedAt := len(pl.order), len(pl.left), len(pl.unlistedW)
	var asides []candidate
	var wAsides []Weighed
	out := s.planLevel(g, ms, 0, from, pl, &asides, &wAsides, []provider.Group{g})
	if peaks(g.Routing) {
		var order []Weighed
		out, order = peakBehind(out, pl.order[at:], peakClock(), 0)
		pl.order = append(pl.order[:at], order...)
	}
	if sinks(g.Sinks(), g.Routing) {
		var order []Weighed
		out, order = sinkPlanned(out, pl.order[at:])
		pl.order = append(pl.order[:at], order...)
	}
	out, pl.order = append(out, asides...), append(pl.order, wAsides...)
	via := func(ws []Weighed) {
		for i := range ws {
			ws[i].Fallback = true
			ws[i].Via = append([]string{g.ID}, ws[i].Via...)
		}
	}
	via(pl.order[at:])
	via(pl.left[leftAt:])
	via(pl.unlistedW[unlistedAt:])
	return out
}

// planGroup is plan for a routing group: every member's keys or accounts
// weighed together as the group's routing says — in order, member by
// member, each as its own provider's routing orders it; else all as one,
// so a subscription whose allowance renews soonest goes first whichever
// provider it is of, but for a provider set to route another way, which
// is planned as a group in the group is (ownRouting). A group in the group is planned by its own routing
// alone, whatever the group's (#576): in order, in its place; else as
// one, weighed with the rest by the one it would try first, and tried
// whole where that one goes — the group's routing picks between its
// groups, never within them. A group in the group sinks by its own Sink
// too, within its own order (#2255), before g's Sink orders the whole.
// A member's fallbacks are not the group's.
func (s *Server) planGroup(g provider.Group, ms []provider.Member, from provider.Protocol) ([]candidate, planned) {
	return s.planGroupAs(g, ms, from, false)
}

// planGroupAs is planGroup, dry for a preview (PlanGroup): every pool's
// strategy, the group's and each member's, orders from its state and
// changes none of it (weighAs).
func (s *Server) planGroupAs(g provider.Group, ms []provider.Member, from provider.Protocol, dry bool) ([]candidate, planned) {
	pl := planned{routing: g.Routing, grouped: true, dry: dry}
	var asides []candidate
	var wAsides []Weighed
	out := s.planLevel(g, ms, 0, from, &pl, &asides, &wAsides, nil)
	// a member never another's stand-in goes only where the group's
	// first, or those before it, are so set too
	var other bool
	out, pl.order, pl.left, other = standInsOut(out, pl.order, pl.left, false)
	asides, wAsides, pl.left, _ = standInsOut(asides, wAsides, pl.left, other)
	if peaks(g.Routing) {
		out, pl.order = peakBehind(out, pl.order, peakClock(), 0)
	}
	if sinks(g.Sinks(), g.Routing) {
		out, pl.order = sinkPlanned(out, pl.order)
	}
	out, pl.order = append(out, asides...), append(pl.order, wAsides...)
	if len(out) == 0 {
		return nil, pl
	}
	placed(ms, out)
	placed(ms, pl.unlisted)
	return restLast(out, pl)
}

// placed sets each of cs's place: where its member is in ms, the group's
// models in the order its list has them, a group in the group by its first.
func placed(ms []provider.Member, cs []candidate) {
	at := map[string]int{}
	for _, m := range ms {
		if len(m.Path) > 0 && at[m.Path[0]] == 0 {
			at[m.Path[0]] = len(at) + 1
		}
	}
	for i := range cs {
		cs[i].place = at[cs[i].member]
	}
}

// innerFirstToken is the FirstToken of the innermost group m is in
// (m.Via, the outermost first) that sets one, 0 for none:
// provider.FirstTokenWait counts as set, so an inner Wait waits.
func innerFirstToken(m provider.Member) int {
	for i := len(m.Via) - 1; i >= 0; i-- {
		if m.Via[i].FirstToken != 0 {
			return m.Via[i].FirstToken
		}
	}
	return 0
}

// innerPatience is the Patience of the innermost group m is in (m.Via,
// the outermost first) that sets one (#2410), 0 for none: PatienceOff
// (-1) counts as set, so an inner Off stops replan for that member.
func innerPatience(m provider.Member) int {
	for i := len(m.Via) - 1; i >= 0; i-- {
		if m.Via[i].Patience != 0 {
			return m.Via[i].Patience
		}
	}
	return 0
}

// planLevel orders the models ms of g, a group depth groups down from the
// one asked for, adding to pl's order as it goes: those set aside and
// those unlisted it gathers for planGroup to put last.
func (s *Server) planLevel(g provider.Group, ms []provider.Member, depth int, from provider.Protocol, pl *planned, asides *[]candidate, wAsides *[]Weighed, hold []provider.Group) []candidate {
	keys := func(m provider.Member) []candidate {
		cs, aside, left, barred := perKeyBarred(m.Provider, m.Model, from)
		// a group the member is reached through that is held to some
		// accounts (Group.Accounts) holds it to them: one it leaves out
		// is said on the plan's left, held, as a gateway key's are
		// and a member on one account of its own (EastonXvii on X) is
		// sent on it alone, never on its provider's others
		if by := append(slices.Clip(hold), m.Via...); m.Account != "" || slices.ContainsFunc(by, func(h provider.Group) bool { return len(h.Accounts) > 0 }) {
			out := func(l []candidate) []candidate {
				return slices.DeleteFunc(l, func(c candidate) bool {
					own := memberHeld(c, m, g)
					name := cmp.Or(own, groupHeld(c, by))
					if name == "" {
						return false
					}
					w := weighed(c, m.Provider, weighing{}, false, from)
					w.Held, w.HeldBy, w.HeldOwn, w.Via = true, name, own != "", m.Groups()
					pl.left = append(pl.left, w)
					return true
				})
			}
			cs, aside, left, barred = out(cs), out(aside), out(left), out(barred)
		}
		// the effort the member is fixed at goes with each of its keys:
		// the same model at another effort is another member's
		for _, l := range [][]candidate{cs, aside, left, barred} {
			for i := range l {
				l[i].effort, l[i].levels, l[i].effortMap, l[i].fast, l[i].ultra = m.Effort, m.Levels, m.EffortMap, m.Fast, m.Ultra
				l[i].firstToken = innerFirstToken(m)
				l[i].redact = m.Masking()
				l[i].patience = innerPatience(m)
				if len(m.Path) > 0 {
					l[i].member = m.Path[0]
				}
			}
		}
		for _, w := range barredOf(barred, m.Provider, false, from, m.Groups()) {
			// it passed the group's hold above: one the group may use
			// (groupsHeldError, #8603)
			w.groupMay = true
			pl.left = append(pl.left, w)
		}
		pl.held = append(pl.held, creditsHeld(barred)...)
		pl.capped = append(pl.capped, capHeldOnly(barred)...)
		*asides = append(*asides, aside...)
		for _, w := range asideOf(aside, m.Provider, false, from) {
			w.Via = m.Groups()
			*wAsides = append(*wAsides, w)
		}
		for _, c := range left {
			w := weighed(c, m.Provider, weighing{}, false, from)
			w.Unlisted, w.Via = true, m.Groups()
			pl.left = append(pl.left, w)
			pl.unlisted = append(pl.unlisted, c)
			pl.unlistedW = append(pl.unlistedW, w)
		}
		return cs
	}
	if routingOf(g.Routing) != provider.Ordered {
		// what the group weighs: each of its models' keys or accounts,
		// and each group in it as one — planned by its own routing, put
		// where the one it would try first is, the rest of it after
		type unit struct {
			m      provider.Member // the model, for one of its keys
			cs     []candidate     // a group in g, or a provider routed its own way: its own order
			order  []Weighed
			member string // as g spells it, for a unit of a group routed by weight
		}
		// a group routed by weight weighs its members, each whole: a
		// model's keys in its provider's order, a group in it in its own
		byWeight := routingOf(g.Routing) == provider.Weighted
		var units []unit
		var heads []candidate
		at := map[string][]int{} // a head's seat → its units, in turn
		add := func(u unit, head candidate) {
			at[head.seat()] = append(at[head.seat()], len(units))
			units, heads = append(units, u), append(heads, head)
		}
		for i := 0; i < len(ms); {
			m := ms[i]
			if len(m.Path) > depth+1 {
				j := i + 1
				for j < len(ms) && len(ms[j].Path) > depth+1 && ms[j].Path[depth] == m.Path[depth] {
					j++
				}
				sub := planned{dry: pl.dry}
				cs := s.planLevel(m.Via[depth], ms[i:j], depth+1, from, &sub, asides, wAsides, hold)
				cs, sub.order = sinkOwn(m.Via[depth], cs, sub.order, depth+1)
				pl.left = append(pl.left, sub.left...)
				pl.capped = append(pl.capped, sub.capped...)
				pl.unlisted = append(pl.unlisted, sub.unlisted...)
				pl.unlistedW = append(pl.unlistedW, sub.unlistedW...)
				if len(cs) > 0 {
					add(unit{cs: cs, order: sub.order, member: m.Path[depth]}, firstAwake(cs))
				}
				i = j
				continue
			}
			if ownRouting(m.Provider, g) || byWeight {
				// a provider routed its own way keeps it, as a group
				// in the group does: weighed as one by the first it
				// would try, and tried whole in its own order (kchen0x
				// on X: Antigravity in order inside a Smart group)
				cs, wg := s.weighAs(m.Provider, keys(m), m.Model, from, pl.dry)
				var order []Weighed
				for k, c := range cs {
					w := weighed(c, m.Provider, wg, false, from)
					w.Turn = k == 0 && goesRound(m.Provider.Routing) && len(cs) > 1
					w.Via = m.Groups()
					order = append(order, w)
				}
				if len(cs) > 0 {
					add(unit{cs: cs, order: order, member: m.Path[depth]}, firstAwake(cs))
				}
				i++
				continue
			}
			for _, c := range keys(m) {
				add(unit{m: m}, c)
			}
			i++
		}
		if byWeight {
			members := make([]string, len(units))
			for i, u := range units {
				members[i] = u.member
			}
			var out []candidate
			for i, k := range weightedUnits(g, members, heads, pl.dry) {
				u := units[k]
				seat := wrrSeat{round: provider.GroupPrefix + g.ID, member: u.member}
				for _, c := range u.cs {
					c.seats = append(slices.Clip(c.seats), seat)
					out = append(out, c)
				}
				order := slices.Clone(u.order)
				if i == 0 && len(units) > 1 && len(order) > 0 {
					order[0].Turn = true
				}
				pl.order = append(pl.order, order...)
			}
			return out
		}
		routing := g.Routing
		if routing == provider.Manual {
			routing = "" // the member picked, its keys or accounts weighed smartly
		}
		weighedHeads, wg := s.weighAs(provider.Provider{ID: provider.GroupPrefix + g.ID, Routing: routing}, heads, "", from, pl.dry)
		var out []candidate
		for i, c := range weighedHeads {
			k := at[c.seat()][0]
			at[c.seat()] = at[c.seat()][1:]
			u := units[k]
			if u.cs != nil {
				// what the group's order counted, its head carries: each
				// of the unit's carries it too, for affinity (speedKept)
				for _, uc := range u.cs {
					uc.probes = append(slices.Clip(uc.probes), c.probes...)
					out = append(out, uc)
				}
				pl.order = append(pl.order, u.order...)
				continue
			}
			w := weighed(c, u.m.Provider, wg, false, from)
			w.Routing, w.Via = g.Routing, u.m.Groups()
			w.Sunk = nil // weighed as the group's, whose own Sink tells
			w.Turn = i == 0 && routingOf(g.Routing) == provider.Rotate && len(weighedHeads) > 1
			pl.order = append(pl.order, w)
			out = append(out, c)
		}
		return out
	}
	var out []candidate
	for i := 0; i < len(ms); {
		m := ms[i]
		if len(m.Path) > depth+1 {
			// a group in g: its models, planned by its routing and
			// sunk by its Sink
			j := i + 1
			for j < len(ms) && len(ms[j].Path) > depth+1 && ms[j].Path[depth] == m.Path[depth] {
				j++
			}
			at := len(pl.order)
			cs := s.planLevel(m.Via[depth], ms[i:j], depth+1, from, pl, asides, wAsides, hold)
			var order []Weighed
			cs, order = sinkOwn(m.Via[depth], cs, pl.order[at:], depth+1)
			pl.order = append(pl.order[:at], order...)
			out = append(out, cs...)
			i = j
			continue
		}
		cs, wg := s.weighAs(m.Provider, keys(m), m.Model, from, pl.dry)
		for k, c := range cs {
			w := weighed(c, m.Provider, wg, false, from)
			w.Turn = k == 0 && goesRound(m.Provider.Routing) && len(cs) > 1
			w.Via = m.Groups()
			pl.order = append(pl.order, w)
		}
		out = append(out, cs...)
		i++
	}
	return out
}

// sinkOwn is cs, the keys and accounts of sub, a group in a group depth
// groups down from the one asked for, as planLevel planned them, with
// those in their plan's peak hours behind the others of their model as
// sub's routing lets (peakBehind), then those that sank behind the others
// when sub's own Sink is on, and order, what the trace says of each, kept
// with them (#2255, ggbdpq): a nested group is planned by its own routing
// (#576) and rules, and its Sink was left unread, only the group the
// agent asked for sinking.
func sinkOwn(sub provider.Group, cs []candidate, order []Weighed, depth int) ([]candidate, []Weighed) {
	if peaks(sub.Routing) {
		cs, order = peakBehind(cs, order, peakClock(), depth)
	}
	if !sinks(sub.Sinks(), sub.Routing) {
		return cs, order
	}
	return sinkPlanned(cs, order)
}

// firstAwake is the first of cs that isn't resting, else the first: what
// a group in a group, or a provider routed its own way, is weighed by.
func firstAwake(cs []candidate) candidate {
	for _, c := range cs {
		if _, resting := restOf(c.restKey()); !resting {
			if _, resting = restOf(c.restID()); !resting {
				return c
			}
		}
	}
	return cs[0]
}

// ownRouting: p, a model's provider in g, is routed by its own routing
// rather than weighed key by key with the rest of g. One left on Smart,
// the default, or routed as g is, is weighed with g's other keys and
// accounts as one pool, so a subscription whose allowance renews soonest
// goes first whichever provider it is of; one set another way keeps it,
// as the user set it, whatever g's routing.
func ownRouting(p provider.Provider, g provider.Group) bool {
	return p.Routing != "" && p.Routing != g.Routing
}

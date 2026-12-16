package gateway

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// barredOf is how the trace tells the accounts or keys the user set not
// to serve the model: left out, as those not listing it are.
func barredOf(cs []candidate, q provider.Provider, fallback bool, from provider.Protocol, via []string) []Weighed {
	var out []Weighed
	for _, c := range cs {
		w := weighed(c, q, weighing{}, fallback, from)
		w.Unlisted, w.Via = true, via
		if h := c.capped; h != nil {
			w.Capped, w.Used, w.NoCredits, w.ExtraUsage, w.Unread, w.CapTurn, w.CapAhead = h.cap, h.used, h.noCredits, h.extra, h.unread, h.turn, h.ahead
			w.CapAmount, w.CapCount, w.CapUnit = h.amount, h.count, h.unit
			w.CapWindow, w.CapOwn, w.CapSpends = h.window, h.own, h.spends
			if sp := h.spend; sp != nil {
				w.SpendCap, w.Spent, w.SpendPeriod = sp.usd, sp.spent, sp.period
				w.SpendAmount, w.SpendCur, w.SpendRate = sp.amount, sp.cur, sp.rate
				w.Budget, w.BudgetUnread, w.SpendFlight = sp.budget, sp.unread, sp.flight
				if sp.period == provider.SpendTotal {
					w.SpendSince = &sp.since
				}
			}
			if !h.back.IsZero() {
				w.CapBack = &h.back
			}
		} else {
			w.Barred, w.barredAccount = true, [2]string{c.p.ID, c.p.AccountID()}
		}
		out = append(out, w)
	}
	return out
}

// barredError says why a request for model went nowhere when every account
// or key that could take it was set not to serve it.
func barredError(model string, ws []Weighed) string {
	var names []string
	for _, w := range ws {
		if !slices.Contains(names, w.Name) {
			names = append(names, w.Name)
		}
	}
	return fmt.Sprintf("model %q is set not to be served by any account or key of %s: each one's own list of models leaves it out. To let one serve it, in magpie's Providers click the model count on that account's or key's row (such as “2 models”), tick the model and Save, or choose All models; or pick another model", model, strings.Join(names, ", "))
}

// asideOf is how the trace tells the keys made for another protocol than
// those routed over: after them, in the order they suit the request.
func asideOf(cs []candidate, q provider.Provider, fallback bool, from provider.Protocol) []Weighed {
	var out []Weighed
	for _, c := range cs {
		w := weighed(c, q, weighing{}, fallback, from)
		w.Aside = true
		out = append(out, w)
	}
	return out
}

// restLast moves those resting after a recent failure behind the rest,
// and a Codex account set to spend its credits last that has gone onto
// them (creditsLast) behind both, those in their own order. Ahead of the
// resting, a model its plugin says is busier than the user's
// settings.BusyLoad (busyOf) goes behind the ready ones: it answers, only
// after a wait in its vendor's queue (axelburks on Discord).
func restLast(out []candidate, pl planned) ([]candidate, planned) {
	if len(out) == 1 {
		if r, ok := restingOf(out[0]); ok {
			pl.order[0].Rest = &r // tried all the same: there is no other
		}
		pl.order[0].CreditsLast = out[0].creditsLast(time.Now())
		return out, pl
	}
	now := time.Now()
	over := settings.Shared().BusyLoad
	var ready, busy, resting, last []candidate
	var wReady, wBusy, wResting, wLast []Weighed
	for i, c := range out {
		r, isResting := restingOf(c)
		if isResting {
			pl.order[i].Rest = &r
		}
		load, isBusy := busyOf(c, over, now)
		switch {
		case c.creditsLast(now):
			pl.order[i].CreditsLast = true
			last, wLast = append(last, c), append(wLast, pl.order[i])
		case isResting:
			resting, wResting = append(resting, c), append(wResting, pl.order[i])
		case isBusy:
			pl.order[i].Busy = load
			busy, wBusy = append(busy, c), append(wBusy, pl.order[i])
		default:
			ready, wReady = append(ready, c), append(wReady, pl.order[i])
		}
	}
	pl.order = append(append(append(wReady, wBusy...), wResting...), wLast...)
	return append(append(append(ready, busy...), resting...), last...), pl
}

// busyOf is the load c's plugin last reported for its model on c's own
// account, else for the provider as a whole, and whether that is over the
// percent over (settings.BusyLoad; 0 is off). A model with no load
// reported, or none within plugin.LoadFresh, isn't busy: unknown is never
// taken for idle nor for busy. The plugin reports it by its own id of the
// model, so a model the user lists by another is looked up by that
// (axelburks on Discord); and by the account, so one account busy on a
// model leaves another of the same provider ready on it (Axel Burks on
// Discord: each account's plan, permissions and pool are its own).
func busyOf(c candidate, over int, now time.Time) (float64, bool) {
	if over <= 0 {
		return 0, false
	}
	load, _, ok := plugin.AccountLoad(c.p.PluginProvider(), c.p.PluginAccountKey(), c.p.OwnModelID(c.model), now)
	return load, ok && load > float64(over)
}

// probeOne keeps, of the candidates resting after a failure, only the one
// back soonest (the first in order on a tie), at its place; the ready ones
// all stay (#1799). Before, every request asked each resting member in
// turn once those ahead of it failed, so a member that was down was asked
// by every request its rest was meant to spare it from, and in an outage
// of the whole group each request went to all of them. Now a request asks
// at most one resting member: the one whose rest is nearest its end,
// whose answer tells whether it is back, as AxonHub's error-aware
// balancing lets a failed channel's penalty decay rather than send it
// every request. A lone candidate is always kept, so a request still gets
// a real answer, and nothing about the request's own content or model
// rests a member (only the model, by restID), so it isn't left out over
// those. The trace keeps every member, the resting ones with their rest.
func probeOne(cs []candidate) []candidate {
	out, _ := probeLeft(cs)
	return out
}

// probeLeft is probeOne, with the resting candidates it left out too, in
// their order.
func probeLeft(cs []candidate) (asked, left []candidate) {
	if len(cs) < 2 {
		return cs, nil
	}
	soonest := -1
	var until time.Time
	rests := 0
	rest := make([]bool, len(cs))
	for i, c := range cs {
		r, ok := restOf(c.restKey())
		if !ok && c.restID() != c.restKey() {
			r, ok = restOf(c.restID())
		}
		if !ok {
			continue
		}
		rests, rest[i] = rests+1, true
		if soonest < 0 || r.Until.Before(until) {
			soonest, until = i, r.Until
		}
	}
	if rests < 2 {
		return cs, nil
	}
	out := make([]candidate, 0, len(cs)-rests+1)
	for i, c := range cs {
		if i == soonest || !rest[i] {
			out = append(out, c)
		} else {
			left = append(left, c)
		}
	}
	return out, left
}

// briefLeftOf is, of the candidates probeLeft left out, those resting
// only for a while magpie guessed: a moment's rate limit (a 429 naming no
// time), an outage (a 5xx, a timeout, no connection) or a slow first
// token, each a minute and longer each time again. The one back soonest
// comes first. When the last candidate a request asks fails for anything
// about itself rather than the request, they are asked next, one at a
// time, before the last one is asked again or the agent is told
// (justforlxz on X: a group's member answered 429 again and again, and
// its other member, resting from a 429 of its own a while before, was
// never asked; "其他的错误码也要处理", a 5xx or a bad key the same). A
// rest for quota, credit, a refused key, a restriction, or till a time
// its vendor named still keeps its member out (#1799): a guess at one
// provider's moment says nothing of another's, and those say when.
func briefLeftOf(left []candidate) []candidate {
	type held struct {
		c     candidate
		until time.Time
	}
	var hs []held
	for _, c := range left {
		r, ok := restOf(c.restKey())
		if !ok && c.restID() != c.restKey() {
			r, ok = restOf(c.restID())
		}
		if !ok || r.Why != failRate && r.Why != failOther && r.Why != failSlow || r.there || vendorTimed(r) || overloadRested(r) {
			// (nor one its vendor said is overloaded: asked through its
			// rest, a ChatGPT account answering 529 was asked again on
			// every request, 希莉綾 on Discord; restOverload)
			continue
		}
		hs = append(hs, held{c, r.Until})
	}
	slices.SortStableFunc(hs, func(a, b held) int { return a.until.Compare(b.until) })
	out := make([]candidate, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.c)
	}
	return out
}

// restingOf is why c rests, by its own key or else its provider's, while
// it does. A key resting out of its own windows has them read again as it
// is planned, behind the request and once a minute at most: an ordered
// group weighs nothing by them, and a reading that finds them full no
// more is what brings it back (renewed).
func restingOf(c candidate) (Rest, bool) {
	r, ok := restOf(c.restKey())
	if !ok && c.restID() != c.restKey() {
		r, ok = restOf(c.restID())
	}
	if ok && r.agent == "" && r.user != "" {
		keyAllowance(c.p)
	}
	return r, ok
}

// quotaHeld is, when every candidate of cs is a key resting out of its
// allowance or its credit — refused with a 429 or a 402 for it, the
// vendor's words kept — the rest of the first, and when the first of them
// is asked again: asked before then, each would be refused the same
// (#1772). A key whose rest magpie guessed the length of, the vendor and
// the user naming no time, is asked again all the same after its first
// refusal, and a minute on after the next (Rest.asksAt): zoecats on Discord, a local aggregator said "quota
// exhausted" for the moment it switched upstreams, and every request,
// the agent's retry first, was answered from its 15-minute rest. A
// subscription account isn't held so: its resets may be spent for it
// (autoReset), and its windows are read again as it is planned. Nor is a
// model of another computer's magpie (Rest.there): that magpie holds its
// own rests, and the user may have changed what it serves since
// (zaidu259434 on X: a group there moved off a spent vendor, and its
// refusal was still given here until the time it named).
func quotaHeld(cs []candidate) (Rest, time.Time, bool) {
	var first Rest
	var back time.Time
	now := time.Now()
	for i, c := range cs {
		r, ok := restingOf(c)
		if !ok || c.p.Account != nil && !copilotHeld(c, r) || r.there || r.Why != failQuota && r.Why != failCredit || !quotaStatus(r.Status) || r.said == "" {
			return Rest{}, time.Time{}, false
		}
		at := r.asksAt(now)
		if !now.Before(at) {
			return Rest{}, time.Time{}, false
		}
		if i == 0 {
			first = r
		}
		if back.IsZero() || at.Before(back) {
			back = at
		}
	}
	return first, back, len(cs) > 0
}

// copilotHeld says c, a Copilot account, rests on GitHub's 402 for its
// allowance (copilotQuotaOut): held as a key is, as it spends no resets
// by itself, and asked again before its rest ends it is refused the same
// (AlanOpsLab, plugins#2123: a lone copilot/auto asked on every request,
// 6 to 12 seconds each, its Codex WebSocket again every quarter hour).
func copilotHeld(c candidate, r Rest) bool {
	return copilotAccount(c.p) && r.Why == failQuota && r.Status == http.StatusPaymentRequired
}

// timedHeld is, when every candidate of cs rests on a 429 for as long as
// its vendor said (vendorTimed), the rest of the first, and when the first
// of them is back. Asked before then, each is refused the same, and asked
// every time the agent tries again it is the vendor's to judge: hsjzg58958
// on X, two accounts each limited for 300 seconds were asked again about
// every half a second, as the agent retried, until the vendor flagged them
// both. A key or an account alike, out of its rate or its allowance: the
// time is the vendor's own, not one magpie guessed (quotaHeld's first
// refusal asked again). A Codex account that spends its resets by itself
// too: autoReset looks at its reset on the held refusal. Not another
// computer's model (Rest.there).
func timedHeld(cs []candidate) (Rest, time.Time, bool) {
	var first Rest
	var back time.Time
	now := time.Now()
	for i, c := range cs {
		r, ok := restingOf(c)
		if !ok || !vendorTimed(r) {
			return Rest{}, time.Time{}, false
		}
		at := r.asksAt(now)
		if !now.Before(at) {
			return Rest{}, time.Time{}, false
		}
		if i == 0 {
			first = r
		}
		if back.IsZero() || at.Before(back) {
			back = at
		}
	}
	return first, back, len(cs) > 0
}

// overloadHeld is, when every candidate of cs rests and at least one
// of them because its vendor said it is overloaded (restOverload), the
// rest of the first overloaded one, and when the first of them is
// asked again. The others rest for a time their vendor named, or out
// of their allowance (vendorTimed, or a quota or credit rest not asked
// again before then): asked before then, an overloaded one is overloaded
// still, and asked as the agent retries — Codex retries a 529 by itself
// — it was asked again every few seconds for days (希莉綾 on Discord: two
// ChatGPT Business accounts banned after days of 529s). The agent is
// answered the 529 at once, with when the first is back as
// Retry-After. Not another computer's model (Rest.there): that magpie
// holds its own rests.
func overloadHeld(cs []candidate) (Rest, time.Time, bool) {
	var first Rest
	var back time.Time
	over := false
	now := time.Now()
	for _, c := range cs {
		r, ok := restingOf(c)
		if !ok || r.there {
			return Rest{}, time.Time{}, false
		}
		at := r.asksAt(now)
		if !now.Before(at) {
			return Rest{}, time.Time{}, false
		}
		switch {
		case overloadRested(r):
			if !over {
				first, over = r, true
			}
		case vendorTimed(r), r.Why == failQuota || r.Why == failCredit:
		default:
			return Rest{}, time.Time{}, false
		}
		if back.IsZero() || at.Before(back) {
			back = at
		}
	}
	return first, back, over
}

// overloadResting says c rests because its vendor said it is
// overloaded (restOverload), and isn't back yet.
func overloadResting(c candidate) bool {
	r, ok := restingOf(c)
	return ok && !r.there && overloadRested(r) && time.Now().Before(r.asksAt(time.Now()))
}

// overloadedFailure says a try's failure is its vendor too busy for the
// request, as restAfterMarked reads it to rest the model on the account
// (vendorOverloaded, restOverload).
func overloadedFailure(c candidate, status int, header http.Header, body []byte) bool {
	status = failedNamed(header, carriedStatus(status, body))
	if c.model == "" || failureOf(c, status, body) != failOther {
		return false
	}
	if modelRefused(status, body) || codeAssistModelMissing(c.p, status, body) || zcodeTrialBlocked(c, status, body) {
		return false
	}
	return vendorOverloaded(status, body)
}

// vendorTimed says whether r, a rest, is a 429's for the time its vendor
// named: its Retry-After or rate-limit reset headers, or the reset its
// refusal gave (rateRest, Rest.By "retry-after" or "resets"). A Codex
// account that spends its resets by itself is no different: the held
// refusal is a failure out of its allowance as one asked is, and autoReset
// looks at its reset on it, so the reset is spent without asking ChatGPT
// for the refusal again (TestCodexHeldAccountSpendsItsResetFirst). Left
// unheld, a used-up account holding no reset, or waiting for its week's
// renewal, was asked on every request and refused each time
// (JasonLeeForOnly on Discord).
func vendorTimed(r Rest) bool {
	if r.there || r.Status != http.StatusTooManyRequests || r.By != "retry-after" && r.By != "resets" {
		return false
	}
	return r.Why == failRate || r.Why == failQuota || r.Why == failCredit
}

// quotaStatus is a status a vendor says a key is out of its allowance with.
func quotaStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusPaymentRequired
}

// soonestBack is when the first of cs is back from its rest, or asked
// again before it is (Rest.asksAt); false when one of them isn't resting.
func soonestBack(cs []candidate) (time.Time, bool) {
	var back time.Time
	now := time.Now()
	for _, c := range cs {
		r, ok := restingOf(c)
		if !ok {
			return time.Time{}, false
		}
		if at := r.asksAt(now); back.IsZero() || at.Before(back) {
			back = at
		}
	}
	return back, !back.IsZero()
}

// spentAfter says whether every candidate in cs rests with its allowance
// run out: none of them is likely to answer.
func spentAfter(cs []candidate) bool {
	for _, c := range cs {
		r, ok := restOf(c.restKey())
		if !ok && c.restID() != c.restKey() {
			r, ok = restOf(c.restID())
		}
		if !ok || r.Why != failQuota && r.Why != failCredit {
			return false
		}
	}
	return len(cs) > 0
}

// spentModel says whether every account or key routing would try for
// p's model is out of its allowance as last known: held at its usage cap,
// resting after the vendor said it is out of quota or credit (the
// account's, or its model's own pool), or with a window that counts the
// model used up. back is when the first of them is, zero when none says.
// A model magpie picks for a call of its own (AutoVision, autoSearcher)
// is one routing would still try: a turn's own model goes to the one
// candidate it has all the same, but the describer or searcher picked in
// its place can be another (#1801). Unknown allowance, or a rest for a
// rate limit or an error, is not spent.
func spentModel(p provider.Provider, model string, from provider.Protocol, now time.Time) (back time.Time, spent bool) {
	out, aside, _, barred := perKeyBarred(p, model, from)
	soonest := func(t time.Time) {
		if !t.IsZero() && (back.IsZero() || t.Before(back)) {
			back = t
		}
	}
	for _, c := range barred {
		if c.capped != nil {
			soonest(c.capped.back)
		}
	}
	for _, c := range append(out, aside...) {
		if r, ok := restingOf(c); ok && (r.Why == failQuota || r.Why == failCredit) {
			soonest(r.Until)
			continue
		}
		if t := c.full(now); !t.IsZero() {
			soonest(t)
			continue
		}
		return time.Time{}, false
	}
	return back, true
}

var restingUntil = struct {
	sync.Mutex
	m    map[string]time.Time
	note map[string]Rest // why each rests
	// lifted is when each rest was lifted before its time — by hand
	// (Unrest), or its windows renewed — by the key it rested by: the
	// kept routes still say it rested, and the Routing page reads this
	// (TraceState.Lifted) to stop showing a rest lifted since it was
	// found, from whichever page lifted it (zoecats on Discord: Try now
	// in the provider's editor left Routing at 429 until a restart)
	lifted map[string]time.Time
	// renewAsked is, by the key it rests by, the end of a rest the vendor
	// timed that a reading's renewal had asked again once
	// (askOnRenewalLocked): not asked so again till another time is named
	renewAsked map[string]time.Time
	// askedResting is when each candidate was last asked while it rested,
	// by the key it rests by: the one probeOne kept, or one handed a
	// request (briefLeftOf). One asked so lately isn't handed another
	// (handOnEvery)
	askedResting map[string]time.Time
	// slowAsks is, by restID, each model resting after slow starts
	// (failSlow) that a request is asking now (takeSlowAsk)
	slowAsks map[string]bool
}{m: map[string]time.Time{}, note: map[string]Rest{}, lifted: map[string]time.Time{}}

// handOnEvery is how often at most a member resting for a while magpie
// guessed is handed a request another failed (briefLeftOf), counting the
// requests that asked it as the one back soonest (#1799). A group that is
// down whole is asked one member a request, as before, and each other
// member once in handOnEvery, not once a request.
var handOnEvery = 30 * time.Second

// noteAskedResting notes that c is asked now while it rests.
func noteAskedResting(c candidate) {
	if _, ok := restingOf(c); !ok {
		return
	}
	now := time.Now()
	restingUntil.Lock()
	defer restingUntil.Unlock()
	if restingUntil.askedResting == nil {
		restingUntil.askedResting = map[string]time.Time{}
	}
	for k, at := range restingUntil.askedResting {
		if now.Sub(at) >= handOnEvery {
			delete(restingUntil.askedResting, k)
		}
	}
	restingUntil.askedResting[c.restKey()] = now
}

// askedLately tells whether c was asked while it rested in the last
// handOnEvery.
func askedLately(c candidate) bool {
	restingUntil.Lock()
	defer restingUntil.Unlock()
	at, ok := restingUntil.askedResting[c.restKey()]
	return ok && time.Since(at) < handOnEvery
}

// takeSlowAsk holds, for the request about to ask c, c's one ask while
// c's model rested after slow starts (restSlow) and hasn't answered
// since: during its rest and once that is over, until it answers. Every
// group the model is in shares its rest, so they share the ask too: while
// one request finds out whether it is back, another with a candidate left
// after c goes on to it, rather than wait out its own first-token time on
// the same model (lumokato on Discord: a model shared by several groups,
// asked by each group's requests at once as its rest ended, 63 slow starts
// in an afternoon). ok is false when another request holds it; held is
// the key to give back (letSlowAsk), "" for nothing held. The last
// candidate, a lone one too, is asked whether or not it gets the ask: it
// is waited for, not cut at the first-token time.
func takeSlowAsk(c candidate) (held string, ok bool) {
	id := c.restID()
	restingUntil.Lock()
	defer restingUntil.Unlock()
	if restingUntil.note[id].Why != failSlow {
		return "", true
	}
	if restingUntil.slowAsks[id] {
		return "", false
	}
	if restingUntil.slowAsks == nil {
		restingUntil.slowAsks = map[string]bool{}
	}
	restingUntil.slowAsks[id] = true
	return id, true
}

// slowAskedSaid is why a request went on past a model takeSlowAsk held
// for another.
const slowAskedSaid = "slow to start lately, and another request is asking whether it is back"

// letSlowAsk gives back the ask takeSlowAsk held.
func letSlowAsk(id string) {
	restingUntil.Lock()
	delete(restingUntil.slowAsks, id)
	restingUntil.Unlock()
}

// nextBrief takes from left the first not asked lately while it rested,
// noting it asked, and returns the rest after it. ok is false for none.
// A member resting after an outage or a slow answer of its own is taken
// only when the one that failed now failed for a moment too (brief: busy,
// overloaded, a 5xx, no connection, slow): a group whose members are down
// isn't asked each of them for one member's spent credit or refused key
// (#1799). One resting for a rate limit is taken for any failure of the
// member's own: its rest says only it was asked too often.
func nextBrief(left []candidate, brief bool) (c candidate, rest []candidate, ok bool) {
	for i, m := range left {
		if r, _ := restingOf(m); (brief || r.Why == failRate) && !askedLately(m) {
			noteAskedResting(m)
			return m, slices.Delete(slices.Clone(left), i, i+1), true
		}
	}
	return candidate{}, nil, false
}

// liftedLocked notes that the rest by key was lifted now, with
// restingUntil held. A lift older than any rest can be is let go.
func liftedLocked(key string, now time.Time) {
	for k, at := range restingUntil.lifted {
		if now.Sub(at) > failwords.LongestMonthly {
			delete(restingUntil.lifted, k)
		}
	}
	restingUntil.lifted[key] = now
	// the limit it was shown for is over too (limit_notice.go): written
	// by saveDropped once the lock is let go
	if dropNotice(key) {
		noticesDropped.Store(true)
	}
}

// liftedRests is when each rest lifted before its time was lifted, by
// the key it rested by.
func liftedRests() map[string]time.Time {
	restingUntil.Lock()
	defer restingUntil.Unlock()
	if len(restingUntil.lifted) == 0 {
		return nil
	}
	out := make(map[string]time.Time, len(restingUntil.lifted))
	for k, at := range restingUntil.lifted {
		out[k] = at
	}
	return out
}

func (s *Server) resting(id string) bool {
	_, ok := restOf(id)
	return ok
}

// restOf is why a candidate is resting, while it is.
func restOf(id string) (Rest, bool) {
	restingUntil.Lock()
	defer restingUntil.Unlock()
	until := restingUntil.m[id]
	if !time.Now().Before(until) {
		return Rest{}, false
	}
	r := restingUntil.note[id]
	r.Until = until
	return r, true
}

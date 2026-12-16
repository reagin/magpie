package gateway

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// Rest is why a candidate sits out after a failure, and until when.
type Rest struct {
	Why    string    `json:"why"`    // failCredit, failQuota, failRate, failOther
	Status int       `json:"status"` // what it answered
	Until  time.Time `json:"until"`
	// By is what set how long: "credit" (half an hour, a key longer each
	// time again: creditLadder), "retry-after" (the
	// vendor's own headers), "resets" (the time Claude Code gave), "window"
	// (the allowance window it filled renews), "quota" (no word of when),
	// "cooldown" (a minute), "backoff" (longer each time it fails again,
	// or is rate limited again as soon as it is back), "restricted" (the
	// vendor restricted the account: two hours, or until lifted by hand),
	// "disabled" (the vendor disabled the account for its terms, Vendor
	// names it: until the user acts, disabledRest),
	// "off" (no rest: its provider is set not to rest after an unknown
	// failure, provider.RestCapOff), "once" (no rest: an account a
	// provider keeps at once failed a 5xx the first time in a row, its
	// failure counted; keepAtOnce), "suspended" (an Azure key that
	// answered before refused 401: a day, or until its probe answers),
	// "overloaded" (its vendor too busy for the model: from 30s, twice as
	// long each spell again up to 10 minutes, Failures the spells in a
	// row; restOverload).
	By       string `json:"by"`
	Failures int    `json:"failures,omitempty"` // in a row, for a backoff
	// Key is what it rests by, for the app to lift the rest (Unrest)
	Key string `json:"key,omitempty"`
	// Model: the one model resting, when the account or key still
	// answers its others (a pooled allowance, a model it doesn't serve);
	// "" for the account or key as a whole. The app shows the rest on
	// that model's rows only (#1960: Antigravity's Claude & GPT pool used
	// up showed gemini-3.8-flash, in a pool of its own, as out too).
	Model string `json:"model,omitempty"`
	// Link: where the vendor said to verify the account, for failVerify
	Link string `json:"link,omitempty"`
	// Vendor: who disabled the account, for a "disabled" rest ("Google"),
	// for its row to say so
	Vendor string `json:"vendor,omitempty"`
	// Probed: a key resting after an outage that names no time (a 5xx, its
	// vendor unreachable) is asked again in the background, and its rest
	// lifted as soon as it answers (rest_probe.go)
	Probed bool `json:"probed,omitempty"`
	// Error: what the vendor said, for the app to show beside "failed"
	// (GanHei37443 on X: three WorkBuddy accounts each "failed · back in
	// 16s", and nothing on the row said why)
	Error string `json:"error,omitempty"`
	// Rate: the vendor called it a rate (frequency) limit and named when
	// it lifts (rateUntilSaid). It rests as out of quota until then, and
	// the app says rate limited, not quota used up: WorkBuddy's "您的使用
	// 量已超出频率限制，将在 … 重置，您也可以切换其他模型继续使用" rests
	// one model of an account with credits left (taoxiaoxin on Discord)
	Rate bool `json:"rate,omitempty"`

	// the subscription account resting, when it is one; agent "" and its
	// provider.KeyAllowanceID for a key out of its own windows
	agent, user string
	said        string    // the error it gave, for a failVerify held
	hold        time.Time // until when a failVerify is answered without asking
	// a key out of its allowance or credit for as long as magpie guessed,
	// the vendor and the user naming no time, is held (quotaHeld) once it
	// was refused so twice in a row, not on the first refusal (first),
	// and asked again from askAt, a minute on: zoecats on Discord, a local
	// aggregator's "quota exhausted" for the moment it switched upstreams
	// held every request for 15 minutes or more
	first bool
	askAt time.Time
	// there: another computer's magpie refused one of its models
	// (remoteModelRest). It routes that model there and holds its own
	// rests, and what it serves under a name can change at any moment (a
	// group moved to another vendor), so its refusal out of quota or
	// credit is never given again here without asking it (quotaHeld):
	// asked, it answers from its own hold at once, or from what it serves
	// now
	there bool
	// out, outHeader: a ChatGPT account's refusal as the backend gave it
	// (codex.OutRefusal) and its x-codex-* windows, for a turn held on it
	// (timedHeld) to be told as Codex is told on its own sign-in
	out       []byte
	outHeader http.Header
}

// asksAt is when r, a key's rest out of its allowance or credit, has it
// asked again: at once after its first refusal, a minute on when magpie
// guessed how long it is out, else when it is back. Any other rest asks
// when it ends.
func (r Rest) asksAt(now time.Time) time.Time {
	switch {
	case r.first:
		return now
	case !r.askAt.IsZero() && r.askAt.Before(r.Until):
		return r.askAt
	}
	return r.Until
}

// renewed lifts the rests of a subscription account whose windows were
// just started again, as a reading of them (Allowances) finds one it was
// full in full no more: out of quota no longer. Only its rests out of
// quota, or failed with a window full ("window"), are lifted, and a
// ChatGPT account's out of its credits, which it needs no more with its
// window back; and of them only what no vendor gave the time of: a
// refusal's own word ("resets", "retry-after") stands till a window truly
// starts again (restarted), or a reset is spent — not till a reading
// merely finds the window less than full, which the vendor's usage can
// say while its own refusal stands, and lifted on that the account was
// tried and refused again every few minutes till its reset (#2718). One
// for a rate limit, another's credit or a verification stays. Told agent
// "", it is a key (provider.KeyAllowanceID) whose windows a reading found
// full no more — its limit raised, or its usage reset — and its rest out
// of them is lifted; a key's other rests aren't noted by it.
func renewed(agent, user string) {
	liftRests(agent, user, false)
}

// eased has the rests out of quota (or a ChatGPT account's credit, as
// liftRests) that a vendor gave the time of asked once again
// (askOnRenewalLocked) when a reading finds room for the rest's model
// that the reading before didn't show: the account's window clearly
// roomier, though not renewed by renewed's rule (a plan upgraded, or a
// reset moved sooner, with no reading having found the window full
// first), or a reading the user asked for of an account routing reads
// nothing of (agy-cli's). mayne_wong on X: an agy-cli account refused
// till a reset 115h on, its plan upgraded, answered that refusal locally
// till magpie restarted. A rest of a model the reading still finds full
// is not asked; nothing is lifted: refused again, the new rest holds as
// the vendor says.
func eased(agent, user string, room func(model string) bool) {
	restingUntil.Lock()
	defer restingUntil.Unlock()
	now := time.Now()
	for k, r := range restingUntil.note {
		if r.agent != agent || !strings.EqualFold(r.user, user) || !(r.Why == failQuota || r.Why == failCredit && agent == "codex") || r.By != "resets" && r.By != "retry-after" {
			continue
		}
		if !room(r.Model) {
			continue
		}
		askOnRenewalLocked(k, r, now)
	}
}

// restarted lifts what a reading's word alone may not: the rests the
// vendor itself gave the time of. Told as renewed is, when a window
// stands started again in fact, or a reset was spent.
func restarted(agent, user string) {
	liftRests(agent, user, true)
	if agent == "codex" {
		liftCodexHold(user)
	}
}

// liftRests lifts an account's rests out of quota, or of a window read
// full: those no vendor timed by renewed's word alone, and those it did
// only by restarted's.
func liftRests(agent, user string, vendorTill bool) {
	defer saveDropped() // after the lock is let go
	restingUntil.Lock()
	defer restingUntil.Unlock()
	now := time.Now()
	for k, r := range restingUntil.note {
		if r.agent != agent || !strings.EqualFold(r.user, user) || !(r.Why == failQuota || r.By == "window" || r.Why == failCredit && agent == "codex") {
			continue
		}
		if timed := r.By == "resets" || r.By == "retry-after"; vendorTill != timed {
			if timed && r.Why != failRate {
				askOnRenewalLocked(k, r, now)
			}
			continue
		}
		delete(restingUntil.m, k)
		delete(restingUntil.note, k)
		liftedLocked(k, now)
	}
}

// askOnRenewalLocked has a rest the vendor gave the time of, out of quota
// or credit, asked again once, without lifting it, when a reading of its
// windows finds the one it was out of full no more while the time the
// vendor named still stands: a reset bought on the vendor's side (Zhipu's
// 重置卡, RookieRicardoR on X) renews the window there, and every request
// was answered with the refusal till the time it named, the vendor never
// asked. The rest stands (#2718: the vendor's usage can say less than full
// while its refusal does too), so a pick that keeps off a resting account
// still does; only the hold is let go (asksAt), for the next request to
// ask. Once for each time the vendor named: refused again with the same
// time, the new rest holds till it, whatever readings say, as before.
func askOnRenewalLocked(k string, r Rest, now time.Time) {
	until, ok := restingUntil.m[k]
	if !ok || !now.Before(until) || restingUntil.renewAsked[k].Equal(until) {
		return
	}
	if restingUntil.renewAsked == nil {
		restingUntil.renewAsked = map[string]time.Time{}
	}
	for x, t := range restingUntil.renewAsked {
		if !now.Before(t) {
			delete(restingUntil.renewAsked, x)
		}
	}
	restingUntil.renewAsked[k] = until
	r.first, r.askAt = false, now
	restingUntil.note[k] = r
}

// creditsKnown lifts the rests out of its allowance of a ChatGPT account
// found to go on past it on credits (provider.OnCredits), whatever time
// the refusal named: a turn turned away before magpie knew of the credits
// — bought once the plan ran out, or its reading failed or not come yet —
// rested the account until its window renewed, days on, while Codex by
// itself goes on on them (@123xtv03k on X). A rate limit's rest, or one
// out of the credits themselves, stands; so does Codex's own hold of a
// relayed turn for them. A plugin's account is lifted the same way, once
// its plugin says it goes on past a used-up window on credits (a Kiro
// month used up while a bonus has credits left): rested until the month
// renewed, it sat out the bonus Kiro would have spent.
func creditsKnown(agent, user string) {
	if agent != "codex" && !strings.HasPrefix(agent, "plugin:") {
		return
	}
	restingUntil.Lock()
	now := time.Now()
	for k, r := range restingUntil.note {
		if r.agent != agent || !strings.EqualFold(r.user, user) || !(r.Why == failQuota || r.By == "window") {
			continue
		}
		delete(restingUntil.m, k)
		delete(restingUntil.note, k)
		liftedLocked(k, now)
	}
	restingUntil.Unlock()
	saveDropped()
	codexHolds.Lock()
	if h, ok := codexHolds.m[strings.ToLower(user)]; ok && h.Why == failQuota {
		delete(codexHolds.m, strings.ToLower(user))
	}
	codexHolds.Unlock()
}

// staleAllowance is provider.StaleAllowance, swapped in tests.
var staleAllowance = provider.StaleAllowance

// codexMayBeUsedUp is provider.CodexMayBeUsedUp, swapped in tests.
var codexMayBeUsedUp = provider.CodexMayBeUsedUp

// awaitAllowance is provider.AwaitAllowance, swapped in tests.
var awaitAllowance = provider.AwaitAllowance

// allowanceWait is how long a quota rest made before the account's
// windows were read waits for a reading to narrow it (narrowWhenRead).
const allowanceWait = time.Minute

// narrowing counts the narrowWhenRead still waiting, for a test to wait on.
var narrowing sync.WaitGroup

// narrowWhenRead narrows an account's quota rest, made while its windows
// were unknown (a start, or a reading that failed), to the model alone
// once a reading says the model's pool is the one used up (#2036,
// Ziqi-Cui): Factory's Standard pool used up leaves Droid Core's models
// in. A reading that says nothing of pools, or none in time, leaves the
// account's rest as it is, and so does a rest lifted or made again since.
// It waits off the request, which has failed over already. await and
// read are awaitAllowance and allowances as they were when the rest was
// made: a test swaps them, and a goroutine an earlier test left reading
// the package vars raced the next test's swap (#8873).
func narrowWhenRead(c candidate, r Rest, await func(context.Context, string, string) bool, read func(string) map[string]provider.Allowance) {
	defer narrowing.Done()
	ctx, done := context.WithTimeout(context.Background(), allowanceWait)
	defer done()
	if !await(ctx, r.agent, r.user) || !c.pooledIn(read, time.Now()) {
		return
	}
	id, rid := c.restKey(), c.restID()
	restingUntil.Lock()
	defer restingUntil.Unlock()
	if now, ok := restingUntil.note[id]; !ok || now.Why != failQuota || !restingUntil.m[id].Equal(r.Until) {
		return
	}
	delete(restingUntil.m, id)
	delete(restingUntil.note, id)
	r.Key, r.Model = rid, c.model
	if until, ok := restingUntil.m[rid]; !ok || until.Before(r.Until) {
		restingUntil.m[rid] = r.Until
		restingUntil.note[rid] = r
	}
}

// keyAllowance and staleKeyAllowance are provider.KeyAllowance and
// provider.StaleKeyAllowance, swapped in tests.
var (
	keyAllowance      = provider.KeyAllowance
	staleKeyAllowance = provider.StaleKeyAllowance
	// remoteSeat is provider.RemoteSeat, swapped in tests
	remoteSeat = provider.RemoteSeat
)

// RestOf is why what rests by key — a provider's id, or its id#key — is
// passed over now, while it is.
func RestOf(key string) (Rest, bool) { return restOf(key) }

// RestsUnder are the rests in force now of what rests by a key starting
// with prefix — a subscription's accounts by "<provider>@", each its own
// (provider@user) and each of its models' (provider@user/model) — with
// Key, and Model for a model's, filled in, soonest back first. The
// Providers page shows them on the account's row (maxleebeta on Discord:
// WorkBuddy's 429 "将在 … 重置" rested a model with credits left, and
// nothing there said so).
func RestsUnder(prefix string) []Rest {
	restingUntil.Lock()
	defer restingUntil.Unlock()
	now := time.Now()
	var out []Rest
	for k, until := range restingUntil.m {
		if !strings.HasPrefix(k, prefix) || !now.Before(until) {
			continue
		}
		r := restingUntil.note[k]
		r.Key, r.Until = k, until
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Rest) int {
		return cmp.Or(a.Until.Compare(b.Until), strings.Compare(a.Key, b.Key))
	})
	return out
}

// Unrest lifts the rest of what rests by key — an account just verified
// with its vendor, say — so the next request asks it again: rate limited
// with Sink on, it is no longer sent to the back of the order either.
// The lift is told to the Routing page (TraceState.Lifted), wherever it
// was asked for. False when it wasn't resting.
func (s *Server) Unrest(key string) bool {
	restingUntil.Lock()
	_, ok := restingUntil.m[key]
	kept := keptRest(restingUntil.note[key])
	delete(restingUntil.m, key)
	delete(restingUntil.note, key)
	liftedLocked(key, time.Now())
	restingUntil.Unlock()
	saveDropped()
	if kept {
		saveRests()
	}
	unsink(key)
	s.trace.lifted()
	s.lanes.signal() // a request waiting in a full lane may go to it now (waitMate)
	return ok
}

// UnrestAll lifts every rest of what rests by key: its own and each of its
// models' (restID, key/model). A key whose value was replaced (#1869) is
// asked again for all of them. It returns how many it lifted.
func (s *Server) UnrestAll(key string) int {
	restingUntil.Lock()
	n, now, kept := 0, time.Now(), false
	for k := range restingUntil.m {
		if k == key || strings.HasPrefix(k, key+"/") {
			kept = kept || keptRest(restingUntil.note[k])
			delete(restingUntil.m, k)
			delete(restingUntil.note, k)
			liftedLocked(k, now)
			n++
		}
	}
	liftedLocked(key, now)
	restingUntil.Unlock()
	// and the notices of its models whose rests ended already
	for _, n := range LimitNoticesUnder(key + "/") {
		if dropNotice(n.Key) {
			noticesDropped.Store(true)
		}
	}
	saveDropped()
	if kept {
		saveRests()
	}
	unsinkAll(key)
	s.trace.lifted()
	s.lanes.signal() // a request waiting in a full lane may go to it now (waitMate)
	return n
}

// verifyHeld is the error to give again, without asking, for a candidate
// its vendor refused a moment ago until the account is verified: rested
// whole, or only its model where that is how it rests (a Remote magpie's
// model, remoteModelRest).
func verifyHeld(c candidate) (string, bool) {
	r, ok := restOf(c.restKey())
	if !ok && c.restID() != c.restKey() {
		r, ok = restOf(c.restID())
	}
	if !ok || r.Why != failVerify || r.said == "" || !time.Now().Before(r.hold) {
		return "", false
	}
	return r.said, true
}

// restrictedHeld is the refusal to give again, without asking, and its
// status, for a candidate resting as one its vendor restricted
// (failRestricted), while it rests: whole, or its model alone where that
// is how it rests (a Remote magpie's model). Left the last one, it was
// asked by every request all the same, as restLast and probeOne keep one
// resting member for a request to get a real answer, and refused by every
// one (leowang on Discord: two Antigravity accounts Google had suspended,
// 23 and 22 tries, none answered, while the rest was meant to cost one
// refused request each per restrictedRest). The refusal is the answer:
// no wait mends it, and the vendor's risk control counts each request
// against the account. Its rest ending, or lifted on the Routing page,
// it is asked again.
func restrictedHeld(c candidate) (int, string, bool) {
	r, ok := restOf(c.restKey())
	if !ok && c.restID() != c.restKey() {
		r, ok = restOf(c.restID())
	}
	if !ok || r.Why != failRestricted || r.said == "" {
		return 0, "", false
	}
	status := r.Status
	if status < 400 {
		status = http.StatusForbidden
	}
	return status, r.said, true
}

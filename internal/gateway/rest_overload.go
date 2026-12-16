package gateway

import (
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
)

// restSlow counts a slow start — let go for no first token in its group's
// FirstToken — against the candidate's model on its account or key
// (restID), and rests that model there from the slowRests'th in a row: a
// minute, twice as long each time after, up to the provider's rest cap.
// One alone rests nothing, a long prompt being slow to start anywhere; a
// run ends when the model answers there (servedCandidate) or slowForget
// passes with none. Its other models and the account's other mates are
// asked as before (小八 on Discord: WorkBuddy's kimi-k3-1 and glm-5.3,
// out of a per-model token limit the vendor never named, stalled 15 times
// in 17 minutes, each request waiting 30s for it before the fallback
// answered). A slow start while it rests for one keeps the count where it
// is, so one request's tries don't stretch it. A provider set never to
// rest after a failure that says nothing of why (RestCapOff) isn't
// rested, nor its slow starts counted.
func (s *Server) restSlow(c candidate, now time.Time) (Rest, bool) {
	if c.p.NoFailRest() || c.off {
		return Rest{}, false
	}
	id := c.restID()
	prev, resting := restOf(id)
	s.routed.Lock()
	run := s.routed.slow[id]
	if now.Sub(run.at) >= slowForget {
		run.n = 0
	}
	if !resting || prev.Why != failSlow || run.n == 0 {
		run.n++
	}
	run.at = now
	s.routed.slow[id] = run
	s.routed.Unlock()
	if run.n < slowRests {
		return Rest{}, false
	}
	d, by := min(fallbackCooldown<<min(run.n-slowRests, 10), c.p.RestCapOr(longestRetry)), "cooldown"
	if run.n > slowRests {
		by = "backoff"
	}
	r := Rest{Why: failSlow, Status: http.StatusGatewayTimeout, Until: onWall(now.Add(d)), By: by, Failures: run.n, Key: id, Model: c.model}
	if a := c.p.Account; a != nil {
		r.agent, r.user = a.UsageAgent(), a.User
	}
	restingUntil.Lock()
	if until, ok := restingUntil.m[id]; ok && until.After(r.Until) {
		// resting longer already, for what another failure said
		kept := restingUntil.note[id]
		kept.Until = until
		restingUntil.Unlock()
		return kept, true
	}
	ladder := keptRest(restingUntil.note[id])
	restingUntil.m[id] = r.Until
	restingUntil.note[id] = r
	restingUntil.Unlock()
	if ladder {
		saveRests() // its ended ladder rest is a slow one's now
	}
	return r, true
}

// restOverload is how long c's model sits out on its account after its
// vendor said it is overloaded (vendorOverloaded), By "overloaded", and
// how many overloads in a row that makes: overloadRest() the first time,
// twice as long for each one after, up to 20 times that (10 minutes),
// each a fifth longer or shorter at random; never shorter than the vendor's
// Retry-After, up to overloadRestMost. Overloaded again while it still
// rests (asked all the same, as the last one left, or by another request
// that took it before the rest) keeps the count where it is, so one
// request's tries don't climb it; it climbs once a rest is over and the
// vendor is still overloaded. The run ends when the model answers there
// (servedCandidate), or overloadForget passes with no overload.
func (s *Server) restOverload(c candidate, header http.Header, now time.Time) (time.Duration, string, int) {
	id := c.restID()
	prev, resting := restOf(id)
	s.routed.Lock()
	run := s.routed.overloads[id]
	overloadStep(&run, resting && prev.By == "overloaded", now)
	s.routed.overloads[id] = run
	s.routed.Unlock()
	return overloadRestFor(run, header, now), "overloaded", run.n
}

// overloadStep moves run, a model's overloads in a row on one account,
// on by an overload at now: a new spell after overloadForget, the same
// step while it still rests for one (resting), one step up otherwise.
func overloadStep(run *slowRun, resting bool, now time.Time) {
	if now.Sub(run.at) >= overloadForget {
		run.n = 0
	}
	if !resting || run.n == 0 {
		run.n++
	}
	run.at = now
}

// overloadRestFor is how long run's step rests the model (restOverload).
func overloadRestFor(run slowRun, header http.Header, now time.Time) time.Duration {
	d := min(overloadRest()<<min(run.n-1, 10), 20*overloadRest())
	d = time.Duration(float64(d) * overloadJitter())
	if w := retryAfter(header, now); w > d {
		d = min(w, overloadRestMost)
	}
	return d
}

// overloadRest is the first rest of a model its vendor said is
// overloaded: 30 times retryPause, 30s, as the patience's longest pause
// (replanLongest).
func overloadRest() time.Duration { return 30 * retryPause }

// overloadJitter spreads an overload rest ±20%, so a pool's accounts
// don't come back together (a variable for tests to set the order they
// come back in, TestGroupAsksAMemberBackAfterTheRound)
var overloadJitter = func() float64 { return 0.8 + 0.4*rand.Float64() }

// forgetOverload lifts c's overload rest and starts its ladder over:
// what was overloaded is no longer where c is asked (a Remote magpie
// saved at another address while a request to it waited, le13ure on X).
func (s *Server) forgetOverload(c candidate) {
	for _, key := range []string{c.restKey(), c.restID()} {
		if r, ok := restOf(key); ok && overloadRested(r) {
			clearRest(key)
		}
	}
	s.routed.Lock()
	delete(s.routed.overloads, c.restID())
	s.routed.Unlock()
}

// overloadRested says r is a rest its vendor's overload took
// (restOverload).
func overloadRested(r Rest) bool {
	return r.By == "overloaded"
}

// backingOff says key still rests after a failure that said nothing of
// why (failOther), whose count a failure now would climb.
func backingOff(key string, now time.Time) bool {
	restingUntil.Lock()
	defer restingUntil.Unlock()
	until, ok := restingUntil.m[key]
	return ok && now.Before(until) && restingUntil.note[key].Why == failOther
}

// freeRateAlone says whether a rate limit is the model's alone because
// it is a free model beside paid ones (OpenCode Go's hy4-flash-free beside
// glm-5.3, xzhih on X): its rest, its backoff count and its sink are kept
// to the model, so the paid models the key still has room for go on.
func freeRateAlone(c candidate, why string) bool {
	return why == failRate && c.p.FreeBesidePaid(c.model)
}

// vendorSaidWhen says whether a 429's headers or body name a time it is
// limited till, as rateRest reads them.
func vendorSaidWhen(header http.Header, body []byte) bool {
	now := time.Now()
	return max(retryAfter(header, now), resetsNoted(header, now), failwords.ResetsAt(body, now)) > 0
}

// rateRest is how long a rate-limited candidate sits out: as long as the
// vendor says (Retry-After, a reset header or a reset time in its error),
// and a minute when it says nothing. One limited again as soon as its rest
// is over sits out twice as long as the last time, up to longestRateRest,
// until it answers: a free model WorkBuddy keeps refusing with 429 while
// the account still has credits was asked every minute, a request lost
// each time before the next model of the group was (01huadalang). Failing
// again while still resting — tried anyway, the last one left — keeps the
// count where it is, so one request's own retries don't stretch it.
func (s *Server) rateRest(c candidate, header http.Header, body []byte, sharedPool bool, now time.Time) (time.Duration, string, int) {
	id := c.restKey()
	if c.isOpenRouterFree() && sharedPool || remoteModelRest(c, failRate, header) || modelLimitedBy(c, failRate, header, body) || freeRateAlone(c, failRate) {
		id = c.restID()
	}
	n := 1
	restingUntil.Lock()
	if prev, ok := restingUntil.note[id]; ok && prev.Why == failRate {
		until := restingUntil.m[id]
		switch {
		case now.Before(until):
			n = max(prev.Failures, 1)
		case now.Sub(until) < rateForget:
			n = max(prev.Failures, 1) + 1
		}
	}
	restingUntil.Unlock()
	d, by := min(fallbackCooldown<<min(n-1, 10), c.p.RestCapOr(longestRateRest)), "cooldown"
	if n > 1 {
		by = "backoff"
	}
	// a Retry-After is held to the longest wait, as any vendor's "try again
	// in" is; a time the refusal names for when the account is back
	// (failwords.ResetsAt, or as keepRetry noted it) is a statement of when
	// it is, believed as far as out of quota believes it: the same words
	// rested 8 days read as out of quota and an hour read as a rate limit
	// (#1669)
	said, saidBy := retryAfter(header, now), "retry-after"
	if w := resetsNoted(header, now); w > said {
		said, saidBy = min(w, longestQuota), "resets"
	}
	if w := failwords.ResetsAt(body, now); w > said {
		said, saidBy = min(w, longestQuota), "resets"
	}
	if said > 0 && said >= d {
		d, by = said, saidBy
	}
	return d, by, n
}

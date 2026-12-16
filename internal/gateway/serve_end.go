package gateway

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/provider"
)

// lastWords answers the last failure with the candidates left out in
// mind: a model too small, a quota, an overload's retry.
func (y *serveTry) lastWords() tryEnd {
	s, rq := y.s, y.rq
	hw, restAfterTry, overTry := y.hw, y.restAfterTry, y.overTry
	// the body is read for why last, once the try is known to have
	// failed: a reply held whole that passed is the whole reply, and
	// failure over a 24MB one held its client past its timeout
	if y.last && len(rq.small) > 0 && rq.pin == "" && (rq.other == nil || upstreamDown(rq.other.Status, []byte(rq.other.Error))) && hw.failed() && !hw.passing && !hw.turnedAway && !hw.refused && !y.outgrew &&
		(y.try.Fail == failQuota || y.try.Fail == failCredit ||
			slices.Contains([]string{failQuota, failCredit}, failure(hw.code(), hw.errBody())) ||
			upstreamDown(hw.code(), hw.errBody())) {
		// every one with room is out of its allowance, or its upstream
		// failed the request before any of it went (a 503, #7367):
		// those roomy left out as too small for the request are asked
		// after all, those not resting, for the agent to be told to
		// compact rather than to wait for an allowance hours away (Kai
		// on Discord: Claude's two accounts spent, its Fallback a
		// Codex model of 272K), or to end the turn on the upstream's
		// error with the narrower member never asked (sunburst89757:
		// an ordered group's wide member answered 503, the request
		// fit no other member, and the 8k fallback never received it).
		// The first failure stays the trace's first try, the cause.
		// This one rests, as one before the last does
		var next []candidate
		var nextW []Weighed
		for k, x := range rq.small {
			if _, resting := restingOf(x); resting {
				continue
			}
			next = append(next, x)
			if len(rq.smallW) == len(rq.small) {
				w := rq.smallW[k]
				w.Window = 0 // asked after all: weighed, not left out
				nextW = append(nextW, w)
			}
		}
		rq.small = nil
		if len(next) > 0 {
			rq.resort = rq.other
			if rq.resort == nil {
				rq.resort = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
			}
			rest := restAfterTry()
			y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
			s.trace.update(rq.tr, func(t *Route) {
				t.Tries[len(t.Tries)-1] = y.try
				t.Order = append(slices.Clip(t.Order), nextW...)
				t.Left = slices.DeleteFunc(slices.Clone(t.Left), func(l Weighed) bool {
					return l.Window > 0 && slices.ContainsFunc(nextW, func(w Weighed) bool { return w.ID == l.ID && w.Model == l.Model })
				})
			})
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			rq.cands = append(rq.cands[:len(rq.cands):len(rq.cands)], next...)
			return nextTry
		}
	}
	if y.last && !y.held && !hw.passing && hw.failed() && quotaStatus(hw.code()) && (y.c.p.Account == nil || !hw.turnedAway && y.try.Fail != failPrompt) && (y.try.Fail == failQuota || y.try.Fail == failCredit || failure(hw.code(), hw.errBody()) == failQuota || failure(hw.code(), hw.errBody()) == failCredit) {
		// the last key left is out of its allowance: it rests as the
		// ones before it did, for the next request to be answered
		// from the rests until the first of them is back (#1772). An
		// account too: not resting, it stayed the one a relay's moment
		// of failure went on to, and its 429 the agent's, request
		// after request, while the relay before it would answer
		// (dbydd on Discord), once its own refusal is read as out of
		// quota or credit (not Antigravity's 429 to a prompt).
		// quotaHeld still holds keys alone, and autoReset lifts the
		// rest of an account it spends a reset of
		rest := restAfterTry()
		y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
	} else if y.last && !y.held && !hw.passing && hw.failed() && hw.code() == http.StatusTooManyRequests && !hw.turnedAway && y.try.Fail != failPrompt && failure(hw.code(), hw.errBody()) == failRate && vendorSaidWhen(hw.header, hw.errBody()) {
		// the last one left is rate limited till a time its vendor
		// named: it rests till then too, for the agent's retries to be
		// answered from the rest (timedHeld) rather than sent on to
		// the vendor, which flags an account asked so (hsjzg58958 on
		// X). A 429 naming no time rests nobody, as before: a relay's
		// moment of saturation is asked again
		rest := restAfterTry()
		y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
	} else if y.last && !y.held && !hw.passing && overTry && y.try.Rest == nil {
		// the last one left is overloaded, with no patience to wait it
		// out: it rests all the same (restOverload), for the agent's
		// retries to be answered from the rest (overloadHeld) rather
		// than sent on to the vendor (希莉綾 on Discord)
		rest := restAfterTry()
		y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
	}
	if !hw.passing && !y.held && overTry && hw.header.Get("Retry-After") == "" {
		// the vendor said nothing of when: the agent is told when
		// magpie asks again, the first of those resting back
		if back, ok := soonestBack(rq.cands[:y.i+1]); ok {
			if wait := time.Until(back); wait > 0 {
				rq.w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			}
		}
	}
	if !hw.passing && hw.code() == http.StatusTooManyRequests && hw.header.Get("Retry-After") == "" {
		// the vendor said nothing of when: the agent is told when
		// magpie asks again, the first of those it rested back
		if y.heldBack.IsZero() {
			y.heldBack, _ = soonestBack(rq.cands[:y.i+1])
		}
		if wait := time.Until(y.heldBack); wait > 0 {
			rq.w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		}
	}
	return tryOn
}

// answered ends the request on this try: a refusal handed back, a reply
// that broke off, or the answer.
func (y *serveTry) answered() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	pass, hw := y.pass, y.hw
	if hw.refused && !hw.passing && from == provider.Anthropic && hw.handBack() {
		// nobody is left, and the agent speaks Anthropic's Messages:
		// it has the refusal as the vendor said it, stop_reason
		// "refusal" and its stop_details, which Claude Code answers by
		// asking its own fallback model (DD on Discord), where a 400
		// is only an error to it
	} else if hw.refused && !hw.passing {
		// nobody is left: the agent is told it was refused, as a
		// request it shouldn't send again as it is, not handed an empty
		// reply it would ask again for, paying for each
		// told with the vendor's own words first (refusalTold)
		failTo(rq.w, rq.kept, from, replyread.RefusedStatus, refusalTold(y.c.p, y.c.model, hw.status, rq.call.Usage.RequestID, hw.failMsg, y.c.p.IsPlugin()))
	} else if hw.turnedAway && hw.failed() {
		// nobody is left to answer what Antigravity turned away: the
		// agent is told why, at a status it doesn't retry, not the 429
		// it would ask again for ten times over, each turned away the
		// same (#1425). The account isn't at fault, and doesn't rest
		rq.call.Status = antigravity.TurnedAwayStatus
		failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
	} else if rq.resort != nil && !hw.passing && hw.code() >= 400 && !y.outgrew && hw.code() != http.StatusRequestEntityTooLarge && !overflowed(hw.code(), failwords.Of(hw.errBody())) {
		// the members left out as too small, asked as the last resort,
		// failed otherwise than as too small for the request: a shorter
		// one wouldn't be answered either, and the agent is told the
		// failure that had them asked, the cause, as it would have been
		// without them (#7367: an outage's 503, not the narrower
		// member's own 500 or 401; a spent allowance's 429, not a
		// signed-out fallback's 401 an agent takes for its own sign-in)
		y.try.Fail, y.try.Earlier = failureOf(y.c, hw.code(), hw.errBody()), true
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = rq.resort.Status, rq.resort.Error, rq.resort.errType
		s.trace.update(rq.tr, func(t *Route) { t.Fail = toldFail(rq.resort) })
		failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
		return stopTries
	} else if f := failure(rq.call.Status, []byte(rq.call.Error)); rq.other != nil && !hw.passing && rq.call.Status >= 400 && (f == failQuota || f == failCredit) {
		// the last one left is out of its allowance, but one before it
		// failed otherwise: the agent is told that one's error, not
		// the allowance's — Codex, told its usage is exhausted, stops
		// taking input though another member would answer next time
		// (Discord, waroy)
		y.try.Fail, y.try.Earlier = f, true
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		// and its row says that one's kind too: a 529 overload told
		// beside the last account's usage_limit_reached read as the
		// overload being the quota (蛋仔 on Discord)
		rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = rq.other.Status, rq.other.Error, rq.other.errType
		s.trace.update(rq.tr, func(t *Route) { t.Fail = toldFail(rq.other) })
		failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
		return stopTries
	} else if y.outgrew {
		// in the agent's own words for it, for it to compact
		failTo(rq.w, rq.kept, from, rq.call.Status, hw.failMsg)
	} else if !hw.passing && hw.code() == http.StatusRequestEntityTooLarge {
		// No member left took the body; only now add the byte-limit hint.
		failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
	} else if !hw.passing && hw.code() >= 400 && rq.kept.compactsInStream(rq.call.Status, rq.call.Error) {
		// the vendor said the conversation is past the model's window:
		// Codex is told in its stream, the one place it compacts on it
		failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
	} else {
		var back time.Time
		if from == provider.Anthropic && y.last && !pass && !hw.passing && !rq.kept.sent && hw.status == http.StatusTooManyRequests && (y.held || y.try.Rest != nil) && len(rq.pl.held) == 0 && len(rq.pl.capped) == 0 {
			// Include candidates probeLeft did not ask again, as well as
			// those added to the walk later. Each must be known spent.
			back = quotaResetBack(time.Now(), rq.all, rq.cands)
		}
		hw.releaseWithQuotaReset(back)
		if hw.passing {
			rq.clientResponseID = rq.call.Usage.ResponseID
		}
	}
	if rq.call.Status < 400 && rq.call.Error != "" && rq.r.Context().Err() == nil {
		// the reply had begun, its 200 sent, and broke off (#733:
		// Cursor's "Unable to reach the model provider" after some of
		// the text): not an answer. What the agent got stays as it is,
		// but the conversation isn't kept here for the agent's retry,
		// and a vendor that failed (not a reply too long, nor one its
		// filter refused) rests, so the retry goes to another member. A
		// reply the agent stopped itself is booked as before
		y.try.Fail = failureOf(y.c, failedNamed(hw.header, rq.call.Status), []byte(rq.call.Error))
		// a compaction a rule sent to a model of its own isn't a turn of
		// the conversation: it leaves the stick where it was when it
		// answers (below), and breaking off mid-reply forgets nothing
		// either (#776's follow-up). A conversation kept strictly
		// forgets nothing: it never moves, so the retry goes back to
		// the one it is on, its failure the agent's, as any other's
		// there is (imwhatiam123 on Discord: Stays: Strict moved a
		// session from Qoder CN to WorkBuddy AI after a reply broke
		// off, the stick gone and the retry routed as a new one)
		if (rq.hit == nil || !rq.hit.Compact) && rq.aff.Why != "strict" {
			s.unanswered(rq.stuck, y.c)
		}
		if hw.looped != "" {
			// the model looped (#1359): its account and key are not at
			// fault, and nobody rests
			y.try.Fail = failLoop
		} else if hw.refusedAfter {
			// the vendor's filter refused the turn it had begun, as it
			// refused one before any of it was said (#248): the account
			// is at fault no more for it, and nobody rests
			y.try.Fail = failRefused
		} else if named := failedNamed(hw.header, namedStatus([]byte(rq.call.Error))); named >= 400 && named < 500 && !retryable(named, []byte(rq.call.Error)) {
			// the error frame named a status that is the request's
			// fault, as it would be before the stream: Antigravity's
			// 400 INVALID_ARGUMENT after its thinking (zRain on
			// Discord, sse_bare.go) fails the same on every account,
			// and nobody rests, as for that 400 sent before the 200
		} else if lateRests(rq.call.Error) {
			rest := s.restAfter(y.c, rq.call.Status, hw.header, []byte(rq.call.Error))
			y.try.Fail, y.try.Rest = restFail(rest, rq.call.Status, []byte(rq.call.Error)), &rest
		}
		if hw.looped == "" && !hw.refusedAfter {
			// an upstream's error frame that named its status (#4855,
			// mycf_711: wps-lingxi's "（HTTP 503）" rows read status=200)
			// is booked at it, in the Routing and Usage views, though
			// the agent's 200 went out before it
			if named := failedNamed(hw.header, namedStatus([]byte(rq.call.Error))); named >= 400 {
				// the try too, as a held try's failure is: the last
				// one was booked 200 with its rests' 429 before it
				// (#9464)
				rq.call.Status, y.try.Status = named, named
			}
		}
	} else if rq.call.Status < 400 {
		s.servedCandidate(y.c, rq.call.Usage.Input+rq.call.Usage.Output+rq.call.Usage.CacheRead+rq.call.Usage.CacheWrite)
		// a thinking reply that went on to an answer is one more in the
		// row that trusts the member's reasoning as it comes
		// (holdsThinking, #4512); one whose filter's content_filter
		// ended it with nothing said takes the trust back (plugins #540)
		if hw.refusedAfter {
			s.thoughtRefused(y.c)
		} else if hw.sawThinking() && rq.call.Usage.Output > 0 {
			s.thoughtAnswered(y.c)
		}
		// how fast it answered, for Speed first (speed.go)
		noteTrySpeed(y.c, y.try, rq.call.Usage.Output, rq.call.Usage.Reasoning, rq.ended)
		// a compaction a rule sent to a model of its own leaves the
		// conversation, and the turn's size, where they were
		if rq.hit == nil || !rq.hit.Compact {
			s.answeredStanding(rq.stuck, y.c, rq.aff.Turn, rq.call.Usage, standsInFor(y.c, rq.plannedCs, rq.plannedOrder), rq.aff.Within)
			// what it answered, it holds: whatever it refused as too
			// long on the way is forgotten (#3453)
			s.forgetOverflow(rq.stuck, y.c)
		}
		// the trigger was kept, so whoever answered sealed it: a
		// fallback whose own native compaction is off too, whose seal
		// only it can read (#2271)
		rq.sealedBy = &y.c
		if rq.hit != nil && !rq.hit.Compact {
			s.ruleAnswered(rq.ruleAt, rq.call.Usage, coldAfter(y.c.p), y.c)
		}
		for _, at := range rq.nestedAt {
			s.ruleAnswered(at, rq.call.Usage, coldAfter(y.c.p), y.c)
		}
	} else if hw.refused {
		y.try.Fail = failRefused
	} else if hw.turnedAway {
		// Antigravity turned the agent's system prompt away (#666), at
		// whatever quota the account has: not a quota used up (#1425)
		y.try.Fail = failPrompt
	} else if promptRefused(rq.call.Status, []byte(rq.call.Error)) {
		y.try.Fail = failPrompt
	} else {
		y.try.Fail = failureOf(y.c, rq.call.Status, []byte(rq.call.Error))
		if y.heldRestricted {
			// its words may be the vendor's alone, read as
			// restricted by its code (WorkBuddy's 11140), gone here
			y.try.Fail = failRestricted
		}
		if s.offlineFailure(y.c, rq.call.Status, []byte(rq.call.Error)) {
			// the last one left failed for want of a network
			// (offline.go): told so, and it doesn't rest
			y.try.Fail = failOffline
		}
		// and one its vendor restricted (riskRefused), for the next
		// request not to be sent to it again
		// A refusal given again without asking (restrictedHeld)
		// rests nobody anew: its rest stands as it was taken, and
		// ends when it would
		// WorkBuddy's 400 11133 is the model's moment, and rests
		// nobody here either (failwords.WorkBuddyModelState)
		if !y.held && (y.try.Fail == failVerify || y.try.Fail == failRestricted || rq.strictAlone) && !hw.modelState {
			// the last one left rests too, for the app to show and the
			// next requests to be held
			rest := y.earlyRest
			if !vendorTimed(rest) {
				rest = s.restAfter(y.c, rq.call.Status, hw.header, []byte(rq.call.Error))
			}
			y.try.Rest = &rest
		}
	}
	if y.try.Fail == failRefused {
		// the filter refused after (or beside) the try's thinking: the
		// member's reasoning is held again (holdsThinking, #4512)
		s.thoughtRefused(y.c)
	}
	// its provider passes errors on as they come (errors=pass): the
	// others weren't asked for that, not for the error itself, and the
	// Routing page says so (Boss_Xiaoyin on X: a Token Harbor key's
	// spent allowance read as "an error another account wouldn't fix")
	y.try.Passed = pass && !y.last && y.try.Fail != ""
	s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
	return stopTries
}

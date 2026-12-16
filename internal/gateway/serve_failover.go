package gateway

import (
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/replyread"
)

// failRest rests or sets aside a candidate that failed for a while: a
// region, a way that doesn't reach it, a risk check, a limit that passes.
func (y *serveTry) failRest() tryEnd {
	s, rq := y.s, y.rq
	hw, overTry := y.hw, y.overTry
	// the ChatGPT backend's 502 "response protection is unavailable"
	// (vs on Discord): the same history fails the same on every one
	// of its accounts and models, so none of them is asked it again,
	// nor this one after a moment, and nobody rests — 62 compactions
	// had cost 616 tries, and the accounts their allowances. Another
	// vendor left in the group is asked, once
	y.protected = !hw.passing && !hw.refused && protectionRefused(hw.code(), hw.errBody())
	// Command Code's Zero Data Retention setting refused the model
	// (plugins #246): every account of the provider is sent the same
	// header, so none of them is asked the model again, and nobody
	// rests — it answers as soon as the switch is off. Another member,
	// its other models among them, is asked
	zdr := !hw.passing && !hw.refused && hw.code() >= 400 && hw.header.Get(zdrHeader) != ""
	// no room on this computer for another Claude Code process
	// (#2956): no account's fault, and each Claude account would wait
	// for the same room, so none rests, none is asked next, nor this
	// one again after a moment. Another provider left is asked
	noRoom := hw.failed() && claude.NoRoom(hw.code(), hw.errBody())
	if y.protected || zdr || noRoom {
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failOther
		left := elsewhere(rq.cands[y.i+1:], y.c)
		if zdr {
			left = notMates(rq.cands[y.i+1:], y.c)
		}
		if len(left) > 0 {
			if !noRoom {
				y.try.Fail = failShape
			}
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			rq.cands = append(rq.cands[:y.i+1:y.i+1], left...)
			return nextTry
		}
		rq.cands = rq.cands[:y.i+1]
		y.last = true
	}
	// nor is it asked again after a moment
	y.protected = y.protected || zdr || noRoom
	if !hw.passing && !hw.refused && hw.failed() && regionRefused(hw.code(), failwords.Of(hw.errBody())) {
		// the vendor refused the model for where the request came from
		// (regionWords). Once, it may be the edge a kept-alive
		// connection reached: the next account, or this one again, is
		// asked on a new connection (regionFresh) and may answer
		// (#5182, ggdayup: answered 12s on). Refused again, it is the
		// place: Google serves some models to no request from it
		// (taoxiaoxin: gemini-3.8-flash refused, Claude models on the
		// same account answered), so none of the provider's other
		// accounts is asked that model, nor this one again. Nobody
		// rests (restAfterMarked); another provider or model left is
		// asked, and the agent is told why (regionNote)
		rq.regionAsked[y.c.p.ID+"\x00"+y.c.model]++
		if rq.regionAsked[y.c.p.ID+"\x00"+y.c.model] > 1 {
			rq.cands = append(rq.cands[:y.i+1:y.i+1], notMates(rq.cands[y.i+1:], y.c)...)
			rq.busyNow = slices.DeleteFunc(rq.busyNow, func(b busyTry) bool { return b.c.p.ID == y.c.p.ID && b.c.model == y.c.model })
			y.last = y.i == len(rq.cands)-1
			y.protected = true
		}
	}
	if !hw.passing && !hw.refused && hw.failed() && unreached(y.c, hw.code(), hw.errBody()) {
		// the account's request got no reply, its connection to the
		// vendor's host broken or never made (unreached.go): the way
		// there failed, not the account, and nobody rests
		// (restAfterMarked). The same one is asked again after a
		// moment, on a new connection, keeping the conversation where
		// it was, as often as the last one left is (lastRetries);
		// failing so each time, the subscription's other accounts that
		// go the same way aren't asked it (Conan on Discord: one conversation went
		// across six ChatGPT accounts on EOF, each rested in turn).
		// Another member that goes another way still is; none left,
		// the agent is told
		route := wayOf(y.c)
		rq.unreachedAsked[route]++
		// (none on a provider set never to be asked again in place,
		// provider.RetryInPlaceOff)
		if rq.unreachedAsked[route] <= lastRetries && !y.c.p.RetryInPlaceOff && hw.mayAskAgain() {
			if rq.other == nil {
				rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
			}
			// and not asked once more as the conversation's own
			// (keptAgain)
			rq.keptAsked = true
			y.try.Fail = failUnreached
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			select {
			case <-time.After(retryPause):
			case <-rq.r.Context().Done():
			}
			y.i--
			return nextTry
		}
		rq.cands = append(rq.cands[:y.i+1:y.i+1], offRoute(rq.cands[y.i+1:], route)...)
		rq.busyNow = offRouteBusy(rq.busyNow, route)
		rq.small, rq.smallW = offRouteWeighed(rq.small, rq.smallW, route)
		y.last = y.i == len(rq.cands)-1
		y.protected = true
	}
	if !hw.passing && !hw.refused && hw.failed() && riskRefused(y.c, hw.code(), hw.header, hw.errBody()) {
		// the vendor's risk control restricted the account (WorkBuddy's
		// 403 11140, ZCode's 3012): its risk control reads the same
		// request on whichever account it comes from, so none of the
		// provider's other accounts is sent it, now or in a later
		// round of this request (_teamtaylor_ on Discord: one request
		// sent on from account to account got each restricted in
		// turn, until its tries ran out). It rests as restricted;
		// another provider left is asked, else the agent is told
		rq.cands = append(rq.cands[:y.i+1:y.i+1], elsewhere(rq.cands[y.i+1:], y.c)...)
		rq.busyNow = slices.DeleteFunc(rq.busyNow, func(b busyTry) bool { return b.c.p.ID == y.c.p.ID })
		rq.small, rq.smallW = elsewhereWeighed(rq.small, rq.smallW, y.c)
		y.last = y.i == len(rq.cands)-1
	}
	if !hw.passing && !hw.refused && hw.failed() && imageSizeLimitRefused(hw.code(), hw.errBody()) {
		// the image is over this model's size cap (#7870): the
		// provider's other accounts hold the same cap for that model,
		// so none of them is sent it; another member is asked, and
		// nobody rests (restAfterMarked)
		rq.cands = append(rq.cands[:y.i+1:y.i+1], notMates(rq.cands[y.i+1:], y.c)...)
		rq.busyNow = slices.DeleteFunc(rq.busyNow, func(b busyTry) bool { return b.c.p.ID == y.c.p.ID && b.c.model == y.c.model })
		y.last = y.i == len(rq.cands)-1
	}
	if wait, ok := passingFor(y.c, hw.code(), hw.header, hw.errBody(), rq.planAgain); ok && !y.protected && !y.last && !hw.passing && !hw.turnedAway && hw.failed() && qwenPlanBusy(y.c.p, hw.code(), hw.errBody()) && !rq.kept.tooQuiet(wait) && !rq.kept.outlives(wait) {
		// the Qwen Token Plan turned the request away for its
		// concurrency, its quota far from used (pelikanade on X): the
		// same account is asked again after a jittered moment, a few
		// times, before the group moves on to its next member, the
		// account resting then as for a rate limit (failwords.DashScopeRate)
		y.try.Fail, y.try.Again = failRate, wait.Milliseconds()
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		rq.planAgain++
		if pauseUntilReaddressed(rq.r.Context(), wait, readdressedOf([]candidate{y.c})) {
			y.i--
			return nextTry
		}
		rq.call.Status, rq.call.Error = canceled(rq.r.Context())
		y.try.Gone = true
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		return stopTries
	}
	rq.planAgain = 0
	if overTry && !y.protected && !y.last && spentAfter(rq.cands[y.i+1:]) {
		// overloaded, and the others left are out of their
		// allowance: this one is the last that may answer, and is
		// waited for as the last one is, after its rest
		// (restOverload), not asked again at once, nor the spent ones
		// after it, whose usage limit the agent would be told
		rq.cands, y.last = rq.cands[:y.i+1], true
	}
	if wait, ok := passing(hw.code(), hw.header, hw.errBody(), rq.again); ok && !y.c.p.RetryInPlaceOff && !y.protected && !y.last && !overTry && hw.failed() && spentAfter(rq.cands[y.i+1:]) {
		// the others left are out of their allowance (Discord, waroy: a
		// Codex account run out, Grok busy a moment): this one is the
		// last that may answer, and is tried again as the last is
		y.try.Fail, y.try.Again = failureOf(y.c, hw.code(), hw.errBody()), wait.Milliseconds()
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		rq.again++
		if pauseUntilReaddressed(rq.r.Context(), wait, readdressedOf([]candidate{y.c})) {
			y.i--
			return nextTry
		}
		rq.call.Status, rq.call.Error = canceled(rq.r.Context())
		y.try.Gone = true
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		return stopTries
	}
	if !y.last && hw.failed() && (codex.Reset(hw.code(), hw.errBody()) || bodyArrivalTimeout(hw.code(), hw.errBody())) {
		// ChatGPT closed the connection before answering a large
		// request (#1628), or Command Code didn't receive its body in
		// time (#8848): it may on any account, it often passes, and
		// no account is at fault for it, so the next is asked and this
		// one doesn't rest (ylorn on Discord: acct-1 had rested for it).
		// The last one left is asked again after a moment, as for any
		// 503, before the agent is told
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failOther
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if !y.last && hw.failed() && hw.wantWhole && strings.HasPrefix(hw.failMsg, replyread.IncompleteReply) {
		// a summary the model cut short — its output limit reached —
		// is the model's doing, not the account's: the next is asked,
		// and nobody rests (#2274)
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failOther
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if !y.last && hw.failed() && strings.Contains(rq.call.Error, replyread.Empty) {
		// said by a second account of the model, it is about the
		// request and no account: the rest of that model's accounts
		// are not asked (emptyAccounts); other providers and models
		// still are
		ek := y.c.p.ID + "\x00" + y.c.model
		if rq.emptied[ek] == nil {
			rq.emptied[ek] = map[string]bool{}
		}
		rq.emptied[ek][y.c.who()] = true
		if len(rq.emptied[ek]) >= emptyAccounts {
			rq.cands = append(rq.cands[:y.i+1:y.i+1], notMates(rq.cands[y.i+1:], y.c)...)
			y.last = y.i == len(rq.cands)-1
		}
	}
	if !y.last && hw.failed() && strings.Contains(rq.call.Error, replyread.Empty) {
		// a reply that said nothing is a failure of the model or
		// request, not the account (#1221): the account doesn't rest,
		// and mates of the same model, likely to end empty too, are
		// asked last
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failOther
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		matesLast(rq.cands[y.i+1:], y.c)
		return nextTry
	}
	return tryOn
}

// failLast hands the request on after a plain 403, a 5xx, a model its
// account doesn't serve, or any other failure while candidates are left.
func (y *serveTry) failLast() tryEnd {
	s, rq := y.s, y.rq
	hw, restAfterTry, overTry := y.hw, y.restAfterTry, y.overTry
	overSpent, signInLost := y.overSpent, y.signInLost
	plain403 := hw.failed() && !hw.refused && plainForbidden(y.c, hw.code(), hw.errBody())
	// a 5xx that says nothing of why, from a provider answering other
	// requests: alike from two accounts, it is the request's too
	var words5xx string
	rq.sameRefusal = false
	if !plain403 && hw.failed() && !hw.refused && !hw.turnedAway && plainUnavailable(y.c, hw.code(), hw.errBody()) && s.answeredLately(y.c.p.ID) {
		words5xx = refusalWords(hw.code(), hw.errBody())
	}
	if alike, others := forbiddenAlike(rq.forbade, y.c, words5xx); (plain403 || words5xx != "") && len(alike) > 0 {
		// a mate refused this request with a plain 403 too, or the
		// same 5xx in the same words: the request is what is refused,
		// not each account (plugins#243, mycf_711's 503s). Neither
		// rests, the mate's rest taken back, and its other mates are
		// asked last, as for a prompt turned away; the last one left
		// isn't asked again after a moment, as one busy is
		rq.sameRefusal = words5xx != ""
		for _, f := range alike {
			s.unforbid(f)
		}
		rq.forbade = others // each taken back once
		y.try.Fail = failOther
		s.trace.update(rq.tr, func(t *Route) {
			for _, f := range alike {
				if f.try >= 0 && f.try < len(t.Tries) {
					t.Tries[f.try].Rest = nil
				}
			}
			if !y.last {
				t.Tries[len(t.Tries)-1] = y.try
			}
		})
		if !y.last {
			if rq.other == nil {
				rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
			}
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			matesLast(rq.cands[y.i+1:], y.c)
			return nextTry
		}
	}
	if hw.failed() && !hw.passing && !hw.turnedAway && !hw.refused && !rq.creditsAsked[y.c.rest] && creditsAgain(y.c, hw.code(), hw.errBody()) {
		// a Codex account that holds credits, refused as out of its
		// allowance: ChatGPT may turn away the turn that uses the
		// window up before it spends the credits, and answers the
		// next on them (Zhenzhen on Discord: the running session
		// ended "usage exhausted" while a new one answered). It is
		// asked again at once, once a request, rather than the turn
		// moved off it or ended
		rq.creditsAsked[y.c.rest] = true
		y.try.Fail, y.try.Credits = failQuota, true
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error+" (asked again, to spend its credits)")
		y.i--
		return nextTry
	}
	if hw.failed() && !hw.passing && len(rq.unlisted) > 0 && unservedTry(y.c, hw.code(), hw.errBody()) {
		rq.unservedBy[y.c.p.ID+"/"+y.c.model] = true
	}
	if key := y.c.p.ID + "/" + y.c.model; rq.unservedBy[key] && hw.failed() && !hw.passing && !hw.turnedAway && !hw.refused && !y.outgrew &&
		!slices.ContainsFunc(rq.cands[y.i+1:], func(x candidate) bool { return x.p.ID+"/"+x.model == key }) {
		// every account of the subscription that lists the model has
		// been asked, and one refused it as a model it doesn't serve:
		// its accounts whose own list lacks it are asked next, before
		// any other member, as a list fetched before the account was
		// given the model is stale (01huadalang on Discord: Gemini 4
		// on one Antigravity account of several), rather than the
		// agent told the first one's error. The one that refused
		// rests, for that model alone
		var next []candidate
		var nextW []Weighed
		next, nextW, rq.unlisted, rq.unlistedW = unlistedNext(rq.unlisted, rq.unlistedW, key)
		if len(next) > 0 && y.last {
			if f := failure(hw.code(), hw.errBody()); rq.other == nil && f != failQuota && f != failCredit {
				rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
			}
			rest := restAfterTry()
			y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
			s.trace.update(rq.tr, func(t *Route) {
				t.Tries[len(t.Tries)-1] = y.try
				t.Order, t.Left = askUnlisted(t.Order, t.Left, y.c, nextW)
			})
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			rq.cands = append(rq.cands[:len(rq.cands):len(rq.cands)], next...)
			return nextTry
		}
		if len(next) > 0 {
			// the rest of the order after them; this try is rested below
			rq.cands = slices.Concat(rq.cands[:y.i+1], next, rq.cands[y.i+1:])
			s.trace.update(rq.tr, func(t *Route) { t.Order, t.Left = askUnlisted(t.Order, t.Left, y.c, nextW) })
		}
	}
	if !y.last && hw.failed() && (strings.Contains(rq.call.Error, replyread.FinishFailed) || strings.Contains(rq.call.Error, replyread.EmptyCompleted)) {
		// a 200 stream the vendor ended with finish_reason "error"
		// (#2471), or with a response.completed that carried nothing
		// and counted no token (also #2471): the turn failed, as the
		// words say, but the account is at fault no more than one
		// whose reply said nothing (#1221) or was cut short by its
		// output limit (#2274): the next is asked, and nobody rests
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failOther
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if !y.last && hw.failed() && failure(hw.code(), hw.errBody()) == failCut {
		// a plugin ended the turn on purpose, its upstream's stream
		// having died mid-call (plugins#38: "the gateway can retry or
		// fail over"). Nobody rests: the parser reads the same but the
		// cut doesn't come again, so the same one is asked again once,
		// then the next member as any failure's is (#2873)
		y.try.Fail = failCut
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		if rq.cuts < cutReasks {
			rq.cuts++
			select {
			case <-time.After(retryPause):
			case <-rq.r.Context().Done():
			}
			y.i--
		}
		return nextTry
	}
	if wait, ok := keptAgain(rq.aff, y.c, hw, rq.keptAsked); ok && !y.last && !overSpent && !rq.kept.tooQuiet(wait) {
		// the one the conversation is kept on, for what its vendor
		// cached of it, failed a way that passes — overloaded, a 5xx,
		// timed out, not a rate limit, quota or sign-in: it is asked
		// once more after a moment, without resting, before the
		// conversation moves and the next one is sent it all uncached
		// (jiabubu on Discord: a channel that errs once and is back a
		// moment later had the conversation moved off it at once)
		rq.keptAsked = true
		y.try.Fail, y.try.Again = failureOf(y.c, hw.code(), hw.errBody()), wait.Milliseconds()
		y.try.Kept = true
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		select {
		case <-time.After(wait):
			y.i--
			return nextTry
		case <-rq.r.Context().Done():
			rq.call.Status, rq.call.Error = canceled(rq.r.Context())
			y.try.Gone = true
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		}
		return stopTries
	}
	if !y.last && hw.failed() {
		if f := failure(hw.code(), hw.errBody()); rq.other == nil && f != failQuota && f != failCredit {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		var rest Rest
		if hw.modelState {
			// WorkBuddy's 400 11133, its code gone from the body
			// told in the agent's shape: nobody rests (failwords.WorkBuddyModelState)
			rest = modelMoment(failureOf(y.c, hw.code(), hw.errBody()), hw.code(), time.Now())
		} else {
			rest = restAfterTry()
		}
		y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
		at := -1
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1], at = y.try, len(t.Tries)-1 })
		if plain403 || words5xx != "" {
			rq.forbade = append(rq.forbade, forbidden{c: y.c, rest: rest, try: at, words: words5xx})
		}
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		if waitsOf(y.c.patience, rq.patienceFallback) > 0 && !hw.turnedAway && busyFor(y.c, hw.code(), hw.errBody()) && !routedThere(hw.header) && !overSpent {
			rq.busyNow = noteBusy(rq.busyNow, y.c, hw.header)
		}
		return nextTry
	}
	// (a plain provider's: not ChatGPT's reset of a large request,
	// which Codex is told at its 503 with what may help, as Codex's
	// own one-account relay leaves it, codexBusy)
	// The last one left out of its allowance, after a member before it
	// failed in a way that passes, has those asked again as well, and
	// rests as they did: the relay's moment of 503 had the agent told
	// it, or the last one's 429, while the relay would answer a moment
	// on (dbydd on Discord: an in-order group of sub2api relays, a
	// Codex account out of its quota last). One already resting out of
	// its allowance, asked only as the one back soonest, isn't: the
	// members before it were asked again as the last that may answer
	// (spentAfter) and the agent is told theirs
	lastSpent := y.last && rq.isGroup && len(rq.busyNow) > 0 && !y.held && !y.spentBeforeTry && !hw.passing && hw.failed() && !busyFor(y.c, hw.code(), hw.errBody()) &&
		slices.Contains([]string{failQuota, failCredit}, failure(hw.code(), hw.errBody()))
	if _, same := passingFor(y.c, hw.code(), hw.header, hw.errBody(), rq.again); y.last && rq.patience > 0 && !y.protected && !rq.sameRefusal && !signInLost && !hw.turnedAway && !hw.refused && hw.failed() && (busyFor(y.c, hw.code(), hw.errBody()) && (!routedThere(hw.header) || len(rq.busyNow) > 0) || lastSpent) &&
		(rq.isGroup || !codex.Reset(hw.code(), hw.errBody())) &&
		(len(rq.busyNow) > 0 || waitsOf(y.c.patience, rq.patienceFallback) > 0 && (!same || overTry)) {
		// every member has failed, each in a way that passes — busy,
		// overloaded, rate limited for a moment — with nothing of a
		// reply sent: after a pause, longer each round and no shorter
		// than a Retry-After, those back by then are asked again in
		// turn, while each member's Patience for the request lasts
		// (#1418: Codex's turn ended on server_is_overloaded, to be
		// told "continue" by hand; #2410: a nested group's own).
		// Another member busy too, this one isn't asked again alone
		// first, as the last one left is: they take turns. The
		// patience is counted from the first time every member had
		// failed, when the agent would have had the error
		if rq.waitFrom.IsZero() {
			rq.waitFrom = time.Now()
		}
		if overTry && !y.held && y.try.Rest == nil {
			// overloaded, the last one left too: it rests, for the
			// round to wait it out (noteBusy) and the agent's retries
			// to be answered from it (overloadHeld)
			rest := restAfterTry()
			y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		}
		if waitsOf(y.c.patience, rq.patienceFallback) > 0 && !lastSpent && !routedThere(hw.header) && !overSpent {
			// (another magpie's routed answer isn't asked again:
			// its own patience had its turn, routedThere)
			rq.busyNow = noteBusy(rq.busyNow, y.c, hw.header)
		}
		// nor once Codex would hang up in the pause, for want of an
		// event (agentQuietMost): it has the error instead
		memberWait := waitsOf(y.c.patience, rq.patienceFallback)
		if memberWait == 0 {
			memberWait = rq.patience
		}
		if next, wait, ok := replan(rq.busyNow, rq.rounds, rq.waitFrom, rq.patienceFallback); ok && !rq.kept.tooQuiet(wait) && !rq.kept.outlives(wait) {
			y.try.Fail, y.try.Again = failureOf(y.c, hw.code(), hw.errBody()), wait.Milliseconds()
			if lastSpent {
				rest := restAfterTry()
				y.try.Fail, y.try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
			}
			if rq.isGroup {
				// a plain provider's is told as the last one left
				// asked again: it has no members taking turns
				y.try.Replan, y.try.Patience = len(next), int(memberWait/time.Second)
			}
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			rq.rounds, rq.busyNow = rq.rounds+1, carriedOver(rq.busyNow, next)
			if pauseAlive(rq.r.Context(), rq.w, rq.kept, rq.streams, rq.start, wait, readdressedOf(next)) {
				rq.cands = append(rq.cands[:y.i+1:y.i+1], next...)
				return nextTry
			}
			rq.call.Status, rq.call.Error = canceled(rq.r.Context())
			y.try.Gone = true
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			return stopTries
		}
	}
	if wait, ok := passingFor(y.c, hw.code(), hw.header, hw.errBody(), rq.again); ok && !y.protected && !rq.sameRefusal && !signInLost && !hw.turnedAway && !overTry && hw.failed() && rq.waitFrom.IsZero() && !rq.kept.tooQuiet(wait) && !rq.kept.outlives(wait) {
		// nobody else is left: the same one again, after a moment (not
		// what Antigravity turned away: it turns it away again; nor
		// once the group's patience is spent; nor an account whose
		// sign-in is gone: a 502 of Claude Code's "Not logged in" was
		// asked six times in a minute, gakiclin1 on X)
		y.try.Fail, y.try.Again = failureOf(y.c, hw.code(), hw.errBody()), wait.Milliseconds()
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		rq.again++
		if pauseUntilReaddressed(rq.r.Context(), wait, readdressedOf([]candidate{y.c})) {
			y.i--
			return nextTry
		}
		rq.call.Status, rq.call.Error = canceled(rq.r.Context())
		y.try.Gone = true
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		return stopTries
	}
	// (not for one account pinned: the others weren't asked)
	if !rq.autoReset && rq.pin == "" && y.last && rq.other == nil && hw.failed() && !hw.passing && !hw.turnedAway && failure(hw.code(), hw.errBody()) == failQuota {
		// everyone is out of their allowance: a Codex or Claude account
		// the user lets spend its resets by itself, its week used up,
		// spends one and is asked again
		rq.autoReset = true
		if pick, out, ok := s.autoReset(rq.r.Context(), rq.all, y.c, rq.pl.held); ok {
			y.try.Fail = failQuota
			y.try.Reset = &AutoReset{Who: pick.p.Account.User, Text: out.Text(), Agent: pick.p.Account.Agent}
			s.trace.update(rq.tr, func(t *Route) {
				t.Tries[len(t.Tries)-1] = y.try
				t.Order, t.Left = unhold(t.Order, t.Left, pick)
			})
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error, pick.label()+": used one of its resets by itself ("+out.Text()+")")
			rq.cands = append(rq.cands[:len(rq.cands):len(rq.cands)], pick)
			return nextTry
		}
	}
	return tryOn
}

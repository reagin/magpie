package gateway

import (
	"bytes"
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/settings"
)

// admit lets go of what the try before held, and decides whether this
// candidate is asked now: not when it is unreachable, resting, overloaded
// or passed over, nor before a lane mate with a free slot.
func (y *serveTry) admit() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	if rq.failedRow != nil {
		rq.failedRow()
		rq.failedRow = nil
	}
	if rq.budgetLet != nil {
		rq.budgetLet()
		rq.budgetLet = nil
	}
	if rq.nearDone != nil {
		rq.nearDone()
		rq.nearDone = nil
	}
	if rq.convoLeave != nil {
		rq.convoLeave(false)
		rq.convoLeave = nil
	}
	y.c = rq.cands[y.i]
	if q, ok := provider.Readdressed(y.c.p); ok {
		// a Remote magpie saved at another address since the
		// request read it is asked there, a retry of it too
		// (le13ure on X), its overload at the old address
		// forgotten
		y.c.p = q
		s.forgetOverload(y.c)
	}
	if y.i < len(rq.cands)-1 && lanUnreachable(y.c.p) {
		// a Remote magpie on a network this computer isn't on now
		// (AlanWang1027713 on X): the next is asked at once, and
		// nothing is held against this one (lan_reach.go)
		rq.skipped = append(rq.skipped, y.c.label()+": "+unreachableSaid)
		return nextTry
	}
	if rq.slowAsk != "" && rq.slowAsk != y.c.restID() {
		letSlowAsk(rq.slowAsk)
		rq.slowAsk = ""
	}
	if rq.slowAsk == "" {
		// a model slow to start again and again, shared by groups, is
		// asked whether it is back by one request at a time; the
		// others go on to their next candidate (takeSlowAsk)
		if held, ok := takeSlowAsk(y.c); ok {
			rq.slowAsk = held
		} else if y.i < len(rq.cands)-1 {
			rq.skipped = append(rq.skipped, y.c.label()+": "+slowAskedSaid)
			return nextTry
		}
	}
	if rq.handed.release != nil && rq.handed.who != y.c.who() {
		rq.handed.release()
		rq.handed.release = nil
	}
	if rq.handed.release != nil {
		// it holds a slot of this one already: no giving way
	} else if staysWithin(rq.aff, y.c) {
		// a kept turn's tool result waits for its own lane, below,
		// not given way: another account would replay the
		// conversation (#9058)
	} else if j := s.laneMate(rq.cands, y.i, rq.isGroup, rq.gaveWay); j > y.i {
		// its key or account is full, and another of its provider's,
		// or of its group, has a slot free: that one is asked first,
		// this one keeps its place after it (#892)
		rq.gaveWay[y.c.who()] = true
		cs := slices.Clone(rq.cands)
		rq.cands = slices.Insert(slices.Delete(cs, y.i, y.i+1), j, y.c)
		y.i--
		return nextTry
	}
	y.timedCandidates = rq.cands[y.i:]
	if y.i < len(rq.cands)-1 {
		_, _, spent := quotaHeld(rq.cands[y.i:])
		_, _, over := overloadHeld(rq.cands[y.i:])
		if _, _, timed := timedHeld(rq.cands[y.i:]); spent || timed || over {
			// every key left is out of its allowance, resting until it
			// is back, or every one left is limited till a time its
			// vendor named, or overloaded: none is asked, and the agent
			// is told so at once (#1772; hsjzg58958 on X; 希莉綾 on
			// Discord)
			rq.cands = rq.cands[:y.i+1]
		} else if _, back, held := timedHeld([]candidate{y.c}); held {
			// The rest covers this model, or its whole key or account.
			rq.skipped = append(rq.skipped, y.c.label()+": resting until "+failwords.HeldClock(back, time.Now()))
			return nextTry
		}
	}
	if len(rq.restLeft) > 0 {
		// asked while it rests, as the one back soonest is, it isn't
		// handed another request for a while (handOnEvery)
		noteAskedResting(y.c)
	}
	if y.i < len(rq.cands)-1 && overloadResting(y.c) {
		// its vendor said it is overloaded, and its rest isn't over
		// (restOverload): it isn't asked through it, as the one back
		// soonest (probeLeft) or a round's member asked after those
		// back (replan), while another is left to ask (希莉綾 on
		// Discord: a ChatGPT account answering 529 was asked again on
		// every request for days, until it was banned). The last one
		// left is answered from its rest (overloadHeld)
		rq.skipped = append(rq.skipped, y.c.label()+": overloaded, resting")
		return nextTry
	}
	if by := accountSkipped(rq.r.Context(), y.c.p, y.c.model); by != "" {
		// a middleware's onAccount passed the account over for this
		// request: the next is asked, as past one that can't be used,
		// before anything of this try is done (no reset spent, no rest,
		// nothing held against it)
		rq.skipped = append(rq.skipped, y.c.label()+": passed over by middleware "+by)
		if y.i < len(rq.cands)-1 {
			return nextTry
		}
		// every one left was passed over: never sent to one all the
		// same (no fail-open). The agent is told the failure of one
		// asked before, else what it is told with none ready
		msg := ""
		switch {
		case rq.other != nil:
			rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = rq.other.Status, rq.other.Error, rq.other.errType
			s.trace.update(rq.tr, func(t *Route) { t.Fail = toldFail(rq.other) })
		case rq.call.Status < 400:
			rq.call.Status, rq.call.Error = 404, "every account passed over by a middleware"
			msg = fmt.Sprintf("none of %s's models is ready", rq.call.Model)
		}
		failTo(rq.w, rq.kept, from, rq.call.Status, cmp.Or(msg, rq.call.Error))
		return stopTries
	}
	if n := y.c.p.SessionLimit(); n > 0 {
		if rq.convo == "" {
			rq.convo = capSession(rq.who.agent, rq.r.Header, rq.body)
		}
		leave, full, _ := s.acctSessions.enter([]sessionCap{{y.c.who(), n}}, rq.convo)
		if full != nil {
			// a conversation new to it, past the conversations its
			// provider lets each key or account serve at once: the
			// next is asked, as past one at capacity, with nothing
			// held against this one (gakiclin1 on X)
			msg := acctSessionsSaid(y.c.label(), n)
			rq.skipped = append(rq.skipped, y.c.label()+": "+msg)
			if y.i < len(rq.cands)-1 {
				return nextTry
			}
			// every one left is full: the agent is told the failure
			// of one asked before, else the limit. Not to be retried
			// at once, nor to rest a magpie that uses this one as its
			// remote for its conversations that go on here
			switch {
			case rq.other != nil:
				rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = rq.other.Status, rq.other.Error, rq.other.errType
				s.trace.update(rq.tr, func(t *Route) { t.Fail = toldFail(rq.other) })
			default:
				rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = http.StatusTooManyRequests, msg, "account_sessions"
				if !rq.kept.sent {
					rq.w.Header().Set("X-Should-Retry", "false")
				}
			}
			failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
			return stopTries
		}
		rq.convoLeave, rq.convoAt = leave, y.c.who()
	}
	if rq.onWay != nil {
		rq.onWay()
		rq.onWay = nil
	}
	if nearPlanned != nil {
		nearPlanned()
	}
	return tryOn
}

// capGate holds a turn on an account near its usage cap, or on a provider
// at its budget, until it has a slot, or hands the request on.
func (y *serveTry) capGate() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	if _, _, watched := capWatched(y.c); watched {
		// a turn found not near its cap is out on the account from
		// its check, not from its lane, and the check and that count
		// are one step: turns of sessions sent together each checked
		// before any took its lane, saw none of the others, and went
		// past the cap together (#6958: 93% of a 90% cap). The key's
		// slot is taken first, as the near path below takes it, so a
		// turn counted out never waits for a key slot a turn near the
		// cap holds while it waits for the count to drop
		if err := rq.takeKeyBeforeCap(); err != nil {
			if !rq.keyRefused(err) {
				rq.call.Status, rq.call.Error = canceled(rq.r.Context())
			}
			return stopTries
		}
		s.nearCap.check.Lock()
		y.nearUsed, y.nearAhead, y.near = s.nearCapOf(y.c, time.Now())
		if !y.near {
			rq.onWay = s.lanes.plan(y.c.who())
		}
		s.nearCap.check.Unlock()
		if nearChecked != nil {
			nearChecked(y.near)
		}
	}
	// an account at its cap as its try begins was let in past it on
	// purpose when a reset was spent for it (letPast), and goes. Any
	// other was planned under its cap and came to it since, as the
	// turns of other sessions came back and were read: it is held
	// now, not sent as though let in, counted out nowhere (#6958: two
	// sessions' turns planned at 88.5% of a 90% cap, checked once a
	// reading said 90%, both went, to 93%)
	var atCap *capHold
	gate := y.near && rq.aff.Why != "strict" && (len(rq.cands) > 1 || userCapped(y.c))
	if gate {
		atCap = capHeld(y.c.p, y.c.p, y.c.model, time.Now())
	}
	if gate && (atCap == nil || !y.c.letPast) {
		// within nearCapPoints of its usage cap, the account takes one
		// turn at a time (dyzdyz010 on Discord): busy, the turn goes to
		// the next one first, this one kept behind them, else waits for
		// the turn before it and is held by what that one left. A
		// conversation kept strictly on it goes on past its cap, as
		// strictKeep keeps it.
		h := atCap
		if h == nil {
			// The slot of its gateway key's is taken first, as every try
			// takes it before its lane: a turn kept on this account after
			// a passing failure holds the key's slot, and one that took
			// the account's turn it gave back, then waited for the key's,
			// left each waiting for the other's till the agents hung up
			// (ox0pine on X: a key held to one provider stuck in routing)
			err := rq.takeKeyBeforeCap()
			if err != nil {
				if !rq.keyRefused(err) {
					rq.call.Status, rq.call.Error = canceled(rq.r.Context())
				}
				return stopTries
			}
			done, ok := s.nearCap.tryTake(y.c.who())
			// a slot of its lane this request took already, handed it
			// as it left another's queue (waitMate), is its own turn,
			// not one out on the account
			own := 0
			if rq.handed.release != nil && rq.handed.who == y.c.who() {
				own = 1
			}
			out, _, _ := s.lanes.out(y.c.who())
			if (!ok || out > own) && y.i < len(rq.cands)-1 && !rq.nearBehind[y.c.who()] {
				if ok {
					done()
				}
				rq.nearBehind[y.c.who()] = true
				rq.cands = append(slices.Delete(slices.Clone(rq.cands), y.i, y.i+1), y.c)
				y.i--
				return nextTry
			}
			held := false
			if !ok {
				// the wait is a known one (noteWait), and the Routing page
				// says the turn is queued, not that routing goes on
				// (tmr11235 on X: "路由中" until the turn before it ended)
				stopQueue := s.showQueued(rq.r.Context(), rq.tr)
				done, err = s.nearCap.take(rq.r.Context(), y.c.who())
				stopQueue()
				if err != nil {
					// the agent went away while it waited: nothing was sent
					rq.call.Status, rq.call.Error = canceled(rq.r.Context())
					return stopTries
				}
				held = true
			}
			if out, _, _ := s.lanes.out(y.c.who()); out > own {
				// turns sent before it came near its cap are still out
				// on it, other sessions' among them: no reading has what
				// they spend, so they end first (yalifesign on X: capped
				// at 90%, five sessions at once, used to 100%)
				stopQueue := s.showQueued(rq.r.Context(), rq.tr)
				err = s.lanes.idle(rq.r.Context(), y.c.who(), own)
				stopQueue()
				if err != nil {
					done()
					rq.call.Status, rq.call.Error = canceled(rq.r.Context())
					return stopTries
				}
				held = true
			}
			_, ended, back := s.lanes.out(y.c.who())
			if nearCapAgain(rq.r.Context(), y.c, y.nearUsed, y.nearAhead, held, ended, back > s.lanes.inReading(y.c.who())) {
				// every turn back before it was read is in it
				s.readTold(y.c.who(), back)
			}
			rq.nearDone = done
			// let in, the turn is out on the account from here, as a turn
			// found far from its cap is from its check: a turn checked
			// before this one took its lane saw none out, was found far
			// at a reading 6 points under its cap, and the two went past
			// it together. One step with the far turns' check and count
			s.nearCap.check.Lock()
			h = s.nearCapHeld(y.c, time.Now())
			if h == nil {
				rq.onWay = s.lanes.plan(y.c.who())
			}
			s.nearCap.check.Unlock()
		}
		if h != nil {
			if rq.nearDone != nil {
				rq.nearDone()
				rq.nearDone = nil
			}
			y.c.capped = h
			ws := barredOf([]candidate{y.c}, y.c.p, false, from, nil)
			msg, back := cappedError(rq.call.Model, ws, time.Now())
			rq.skipped = append(rq.skipped, y.c.label()+": "+msg)
			if y.i < len(rq.cands)-1 {
				return nextTry
			}
			// held at its cap by the turn before it: the agent is told
			// the failure of one asked before, else the cap
			if rq.other != nil {
				rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = rq.other.Status, rq.other.Error, rq.other.errType
				s.trace.update(rq.tr, func(t *Route) { t.Fail = toldFail(rq.other) })
				failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
				return stopTries
			}
			if d := time.Until(back); d > 0 && !rq.kept.sent {
				rq.w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
			}
			rq.call.Status, rq.call.Error, rq.call.CapHeld = 429, cappedRecord(ws), capHeldOne(ws)
			if from == provider.Anthropic && !rq.kept.sent && y.i == 0 && len(rq.all) == 1 && len(rq.pl.capped) == 0 && len(rq.pl.held) == 0 {
				msg = quotaResetHint(msg, cappedQuotaResetBack(ws, time.Now()))
			}
			failTo(rq.w, rq.kept, from, 429, msg)
			return stopTries
		}
	}
	if y.c.p.Account == nil && len(y.c.p.BudgetsOn()) > 0 {
		// a provider's budget is checked again as its try begins, the
		// tries under way counted: tries planned together, or a long
		// wait since, could take it past (provider_budget.go). Held,
		// it goes as one at its budget at plan time does
		let, h := budgetTake(y.c.p, y.c.model, int64(len(rq.body)), time.Now())
		if h == nil {
			rq.budgetLet = let
		} else {
			y.c.capped = h
			ws := barredOf([]candidate{y.c}, y.c.p, false, from, nil)
			msg, back := cappedError(rq.call.Model, ws, time.Now())
			rq.skipped = append(rq.skipped, y.c.label()+": "+msg)
			if y.i < len(rq.cands)-1 {
				return nextTry
			}
			if rq.other != nil {
				rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = rq.other.Status, rq.other.Error, rq.other.errType
				s.trace.update(rq.tr, func(t *Route) { t.Fail = toldFail(rq.other) })
				failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
				return stopTries
			}
			if d := time.Until(back); d > 0 && !rq.kept.sent {
				rq.w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
			}
			rq.call.Status, rq.call.Error = 429, cappedRecord(ws)
			failTo(rq.w, rq.kept, from, 429, msg)
			return stopTries
		}
	}
	if !rq.autoReset && y.c.onCredits() {
		// going to the account on its credits, its week used up: a
		// reset it spends by itself when the week runs out goes
		// first (resetBeforeCredits)
		if out, ok := s.resetBeforeCredits(rq.r.Context(), y.c); ok {
			rq.autoReset = true
			rq.resetFirst = &AutoReset{Who: y.c.p.Account.User, Text: out.Text(), Agent: y.c.p.Account.Agent}
		}
	}
	return tryOn
}

// holdReply sets up the writer that holds the reply back while a failure
// could still hand the request on, and what it holds.
func (y *serveTry) holdReply() {
	s, from, rq := y.s, y.from, y.rq
	y.last = y.i == len(rq.cands)-1
	// the last one's failure is held too when an earlier one failed,
	// for its allowance running out to be told as that one's error
	// and once the agent has the stream's headers from an earlier try's
	// keepalives, for a failure to be told as the stream's error
	// a provider whose errors the user leaves to the client
	// (errors=pass, ne9ko9 on Discord) is held for nothing: its reply,
	// an error too, goes to the agent as it comes, and nothing is
	// asked again, of it or of the next candidate. Only a stream the
	// agent has the headers of already is held, to be told in it
	y.pass = y.c.p.PassesErrors()
	// an answer of a member the group's reviewer reads is held whole
	// for it (review.go)
	reviewed := !y.pass && reviewsAfter(rq.cands, y.i, rq.reviewer)
	// a member of a group in the group is timed by the innermost
	// group that sets a FirstToken (#2246), else by the group asked
	// for, which follows the default for every group when it sets none
	y.firstToken = y.c.firstToken
	if y.firstToken == 0 && rq.isGroup {
		y.firstToken = rq.g.FirstTokenOr()
	}
	if y.c.p.FirstToken > 0 {
		// the provider's own, in a group or not: its next key or
		// account, or the next member, is asked (GoForceX on X)
		y.firstToken = y.c.p.FirstToken
	}
	// the last one left, slow to start, is let go once at FirstToken
	// and asked again on a connection of its own, the second time
	// waited for (uk.jent on Discord): a stream stalled before its
	// first token on a vendor's busy connection mostly starts at once
	// on a new one. Not when a group's walk has less than that left
	y.lastCut = y.firstToken > 0 && y.last && rq.streams && !y.pass && !rq.lastCutDone &&
		(!rq.isGroup || groupBudget-time.Since(rq.walkBegan) >= time.Duration(y.firstToken)*time.Second)
	y.hw = newHoldWriter(rq.w, rq.kept.sent || !y.pass && (!y.last || y.lastCut || len(rq.briefLeft) > 0 || len(rq.strictLeft) > 0 || rq.again < max(lastRetries, rateRetries) || rq.other != nil || autoPicks(y.c) && rq.repicked < 2 ||
		rq.patience > 0 && rq.rounds < replanRounds && (rq.waitFrom.IsZero() || time.Since(rq.waitFrom) < rq.patience) || rq.wantWhole || reviewed))
	// a compaction's summary is held to its end, for a cut or an
	// error halfway to go to the next candidate (#2274)
	y.hw.wantWhole = (rq.wantWhole || reviewed) && !y.pass
	y.hw.review = reviewed
	y.hw.reviewCalls = reviewed && rq.reviewStalled
	// a group member's reply that said nothing at all goes to the
	// next member while one is left (emptyEnded, #6712); the last
	// one's goes as it came
	y.hw.emptyFails = rq.isGroup && !y.last && !y.pass
	// WorkBuddy's 400 11133 goes to the next one too
	// (failwords.WorkBuddyModelState)
	y.hw.p = y.c.p
	// Claude's and GPT's reasoning is held for a refusal after it only
	// while another candidate could answer instead: the last one's
	// refusal isn't asked again, so holding it only kept a lone relay's
	// thinking from Claude Code and Codex until the text began, all at
	// once (iTianbao on X). Gemini's goes as it comes there too: a
	// reply that only reasoned is asked again in place, its reasoning
	// kept and the next try's after it (streamTranslated, #667), so
	// holding it kept Codex on a Gemini model with nothing at all,
	// not even response.created, for the whole of its thinking
	// (LuckymanJC on Discord). DeepSeek's goes as it comes there too
	// once its member has gone on from its thinking to an answer
	// thoughtCleanMost times running (holdsThinking, #4512): its
	// filter refuses after thinking hardly ever, and held, the agent
	// waited every request's whole thinking out.
	// Claude's, GPT's and Gemini's go as they come the same way while
	// a refusal after them can still be handed over (hw.over): held,
	// a group's Claude showed Claude Code its thinking only with its
	// text, all at once, and never its "thinking with <effort>
	// effort" (#4166). Set below, once hw.over is.
	y.hw.ctx, y.hw.alive, y.hw.streams = rq.r.Context(), rq.kept, rq.streams
	// a Claude subscription account's refusal of a big conversation
	// isn't told again to the subscription's other accounts
	// (tooBigToRetell), decided before the try, for its refusal not to
	// be handed over to nobody
	y.retell, y.noRetell = 0, false
	if !y.last && y.c.claudeAccount() && slices.ContainsFunc(rq.cands[y.i+1:], candidate.claudeAccount) {
		y.retell, y.noRetell = tooBigToRetell(from, rq.body)
	}
	// the last of a strict conversation's own isn't, for a refusal,
	// while Strict left others out (strictLeft)
	refusedLast := y.last && len(rq.strictLeft) == 0
	if !y.pass && handsOver(rq.streams, refusedLast || y.noRetell && len(otherThanClaudeAccounts(rq.cands[y.i+1:])) == 0, rq.wantWhole || reviewed, from, rq.refusals) {
		// reasoning that went through as it came, and a refusal after
		// it with nothing yet said: the next candidate answers in the
		// same stream (refusalHandover; yhwangl on X)
		y.hw.over = &refusalHandover{proto: from, seq: -1}
	}
	// the reasoning's hold, above, once the handover is known
	y.hw.thinkingShown = !s.holdsThinking(y.c, y.hw.over != nil) || refusedLast
	report := rq.cacheReport
	if y.c.p.Account == nil || y.c.p.Account.Agent != "claude" {
		report = nil
	}
	cacheReportTry(y.hw, report)
	if rq.streams && !settings.Shared().NoLoopGuard {
		// a reply stuck in a loop is ended, not let run to its limit
		// (#1359)
		y.hw.loop = &loopGuard{}
		y.hw.loopLang = conversationLang(from, rq.body)
		y.hw.reloop = rq.reloops < loopReasks && !y.pass
	}
	if y.firstToken > 0 && (!y.last || y.lastCut) && rq.streams && !y.pass {
		// slow to start, the next member is asked (Group.FirstToken)
		y.hw.firstWait = time.Duration(y.firstToken) * time.Second
		if left := groupBudget - time.Since(rq.walkBegan); rq.isGroup && left < y.hw.firstWait {
			// the members before it used the walk's time: it gets
			// what is left, so the walk ends before the client's
			y.hw.firstWait, y.hw.budgeted = max(left, time.Millisecond), true
		}
	}
}

// tryBody starts the try's record and fits the body to this candidate:
// its member's request, images it can't take, the user's system prompt
// for it and the reply's room.
func (y *serveTry) tryBody() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	hw := y.hw
	rq.call.Provider, rq.call.To, rq.call.Usage = y.c.p.ID, "", ir.Usage{}
	// Codex is told its usage counts every turn's reasoning when this
	// model said so last (reasoning_included.go, #9984)
	claimReasoning(hw, rq.r, rq.agent, from, y.c)
	rq.model = y.c.model
	rq.lastTried = y.c.p
	rq.where = y.c.p.Where()
	rq.providerKeyID, rq.providerKeyName = "", ""
	if y.c.p.Account == nil && y.c.p.Key != "" {
		rq.providerKeyID, rq.providerKeyName = provider.KeyID(y.c.p.Key), y.c.p.KeyName
	}
	rq.providerAccount = accountOf(y.c.p)
	y.began = time.Now()
	rq.ended = time.Time{}
	if rq.firstBegan.IsZero() {
		rq.firstBegan = y.began
	}
	hw.first.start = y.began
	hw.first.onFirst = s.trace.firstContent(rq.tr)
	y.attemptBody = rq.body
	if from == provider.Responses {
		// what another sealed, which this one refused earlier in the
		// conversation, isn't sent to be refused again; its own is
		if b, ok := s.withoutRefusedSeals(rq.stuck, y.c.vendor(), y.attemptBody); ok {
			y.attemptBody = b
		}
	}
	if rq.isGroup {
		in := membersImageInput([]provider.Member{{Provider: y.c.p, Model: y.c.model}})
		if rq.seenGroup != nil && s.blindTo(y.c.p.ID, y.c.model, in) {
			rq.groupUnknown = in == nil
			b, err := rq.seenGroup()
			if err != nil {
				// only an image of the latest turn fails to be described
				rq.call.Error = "image not described"
				if !y.last {
					rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
					return nextTry
				}
				see, _ := rq.seeing()
				rq.call.Status = 502
				if rq.r.Context().Err() != nil {
					rq.call.Status, rq.call.Error = canceled(rq.r.Context())
				}
				failTo(rq.w, rq.kept, from, rq.call.Status, fmt.Sprintf("model %q can't see images, and %s couldn't describe the image for it: %v%s%s", y.c.p.ID+"/"+y.c.model, see, err, missingSeerNote(), autoSeerNote(see)))
				return stopTries
			}
			y.attemptBody = b
		} else if in != nil && !*in {
			y.attemptBody, _ = picture.TextOnlyBody(from, rq.body) // omit images in prior turns and tool results
		}
	}
	if s.sightRefused(y.c.p.ID, y.c.model) && picture.HasImage(from, y.attemptBody) {
		// one that turned an image away, with nothing to describe it
		// (else it was described above), is given its tool results'
		// and earlier turns' images omitted, as one its list says is
		// text-only is: a Codex session's screenshot in the history
		// had every later turn refused (aaron0x10 on X). A new image
		// stays, for it to turn away and the next to be asked
		y.attemptBody, _ = picture.TextOnlyBody(from, y.attemptBody)
	}
	// sightBody is the try's images where the client put them, before
	// a tool's are moved into a user turn: a moved one is the tool's
	// still, not an image of the user's to be turned away for
	y.sightBody = y.attemptBody
	if s.toolImagesRefused(y.c.p.ID, y.c.model) {
		// a model that took a tool's image only as text ("Only text
		// tool outputs are supported") is sent it in a user turn after
		// the output, where it sees it (tool_images.go)
		y.attemptBody = toolImagesAsUserTurn(from, y.attemptBody)
	}
	// a middleware's onProvider changes what this provider is sent
	y.attemptBody = triedOn(rq.r.Context(), y.c.p, y.c.model, y.attemptBody)
	// the system prompt the user gave this model goes after the
	// agent's own (model_system.go)
	y.attemptBody = withModelSystem(rq.r, y.c.p, y.c.model, from, y.attemptBody)
	if !s.fits(y.c.p.ID, picture.WebPRefused, from) {
		// a provider that took a webp picture for one it can't read
		// (picture/webp.go) has every one of its requests' webps written again
		// before they leave, its later turns not paying the refusal
		// again (#4732)
		y.attemptBody = picture.WebPAsJPEG(from, y.attemptBody)
	}
	// Codex's detail "original" goes only where it is taken (qiu_eth)
	if from == provider.Responses && !picture.TakesOriginalDetail(y.c.p) {
		y.attemptBody = picture.OriginalAsHigh(y.attemptBody)
	}
	// a value masking swapped for a placeholder: the model is told to
	// use it as written (treeMan on Discord). A conversation's values
	// are masked again on every turn, so once one is, every later
	// turn is told the same, and its cached prefix holds
	if rq.maskedHits.n > 0 && notesPlaceholders(y.c.p, from, y.attemptBody) {
		y.attemptBody = withPlaceholderNote(from, y.attemptBody)
	}
	if hint := s.antigravityForeseen(y.c.p, from, y.attemptBody); !y.last && hint != "" {
		// Antigravity would only turn it away, as it did lately, and
		// someone after it may answer: it isn't asked, and nothing is
		// held against the account (#2156). If nobody after it answers
		// but with a quota, the agent is told this, as it would be had
		// Antigravity been asked
		if rq.other == nil {
			rq.other = &Try{Status: antigravity.TurnedAwayStatus, Error: y.c.p.Name + ": " + hint, errType: antigravity.TurnedAwayErrType}
		}
		rq.skipped = append(rq.skipped, y.c.label()+": "+hint)
		return nextTry
	}
	// a group tells agents the longest reply a member of it gives
	// (groupEntries); each member is asked for no more than its own.
	// Outside a group only the user's own Max output lowers a request
	// (userOutput): a vendor's figure may be stale, the user's is asked
	if rq.isGroup {
		if n := outputLimit(y.c.p, y.c.model); n > 0 {
			y.attemptBody = withMaxOutput(from, y.attemptBody, n)
		}
	} else if n := userOutput(y.c.p, y.c.model); n > 0 {
		y.attemptBody = withMaxOutput(from, y.attemptBody, n)
	}
	// a request naming no reply limit, to an API that would cut it
	// short (DeepSeek's 8K), asks for the model's own, relayed or
	// translated (withOwnOutput)
	y.attemptBody = withOwnOutput(y.c.p, y.c.model, from, y.attemptBody)
	// a request naming no reply limit, to a model whose API's own
	// default cut a reply having said nothing (noteVoid), asks for
	// the room the model has
	y.roomless = !namesOutput(from, y.attemptBody)
	y.attemptBody, y.voidRoomed = s.withVoidRoom(y.c.p, y.c.model, from, y.attemptBody)
	y.attemptBody = withThinkingRoom(y.c.p, y.c.model, from, y.attemptBody)
	if rq.roomFor == y.c.who()+"|"+y.c.model {
		if b, ok := withReplyCap(from, y.attemptBody, rq.roomCap); ok {
			y.attemptBody = b
		}
	}
	return tryOn
}

// effortFor picks the reasoning and the service tier this candidate is
// asked at.
func (y *serveTry) effortFor() tryEnd {
	from, rq := y.from, y.rq
	// a member fixed at an effort (#189), else the model asked for at
	// one (#536)
	// the levels the group offers (Group.Levels) bound what the agent,
	// a model's suffix or the turn's pick asks for (#671); a member the
	// user fixed at an effort is asked for it
	var levels []string
	if rq.isGroup {
		levels = groupLevels(rq.g, rq.ms, y.c)
	}
	y.fixed = cmp.Or(y.c.effort, withinLevels(rq.askedEffort, levels))
	if y.c.effort == "" {
		if y.ruled = ruleEffort(y.c, rq.hit, rq.nested, rq.ms); y.ruled != "" {
			y.fixed = ""
		}
	}
	if y.fixed == "" && y.ruled == "" && rq.effort == "" && rq.agentPick != "" && !agyLevelAsked(rq.agent, from, y.attemptBody) && y.c.p.Thinks(y.c.model) {
		// the effort picked in magpie for an agent whose config can't
		// carry one (Cursor Private Inference, #1003), in place of the
		// level it sent, on a model that reasons; a member fixed at
		// one, a suffix and the turn's pick are more particular
		y.fixed = withinLevels(rq.agentPick, levels)
	}
	// a member that sends another level than the one asked (its
	// EffortMaps, LuckymanJC on Discord: one vendor's high is
	// another's xhigh) is sent that, whoever asked: a suffix, the
	// agent's pick in magpie, the turn's pick or the agent itself. A
	// rule's effort is the user's for this member already
	var mapped string
	y.mappedFrom, mapped = "", ""
	if y.c.effort == "" && y.ruled == "" && len(y.c.effortMap) > 0 {
		in := y.fixed
		if in == "" && rq.effort != "" {
			in = withinLevels(rq.effort, levels)
		}
		if in == "" {
			in = withinLevels(askedLevel(from, y.attemptBody), levels)
		}
		if to, ok := mappedLevel(y.c.effortMap, in); ok {
			y.mappedFrom, mapped = in, to
		}
	}
	if mapped != "" {
		// "none" turns its reasoning off; another level is asked at
		// the one its model has nearest, as a fixed member's is
		efforts := y.c.p.Efforts(y.c.model)
		if mapped != "none" {
			mapped = fitLevel(mapped, efforts)
		}
		y.attemptBody = withModelEffort(from, y.attemptBody, y.c.model, mapped, efforts)
	} else if y.ruled != "" {
		// asked even of a request that asked for no reasoning, as a
		// member fixed at an effort is; already fitted to its levels
		y.attemptBody = withModelEffort(from, y.attemptBody, y.c.model, y.ruled, y.c.p.Efforts(y.c.model))
	} else if y.fixed != "" {
		// a member fixed at an effort is asked for it, at the level its
		// model has nearest, whatever the agent asked or the turn's
		// pick: even a request that asked for no reasoning
		efforts := y.c.p.Efforts(y.c.model)
		y.attemptBody = withModelEffort(from, y.attemptBody, y.c.model, fitLevel(y.fixed, efforts), efforts)
	} else if rq.effort != "" {
		// the level this model has nearest to the one picked; one whose
		// levels aren't known isn't asked for more than high, which
		// every vendor with levels takes. The conversation kept a
		// higher one for its cache (keepsEffort) unless an effort
		// update carries the turn's own without losing it.
		pick := rq.effort
		if rq.wanted != "" && from == provider.Responses && rq.plainFor != y.c.who()+"|"+y.c.model && takesEffortUpdates(y.c.p, y.c.model) {
			pick = rq.wanted
		}
		if b := withEffort(from, y.attemptBody, fitLevel(withinLevels(pick, levels), y.c.p.Efforts(y.c.model))); !bytes.Equal(b, y.attemptBody) {
			y.attemptBody, y.picked = b, true
		}
	} else if e := agentEffort(from, y.attemptBody); e != "" && e != "none" {
		// the agent's own level, where the group doesn't offer it
		if want := withinLevels(e, levels); want != e {
			y.attemptBody = withEffort(from, y.attemptBody, want)
		}
	}
	if rq.isGroup && !y.c.p.HasPersistent(y.c.model) {
		y.attemptBody = persistentFor(from, y.attemptBody, y.c.p.Efforts(y.c.model))
	}
	// a member sent fast is, in its vendor's words, where its model
	// has a fast mode; else it goes as the agent asked
	y.fast = y.c.fast && provider.CanFast(y.c.p, y.c.model)
	y.ownFast = y.fast && provider.OwnFast(y.c.p, y.c.model)
	if y.fast && (!y.ownFast || from == provider.Chat || from == provider.Responses) {
		// the user's own provider is never sent Claude's speed "fast"
		// in the agent's words, which a relay of theirs may turn
		// away: it is asked for priority on its OpenAI API (#1615,
		// forwardTranslated)
		y.attemptBody = withFast(from, y.attemptBody)
	}
	// a pick sent Ultrafast (#1954) asks for it in OpenAI's words; in
	// Claude's, which have none, the try carries it (withUltra). So
	// does one sent fast on a provider whose extra body asks for
	// Ultrafast itself (KoiLx0 on X): fast is never sent slower than
	// the user asked of the provider, and a tier the extra body forces
	// ("!service_tier") goes over both as it says (WithExtraBody). On
	// a provider the user added by its address it is asked for as its
	// Fast is (OwnFast), and turned away, asked again without it
	y.ultra = y.fast && (y.c.ultra || extraUltra(y.c.p))
	if y.ultra && (from == provider.Chat || from == provider.Responses) {
		y.attemptBody = fastjson.WithFields(y.attemptBody, map[string]any{"service_tier": "ultrafast"})
	}
	// a member known not to think is sent no reasoning ask (#950): the
	// group reasons for the members that do, and asking one that can't
	// is what some vendors turn away with a 400. Every other field goes
	// as the agent sent it, and which member goes first is unchanged.
	// One the user fixed at an effort is left as it is: that is the
	// user saying this model does think, over a catalog that may be
	// wrong about it (the Trae plugin's own model, #950)
	quiet := rq.isGroup && y.c.effort == "" && len(y.c.levels) == 0 && quietTo(y.c.p.ID, y.c.model)
	if provider.Reasonless(y.c.p.ID, y.c.model) {
		// a model the user said takes no reasoning ask is sent none,
		// in a group or not, at a fixed effort or not: not even
		// reasoning turned off (yuexian7 on Discord: its vendor
		// answers reasoning_effort with 422)
		quiet = true
		y.attemptBody, y.picked = withoutAnyReasoning(from, y.attemptBody), false
	} else if quiet {
		y.attemptBody, y.picked = withoutReasoningAsk(from, y.attemptBody), false
	}
	// the reasoning the model is asked for, whoever chose it
	rq.sent = sentEffort(from, y.attemptBody, y.c.p, y.c.model)
	if !takesEffort(y.c, rq.sent) {
		if j := effortMate(rq.cands[y.i+1:], y.c, rq.sent); j >= 0 {
			// its plan doesn't take this level, which another account
			// of its member may (#520): that one first, this one after
			j += y.i + 1
			cs := slices.Clone(rq.cands)
			rq.cands = slices.Insert(slices.Delete(cs, y.i, y.i+1), j, y.c)
			y.i--
			return nextTry
		}
	}
	// Ultrafast goes first to an account whose plan offers it, and an
	// account whose own list doesn't is asked for priority (Fast)
	// instead, which every plan with Fast takes (yxinyu715 on X): asked
	// by the client in either of OpenAI's APIs, or by a pick (#1954)
	// OpenAI's own Chat Completions turns Ultrafast away, which its
	// Responses take (OoopsHh on X), so there it goes as Fast too
	openAI := from == provider.Chat || from == provider.Responses
	if (openAI && askedTier(y.attemptBody) == "ultrafast" || y.ultra && from == provider.Anthropic) && (!takesTier(y.c, "ultrafast") || from == provider.Chat && chatNoUltra(y.c.p)) {
		if j := tierMate(rq.cands[y.i+1:], y.c, "ultrafast"); j >= 0 {
			j += y.i + 1
			cs := slices.Clone(rq.cands)
			rq.cands = slices.Insert(slices.Delete(cs, y.i, y.i+1), j, y.c)
			y.i--
			return nextTry
		}
		if openAI {
			y.attemptBody = fastjson.WithFields(y.attemptBody, map[string]any{"service_tier": "priority"})
		}
		y.ultra = false
	}
	if from == provider.Responses && !quiet && rq.plainFor != y.c.who()+"|"+y.c.model && takesEffortUpdates(y.c.p, y.c.model) {
		if b, ok := withEffortUpdates(rq.stuck, y.c.who(), y.c.model, rq.sent, y.attemptBody); ok {
			y.attemptBody, y.updated = b, true
		}
	}
	return tryOn
}

// prepareSend notes the try on the route and sets up the rests a failure
// of it leaves.
func (y *serveTry) prepareSend() {
	s, from, rq := y.s, y.from, y.rq
	hw, began, fast := y.hw, y.began, y.fast
	window := windowOf(y.c.p, y.c.model) // as the route's end reads it
	s.trace.update(rq.tr, func(t *Route) {
		t.imageProvider = y.c.p.ID
		t.Tries = append(t.Tries, Try{ID: y.c.rest, Model: y.c.model, Effort: rq.sent, Picked: y.picked, Fixed: y.fixed, RuleEffort: y.ruled, MappedFrom: y.mappedFrom, Fast: fast, Start: began})
		t.window = window
		if t.Prompt != nil && !t.Done {
			t.Prompt = livePrompt(t.Prompt, window)
		}
	})
	y.at = &wire.SentAt{} // the level a translated request was built at
	// the models Copilot's Auto picked for it, where from, and which
	// were refused (#256)
	y.autoPicked = func() []copilot.AutoPick { return nil }
	y.entryOf = func() (string, string) { return "", "" }
	y.restAfterTry = func() Rest {
		if vendorTimed(y.earlyRest) {
			return y.earlyRest
		}
		return s.restAfterMarked(y.c, hw.code(), hw.header, hw.errBody(), hw.sharedPool)
	}
	y.holdTimed = func(rested Rest, back time.Time) {
		said := cmp.Or(rested.Error, http.StatusText(rested.Status))
		what := "rate limited"
		if rested.Why != failRate {
			what = "out of its allowance"
		}
		msg := fmt.Sprintf("%s (%s: not asked again before %s)", said, what, failwords.HeldClock(back, time.Now()))
		y.held, y.heldBack, rq.call.Status, rq.call.Error = true, back, rested.Status, media.NameOnce(y.c.p, msg)
		if wait := time.Until(back); wait > 0 {
			hw.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		}
		noteMember(hw, rq.r, y.c.p, y.c.model)
		if rested.out != nil && from == provider.Responses {
			// Codex reads usage_limit_reached with the backend's plan and reset.
			writeCodexOut(hw, rested.outHeader, rq.call.Status, msg, rested.out)
		} else {
			writeError(hw, from, rq.call.Status, msg)
		}
	}
}

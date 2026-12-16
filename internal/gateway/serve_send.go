package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/usage"
)

// send asks the candidate, or answers from what holds it back: a
// verification, a restriction, its quota or a rest.
func (y *serveTry) send() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	timedCandidates, hw, began := y.timedCandidates, y.hw, y.began
	ownFast, at, holdTimed := y.ownFast, y.at, y.holdTimed
	if said, ok := verifyHeld(y.c); ok && y.last {
		// the account must be verified first (#152): the agent's
		// reconnects are told so again, not sent on to a vendor that
		// just refused it
		y.held, rq.call.Status, rq.call.Error = true, http.StatusForbidden, said
		noteMember(hw, rq.r, y.c.p, y.c.model)
		writeError(hw, from, rq.call.Status, said)
	} else if status, said, ok := restrictedHeld(y.c); ok && y.last {
		// its vendor restricted the account, and it rests so: the
		// refusal is given again without asking (restrictedHeld),
		// until the rest ends or is lifted
		y.held, y.heldRestricted, rq.call.Status, rq.call.Error = true, true, status, said
		noteMember(hw, rq.r, y.c.p, y.c.model)
		writeError(hw, from, rq.call.Status, said)
	} else if rested, back, ok := quotaHeld(rq.cands[y.i:]); ok && y.last {
		// it rests out of its allowance, and so does every key that
		// was left (#1772: four Ollama Cloud keys out for the week,
		// each asked again, and refused, on every request): its
		// refusal is given again without asking, with when the first
		// of them is back as Retry-After, for an agent that waits as
		// told to ask then rather than at once
		msg := fmt.Sprintf("%s (out of its allowance: not asked again before %s)", rested.said, failwords.HeldClock(back, time.Now()))
		y.held, y.heldBack, rq.call.Status, rq.call.Error = true, back, rested.Status, media.NameOnce(y.c.p, msg)
		// the answer names who held it, as one asked would: a magpie
		// using this one rests that model of it alone (remoteModelRest)
		noteMember(hw, rq.r, y.c.p, y.c.model)
		writeError(hw, from, rq.call.Status, msg)
	} else if rested, back, ok := timedHeld(timedCandidates); ok && y.last {
		// it rests on a 429 till the time its vendor named, and so
		// does every one that was left (hsjzg58958 on X: limited for
		// 300 seconds, each account was asked again about every half a
		// second as the agent retried, until the vendor flagged them):
		// the agent is answered here, with when the first of them is
		// back as Retry-After. Set on the held answer too, so it isn't
		// taken for a moment's limit and asked again in a second
		// (passing) or in the patience's rounds (busy)
		holdTimed(rested, back)
	} else if rested, back, ok := overloadHeld(rq.cands[y.i:]); ok && y.last {
		// its vendor said it is overloaded, and it rests so, as does
		// every one that was left, or out of its allowance or limited
		// till a time named: the agent is answered the overload here,
		// with when the first of them is back as Retry-After, rather
		// than the vendor asked again on every retry of the agent's
		// (希莉綾 on Discord: two ChatGPT Business accounts banned
		// after days of 529s, each asked again as Codex retried)
		said := rested.Error
		if said == "" {
			said = http.StatusText(rested.Status)
		}
		msg := fmt.Sprintf("%s (overloaded: not asked again before %s)", said, failwords.HeldClock(back, time.Now()))
		y.held, y.heldOver, y.heldBack, rq.call.Status, rq.call.Error = true, true, back, rested.Status, media.NameOnce(y.c.p, msg)
		if wait := time.Until(back); wait > 0 {
			hw.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		}
		noteMember(hw, rq.r, y.c.p, y.c.model)
		writeError(hw, from, rq.call.Status, msg)
	} else {
		// a stream that fails before anything is said is let go at
		// once (hw.stop), not read on until the vendor hangs up
		ctx, stop := context.WithCancel(wire.WithSentAt(rq.r.Context(), at))
		if rq.isGroup {
			ctx = groupTry(ctx)
		}
		if ownFast {
			ctx = withOwnFast(ctx)
		}
		if y.ultra && from == provider.Anthropic {
			ctx = withUltra(ctx)
		}
		if !y.last {
			// another candidate is asked if this one can't answer
			// now: a plugin whose vendor queues the request says so
			// at once instead of waiting in the queue (FallbackHeader)
			ctx = withFallback(ctx)
		}
		if rq.freshNext {
			// asked again after a slow start (lastCut): not on the
			// connection it stalled on
			ctx, rq.freshNext = netproxy.Fresh(ctx), false
		}
		hw.stop, hw.name = stop, y.c.p.Name
		if magpieAsks(rq.r) {
			// another magpie asked: its log is told the tier this
			// one sent (stampTier)
			p := y.c.p
			hw.tierStamp = func(h http.Header) { stampTier(h, p, at.Tier) }
		}
		if sentBy(y.c.p) == "claude" {
			// the entry point its Claude Code run takes, for the
			// try's row (Try.Entry)
			ctx, y.entryOf = claude.WithEntry(ctx)
		}
		if autoPicks(y.c) {
			// the reply names the pick it went as last (#256: it
			// named one Copilot refused)
			p := y.c.p
			ctx, y.autoPicked = copilot.WithAutoPicks(ctx, func(m string) { noteMember(hw, rq.r, p, m) })
		}
		// when the request last went out to the vendor, its body
		// written: what came after is the vendor's (Record.Sent).
		// Before it, from when it began to go out, is connecting and
		// sending the body, and before that magpie's (#1532); and each
		// step of its way out, for the Routing page to say whose time
		// a slow turn was (TryNet)
		ctx = httptrace.WithClientTrace(ctx, y.nt.hooks(&y.asking, &y.asked, &y.wrote))
		// the headers of its vendor's reply the provider passes on go
		// with the try's own, to the agent if it is the one it gets
		// (#4145)
		ctx = withReplySink(ctx, y.c.p.ID, hw.heardUpstream)
		if from != provider.Responses {
			// the reasoning its calls carry that this one refused
			// earlier in the conversation isn't sent to be refused
			// again (reasoning_carry.go, #4798)
			ctx = withSealScope(ctx, y.c.p.ID, rq.stuck, y.c.vendor())
		}
		// a key or account with a MaxConcurrency is asked once one of
		// its slots is free, in turn; the agent gone while it waits,
		// nothing is sent (the 499 below)
		// its queue full, or waited out (QueueLimit, QueueWait), it is
		// turned away below
		// queued is only the time it stood in its lane's queue and
		// waited for its minute, not the keepalive's start and stop
		// around them: a provider with no limit, or a slot and room
		// free at once, never reads as queued (#2153: 1ms on a busy
		// machine)
		// a streaming agent waiting is kept alive meanwhile
		queuedAlive := hw.keepQueued()
		var release func()
		var inLane time.Duration
		var mate candidate
		// the slot of its gateway key's first, once for the request
		// (key_slots.go): its agent gone meanwhile, nothing is sent
		inKey, err := keySlot(ctx)
		inKey, rq.nearInKey = inKey+rq.nearInKey, 0
		if err == nil && rq.handed.release != nil {
			// it left a full lane's queue for this one, whose slot it
			// took as it did (waitMate): the wait there is its queue
			release, rq.handed.release = rq.handed.release, nil
			inLane, rq.handed.waited = rq.handed.waited, 0
		} else if err == nil {
			// waiting, it goes to the first other key or account with
			// room, not resting, once there is one (01huadalang on
			// Discord: the requests already waiting for a third ZCode
			// account waited on once the first two were back), unless
			// it is a kept turn's tool result, which waits for its
			// own (staysWithin, #9058)
			var move func() (bool, time.Time)
			if !staysWithin(rq.aff, y.c) {
				move = func() (bool, time.Time) {
					m, rel, next, ok := s.waitMate(rq.cands, y.i, rq.isGroup, rq.gaveWay, rq.all)
					if !ok {
						return false, next
					}
					mate, rq.handed.who, rq.handed.release = m, m.who(), rel
					return true, time.Time{}
				}
			}
			queue := y.c.p.QueueLimit
			if y.c.p.NoQueue {
				queue = noLaneQueue
			}
			release, inLane, err = s.lanes.take(ctx, y.c.who(), y.c.p.LaneLimit(), queue, time.Duration(y.c.p.QueueWait)*time.Second, move)
		}
		if err == nil {
			// the reply's reading has the turns come back by now
			// (turnSpends), and its lane counts it. A Codex reply
			// tells it in its headers (toldReading), a Claude run in
			// its rate_limit_event (readOutput, #9148); any other
			// reply, or no reply, is taken to have it now, as before
			// #9137
			claim := s.lanes.began(y.c.who())
			if y.c.p.Account != nil && (y.c.p.Account.Agent == "codex" || y.c.p.Account.Agent == "claude") {
				ctx = withReadClaim(ctx, claim)
			} else {
				claim.told()
			}
			if rq.onWay != nil {
				rq.onWay()
				rq.onWay = nil
			}
		}
		if errors.Is(err, errMoved) {
			// nothing was sent, and nobody failed: the one with room is
			// asked now, this one keeps its place after it. The try
			// never went out, so the route lists it no more
			queuedAlive()
			stop()
			s.trace.update(rq.tr, func(t *Route) { t.Tries = t.Tries[:len(t.Tries)-1] })
			if rq.firstBegan.Equal(began) {
				// the first try's wait is the next one's queue, not a
				// failed try's time
				rq.firstBegan, rq.handed.waited = time.Time{}, inKey+inLane
			}
			rq.gaveWay[y.c.who()] = true
			rq.cands = movedAhead(rq.cands, y.i, mate)
			y.i--
			return nextTry
		}
		var inMinute time.Duration
		var rested Rest
		var back time.Time
		var cooled bool
		if err == nil {
			rested, back, cooled = timedHeld([]candidate{y.c})
		}
		if err == nil && !cooled && y.c.p.RPMLimit() > 0 {
			// with a MaxRPM, it then waits for room in the minute, and
			// goes counted in it; the requests it makes on the way
			// count too (rpm.go)
			if inMinute, err = s.rpms.wait(ctx, y.c.who(), y.c.p.RPMLimit(), rpmWait(y.c.p)); err != nil {
				release()
			} else {
				ctx = s.paidFor(ctx, y.c.p, y.c.who())
				rested, back, cooled = timedHeld([]candidate{y.c})
			}
		}
		queuedAlive()
		y.queued = (inKey + inLane + inMinute).Milliseconds()
		if err != nil && rq.keyRefused(err) {
			stop()
			s.trace.update(rq.tr, func(t *Route) {
				tt := &t.Tries[len(t.Tries)-1]
				tt.Done, tt.Status, tt.Error, tt.Queued, tt.Millis = true, rq.call.Status, rq.call.Error, y.queued, time.Since(began).Milliseconds()
			})
			return stopTries
		}
		var tooMany *errRPM
		if errors.Is(err, errQueueFull) || errors.Is(err, errQueueWait) || errors.As(err, &tooMany) {
			y.laneErr = err
		}
		if cooled {
			// The previous occupant may have published a limit while this
			// request waited for its lane. Return the slot without sending.
			release()
			if !y.last {
				if allRested, firstBack, allHeld := timedHeld(rq.cands[y.i:]); allHeld {
					rested, back = allRested, firstBack
					rq.cands, y.last = rq.cands[:y.i+1], true
				} else {
					stop()
					s.trace.update(rq.tr, func(t *Route) { t.Tries = t.Tries[:len(t.Tries)-1] })
					if rq.firstBegan.Equal(began) {
						rq.firstBegan, rq.nearInKey = time.Time{}, inKey+inLane+inMinute
					}
					rq.skipped = append(rq.skipped, y.c.label()+": resting until "+failwords.HeldClock(back, time.Now()))
					return nextTry
				}
			}
			holdTimed(rested, back)
		} else if err == nil {
			if y.queued > 0 {
				s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1].Queued = y.queued })
			}
			if rq.isGroup && len(rq.busyNow) > 0 {
				// This try can publish its own rest before releasing the lane.
				y.spentBeforeTry = spentAfter([]candidate{y.c})
			}
			func() {
				// the slot is the vendor's until the reply is read to
				// its end or the agent has gone: attempt returns then
				defer release()
				func() {
					defer hw.watch()()
					defer notePhase(ctx, "upstream")()
					rq.call.Status, rq.call.Error = s.attempt(hw, rq.r.WithContext(ctx), from, y.c.p, y.c.model, y.attemptBody, &rq.call)
				}()
				if hw.code() == http.StatusTooManyRequests && hw.failed() && !hw.refused && !hw.turnedAway && !hw.modelState {
					body := hw.errBody()
					if !promptRefused(hw.code(), body) && !qwenPlanBusy(y.c.p, hw.code(), body) && !creditsAgain(y.c, hw.code(), body) {
						y.earlyRest = s.restAfterFailure(y.c, hw.code(), hw.header, body, hw.sharedPool, true)
					}
				}
			}()
		}
		stop()
	}
	return tryOn
}

// settle reads how the reply ended: its status, a handover, a review, a
// refusal or a loop.
func (y *serveTry) settle() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	hw, began, at := y.hw, y.began, y.at
	if rq.handed.release != nil && rq.handed.who == y.c.who() {
		// answered without asking (verifyHeld, restrictedHeld,
		// quotaHeld): the slot taken for it goes back
		rq.handed.release()
		rq.handed.release = nil
	}
	if y.laneErr != nil {
		// its key's or account's queue was full, or it waited as long
		// as it may: nobody failed, and nobody rests; the next is
		// asked, else the agent is told (#892)
		rq.call.Status, rq.call.Error = http.StatusTooManyRequests, laneMessage(y.c, y.laneErr, y.queued)
		s.trace.update(rq.tr, func(t *Route) {
			tt := &t.Tries[len(t.Tries)-1]
			tt.Done, tt.Status, tt.Error, tt.Queued, tt.Millis = true, rq.call.Status, rq.call.Error, y.queued, time.Since(began).Milliseconds()
		})
		if !y.last {
			// a reserve of its provider is not asked in its place: a
			// full lane fails nobody, and the reserve is held back for
			// the provider not to be used from one account more at
			// once (keepAtOnce)
			rq.cands = dropReserves(rq.cands, y.i, y.c.p.ID)
		}
		if y.i < len(rq.cands)-1 {
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			return nextTry
		}
		if !rq.kept.sent {
			after := "1"
			if e := (*errRPM)(nil); errors.As(y.laneErr, &e) {
				after = e.retryAfter() // when the minute has room
			}
			rq.w.Header().Set("Retry-After", after)
		}
		failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
		// nobody was asked, and the agent is told: the ledger gets
		// the row, as any other turn-away leaves one, and the usual
		// entry in Recent calls is the one serve writes at its end
		rq.call.Millis = time.Since(rq.start).Milliseconds()
		rq.logged()
		return stopTries
	}
	hw.settle()
	if hw.code() > 0 && hw.code() < 400 && !hw.refused {
		heardReasoning(rq.r, rq.agent, rq.call.Kind, from, y.c, rq.call.To, rq.call.Usage)
	}
	if hw.handedOver {
		// its refusal came after its reasoning went to the agent: the
		// next try's stream follows it as the same reply
		rq.w = spliceAfter(rq.w, hw.over)
	}
	rq.reasked += hw.reasked
	if hw.code() > 0 && hw.code() < 400 && !hw.refused {
		// an answer, passing or held whole: the model holds a prompt
		// this size (tooLongUnsaid)
		s.noteHeld(y.c.p.ID, y.c.model, rq.call.Usage.Prompt())
	}
	if hw.passing {
		rq.clientResponseID = rq.call.Usage.ResponseID
	}
	if !hw.passing && !hw.refused && modelRetired(hw.code(), hw.errBody()) {
		// the vendor's list may still name it (OpenCode Zen's
		// exo-free): it leaves the lists of this provider's models; a
		// refusal is about the request, whatever it says (#3274)
		provider.Retire(y.c.p.ID, y.c.model)
	}
	if !hw.passing && !hw.refused && hw.code() >= 400 {
		size := func() int {
			req, err := parse(from, y.attemptBody)
			if err != nil {
				return -1
			}
			return estimate(req)
		}
		if msg, ok := tooLongUnsaidOf(y.c.p, y.c.model, size, s.heldOf(y.c.p.ID, y.c.model), hw.code(), hw.errBody()); ok {
			// told as an overflow: not asked again, of this one or
			// another, and nobody rests
			hw.failure, hw.failMsg, y.outgrew = http.StatusBadRequest, msg, true
		}
	}
	if hw.review && !hw.passing && hw.failure == 0 && hw.code() >= 200 && hw.code() < 300 && rq.r.Context().Err() == nil {
		// an answer that ends the turn, held whole: the reviewer reads
		// it before the agent has it. Or the next step of a long
		// turn's work, read for a stall
		var ask *Request
		what, sentBack := "", ""
		said, final := finalAnswer(from, hw.held.Bytes())
		switch {
		case final && rq.reviewAnswer:
			ask, what, sentBack = reviewFor(rq.reviewReq, said, reviewRoom(rq.cands, rq.reviewer)), reviewedAnswer, reviewRedo
		case rq.reviewStalled:
			if step, ok := stepOf(from, hw.held.Bytes()); ok {
				ask, what, sentBack = stallFor(rq.reviewReq, step, reviewRoom(rq.cands, rq.reviewer)), reviewedStall, reviewStuck
			}
		}
		if ask != nil {
			redo, why, err := s.review(rq.r, ask, rq.reviewer)
			switch {
			case err != nil:
				// not counted: a later reply of the turn is read
				y.reviewedAs = "unreviewed"
			case redo:
				y.reviewedAs = "redo"
				hw.failure, hw.failMsg = http.StatusBadGateway, sentBack+": "+why
				noteReviewed(rq.reviewKey, rq.reviewTurnN, rq.reviewOpen, what, true, time.Now())
			default:
				y.reviewedAs = "approved"
				noteReviewed(rq.reviewKey, rq.reviewTurnN, rq.reviewOpen, what, false, time.Now())
			}
		}
	}
	if hw.failure != 0 { // the stream failed before any of it was sent
		rq.call.Status, rq.call.Error = hw.failure, media.NameOnce(y.c.p, hw.failMsg)
		if hw.turnedAway {
			// Antigravity's refusal said as the stream's error event:
			// its words, and why, as its 429 is told (#1425)
			rq.call.Error = providerError(y.c.p, hw.failMsg, []byte(hw.failMsg))
		}
	}
	if hw.turnedAway {
		s.agTurnedAway.Store(time.Now().UnixNano())
	}
	if hw.turnedAway && !strings.HasSuffix(rq.call.Error, hw.turnedAwayHint) {
		rq.call.Error += " — " + hw.turnedAwayHint
	}
	if hw.refused {
		// the vendor's safety filter, with nothing said (#248)
		rq.call.Error = refusedError(y.c.p, y.c.model, hw.failMsg)
	}
	if hw.looped != "" {
		// ended for looping (#1359): the agent had its 200 and the
		// stream's error; logged apart from the vendor's own errors
		rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = hw.status, y.c.p.Name+": "+hw.looped, loopErrType
	}
	if rq.wentAt = rq.sent; at.Set {
		rq.wentAt = at.Effort
	}
	rq.wentTier = at.Tier
	if t, ok := hw.sentThere(); ok && y.c.p.IsRemoteMagpie() {
		// the tier the remote magpie sent its vendor (stampTier)
		rq.wentTier = t
	}
	rq.ended = time.Now()
	return tryOn
}

// noteTry writes the try into the route, and the request's timings.
func (y *serveTry) noteTry() {
	from, rq := y.from, y.rq
	hw, began, fast, at := y.hw, y.began, y.fast, y.at
	y.try = Try{ID: y.c.rest, Model: y.c.model, Effort: rq.wentAt, Picked: y.picked, Fixed: y.fixed, RuleEffort: y.ruled, MappedFrom: y.mappedFrom, Fast: fast, Start: began, Done: true, Status: rq.call.Status, Millis: rq.ended.Sub(began).Milliseconds(), Error: rq.call.Error, Queued: y.queued,
		Served: rq.call.Usage.Served, Upstream: rq.call.Usage.Upstream, Counted: rq.call.Usage.Counted, Pin: y.c.p.ClinePassAsked(y.c.model), Tier: rq.wentTier, TierServed: rq.call.Usage.Tier, Auto: y.autoPicked(),
		Net: y.nt.timing(began, y.queued), SentBy: sentBy(y.c.p)}
	if rq.resetFirst != nil {
		// the reset spent for it before it was asked
		y.try.Reset, rq.resetFirst = rq.resetFirst, nil
	}
	asName := provider.SentNameOnIn(wiresOf(rq.r.Context()), y.c.p.ID, accountAgent(y.c.p), y.c.model, rq.sent)
	rq.wentAs = wire.SentName(y.c.model, at.Model, asName)
	y.try.Wire = rq.wentAs
	y.try.Entry, y.try.EntryWhy = y.entryOf()
	y.try.Swapped, y.try.Routed = swapped(asName, rq.call.Usage.Served) && !usage.ListedAs(y.c.p.ID, y.c.model, rq.call.Usage.Served), usage.GroupRouted(asName, rq.call.Usage.Served)
	y.try.TTFT, y.try.FirstText = hw.first.ms()
	// the reply's first reasoning, or, when its stream didn't show the
	// reasoning being written, the time it went to the vendor
	// (reasonedFrom, Anotiaww on X)
	sentAt := y.nt.sentAt(began)
	y.try.FirstReasoning = hw.first.reasonedFrom(began, sentAt, rq.call.Usage.Billed().Reasoning)
	y.try.ReasoningHidden = hw.first.hidesReasoning(rq.call.To, rq.call.Usage.Billed().Reasoning)
	rq.call.ReasoningHidden = y.try.ReasoningHidden
	y.try.Flow = hw.first.flowFor(rq.call.Usage.Reasoning)
	rq.call.Flow = y.try.Flow
	// the request's, from when it came as its ms are: the time before
	// this try, the ones that failed first, is in it
	rq.call.TTFT, rq.call.FirstText = sinceStart(began.Sub(rq.start), hw.first.first), sinceStart(began.Sub(rq.start), hw.first.text)
	rq.call.FirstReasoning = hw.first.reasonedFrom(rq.start, sentAt, rq.call.Usage.Billed().Reasoning)
	// A try that fails from here and hands the request on, to another
	// account or member or the same one again, is in the ledger with
	// what its vendor billed for it, as a refusal's is: a Claude
	// subscription run that failed after Anthropic began its reply had
	// written the whole conversation to that account's cache, and the
	// next account wrote it again, while the Usage page counted the
	// second alone, "2 tries" the only sign of the first (hhxk233 and
	// Kayrainforest on X). So is one that billed nothing, with its
	// status and the vendor's words: a member's 429 or 529 the
	// Routing page showed for a moment was nowhere on the Requests
	// page, the answer's "2 tries" the only sign of it (Dazzle_sys on
	// X), while Codex's own sign-in already kept a row for each try
	// it handed on (codexUpstreamOn's handOn). A try that never went
	// out (call.To empty) has none.
	rq.failedRow = func() {
		if rq.call.To == "" {
			return
		}
		u := rq.call.Usage.Billed()
		rec := usage.Record{RouteID: rq.tr.ID, Time: began, Agent: rq.call.Agent, Via: rq.call.Via, Provider: rq.call.Provider, Host: rq.where, Model: y.c.model,
			ProviderKeyID: rq.providerKeyID, ProviderKeyName: rq.providerKeyName, ProviderAccount: rq.providerAccount,
			Requested: rq.call.Model, Served: rq.call.Usage.Served, Wire: rq.wentAs, Upstream: rq.call.Usage.Upstream,
			Input: u.Input, Output: u.Output, CacheRead: u.CacheRead,
			CacheWrite: u.CacheWrite, CacheWrite1h: u.CacheWrite1h, CacheUnknown: u.CacheNotCounted(), Reasoning: u.Reasoning, Credits: rq.call.Usage.Credits, Effort: rq.wentAt, Millis: y.try.Millis, Status: rq.call.Status,
			TierAsked: rq.tierAsked, TierSent: rq.wentTier, TierServed: rq.call.Usage.Tier,
			TTFT: y.try.TTFT, FirstText: y.try.FirstText, FirstReasoning: y.try.FirstReasoning, ReasoningHidden: y.try.ReasoningHidden, Flow: y.try.Flow, Session: sessionOf(rq.r.Header), NativeSession: nativeSessionOf(rq.r.Header), Kind: rq.call.Kind,
			RequestID: rq.call.Usage.RequestID, Endpoint: endpointOf(rq.r, from, rq.call.To, y.c.p, y.c.model), Archive: rq.call.archiveName(), HandedOn: true}
		failedWith(&rec, rq.call.Status, rq.call.Error, rq.call.Usage.ErrType)
		failed := &Call{RequestBody: rq.call.RequestBody, RequestTruncated: rq.call.RequestTruncated, ResponseBody: string(hw.errBody()), maskIn: rq.call.maskIn}
		if rq.call.wholeIn != nil {
			failed.wholeIn, failed.wholeOut = rq.call.wholeIn, hw.errBody()
		}
		withBodies(&rec, failed)
		appendAdvised(rq.r, rec, rq.call.Usage)
	}
	rq.sentMs, rq.ownMs, rq.retriedMs, rq.queuedMs = 0, 0, 0, 0
	if at := y.wrote.Load(); at > 0 && rq.call.TTFT > 0 {
		rq.sentMs = min(max(time.Unix(0, at).Sub(rq.start).Milliseconds(), 1), rq.call.TTFT)
		rq.ownMs, rq.retriedMs, rq.queuedMs = splitSent(rq.sentMs, rq.start, rq.firstBegan, began, y.asked.Load(), y.queued)
	}
}

// stalls ends the request when the agent went away, and asks again or on
// after a reply that stalled, started slow or looped.
func (y *serveTry) stalls() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	lastCut, hw := y.lastCut, y.hw
	if rq.r.Context().Err() != nil && !hw.ended {
		// the agent went away: nobody failed, and nobody else is asked
		rq.call.Status, rq.call.Error = canceled(rq.r.Context())
		y.try.Status, y.try.Error, y.try.Fail = rq.call.Status, rq.call.Error, failCanceled
		rq.watched.attempt(rq.call, y.try, y.c.p.ID, rq.sent, hw, rq.capture)
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		return stopTries
	}
	if hw.stuck != "" {
		// the vendor said nothing for translatedQuietLongest while the
		// agent was kept alive (keepQuiet): it is told so, and nobody
		// else is asked after it has waited that long
		rq.call.Status, rq.call.Error = http.StatusGatewayTimeout, hw.stuck
		y.try.Status, y.try.Error = rq.call.Status, rq.call.Error
		rq.watched.attempt(rq.call, y.try, y.c.p.ID, rq.sent, hw, rq.capture)
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		if !hw.ended {
			failTo(rq.w, rq.kept, from, rq.call.Status, hw.stuck)
		}
		return stopTries
	}
	if hw.slow {
		// no first content in the group's FirstToken, and nothing of
		// it sent: the next member is asked, and this one doesn't
		// rest the first time, a long prompt being slow to start
		// anywhere; slow again and again, its model rests on this
		// account (restSlow)
		rq.call.Status, rq.call.Error = http.StatusGatewayTimeout, fmt.Sprintf("%s: no first token in %ds", y.c.p.Name, y.firstToken)
		y.try.Status, y.try.Error, y.try.Fail = rq.call.Status, rq.call.Error, failSlow
		// a member left out as resting only for a while (briefLeftOf)
		// is asked next, as after a failure, before the last one is
		// asked again (#9166): it is not the last one left
		leftOut := false
		if y.last && len(rq.briefLeft) > 0 {
			if m, more, ok := nextBrief(rq.briefLeft, false); ok {
				rq.cands, rq.briefLeft, leftOut = append(slices.Clip(rq.cands), m), more, true
			}
		}
		if lastCut && !leftOut {
			// the last one left: asked again, once, on a connection
			// dialled for it (netproxy.Fresh), and waited for. It
			// doesn't rest: it is the only one there is, and one slow
			// start is the stalled connection's as much as its own.
			// Its vendor may bill the try let go
			rq.lastCutDone, rq.freshNext = true, rq.r.Context().Err() == nil
		} else if hw.budgeted {
			// cut short by the walk's budget, not slow of its own
			// accord: nobody rests for it
			rq.call.Error = fmt.Sprintf("%s: no first token within the group's %ds budget", y.c.p.Name, int(groupBudget.Seconds()))
			y.try.Error = rq.call.Error
		} else if rest, ok := s.restSlow(y.c, time.Now()); ok {
			y.try.Rest = &rest
		}
		rq.call.TTFT, rq.call.FirstText, rq.call.Flow, rq.call.FirstReasoning = 0, 0, 0, 0
		rq.watched.attempt(rq.call, y.try, y.c.p.ID, rq.sent, hw, rq.capture)
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		if rq.freshNext {
			y.i--
			return nextTry
		}
		if hw.budgeted || rq.isGroup && time.Since(rq.walkBegan) >= groupBudget {
			// the group's time is spent: no further member is asked
			// to start after the client has given up, and the error
			// names the budget (#5113)
			msg := fmt.Sprintf("no member of the group answered within its %ds budget", int(groupBudget.Seconds()))
			rq.call.Status, rq.call.Error = http.StatusGatewayTimeout, msg
			failTo(rq.w, rq.kept, from, rq.call.Status, msg)
			return stopTries
		}
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if hw.relooped {
		// its reasoning ran into a loop before it said a word (#1359),
		// and it was let go: asked again, once, of the same one, as a
		// translated reply is in place; asked again, it mostly doesn't
		// loop. The agent keeps what it has, and the next try's stream
		// follows it. Nobody rests: the model looped, not the account
		// (#2436: pi's Chat to WorkBuddy was ended at once)
		rq.reloops++
		rq.call.Error = y.c.p.Name + ": " + replyread.Relooped
		y.try.Status, y.try.Error, y.try.Fail = rq.call.Status, rq.call.Error, failLoop
		rq.call.TTFT, rq.call.FirstText, rq.call.Flow, rq.call.FirstReasoning = 0, 0, 0, 0
		rq.watched.attempt(rq.call, y.try, y.c.p.ID, rq.sent, hw, rq.capture)
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		select {
		case <-time.After(retryPause):
		case <-rq.r.Context().Done():
		}
		y.i--
		return nextTry
	}
	return tryOn
}

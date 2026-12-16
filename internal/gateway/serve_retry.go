package gateway

import (
	"bytes"
	"log"
	"net/http"
	"slices"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/usage"
)

// retryShape asks the candidate again in a shape it takes, after a
// failure magpie can fix: a redo, a stream cut, a seal, the effort,
// images or the reply's room.
func (y *serveTry) retryShape() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	hw, sightBody, roomless := y.hw, y.sightBody, y.roomless
	voidRoomed := y.voidRoomed
	y.try.Reviewed = y.reviewedAs
	rq.watched.attempt(rq.call, y.try, y.c.p.ID, rq.sent, hw, rq.capture)
	// its vendor said it is overloaded (vendorOverloaded): it rests,
	// longer each time (restOverload), and is asked no more than
	// overloadAsks times in this request (overSpent), never again at
	// once but for a kept conversation's one ask after a moment
	// (keptAgain, jiabubu), and in a round not before its rest is
	// over (noteBusy)
	y.overTry = y.heldOver || hw.failed() && !hw.refused && !hw.turnedAway && overloadedFailure(y.c, hw.code(), hw.header, hw.errBody())
	if y.overTry && !y.heldOver {
		rq.overAsked[y.c.restID()]++
	}
	y.overSpent = y.heldOver || y.overTry && rq.overAsked[y.c.restID()] >= overloadAsks
	if y.reviewedAs == "redo" {
		// the reviewer sent the answer back: it answers in its place,
		// its candidates next, and the rest of the turn goes to it
		// first. Nobody rests: the answer was the model's, not the
		// account's
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		rq.cands = reviewerFirst(rq.cands, y.i+1, rq.reviewer)
		y.try.Fail = failOther
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if hw.stream && hw.failure != 0 && !hw.passing && !hw.refused && !y.c.p.PassesErrors() &&
		streamEffortRefused(hw.failure, hw.errBody(), rq.wentAt) && !s.turnedAway(y.c.p, y.c.model, rq.wentAt, rq.call.To) {
		// A refusal of none can be an error event inside a 200 stream
		// (#4311), after the HTTP retry path returned. Nothing reached
		// the client, so learn the refusal and ask this one at its
		// lowest level, as for an HTTP 400. The learned mark bounds
		// the retry even when the next stream refuses that level too.
		refused := offRefused(y.c.model)
		if otherOffNamed[rq.wentAt].Match(hw.errBody()) {
			refused = levelRefused(y.c.model, rq.wentAt)
		}
		s.markUnfit(y.c.p.ID, refused, rq.call.To)
		y.try.Fail = failEffort
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		y.i--
		return nextTry
	}
	if y.last && len(rq.briefLeft) > 0 && hw.failed() && !hw.refused && !hw.turnedAway && hw.mayAskAgain() &&
		!routedThere(hw.header) {
		// the last one asked failed for something of its own, not
		// the request's (failed: rate limited, busy, a 5xx, no
		// connection, its key or allowance), and a member left out
		// as resting only for a while magpie guessed may answer now
		// (briefLeftOf): it is asked next, as one after this in the
		// order would be, rather than this one again until the agent
		// has its error (justforlxz on X). This one fails over as
		// any before the last does, and rests as it would. A
		// failure about the request (a 400) isn't failed, and the
		// vendor's safety filter (refused) or a prompt turned away
		// is the request's too. A member asked while it rested in
		// the last handOnEvery isn't handed it, so a group down whole
		// isn't asked every member a request (#1799)
		if m, more, ok := nextBrief(rq.briefLeft, busyFor(y.c, hw.code(), hw.errBody())); ok {
			rq.cands, rq.briefLeft = append(slices.Clip(rq.cands), m), more
			y.last = false
		}
	}
	if autoPicks(y.c) && rq.repicked < 2 && !hw.passing && hw.code() == http.StatusBadRequest &&
		(copilot.Refusal(hw.errBody()) || wrongEndpoint(hw.code(), hw.errBody())) {
		// Copilot refused the model its Auto picked, and Auto has
		// picked another, which is asked for on the APIs it is
		// served on (#256)
		rq.repicked++
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		y.i--
		return nextTry
	}
	if rq.resealed < 3 && from != provider.Responses && !hw.passing && hw.code() >= 400 && foreignReasoning.Match(hw.errBody()) {
		// the same refusal of a client of another API: the sealed
		// reasoning its calls' ids carry (reasoning_carry.go), which
		// a Responses upstream other than the one that sealed it
		// can't read, and which every later turn of the client's
		// history carries again. Asked again without it, and never
		// sent here again in the conversation (#4798): first what
		// another sealed, its own kept (sealedWho); refused still, all
		// of it
		others := rq.resealed == 0
		rq.resealed = 3
		if others && s.refuseCarried(rq.stuck, y.c.vendor(), from, y.attemptBody, true) {
			rq.resealed = 1
		}
		if rq.resealed == 1 || s.refuseCarried(rq.stuck, y.c.vendor(), from, y.attemptBody, false) {
			y.try.Fail = failForeign
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			y.i--
			return nextTry
		}
	}
	if rq.resealed == 0 && from == provider.Responses && !hw.passing && hw.code() >= 400 && foreignReasoning.Match(hw.errBody()) {
		// a conversation back on an account it was on before carries
		// what that one sealed itself beside another's: asked again
		// first with only the other's left out (sealedWho), for its
		// cache to read on past them
		rq.resealed = 1
		if others, all := s.refuseOthers(rq.stuck, y.c.vendor(), y.attemptBody); others {
			if all {
				// nothing of its own kept: asked as without every seal,
				// whoever is asked next, and only the compaction is
				// left to take out
				rq.resealed = 2
				if b, ok := withoutSeals(rq.body); ok {
					rq.body = b
				}
			}
			y.try.Fail = failForeign
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			y.i--
			return nextTry
		}
	}
	if rq.resealed < 3 && from == provider.Responses && !hw.passing && hw.code() >= 400 && foreignReasoning.Match(hw.errBody()) {
		// the conversation moved here from another account or vendor,
		// whose seals this one can't read: asked again without them
		// (its reasoning, and each message's, call's and web search's
		// sealed copy, #3887), and what it refused isn't sent here
		// again. xAI says so as a 400, or as the stream's error, which
		// may be read as another status. Refused again, or with
		// nothing else sealed to leave out, it's the compaction OpenAI
		// sealed that goes (waroy: Codex compacted on GPT, then
		// switched to Grok)
		b, ok := []byte(nil), false
		if rq.resealed == 1 {
			rq.resealed = 2
			if b, ok = withoutSeals(rq.body); ok {
				s.refused(rq.stuck, y.c.vendor(), y.attemptBody, b)
			}
		}
		// a compaction sealed where native compaction is on is never
		// left out: its writer's refusal goes back as it came (#1099)
		if !ok && rq.checkpoint == nil && !s.compactsNatively(y.c.p, y.c.model) {
			rq.resealed = 3
			if b, ok = withoutRefusedCompaction(rq.body); ok {
				s.refused(rq.stuck, y.c.vendor(), y.attemptBody, b)
			}
		}
		if ok {
			rq.body = b
			y.try.Fail = failForeign
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			y.i--
			return nextTry
		}
	}
	if y.updated && !y.outgrew && !hw.passing && hw.code() == 400 {
		// the upstream turned the update items away: asked again as
		// the agent sent it, and if that goes, never sent them again
		rq.plainFor = y.c.who() + "|" + y.c.model
		y.try.Fail = failUpdate
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		y.i--
		return nextTry
	}
	if rq.plainFor == y.c.who()+"|"+y.c.model && rq.call.Status > 0 && rq.call.Status < 400 {
		effortUpdatesRefused(y.c.who(), y.c.model)
	}
	if !hw.passing && !s.toolImagesRefused(y.c.p.ID, y.c.model) && toolImageRefused(hw.code(), hw.errBody()) && picture.HasToolImage(from, sightBody) {
		// the model takes an image from the user but not in a tool's
		// output ("Only text tool outputs are supported"): it is asked
		// again at once with the tool's images in a user turn after
		// it, as every later request to it is, keeping its place, and
		// doesn't rest
		s.refuseToolImages(y.c.p.ID, y.c.model)
		y.try.Fail = failToolImages
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		y.i--
		return nextTry
	}
	if !hw.passing && !s.sightRefused(y.c.p.ID, y.c.model) && imageRefused(hw.code(), hw.errBody()) && picture.HasImage(from, y.attemptBody) {
		// the model turned the image away, its list or models.dev
		// having said it sees: it is text-only from now on (blindTo),
		// and with a model to describe images it is asked again with
		// them described, before any other candidate — the user picked
		// this one, and the Image recognition model is what they set
		// for it. A pick of DeepSeek-V4.1-Flash at a relay serving it
		// text-only went on to the same model at another provider
		// (xyenon). With nothing to describe them it goes on as
		// before, to a candidate that may see.
		s.refuseSight(y.c.p.ID, y.c.model)
		if rq.isGroup && rq.seenGroup != nil {
			y.try.Fail = failSight
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			y.i--
			return nextTry
		}
		if see, ok := rq.seeing(); ok && !rq.isGroup {
			if seen, err := s.seenBody(withDescribeFor(rq.r.Context(), rq.call.Agent, rq.call.Model, sessionOf(rq.r.Header), false), from, rq.body, see); err == nil {
				rq.body = seen
				y.try.Fail = failSight
				s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
				y.i--
				return nextTry
			}
		} else if _, current := picture.TextOnlyBody(from, sightBody); !current {
			// nothing describes them, and the images are a tool's or
			// an earlier turn's: it is asked again with them omitted
			// (sightRefused above), keeping its place (aaron0x10 on X)
			y.try.Fail = failSight
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			y.i--
			return nextTry
		}
	}
	if !rq.floored && !hw.passing && hw.code() == 400 {
		// asked for fewer tokens than this provider answers with (#64)
		if b, ok := withTokenFloor(rq.body, tokenFloor(hw.errBody())); ok {
			rq.floored, rq.body = true, b
			y.try.Fail = failFloor
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			y.i--
			return nextTry
		}
	}
	if voidRoomed && !hw.passing && outputFieldRefused(hw.code(), hw.errBody()) {
		// the room asked for after a void (noteVoid) turned away as
		// more than the model takes: asked again naming none, as the
		// client did, and so from then on
		s.forgetVoidRoom(y.c.p.ID, y.c.model)
		y.try.Fail = failRoom
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		y.i--
		return nextTry
	}
	if rq.voidFor != y.c.who()+"|"+y.c.model && roomless && !voidRoomed && !hw.passing && hw.failed() && fastjson.BodyHas(hw.errBody(), cutVoidWords) && s.voidRoomOf(y.c.p.ID, y.c.model) > 0 {
		// the request named no reply limit and the API's own default
		// cut the reply having said nothing (noteVoid): the same one
		// is asked again, at once, for the room its model has —
		// another ask, not the same budget burnt twice (#2972)
		rq.voidFor = y.c.who() + "|" + y.c.model
		y.try.Fail = failRoom
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		y.i--
		return nextTry
	}
	if rq.roomFor != y.c.who()+"|"+y.c.model && !hw.passing && (hw.code() == 400 || hw.code() == 422) {
		// the window holds the prompt but not the reply asked for with
		// it: DeepSeek counts max_tokens in its 1M window, and a client
		// asking its full 384K for a 700K conversation (max_completion_
		// tokens, passed as max_tokens since #2355) was refused as too
		// long, where every other member of its group answered
		// (molvqingtai on Discord). The same one is asked again for what
		// the window has left, as the vendor counted it
		if left := replyLeft(failwords.Of(hw.errBody())); left >= leastReplyLeft {
			if _, ok := withReplyCap(from, y.attemptBody, left); ok {
				rq.roomFor, rq.roomCap = y.c.who()+"|"+y.c.model, left
				y.try.Fail = failRoom
				s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
				y.i--
				return nextTry
			}
		}
	}
	return tryOn
}

// failover hands the request on after a refusal, a request turned away,
// or a failure the next candidate need not have.
func (y *serveTry) failover() tryEnd {
	s, from, rq := y.s, y.from, y.rq
	hw, began := y.hw, y.began
	if hw.failed() && hw.refused {
		rq.refusals++
		// the member's filter refused beside its thinking: its
		// reasoning is held again (holdsThinking, #4512)
		s.thoughtRefused(y.c)
		if !refusalAsksAgain(rq.refusals) {
			// asked as many times as Settings' RefusalRetries lets a
			// refusal be: nobody else is, and the agent has it now
			rq.cands = rq.cands[:y.i+1]
			y.last = true
		} else if y.last && len(rq.strictLeft) > 0 && hw.mayAskAgain() {
			// the last of a strict conversation's own refused it: the
			// others Strict left out are asked, as a group's members
			// or a provider's accounts are for any other conversation.
			// The one that answers keeps the conversation, whose
			// words this one refuses. Not a Claude subscription's
			// other accounts for a big conversation (tooBigToRetell)
			left := rq.strictLeft
			if _, big := tooBigToRetell(from, rq.body); big && y.c.claudeAccount() {
				left = otherThanClaudeAccounts(left)
			}
			rq.cands, rq.strictLeft = append(slices.Clip(rq.cands), left...), nil
			y.last = y.i == len(rq.cands)-1
		} else if y.noRetell {
			// another Claude subscription account is a new Claude Code
			// told the whole conversation, a cache written again on that
			// account, for a refusal about the request's content that it
			// most likely gives too: a 900K conversation refused cost a
			// Pro account most of its 5 hours (Aisiverto on X). Other
			// members are still asked
			rq.cands = append(rq.cands[:y.i+1], otherThanClaudeAccounts(rq.cands[y.i+1:])...)
			y.last = y.i == len(rq.cands)-1
			log.Printf("claude: %s refused a conversation of ~%dK tokens; the subscription's other accounts aren't told it again", y.c.label(), y.retell/1000)
		}
	}
	if !y.last && hw.failed() && hw.refused {
		// another account or model may answer what this one refused;
		// this one isn't set aside, as nothing is wrong with it, and
		// what the refusal cost is logged on its own
		y.try.Fail = failRefused
		s.trace.update(rq.tr, func(t *Route) {
			t.Tries[len(t.Tries)-1] = y.try
			if rq.call.To != "" {
				t.Usage = append(t.Usage, routeUsage(rq.call.Provider, y.c.model, rq.providerKeyID, rq.call.Usage, y.try.Tier, y.try.TierServed)...)
			}
		})
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		matesFirst(rq.cands[y.i+1:], y.c)
		if rq.call.To != "" {
			rec := usage.Record{RouteID: rq.tr.ID, Time: began, Agent: rq.call.Agent, Via: rq.call.Via, Provider: rq.call.Provider, Host: rq.where, Model: y.c.model,
				ProviderKeyID: rq.providerKeyID, ProviderKeyName: rq.providerKeyName, ProviderAccount: rq.providerAccount,
				Requested: rq.call.Model, Served: rq.call.Usage.Served, Wire: rq.wentAs, Upstream: rq.call.Usage.Upstream,
				Input: rq.call.Usage.Billed().Input, Output: rq.call.Usage.Billed().Output, CacheRead: rq.call.Usage.Billed().CacheRead,
				CacheWrite: rq.call.Usage.Billed().CacheWrite, CacheWrite1h: rq.call.Usage.Billed().CacheWrite1h, CacheUnknown: rq.call.Usage.Billed().CacheNotCounted(), Reasoning: rq.call.Usage.Billed().Reasoning, Credits: rq.call.Usage.Credits, Effort: rq.wentAt, Millis: y.try.Millis, Status: rq.call.Status,
				TierAsked: rq.tierAsked, TierSent: rq.wentTier, TierServed: rq.call.Usage.Tier,
				TTFT: y.try.TTFT, FirstText: y.try.FirstText, FirstReasoning: y.try.FirstReasoning, ReasoningHidden: y.try.ReasoningHidden, Flow: y.try.Flow, Session: sessionOf(rq.r.Header), NativeSession: nativeSessionOf(rq.r.Header), Kind: rq.call.Kind,
				RequestID: rq.call.Usage.RequestID, Endpoint: endpointOf(rq.r, from, rq.call.To, y.c.p, y.c.model), Archive: rq.call.archiveName(), HandedOn: true}
			failedWith(&rec, rq.call.Status, rq.call.Error, rq.call.Usage.ErrType)
			// what this account answered is its refusal, the reply
			// captured so far being no one's yet
			refusal := &Call{RequestBody: rq.call.RequestBody, RequestTruncated: rq.call.RequestTruncated, ResponseBody: string(hw.errBody()), maskIn: rq.call.maskIn}
			if rq.call.wholeIn != nil {
				refusal.wholeIn, refusal.wholeOut = rq.call.wholeIn, hw.errBody()
			}
			withBodies(&rec, refusal)
			appendAdvised(rq.r, rec, rq.call.Usage)
		}
		rq.failedRow = nil // its row is written
		return nextTry
	}
	if !y.last && hw.failed() && hw.turnedAway {
		// another member may answer what this account was turned away
		// from, and this one isn't set aside: Antigravity refused the
		// request, whatever quota the account has left, so nothing is
		// wrong with it and no usage is asked again (#666). Its own
		// mates are asked last, not first: they carry the same system
		// prompt, so each is turned away just the same before the group
		// reaches a member that answers. It is told as the agent's prompt
		// turned away, as WorkBuddy's is, not a quota (#1425); and if
		// nobody after it answers but with a quota of its own, that is
		// what the agent is told, at a status it doesn't retry
		if rq.other == nil {
			rq.other = &Try{Status: antigravity.TurnedAwayStatus, Error: rq.call.Error, errType: antigravity.TurnedAwayErrType}
		}
		y.try.Fail = failPrompt
		s.trace.update(rq.tr, func(t *Route) {
			t.Tries[len(t.Tries)-1] = y.try
			if rq.call.To != "" {
				t.Usage = append(t.Usage, routeUsage(rq.call.Provider, y.c.model, rq.providerKeyID, rq.call.Usage, y.try.Tier, y.try.TierServed)...)
			}
		})
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		matesLast(rq.cands[y.i+1:], y.c)
		if rq.call.To != "" {
			rec := usage.Record{RouteID: rq.tr.ID, Time: began, Agent: rq.call.Agent, Via: rq.call.Via, Provider: rq.call.Provider, Host: rq.where, Model: y.c.model,
				ProviderKeyID: rq.providerKeyID, ProviderKeyName: rq.providerKeyName, ProviderAccount: rq.providerAccount,
				Requested: rq.call.Model, Served: rq.call.Usage.Served, Wire: rq.wentAs,
				Input: rq.call.Usage.Billed().Input, Output: rq.call.Usage.Billed().Output, CacheRead: rq.call.Usage.Billed().CacheRead,
				CacheWrite: rq.call.Usage.Billed().CacheWrite, CacheWrite1h: rq.call.Usage.Billed().CacheWrite1h, CacheUnknown: rq.call.Usage.Billed().CacheNotCounted(), Reasoning: rq.call.Usage.Billed().Reasoning, Credits: rq.call.Usage.Credits, Effort: rq.wentAt, Millis: y.try.Millis, Status: rq.call.Status,
				TierAsked: rq.tierAsked, TierSent: rq.wentTier, TierServed: rq.call.Usage.Tier,
				TTFT: y.try.TTFT, FirstText: y.try.FirstText, FirstReasoning: y.try.FirstReasoning, ReasoningHidden: y.try.ReasoningHidden, Flow: y.try.Flow, Session: sessionOf(rq.r.Header), NativeSession: nativeSessionOf(rq.r.Header), Kind: rq.call.Kind,
				RequestID: rq.call.Usage.RequestID, Endpoint: endpointOf(rq.r, from, rq.call.To, y.c.p, y.c.model), Archive: rq.call.archiveName(), HandedOn: true}
			failedWith(&rec, rq.call.Status, rq.call.Error, rq.call.Usage.ErrType)
			// what this account answered is its refusal, the reply
			// captured so far being no one's yet
			refusal := &Call{RequestBody: rq.call.RequestBody, RequestTruncated: rq.call.RequestTruncated, ResponseBody: string(hw.errBody()), maskIn: rq.call.maskIn}
			if rq.call.wholeIn != nil {
				refusal.wholeIn, refusal.wholeOut = rq.call.wholeIn, hw.errBody()
			}
			withBodies(&rec, refusal)
			appendAdvised(rq.r, rec, rq.call.Usage)
		}
		rq.failedRow = nil // its row is written
		return nextTry
	}
	if !y.last && hw.failed() && promptRefused(hw.code(), hw.errBody()) {
		// WorkBuddy's "Illegal API invocation from an unapproved
		// channel": its security policy turns away the agent's system
		// prompt (Claude Code's own, #182), whichever account and
		// reasoning level it is asked at (Discord, lemon: both WorkBuddy
		// AI accounts rested over an agent's chat, for every agent).
		// Nothing is wrong with the account, so it doesn't rest; its
		// mates, carrying the same prompt, are asked last
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failPrompt
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		matesLast(rq.cands[y.i+1:], y.c)
		return nextTry
	}
	if y.c.p.Account != nil && !hw.passing && hw.code() >= 400 && hw.code() < 500 && modelTakes(y.c, rq.sent) {
		if takes, ok := effortRefused(hw.errBody(), rq.sent); ok {
			// the account's plan doesn't take the level, which the
			// model has (#520: a Free ChatGPT account, gpt-6-luna at
			// high): another account is asked, and this one doesn't
			// rest, as it serves the model at other levels
			noteEffortRefused(y.c, rq.sent, takes)
			y.try.Fail = failEffort
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			if !y.last {
				matesFirst(rq.cands[y.i+1:], y.c)
				return nextTry
			}
			rq.call.Status, rq.call.Error = http.StatusBadRequest, effortError(y.c, rq.sent, takes, rq.call.Error)
			failTo(rq.w, rq.kept, from, rq.call.Status, rq.call.Error)
			return stopTries
		}
	}
	if !y.last && !hw.passing && !hw.refused && (hw.code() == http.StatusRequestEntityTooLarge || overflowed(hw.code(), hw.errBody())) {
		// too long for this member's model, and as long on every
		// account of it, but another member — another model, or this
		// one at another vendor — may hold it (#700: the overflow went
		// to Kimi Code, which took 0.85 of the request for the model's
		// window, where the next member would have answered). Only
		// those not known to be too small are left to ask; none, and
		// the agent is told, to compact. A byte cap (413) also belongs
		// to this member: another vendor may take the same body. It
		// doesn't say the request exceeds another model's window, so
		// no token estimate filters those members. Nobody rests.
		tokens := 0
		if hw.code() != http.StatusRequestEntityTooLarge {
			if req, err := parse(from, y.attemptBody); err == nil {
				tokens = estimate(req)
			}
		}
		if left := withRoom(rq.cands[y.i+1:], y.c, tokens); len(left) > 0 {
			if rq.other == nil {
				rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
			}
			y.try.Fail = failOverflow
			if hw.code() == http.StatusRequestEntityTooLarge {
				y.try.Fail = failOther
			} else {
				// the conversation is remembered what this model
				// refused as too long, to ask it last next time
				// (#3453); a byte cap (413 above) isn't the
				// conversation too long for the model, and isn't one
				s.noteOverflow(rq.stuck, y.c, len(rq.body))
			}
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
			rq.cands = append(rq.cands[:y.i+1:y.i+1], left...)
			return nextTry
		}
	}
	if !hw.passing && badRequest(hw.code()) && hw.mayAskAgain() && picture.ZhipuRefusal.Match(failwords.Of(hw.errBody())) {
		if b := picture.WebPAsJPEG(from, y.attemptBody); !bytes.Equal(b, y.attemptBody) {
			// GLM can't read a webp picture (Claude Desktop's browser
			// screenshot, #4732), and the session's history carries it,
			// so every turn was refused again: written here as a JPEG,
			// which it takes, and this member asked once more — from
			// then on written before the request leaves (picture.WebPRefused).
			// A picture gone as an URL is none's to write: the member
			// falls through, and the next is asked (shapeRefused)
			s.markUnfit(y.c.p.ID, picture.WebPRefused, from)
			y.try.Fail = failShape
			s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
			y.i--
			return nextTry
		}
	}
	if !y.last && (hw.failed() && shapeRefused(hw.code(), hw.errBody()) || !hw.passing && pluginShapeRefused(hw.code(), hw.header)) {
		// a request this vendor's API can't read (xAI's 422 over an
		// input item it doesn't know, #350) another's may: the next is
		// asked once, as each is, and this one doesn't rest. A plugin
		// saying so of its own refusal (pluginShapeRefused: agy-tui's
		// 400 over what agy can't be given, mayne_wong on X) is one
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failShape
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if !y.last && !hw.passing && !hw.refused && imageRefused(hw.code(), hw.errBody()) && picture.HasImage(from, y.attemptBody) {
		// the model can't take the image it was sent, and nothing
		// describes it (else it was asked again above): a 400 over
		// the image, not the request, so the next candidate, which may
		// see, is asked, and this one doesn't rest (it isn't retryable).
		// CatPaw's text-only prompt refused a Codex screenshot, and the
		// group ended there (aaron0x10 on X). Its other accounts hold
		// the same model and aren't sent it; refuseSight keeps it from
		// the next turn's new images (#756's pick)
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failSight
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		rq.cands = append(rq.cands[:y.i+1:y.i+1], notMates(rq.cands[y.i+1:], y.c)...)
		rq.busyNow = slices.DeleteFunc(rq.busyNow, func(b busyTry) bool { return b.c.p.ID == y.c.p.ID && b.c.model == y.c.model })
		if y.i < len(rq.cands)-1 {
			return nextTry
		}
		y.last = true
	}
	if !y.last && hw.failed() && failure(hw.code(), hw.errBody()) == failProxy {
		// the proxy didn't take the connection: the request never got
		// to the vendor, so this one doesn't rest, and a member that
		// goes another way (or the proxy back up) may still answer (#381)
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failProxy
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if !y.last && hw.failed() && s.offlineFailure(y.c, hw.code(), hw.errBody()) {
		// this computer has no network (usrname1833 on Discord): the
		// request never reached the vendor, so this one doesn't rest,
		// and is asked first again once the network is back
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failOffline
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	if !y.last && hw.failed() && lanUnreached(y.c, hw.code(), hw.errBody()) {
		// a Remote magpie on a LAN took no connection: the network's
		// doing, not its own, so it doesn't rest; it is passed over
		// while it can't be reached (lan_reach.go)
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	// the account's sign-in is gone, refused by Anthropic or not had
	// by Claude Code: neither a pause nor a rest brings it back
	y.signInLost = hw.failed() && failureOf(y.c, hw.code(), hw.errBody()) == failAuth
	if !y.last && y.signInLost {
		// no rest is told; it is passed over until it is signed in
		// again (provider/claude_auth.go), and the next one is asked
		if rq.other == nil {
			rq.other = &Try{Status: rq.call.Status, Error: rq.call.Error, errType: rq.call.Usage.ErrType}
		}
		y.try.Fail = failAuth
		s.trace.update(rq.tr, func(t *Route) { t.Tries[len(t.Tries)-1] = y.try })
		rq.skipped = append(rq.skipped, y.c.label()+": "+rq.call.Error)
		return nextTry
	}
	return tryOn
}

package gateway

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// beginRoute holds back candidates resting, answers a cache report, and
// starts the request's route for the Routing page.
func (rq *serveTurn) beginRoute() bool {
	s, from := rq.s, rq.from
	start, capture, metadata := rq.start, rq.capture, rq.metadata
	watched, turnedAway := rq.watched, rq.turnedAway
	subagentEffort, subagentID := rq.subagentEffort, rq.subagentID
	convID, aff, pin := rq.convID, rq.aff, rq.pin
	// of those resting, only the one back soonest is asked (#1799); the
	// whole list still finds a Codex account to spend a reset on
	rq.all = rq.cands
	rq.cands, rq.restLeft = probeLeft(rq.cands)
	rq.strictLeft, _ = probeLeft(rq.strictLeft)
	// those it left out resting only for a while magpie guessed are asked
	// next, once every one asked has failed for itself (briefLeftOf)
	rq.briefLeft = briefLeftOf(rq.restLeft)
	if claude.WantsClientCache(rq.r, from) && slices.ContainsFunc(rq.cands, func(c candidate) bool { return c.p.Account != nil && c.p.Account.Agent == "claude" }) {
		var err error
		rq.cacheReport, err = parseAnthropicRequest(rq.body, true)
		if err != nil {
			rq.call.Status, rq.call.Error = 400, err.Error()
			writeError(rq.w, from, 400, err.Error())
			turnedAway()
			return true
		}
		// Tool drops are known before a queue or slow run selection can
		// send streaming headers. Message drops wait for that selection.
		rq.cacheReport.clientCache.Fresh = true
	}
	shown := aff
	if len(rq.cands) == 1 && aff.Why != "strict" {
		shown = nil // nobody else to stay away from; strict left one alone (#1797)
	}
	rq.link = s.titlePrompts.observe(rq.r, rq.body, metadata, rq.call.Kind, start)
	turn, tools := agentTurnOf(rq.r, rq.call.Kind)
	if turn {
		capture.tools = tools
	}
	rq.tierAsked = bodyTier(from, rq.body) // the service tier the client asked for (#1784)
	rq.tr = s.trace.beginFor(rq.r, Route{turn: turn, dirOf: dirOf(from, rq.plain), tools: tools, imageTurn: drawingTurnID(metadata.Turn), imageCaller: codex.TurnKey(rq.r, rq.call.Agent), TitleLink: rq.link, Pinned: pinnedName(pin), Time: start, Agent: rq.call.Agent, Session: sessionOf(rq.r.Header), Conv: convOfBy(rq.r.Header, rq.call.Agent, rq.plain, convID), LastConvs: dshLastConvs(rq.call.Agent, rq.body), ParentSession: titleParentSession(rq.r.Header, metadata, rq.call.Kind), Kind: rq.call.Kind, For: rq.call.For, Model: rq.call.Model, Effort: requestEffort(from, rq.body), Tier: rq.tierAsked, Provider: rq.p.ID, Group: rq.group, Rule: rq.hit, Nested: rq.nested, SealedTask: rq.sealedTask, LeadAccount: rq.leadAccount, Compaction: compactionWho(rq.checkpoint), Subagent: rq.subagent, Moved: rq.moved, SubagentEffort: subagentEffort, Sub: subOf(rq.r.Header), SubagentID: subagentID, Affinity: shown, Order: rq.pl.order, Left: append(slices.Clip(rq.pl.left), rq.smallW...)})
	if watched != nil {
		watched.routeID = rq.tr.ID
	}
	return false
}

// triesBegin sets up what the tries share: the prompt card, the stream
// kept alive for the agent, and the slot a waiting request took.
func (rq *serveTurn) triesBegin() {
	s, from := rq.s, rq.from
	start, askedFor, aff, pin := rq.start, rq.askedFor, rq.aff, rq.pin
	tr := rq.tr
	// the card's text is the masked body, even where the request went
	// unmasked: masked by PromptText when it went whole (#3973)
	rq.promptRead = s.inspectPrompt(tr, from, rq.body, rq.body, rq.sentWhole)
	// the account and model asked again for a reply that fits the window
	// the prompt leaves, and how long that is (roomCap)
	rq.roomFor, rq.roomCap = "", 0
	// the key or subscription account the last try went to (#557)
	rq.providerKeyID, rq.providerKeyName, rq.providerAccount = "", "", ""
	rq.autoReset = rq.resetFirst != nil         // a Codex or Claude reset looked at, once a request
	rq.creditsAsked = map[string]bool{}         // Codex accounts asked again onto their credits, once each (creditsAgain)
	rq.emptied = map[string]map[string]bool{}   // a provider's model's accounts whose reply said nothing, this request (emptyAccounts)
	rq.regionAsked = map[string]int{}           // a provider's model refused for where the request came from, times this request (#5182)
	rq.unreachedAsked = map[string]int{}        // a way to a subscription's host that gave no reply, times this request (unreached.go)
	rq.lastCutDone, rq.freshNext = false, false // the last one left let go at FirstToken, once a request, and asked again on a new connection
	// the subscription/model pairs an account refused as a model it doesn't
	// serve, for the accounts whose own list lacks it to be asked next
	// (unlistedNext); none for a request pinned to an account, a
	// conversation sealed to one or kept strictly on one
	rq.unservedBy = map[string]bool{}
	rq.unlisted, rq.unlistedW = rq.pl.unlisted, rq.pl.unlistedW
	if pin != "" || rq.checkpoint != nil || aff.Why == "strict" {
		rq.unlisted, rq.unlistedW = nil, nil
	}
	// what the tries' held streams sent the agent ahead of a reply (#751)
	rq.kept = &keptAlive{proto: from, model: askedFor, told: start, whole: codex.WantsWhole(rq.r.Context()), clientEnd: clientEnd(rq.r.Header, start)}
	if k := handedOnOf(rq.r); k != nil && !rq.kept.whole {
		// Codex's own sign-in waited for first, with Codex kept alive
		rq.kept = k
	}
	rq.streams = streamOf(rq.body)
	rq.kept.streams = rq.streams
	rq.kept.codex = fromCodex(rq.r.Header) || codexForHost(rq.r.Header)
	if from == provider.Gemini {
		rq.streams = strings.Contains(rq.r.URL.Path, "streamGenerateContent")
	}
	rq.gaveWay = map[string]bool{} // keys and accounts that gave way, full, to one free (laneMate, waitMate)
}

// groupPatience sets how long a group's members that fail in a way that
// passes are asked again.
func (rq *serveTurn) groupPatience() {
	if rq.isGroup {
		rq.patienceFallback = rq.g.Waits()
	} else {
		// one provider asked for, not a group: its accounts busy are kept
		// for its own Patience, as long by default as a group that sets
		// none (zoecats on Discord: a relay's short 429 went straight to
		// the agent once the few same-one retries were spent)
		rq.patienceFallback = waitsOf(rq.p.Patience, singlePatience)
	}
	rq.patience = maxWaits(rq.cands, rq.patienceFallback)
	if patienceSpared(rq.r) {
		rq.patience = 0 // a classifier with another after it (askChat)
	}
	// a reply passed through whose reasoning looped before it said a word,
	// asked again (loopReasks); reasked, the times a translated one was
	// asked again in place, tries the route doesn't list (#2436)
	rq.reloops, rq.reasked = 0, 0
	// how many times this request asked each model on its account its
	// vendor said is overloaded (overloadAsks), by restID
	rq.overAsked = map[string]int{}
	rq.wantWhole = codex.WantsWhole(rq.r.Context())
}

// capTakes sets up taking a key's slot before an account's usage cap is
// checked.
func (rq *serveTurn) capTakes() {
	from := rq.from
	start, logged := rq.start, rq.logged
	rq.nearBehind = map[string]bool{} // accounts near their cap moved behind the rest once
	rq.takeKeyBeforeCap = func() error {
		if rq.r.Context().Value(keyHoldKey{}) == nil {
			return nil
		}
		hw := newHoldWriter(rq.w, false)
		hw.ctx, hw.alive, hw.streams = rq.r.Context(), rq.kept, rq.streams
		stop := hw.keepQueued()
		defer stop()
		waited, err := keySlot(rq.r.Context())
		rq.nearInKey += waited
		return err
	}
	rq.keyRefused = func(err error) bool {
		var full *keyQueueFull
		if !errors.As(err, &full) || rq.r.Context().Err() != nil {
			return false
		}
		rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = http.StatusTooManyRequests, full.Error(), "gateway_key_concurrency"
		writeKeySlotFull(rq.w, rq.r, rq.kept, from, full)
		rq.call.Millis = time.Since(start).Milliseconds()
		logged()
		return true
	}
}

// reviewSetup sets up the group's reviewer, which reads a member's answer
// before the agent has it.
func (rq *serveTurn) reviewSetup() {
	from := rq.from
	wantWhole := rq.wantWhole
	// the group's reviewer (provider.Group.Review, review.go): another
	// member's answer is held for it to read while one of its candidates
	// is left, and a turn whose answer it sent back goes to it first
	rq.reviewer, rq.reviewKey, rq.reviewTurnN, rq.reviewOpen = "", "", 0, ""
	rq.reviewAnswer, rq.reviewStalled = false, false
	if rq.isGroup && rq.g.Review != "" && !wantWhole && reviews(from) && !ownReview(rq.r) {
		rq.reviewReq = rq.ruleReq
		if rq.reviewReq == nil {
			rq.reviewReq, _ = parse(from, rq.body)
		}
		if rq.reviewReq != nil {
			key := ruleKey(rq.g, rq.r.Header, rq.reviewReq)
			turn, _, at := turnBegun(rq.reviewReq)
			open := turnOpening(rq.reviewReq, at)
			t := reviewedOf(key, turn, open, time.Now())
			if t.redo {
				rq.cands = reviewerFirst(rq.cands, 0, rq.g.Review)
			} else {
				// only a turn of work is reviewed, and a turn once: an
				// answer to a question streams as it comes. A turn of
				// many steps is checked once for a stall, its next
				// reply held whole whatever it is
				rq.reviewAnswer = turnResults(rq.reviewReq, at) >= reviewLeast && !t.answer
				rq.reviewStalled = turnRounds(rq.reviewReq, at) >= reviewStall && !t.stall
			}
			if rq.reviewAnswer || rq.reviewStalled {
				rq.reviewer, rq.reviewKey, rq.reviewTurnN, rq.reviewOpen = rq.g.Review, key, turn, open
			}
		}
	}
}

// record writes the request's route, call and usage row once its tries
// are over.
func (rq *serveTurn) record() {
	s, from := rq.s, rq.from
	start, finishCapture, link := rq.start, rq.finishCapture, rq.link
	tierAsked, tr, promptRead := rq.tierAsked, rq.tr, rq.promptRead
	if len(rq.skipped) > 0 {
		rq.call.Fallback = strings.Join(rq.skipped, "; ")
	}
	rq.call.Millis = time.Since(start).Milliseconds()
	if !rq.ended.IsZero() {
		rq.call.Millis = rq.ended.Sub(start).Milliseconds()
	}
	rq.call.Usage.ResponseID = rq.clientResponseID
	finishCapture()
	// a reply the vendor gave that is no use to its caller all the same —
	// a title request answered with no title (#743) — is in the Routing
	// and Usage views with why
	if check := codex.ReplyCheck(rq.r.Context()); check != nil && rq.call.Status < 400 && rq.call.Error == "" && !rq.call.ResponseTruncated {
		rq.call.Error = check(rq.call.ResponseBody)
	}
	replyDigest := ""
	if link != nil && isTitleKind(rq.call.Kind) && rq.call.Status < 400 && rq.call.Error == "" && !rq.call.ResponseTruncated {
		replyDigest = titleReplyDigest([]byte(rq.call.ResponseBody), codex.ReplyTitleShape(rq.r.Context()))
	}
	prompt, window := promptRead(), 0
	if prompt != nil && rq.lastTried.ID != "" {
		window = windowOf(rq.lastTried, rq.model)
	}
	tries := 0 // the request's tries, as its route lists them
	s.trace.update(tr, func(t *Route) {
		t.Done, t.Status, t.Error, t.Millis = true, rq.call.Status, rq.call.Error, rq.call.Millis
		t.CapHeld = rq.call.CapHeld
		// the id the agent reads beside the reply, so the session that
		// keeps it can be found after the fact (dsh's replays)
		t.ResponseID = rq.call.Usage.ResponseID
		tries = len(t.Tries) + rq.reasked
		if t.TitleLink != nil && isTitleKind(t.Kind) && rq.call.Status < 400 && rq.call.Error == "" && !rq.call.ResponseTruncated {
			link := *t.TitleLink
			link.Reply = replyDigest
			t.TitleLink = &link
		}
		if rq.call.To != "" {
			t.Usage = append(t.Usage, routeUsage(rq.call.Provider, rq.model, rq.providerKeyID, rq.call.Usage, rq.wentTier, rq.call.Usage.Tier)...)
		}
		t.Tokens = rq.call.Usage.Input + rq.call.Usage.Output + rq.call.Usage.CacheRead + rq.call.Usage.CacheWrite
		t.FirstReasoning, t.ReasoningHidden = rq.call.FirstReasoning, rq.call.ReasoningHidden
		t.Output, t.Reasoning, t.TTFT, t.FirstText, t.Flow = rq.call.Usage.Output, rq.call.Usage.Reasoning, rq.call.TTFT, rq.call.FirstText, rq.call.Flow
		t.Sent, t.Own, t.Retried, t.Queued = rq.sentMs, rq.ownMs, rq.retriedMs, rq.queuedMs
		t.Masking = maskingMs(rq.r.Context(), rq.ownMs)
		if prompt != nil {
			t.Prompt = prompt.calibrated(promptCounted(t.Usage), window)
		}
		if n := len(t.Tries); n > 0 && rq.call.Status < 400 {
			t.Served, t.Swapped, t.Routed = t.Tries[n-1].Served, t.Tries[n-1].Swapped, t.Tries[n-1].Routed
			t.Upstream, t.Counted = t.Tries[n-1].Upstream, t.Tries[n-1].Counted
		}
		t.Archive = rq.call.archiveName()
	})
	rq.call.Route = tr.ID
	rq.call.Masked = s.trace.maskedOf(tr)
	s.record(rq.call)
	if rq.call.To != "" {
		rec := usage.Record{RouteID: tr.ID, Time: start, Agent: rq.call.Agent, Via: rq.call.Via, Provider: rq.call.Provider, Host: rq.where, Model: rq.model,
			ProviderKeyID: rq.providerKeyID, ProviderKeyName: rq.providerKeyName, ProviderAccount: rq.providerAccount,
			Requested: rq.call.Model, Served: rq.call.Usage.Served, Wire: rq.wentAs, Upstream: rq.call.Usage.Upstream,
			Input: rq.call.Usage.Billed().Input, Output: rq.call.Usage.Billed().Output, CacheRead: rq.call.Usage.Billed().CacheRead,
			CacheWrite: rq.call.Usage.Billed().CacheWrite, CacheWrite1h: rq.call.Usage.Billed().CacheWrite1h, CacheUnknown: rq.call.Usage.Billed().CacheNotCounted(), Reasoning: rq.call.Usage.Billed().Reasoning, Credits: rq.call.Usage.Credits, Effort: rq.wentAt, Millis: rq.call.Millis, Status: rq.call.Status,
			TierAsked: tierAsked, TierSent: rq.wentTier, TierServed: rq.call.Usage.Tier,
			TTFT: rq.call.TTFT, FirstText: rq.call.FirstText, FirstReasoning: rq.call.FirstReasoning, ReasoningHidden: rq.call.ReasoningHidden, Flow: rq.call.Flow, Sent: rq.sentMs, Own: rq.ownMs, Masking: maskingMs(rq.r.Context(), rq.ownMs), Retried: rq.retriedMs, Queued: rq.queuedMs, Session: sessionOf(rq.r.Header), NativeSession: nativeSessionOf(rq.r.Header), Kind: rq.call.Kind,
			RequestID: rq.call.Usage.RequestID, ResponseID: rq.call.Usage.ResponseID, Endpoint: endpointOf(rq.r, from, rq.call.To, rq.lastTried, rq.model), Stop: rq.call.Usage.Stop, Archive: rq.call.archiveName()}
		if tries > 1 {
			// answered, or not, after a try that failed first: the ledger
			// counts it once, as the request it is (小一 on Discord)
			rec.Tries = tries
		}
		if up := upBytesOf(rq.r.Context()); up != nil {
			rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
			rec.DownBytes, rec.ImageFilesSaved, rec.ImageFiles = up.downOf(), up.saved, up.images
			rec.UpParts = upParts(prompt, up)
		}
		failedWith(&rec, rq.call.Status, rq.call.Error, rq.call.Usage.ErrType)
		withBodies(&rec, &rq.call)
		appendAdvised(rq.r, rec, rq.call.Usage)
		if rq.call.Status < 400 {
			// what its model searched with its provider's own tool
			websearch.LogNative(rq.r.Context(), rq.call.Usage.Searches, start, rq.call.Agent, rq.call.Provider, rq.where, rq.model)
		}
	}
}

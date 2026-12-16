package gateway

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/usage"
)

// begin waits for the key's slot, counts the request's bytes in its own
// context, and reads where it goes: the ChatGPT backend, or OpenAI's API
// for Codex's API key, and the provider whose settings it goes by.
func (ut *upstreamTurn) begin() bool {
	s, rest, on := ut.s, ut.rest, ut.on
	// a gateway key's turn on Codex's own sign-in waits for its key's slot
	// here, outside serve (key_slots.go); its agent gone, nothing is sent
	if _, err := keySlot(ut.r.Context()); err != nil {
		refuseKeySlot(ut.w, ut.r, handedOnOf(ut.r), provider.Responses, err)
		return true
	}
	ut.start = time.Now()
	usage.Saw(agentOf(ut.r))
	// Codex's own turns come here from the mux, not through serve: the
	// row written below sums this call's tries in its own context (#4456)
	ut.r = ut.r.WithContext(s.countBytes(ut.r.Context()))
	ut.w0, ut.body0 = ut.w, ut.body // as they came, for the fallbacks (codexFallBack)
	// Claude's blocks magpie gave Codex (claudeseal) are Claude's alone:
	// to OpenAI each item is its summary, as before magpie carried them
	ut.body = claude.WithoutSeals(ut.body)
	ut.base = provider.CodexBase
	if codex.APIKey(ut.r.Header) && rest != "/models" {
		ut.base = codex.APIBase
	}
	ut.configured = on
	if ut.configured == nil && ut.base == provider.CodexBase && ut.r.Method == http.MethodPost {
		ut.configured, _ = provider.Find("codex")
	}
	ut.retryInPlace = ut.configured == nil || !ut.configured.RetryInPlaceOff
	return false
}

// held answers a turn on an account ChatGPT limited till a time it named,
// or a model resting after an overload, from the fallbacks or with the
// hold, without asking it again.
func (ut *upstreamTurn) held() bool {
	s, rest, on := ut.s, ut.rest, ut.on
	start, w0, body0 := ut.start, ut.w0, ut.body0
	// the account ChatGPT limited till a time it named is not asked again
	// before it: Codex's retries are answered here (codexHolds)
	if ut.r.Method == http.MethodPost && (rest == "/responses" || rest == "/responses/compact") {
		ut.holdKey = codex.HoldKey(ut.base, on)
		h, ok := codexHeld(ut.holdKey, start)
		if !ok && rest == "/responses" && ut.base == provider.CodexBase && on == nil {
			// the model the backend said is overloaded, past the turn's
			// retries, rests on the one account (noteCodexOverload)
			h, ok = codexHeld(codex.OverKey(ut.holdKey, modelOf(body0)), start)
		}
		if ok {
			if rest == "/responses" && ut.base == provider.CodexBase && on == nil && s.codexFallsBack(ut.r, body0) {
				// Codex's own sign-in held, and somewhere for the turn to
				// go on to: the fallbacks answer, as they did the refusal
				// that held it, not Codex handed that refusal again while
				// it lasts (riverleaf88 on X: the turn after went on to
				// the group no more, nor did the auto-review)
				s.codexFallBack(w0, ut.r, body0, &keptAlive{proto: provider.Responses, told: start, streams: streamOf(body0)})
				return true
			}
			s.writeCodexHeld(ut.w, ut.r, h, ut.base, on, modelOf(ut.body), start)
			return true
		}
	}
	return false
}

// fitBody fits the body to the ChatGPT backend: a replayed web search
// declared, calls by names it refuses renamed, citations without offsets
// left out and the service tiers it takes; and makes the URL it goes to.
func (ut *upstreamTurn) fitBody() {
	rest := ut.rest
	if ut.r.Method == http.MethodPost && rest == "/responses" && ut.base == provider.CodexBase {
		// a replayed web search the request doesn't declare the tool for
		// is refused by the ChatGPT backend (#1270), as on an account's
		ut.body = providercodex.DeclareSearch(ut.body, strings.EqualFold(ut.r.Header.Get("X-OpenAI-Internal-Codex-Responses-Lite"), "true"))
	}
	if ut.r.Method == http.MethodPost && ut.base == provider.CodexBase {
		// a call in the history by a name the backend refuses (another
		// provider's model wrote it) turned every turn and compaction
		// away, as on an account's (provider.CodexToolNames, wing3556)
		ut.body = providercodex.ToolNames(ut.body)
		// and a citation without the offsets the backend's schema wants,
		// another vendor's Responses reply's (Volcengine Ark's
		// url_citation) as Codex stored it, turned them away alike
		// (#4921)
		ut.body = withoutOffsetlessCitations(ut.body)
		// a client-written service_tier the ChatGPT backend refuses (such
		// as "flex", an OpenAI API billing tier) would 400 every turn of
		// the thread (#7793); keep only the tiers the backend takes,
		// matching provider.codexBody on /v1/responses
		ut.body = codexTierTakenOut(ut.body)
	}
	ut.u = ut.base + rest
	if ut.r.URL.RawQuery != "" {
		ut.u += "?" + ut.r.URL.RawQuery
	}
}

// overloadRest decides whether an overload of the backend is asked again,
// as it is for a turn on Codex's own sign-in, and sets how the overload
// the turn ends on rests the model.
func (ut *upstreamTurn) overloadRest() {
	rest, on := ut.rest, ut.on
	body0 := ut.body0
	// Codex's turn on its own sign-in, the one account it has, with
	// nobody else to ask (codexAccounts): an overload of the backend's —
	// a busy status, or server_is_overloaded on a stream that has said
	// nothing yet (#1418), which Codex doesn't ask again for — is asked
	// again of it, as the accounts loop asks its last account, the same
	// bytes with the same sign-in, and then of the subscription's
	// fallbacks (夜松云 on Discord). One its vendor said is overloaded
	// past those retries rests the model on the account (restOver), and
	// the turns after it are answered from that rest (#9333)
	ut.overload = ut.r.Method == http.MethodPost && rest == "/responses" && ut.base == provider.CodexBase && on == nil
	overRested := false
	// restOver rests the model after an overload the turn ends on, once
	ut.restOver = func(status int, header http.Header, msg []byte) {
		if ut.overload && !overRested && vendorOverloaded(status, msg) {
			overRested = true
			noteCodexOverload(ut.holdKey, modelOf(body0), status, header, msg)
		}
	}
}

// triesBegin starts what the tries share: whether the turn streams, the
// keepalive Codex is sent while it waits, where a try's time goes, the
// reply's first tokens, and the session's metadata and kind.
func (ut *upstreamTurn) triesBegin() {
	start := ut.start
	ut.streams = streamOf(ut.body)
	ut.kept = &keptAlive{proto: provider.Responses, told: start, streams: ut.streams}
	// where the try now going spent its time (TryNet): the request goes
	// out through magpie's own client, as a routed try's does, so the
	// Routing page says whose time a slow turn was here too
	ut.nt = &netTrace{}
	ut.first = firstToken{start: start} // the reply's first tokens (#196), counted as ms are
	ut.metadata = requestSessionMetadata(ut.r.Header, ut.body)
	ut.kind = requestCallKind(ut.r.Header, ut.metadata)
}

// callEnd sets how a request that is no turn ends, its failure in the
// request log and the usage, and notes its masking with no route of its
// own.
func (ut *upstreamTurn) callEnd() {
	s, rest, on := ut.s, ut.rest, ut.on
	start, kind := ut.start, ut.kind
	// Non-turn endpoints have no live route or token sniffer, but a failure
	// still belongs in Usage Requests and Recent calls (#7547).
	ut.end = func(status int, msg string, tokens, out int) {
		if status < 400 {
			return
		}
		call := Call{Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(ut.body),
			Provider: "openai", Agent: callerOf(ut.r).agent, Kind: kind, Status: status,
			Millis: time.Since(start).Milliseconds(), Error: msg, headers: headerLogOf(ut.r.Context())}
		s.record(call)
		servedProvider, servedAccount := codex.Served(ut.base, ut.r.Header, on)
		rec := usage.Record{Time: start, Agent: call.Agent, Provider: servedProvider, Host: provider.HostOf(ut.base),
			ProviderAccount: servedAccount, Model: call.Model, Requested: call.Model, Millis: call.Millis,
			Masking: maskingMs(ut.r.Context(), 0), Status: status, Session: sessionOf(ut.r.Header), NativeSession: nativeSessionOf(ut.r.Header),
			Kind: kind, Endpoint: ut.r.URL.Path}
		failedWith(&rec, status, msg, provider.ErrorType(ut.refusal))
		if ut.res != nil {
			rec.RequestID = requestID(ut.res.Header)
		}
		if up := upBytesOf(ut.r.Context()); up != nil {
			rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
			rec.DownBytes = up.downOf()
		}
		appendUsage(ut.r, rec)
	}
	if rest != "/responses" {
		// no route of its own (a compaction, a memory): recorded alone
		noteMasked(ut.r, "chat", ut.maskedHits, sentOf(ut.maskedHits, ut.body), 0, "openai", modelOf(ut.body))
		noteRulesAlone(ut.r, ut.maskedHits)
	}
}

// beginRoute starts a turn's route in the Routing view, its prompt card
// and its live row, and sets how the turn ends there: its last try's
// timing, usage and reply.
func (ut *upstreamTurn) beginRoute() {
	s, rest, on := ut.s, ut.rest, ut.on
	start, sentWhole, kept := ut.start, ut.sentWhole, ut.kept
	metadata, kind := ut.metadata, ut.kind
	if rest == "/responses" {
		imageProvider := ""
		if !codex.APIKey(ut.r.Header) {
			imageProvider = "codex"
		}
		who := "Codex's own sign-in"
		if ut.base == codex.APIBase {
			who = "Codex's API key"
		}
		model := modelOf(ut.body)
		kept.model = model // only a turn is kept alive (overload)
		ut.effort = requestEffort(provider.Responses, ut.body)
		// the service tier the body goes out at, on the route and on each
		// of its tries as the accounts loop's tries say it, so the Routing
		// page's row tells a /fast turn (priority) apart (Anotiaww on X)
		tier := bodyTier(provider.Responses, ut.body)
		seat := Weighed{ID: "codex", Provider: "openai", Name: "OpenAI", Icon: "openai", Who: who, Kind: "account", Agent: "codex", Model: model}
		// whose sign-in it is, for the Routing page to find the account's
		// card on the Usage page by: what is left of it
		if p, ok := codex.RelayedAccount(ut.base, ut.r.Header, on); ok {
			seat.User = p.Account.User
		}
		link := s.titlePrompts.observe(ut.r, ut.body, metadata, kind, start)
		ut.captureTitle = link != nil && isTitleKind(kind)
		turn, scan := agentTurnOf(ut.r, kind)
		ut.tools = scan
		// the window Codex holds the conversation to, not models.dev's
		// for the id, which is OpenAI's API's (netube on Discord: 922K
		// on Routing for a Codex Plus account's 272K), known as the turn
		// goes out (livePrompt)
		user := ""
		if on != nil && on.Account != nil {
			user = on.Account.User
		}
		window := cmp.Or(provider.CodexWindow(user, model), catalog.ContextOf(model))
		ut.tr = s.trace.beginFor(ut.r, Route{turn: turn, window: window, dirOf: dirOf(provider.Responses, ut.body), tools: ut.tools, imageTurn: drawingTurnID(metadata.Turn), imageCaller: codex.TurnKey(ut.r, callerOf(ut.r).agent), imageProvider: imageProvider, TitleLink: link, Time: start, Agent: callerOf(ut.r).agent, Session: sessionOf(ut.r.Header), Conv: convOf(ut.r.Header, callerOf(ut.r).agent, ut.body, ut.body), ParentSession: titleParentSession(ut.r.Header, metadata, kind), Kind: kind, Model: model, Effort: ut.effort, Tier: tier, Provider: "openai", Subagent: codex.SubagentPickOf(ut.r),
			Order: []Weighed{seat}, Tries: []Try{{ID: seat.ID, Model: model, Effort: ut.effort, Tier: tier, Start: start}}})
		noteChecked(ut.r, sentWhole, ut.maskedHits)
		if m := noteMasked(ut.r, "chat", ut.maskedHits, sentOf(ut.maskedHits, ut.body), ut.tr.ID, "openai", model); m != nil {
			s.trace.update(ut.tr, func(t *Route) { t.Masked = m })
		}
		ut.first.onFirst = s.trace.firstContent(ut.tr)
		ut.live = liveBegin(inflightOf(ut.r.Context()), model, provider.Responses)
		ut.live.routed("openai", model)
		promptRead := s.inspectPrompt(ut.tr, provider.Responses, ut.body, ut.body, sentWhole)
		ut.end = func(status int, msg string, tokens, out int) {
			ms := time.Since(start).Milliseconds()
			ttft, text := ut.first.ms()
			replyDigest := ""
			if ut.captureTitle && status < 400 && msg == "" && !ut.titleReply.truncated {
				replyDigest = titleReplyDigest(ut.titleReply.buf.Bytes(), nil)
			}
			prompt := promptRead() // outside the trace's lock, which reading it takes
			ut.sentPrompt = prompt
			s.trace.update(ut.tr, func(t *Route) {
				// what masking took: magpie's own time isn't split here
				t.Masking = maskingMs(ut.r.Context(), 0)
				// the last try: the turn asked again for an overload has one each
				try := &t.Tries[len(t.Tries)-1]
				try.Done, try.Status, try.Millis, try.Error = true, status, time.Since(try.Start).Milliseconds(), msg
				// the try's first token from its own Start, as its timing's
				// first byte is: a turn asked again for an overload began
				// after the request did
				before := try.Start.Sub(start).Milliseconds()
				fromTry := func(ms int64) int64 {
					if ms <= 0 {
						return 0 // none came
					}
					return max(ms-before, 1)
				}
				try.TTFT, try.FirstText = fromTry(ttft), fromTry(text)
				// its first reasoning, or when it went to the vendor if the
				// stream didn't show it being written (reasonedFrom)
				sentAt := ut.nt.sentAt(try.Start)
				try.FirstReasoning = ut.first.reasonedFrom(try.Start, sentAt, ut.uu.Reasoning)
				try.Net = ut.nt.timing(try.Start, 0)
				t.ReasoningHidden = ut.first.hidesReasoning(provider.Responses, ut.uu.Reasoning)
				try.ReasoningHidden = t.ReasoningHidden
				t.Done, t.Status, t.Error, t.Millis, t.Tokens = true, status, msg, ms, tokens
				if t.TitleLink != nil && isTitleKind(kind) && status < 400 && msg == "" && !ut.titleReply.truncated {
					link := *t.TitleLink
					link.Reply = replyDigest
					t.TitleLink = &link
				}
				t.Output, t.Reasoning, t.TTFT, t.FirstText = out, ut.uu.Reasoning, ttft, text
				t.FirstReasoning = ut.first.reasonedFrom(start, sentAt, ut.uu.Reasoning)
				flow := ut.first.flowFor(ut.uu.Reasoning)
				t.Flow, try.Flow = flow, flow
				// what the reply said it ran at; the ChatGPT backend's
				// "auto"/"default" tell nothing (servedTierAt)
				try.TierServed = servedTierAt(provider.HostOf(ut.base), ut.uu.Tier)
				t.Usage = routeUsage("openai", model, "", ut.uu, try.Tier, try.TierServed)
				if prompt != nil {
					t.Prompt = prompt.calibrated(promptCounted(t.Usage), window)
				}
				try.Served, try.Swapped = ut.served, swapped(model, ut.served)
				t.Served, t.Swapped = try.Served, try.Swapped
			})
		}
	}
}

// retrySetup sets up how a try that failed is told and asked again: to
// Codex before any reply, as a try handed on in the trace and the usage,
// and after a pause that keeps Codex waiting.
func (ut *upstreamTurn) retrySetup() {
	s, on := ut.s, ut.on
	start, streams, kept, kind := ut.start, ut.streams, ut.kept, ut.kind
	ut.sent = len(ut.body) // the bytes that went, compressed (provider.CodexCompressed)
	ut.began = start       // when the try now going began
	// failWith tells Codex of a failure before any reply: as the stream's
	// error once it was sent the stream's headers while it waited
	ut.failWith = func(status int, msg string) {
		if kept.sent {
			streamError(ut.w, provider.Responses, kept.model, status, msg)
			return
		}
		writeError(ut.w, provider.Responses, status, msg)
	}
	// handOn notes a try that failed for an overload, which the turn goes
	// on from, after wait: in the trace, and as a row handed on, as the
	// accounts loop notes one
	ut.handOn = func(status int, msg string, wait time.Duration) {
		s.trace.update(ut.tr, func(t *Route) {
			try := &t.Tries[len(t.Tries)-1]
			try.Done, try.Status, try.Error, try.Fail = true, status, msg, failOther
			try.Millis, try.Again = time.Since(try.Start).Milliseconds(), wait.Milliseconds()
			try.Net = ut.nt.timing(try.Start, 0)
		})
		servedProvider, servedAccount := codex.Served(ut.base, ut.r.Header, on)
		rec := usage.Record{RouteID: ut.tr.ID, Time: ut.began, Agent: callerOf(ut.r).agent, Provider: servedProvider, Host: provider.HostOf(ut.base),
			ProviderAccount: servedAccount, Model: modelOf(ut.body), Requested: modelOf(ut.body), Effort: ut.effort,
			Millis: time.Since(ut.began).Milliseconds(), Status: status, Session: sessionOf(ut.r.Header), NativeSession: nativeSessionOf(ut.r.Header),
			Kind: kind, Endpoint: ut.r.URL.Path, HandedOn: true,
			TierAsked: bodyTier(provider.Responses, ut.body), TierSent: bodyTier(provider.Responses, ut.body)}
		failedWith(&rec, status, msg, "")
		appendUsage(ut.r, rec)
		ut.tried = append(ut.tried, fmt.Sprintf("openai: %d %s", status, msg))
	}
	// handOut is handOn for a try the account was out for (codexAccountOut),
	// the trace saying why as a routed try's does
	ut.handOut = func(status int, msg string, body []byte) {
		ut.handOn(status, msg, 0)
		s.trace.update(ut.tr, func(t *Route) { t.Tries[len(t.Tries)-1].Fail = failure(status, body) })
	}
	// askAgain pauses wait, Codex kept alive meanwhile, for the turn to be
	// asked again; false when Codex went away in it
	ut.askAgain = func(status int, msg string, wait time.Duration) bool {
		ut.handOn(status, msg, wait)
		ut.busyAgain++
		if !pauseAlive(ut.r.Context(), ut.w, kept, streams, start, wait, nil) {
			s.trace.update(ut.tr, func(t *Route) { t.Tries[len(t.Tries)-1].Gone = true })
			ut.end(status, msg, 0, 0)
			return false
		}
		ut.began, ut.nt = time.Now(), &netTrace{}
		s.trace.update(ut.tr, func(t *Route) {
			again := t.Tries[0]
			t.Tries = append(t.Tries, Try{ID: again.ID, Model: again.Model, Effort: again.Effort, Tier: again.Tier, Start: ut.began})
		})
		ut.first, ut.titleReply = firstToken{start: start, onFirst: s.trace.firstContent(ut.tr)}, capturedBody{}
		return true
	}
}

// resetFirst spends a reset the account spends by itself before it goes
// on its credits, its week used up.
func (ut *upstreamTurn) resetFirst() {
	s, rest, on := ut.s, ut.rest, ut.on
	if rest == "/responses" && ut.base != codex.APIBase {
		// the account goes on its credits, its week used up: a reset it
		// spends by itself when the week runs out goes first
		// (resetBeforeCredits)
		if who, out, ok := s.resetBeforeCreditsOn(ut.r.Context(), on); ok {
			ut.autoReset = true
			s.trace.update(ut.tr, func(t *Route) { t.Tries[len(t.Tries)-1].Reset = &AutoReset{Who: who, Text: out.Text()} })
			ut.resetNote = "openai (" + who + "): used one of its resets by itself before its credits (" + out.Text() + ")"
		}
	}
}

// ask sends the turn, signed as the account when it is one of magpie's,
// and asks again at once what may pass: a connection dropped unanswered,
// a refusal its credits or a reset answer, a large request ChatGPT closed
// on, an overload, an item it can't read.
func (ut *upstreamTurn) ask() bool {
	s, rest, on := ut.s, ut.rest, ut.on
	retryInPlace, overload := ut.retryInPlace, ut.overload
	failWith, askAgain := ut.failWith, ut.askAgain
	for tries := 0; ; tries++ {
		// a request asked again within the try (a reset spent, a
		// dropped one, an item taken out) is its Before
		var asking, asked, wrote atomic.Int64
		traced := httptrace.WithClientTrace(ut.attempt, ut.nt.hooks(&asking, &asked, &wrote))
		// through the model's own proxy, when the user gave it one
		ctx := provider.ViaSignedInFor(traced, "codex", modelOf(ut.body))
		if on != nil {
			ctx = on.Via(provider.WithModel(traced, on.ID, modelOf(ut.body)))
		}
		req, err := http.NewRequestWithContext(ctx, ut.r.Method, ut.u, bytes.NewReader(ut.body))
		if err != nil {
			failWith(502, err.Error())
			ut.end(502, err.Error(), 0, 0)
			return true
		}
		copyHeaders(req.Header, ut.r.Header)
		if on != nil {
			// the account's own token and id in place of the sign-in's;
			// what Codex said it takes back stays as it said it
			accept := req.Header.Values("Accept")
			if err := on.Sign(ctx, req, provider.Responses, ut.body); err != nil {
				msg := codex.Who("", on) + ": " + err.Error()
				writeError(ut.w, provider.Responses, 502, msg)
				ut.end(502, msg, 0, 0)
				return true
			}
			// a sign-in its vendor revoked isn't sent again (#1793)
			if why, ok := provider.RevokedSignIn(on.Account, req); ok {
				writeError(ut.w, provider.Responses, 401, why)
				ut.end(401, why, 0, 0)
				return true
			}
			req.Header.Del("Accept")
			for _, v := range accept {
				req.Header.Add("Accept", v)
			}
			// what holds for the sign-in's account alone stays with
			// the sign-in, as in codex.Header: its plan's allowance
			// used up, its turn's routing, its workspace residency
			for _, k := range []string{"x-openai-codex-luna-reserve", "x-codex-turn-state", "x-openai-account-routing-override"} {
				req.Header.Del(k)
			}
		}
		if rest == "/responses" && ut.base == provider.CodexBase {
			// the model and tier the turn goes at, which magpie may
			// have changed from Codex's (codexTiered,
			// codexTierTakenOut), as Codex says them
			providercodex.RoutingHint(req.Header, ut.body)
		}
		// the cookies the account's replies set (backend/codex/cookies.go)
		cookieAcct := ""
		if acct, ok := codex.RelayedAccount(ut.base, ut.r.Header, on); ok {
			cookieAcct = codex.TurnAccount(acct, req.Header)
		}
		codex.SendCookies(req, cookieAcct)
		// left to the transport, the reply comes back plain for the usage in it
		req.Header.Del("Accept-Encoding")
		// a turn to ChatGPT goes zstd-compressed again, as Codex sent it
		// before magpie read it (ylorn on X); an API key's goes plain
		ut.sent = provider.CodexCompressed(req, ut.body)
		// counted for the request's ledger row, as forwardOnce's are (#4456)
		sentUp(ut.r.Context(), ut.sent, len(ut.body))
		ut.res, err = s.client.Do(req)
		ut.res = gotDown(ut.r.Context(), ut.res)
		if err == nil {
			codex.HeardCookies(cookieAcct, req, ut.res)
		}
		if err != nil {
			msg := "OpenAI: " + err.Error()
			if retryInPlace && overload && ut.busyAgain < lastRetries && codex.DroppedUnanswered(ut.r.Context(), err) {
				// the connection closed with nothing of a reply (a
				// proxy's or ChatGPT's front's "EOF" on a fresh
				// connection, which Go doesn't send again by itself):
				// asked again after a moment on a new one, as the
				// accounts loop asks its last account again after the
				// same 502 (aetrox333 on Discord: gpt-6-luna failed
				// in 43ms every time, auto/gpt-6-luna never)
				if !askAgain(502, msg, retryPause<<ut.busyAgain) {
					return true
				}
				continue
			}
			if rest == "/responses" {
				msg = codex.Unreached(modelOf(ut.body), err)
			}
			failWith(502, msg)
			ut.end(502, msg, 0, 0)
			return true
		}
		if on != nil {
			// one of magpie's accounts: a revoked sign-in shows on its
			// row, to sign in again (#1793)
			noteSignIn(ctx, on.Account, req, ut.res)
		}
		if rest == "/responses" && ut.res.StatusCode == http.StatusTooManyRequests {
			if acct, ok := codex.RelayedAccount(ut.base, ut.r.Header, on); ok {
				// what the refusal says of the account's credits, for
				// asking again on them below (codex.HeardCredits)
				codex.HeardCredits(acct, ut.res.Header)
			}
		}
		if !ut.creditsAsked && rest == "/responses" && ut.base != codex.APIBase && ut.res.StatusCode == http.StatusTooManyRequests && relayOnCredits(on) {
			// the account holds credits and was refused as out of its
			// allowance: ChatGPT may turn away the turn that uses the
			// window up before it spends them, and answers the next
			// on them (Zhenzhen on Discord). Asked again at once,
			// before a reset is looked at, rather than the turn ended
			ut.creditsAsked = true
			msg, _ := io.ReadAll(io.LimitReader(ut.res.Body, 1<<20))
			ut.res.Body.Close()
			ut.res.Body = io.NopCloser(bytes.NewReader(msg))
			if failure(ut.res.StatusCode, msg) == failQuota {
				s.trace.update(ut.tr, func(t *Route) { t.Tries[len(t.Tries)-1].Credits = true })
				continue
			}
		}
		if !ut.autoReset && rest == "/responses" && ut.base != codex.APIBase && ut.res.StatusCode == http.StatusTooManyRequests {
			// the account is out of its allowance: one it lets spend its
			// resets by itself, its week used up, spends one and is asked
			// again — nobody else is there to ask
			ut.autoReset = true
			msg, _ := io.ReadAll(io.LimitReader(ut.res.Body, 1<<20))
			ut.res.Body.Close()
			ut.res.Body = io.NopCloser(bytes.NewReader(msg))
			if failure(ut.res.StatusCode, msg) == failQuota {
				if who, out, ok := s.autoResetSignedIn(ut.r.Context()); ok {
					s.trace.update(ut.tr, func(t *Route) { t.Tries[len(t.Tries)-1].Reset = &AutoReset{Who: who, Text: out.Text()} })
					ut.resetNote = "openai (" + who + "): used one of its resets by itself (" + out.Text() + ")"
					continue
				}
			}
		}
		if retryInPlace && rest == "/responses" && ut.base != codex.APIBase && codex.EdgeMayDrop(ut.res.StatusCode, ut.sent) && ut.resets < lastRetries {
			// ChatGPT closed the connection before answering a large
			// request, which often passes (#1628), or its front couldn't
			// retry one that large (#2034): asked again after a moment,
			// as the accounts loop asks its last one again
			head, _ := io.ReadAll(io.LimitReader(ut.res.Body, 4<<10))
			ut.res.Body.Close()
			ut.res.Body = io.NopCloser(bytes.NewReader(head))
			if codex.EdgeSaidDrop(ut.res.StatusCode, head) {
				wait := retryPause << ut.resets
				ut.resets++
				select {
				case <-time.After(wait):
					continue
				case <-ut.r.Context().Done():
				}
			}
		}
		if retryInPlace && overload && ut.busyAgain < lastRetries && ut.res.StatusCode >= 400 {
			// the backend too busy for the turn, said as its status
			msg, _ := io.ReadAll(io.LimitReader(ut.res.Body, 1<<20))
			ut.res.Body.Close()
			ut.res.Body = io.NopCloser(bytes.NewReader(msg))
			if codexBusy(ut.res.StatusCode, msg) {
				if wait, ok := passing(ut.res.StatusCode, ut.res.Header, msg, ut.busyAgain); ok {
					if !askAgain(ut.res.StatusCode, provider.APIError(msg, ut.res.Status), wait) {
						return true
					}
					continue
				}
			}
		}
		if rest != "/responses" || tries >= 3 || (ut.res.StatusCode != 400 && ut.res.StatusCode != 404) {
			break
		}
		// an item OpenAI can't take — sealed by another account, or
		// another vendor's that it looks up and doesn't have — is taken
		// out and the rest asked again, rather than the conversation
		// stuck on it for good
		msg, _ := io.ReadAll(io.LimitReader(ut.res.Body, 1<<20))
		ut.res.Body.Close()
		ut.res.Body = io.NopCloser(bytes.NewReader(msg))
		b, ok := withoutUnreadable(ut.body, msg)
		if !ok {
			break
		}
		ut.body = b
	}
	return false
}

// heard keeps what the reply tells of the account it went out on, its
// usage windows and its image row, and reads a web page or a closed
// connection as the failure it stands for.
func (ut *upstreamTurn) heard() {
	rest, on := ut.rest, ut.on
	if rest == "/images/generations" || rest == "/images/edits" {
		if acct, ok := codex.RelayedAccount(ut.base, ut.r.Header, on); ok {
			// Codex's own drawing, relayed: the image window its reply
			// tells is the account's image row (#6412)
			heardCodexImage(acct, ut.res.Header)
		}
	}
	if rest == "/responses" {
		if acct, ok := codex.RelayedAccount(ut.base, ut.r.Header, on); ok {
			// the windows the reply tells of the account it went out on
			// are kept as its usage, and a full one has it read again at
			// once, as a turn served through magpie's accounts has: with
			// Codex's sign-in the only account, every turn comes this way,
			// and the Codex app was moved off a used-up account only at
			// the next look, minutes on, Send greyed until it was
			// restarted (unsplashz on Discord)
			heardCodexLimits(ut.r.Context(), acct, ut.res)
			ut.relayedAcct = acct.Account.User
		}
		// a web page or nothing at all, served 200, is the 502 it stands
		// for (#1012)
		ut.res = notAnAPIReply(ut.res, "OpenAI: ")
		if ut.base != codex.APIBase {
			// still closed on after that: Codex is told what may help,
			// at the 503 it asks again for (#1628)
			ut.res = codex.Dropped(ut.res, ut.sent)
		}
	}
}

// refused answers a refusal: Codex's API key turned away, an account held
// till it is back, an overload or an account out of its allowance handed
// to the fallbacks, a failure with nothing said of it.
func (ut *upstreamTurn) refused() bool {
	s, rest, on := ut.s, ut.rest, ut.on
	start, w0, body0, overload := ut.start, ut.w0, ut.body0, ut.overload
	restOver, kept, failWith := ut.restOver, ut.kept, ut.failWith
	handOn, handOut := ut.handOn, ut.handOut
	if ut.base == codex.APIBase && ut.res.StatusCode == http.StatusUnauthorized {
		// Codex signed in with an API key OpenAI refuses — often one a
		// relay issued, left in ~/.codex/auth.json — and one of Codex's own
		// models was picked, which goes out with Codex's own sign-in
		msg, _ := io.ReadAll(io.LimitReader(ut.res.Body, 1<<20))
		ut.refusal = msg
		writeError(ut.w, provider.Responses, ut.res.StatusCode, codex.KeyRefused(msg))
		if ut.tr != nil {
			s.record(Call{Route: routeOf(ut.tr), Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(ut.body),
				Provider: "openai", Agent: callerOf(ut.r).agent, Status: ut.res.StatusCode,
				Millis: time.Since(start).Milliseconds(), Error: ut.res.Status, headers: headerLogOf(ut.r.Context())})
		}
		said := ut.res.Status
		if ut.tr == nil {
			said = provider.APIError(msg, ut.res.Status)
		}
		ut.end(ut.res.StatusCode, said, 0, 0)
		return true
	}
	if (rest == "/responses" || rest == "/responses/compact") && ut.res.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(ut.res.Body, 1<<20))
		ut.refusal = msg
		ut.res.Body = io.NopCloser(bytes.NewReader(msg))
		// its credits and resets looked at above, a 429 that names
		// when the account is back holds it till then (codexHolds)
		// (the most the user set a limit rests it: its account's, or
		// the Codex subscription's for Codex's own sign-in, #1421)
		var most time.Duration
		if ut.configured != nil {
			most = ut.configured.LimitRestMost()
		}
		noteCodexHold(ut.holdKey, ut.res.StatusCode, ut.res.Header, msg, relayOnCredits(on), most)
		if codexBusy(ut.res.StatusCode, msg) {
			restOver(ut.res.StatusCode, ut.res.Header, msg)
		}
		if overload && codexBusy(ut.res.StatusCode, msg) && s.codexFallsBack(ut.r, ut.body) {
			// still too busy once asked again: the fallbacks answer
			said := provider.APIError(msg, ut.res.Status)
			handOn(ut.res.StatusCode, said, 0)
			ut.end(ut.res.StatusCode, said, 0, 0)
			s.codexFallBack(w0, ut.r, body0, kept)
			return true
		}
		if overload && codexAccountOut(ut.res.StatusCode, msg) && s.codexFallsBack(ut.r, ut.body) {
			// the account out of its allowance (its credits and resets
			// looked at above): the fallbacks answer, as they do for a
			// turn through magpie's accounts, rather than Codex handed
			// the refusal (adorable_piglet on Discord)
			said := provider.APIError(msg, ut.res.Status)
			handOut(ut.res.StatusCode, said, msg)
			ut.end(ut.res.StatusCode, said, 0, 0)
			s.codexFallBack(w0, ut.r, body0, kept)
			return true
		}
		if said, ok := codexSaidNothing(rest, modelOf(ut.body), codex.Who(ut.base, on), ut.res, msg); ok {
			// a failure with nothing said of it, which Codex shows as
			// "Unknown error" alone (#409), or a web page Codex shows
			// as its markup: said where the turn, or the compaction
			// (outrageous_piglet on Discord), went
			failWith(ut.res.StatusCode, said)
			if ut.tr != nil {
				s.record(Call{Route: routeOf(ut.tr), Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(ut.body),
					Provider: "openai", Agent: callerOf(ut.r).agent, Kind: callKind(ut.r.Header), Status: ut.res.StatusCode,
					Millis: time.Since(start).Milliseconds(), Error: said, headers: headerLogOf(ut.r.Context())})
			}
			ut.end(ut.res.StatusCode, said, 0, 0)
			return true
		}
	}
	return false
}

// passReply passes the reply on to Codex as it comes, held back while the
// turn may still be asked again, its usage, first tokens and tool calls
// read on the way.
func (ut *upstreamTurn) passReply() {
	s, rest := ut.s, ut.rest
	overload, streams, kept := ut.overload, ut.streams, ut.kept
	// a stream that may still be asked again, or whose Codex has the
	// stream's headers already, goes through a holdWriter: the frames
	// before a reply held, its reasoning and text let through as they
	// come, an error before them held for the turn to be asked again
	out := ut.w
	ut.hw = nil
	if overload && streams && (ut.busyAgain < lastRetries || kept.sent || s.codexFallsBack(ut.r, ut.body)) {
		ut.hw = newHoldWriter(ut.w, true)
		ut.hw.alive, ut.hw.streams, ut.hw.ctx, ut.hw.stop = kept, true, ut.r.Context(), ut.cancel
		// reasoning goes to Codex at once, as it always went
		ut.hw.thinkingShown = true
		out = ut.hw
	}
	for k, vs := range ut.res.Header {
		if !codex.HopHeader(k) {
			out.Header()[k] = vs
		}
	}
	if ut.hw != nil && ut.res.StatusCode < 400 && ut.res.Header.Get("Content-Type") == "" {
		// the ChatGPT backend streams without saying so: held as the
		// stream it is
		out.Header().Set("Content-Type", "text/event-stream")
	}
	codex.ModelsEtag(out.Header())
	out.WriteHeader(ut.res.StatusCode)
	stopWatch := func() {}
	if ut.hw != nil {
		stopWatch = ut.hw.watch()
	}
	if rest == "/responses" {
		ct := ut.res.Header.Get("Content-Type")
		if ct == "" && streams { // the ChatGPT backend streams without saying so
			ct = "text/event-stream"
		}
		ut.sniff = newSniffer(provider.Responses, ct)
	}
	f, _ := out.(http.Flusher)
	buf := make([]byte, 32<<10)
	ut.refusal = nil
	ut.readErr, ut.writeErr, ut.passed = nil, nil, 0
	for {
		n, err := ut.res.Body.Read(buf)
		if err != nil && err != io.EOF {
			ut.readErr = err
		}
		if n > 0 {
			if ut.captureTitle {
				ut.titleReply.add(buf[:n])
			}
			if ut.sniff != nil {
				ut.sniff.write(buf[:n])
				ut.first.see(buf[:n])
				ut.tools.add(buf[:n])
			}
			if ut.res.StatusCode >= 400 && len(ut.refusal) < 8<<10 {
				ut.refusal = append(ut.refusal, buf[:n]...)
			}
			m, werr := out.Write(buf[:n])
			ut.passed += int64(m)
			ut.live.observe(buf[:m])
			if werr != nil {
				ut.writeErr = werr
				break
			}
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			break
		}
	}
	stopWatch()
}

// record writes the turn's call and usage row once its reply has ended,
// saying how it ended: refused, Codex gone, a failure said on the stream,
// the stream cut.
func (ut *upstreamTurn) record() {
	s, on := ut.s, ut.on
	start, body0, overload := ut.start, ut.body0, ut.overload
	restOver, kind := ut.restOver, ut.kind
	call := Call{Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(ut.body),
		Provider: "openai", Agent: callerOf(ut.r).agent, Kind: kind, Status: ut.res.StatusCode,
		Millis: time.Since(start).Milliseconds(), Fallback: ut.resetNote, headers: headerLogOf(ut.r.Context())}
	if len(ut.tried) > 0 {
		// the overloads it was asked again for, before the one that answered
		call.Fallback = strings.Join(append(ut.tried, call.Fallback), "; ")
		call.Fallback = strings.TrimSuffix(call.Fallback, "; ")
	}
	call.TTFT, call.FirstText = ut.first.ms()
	ut.uu.Add(ut.sniff.usage())
	call.FirstReasoning = ut.first.reasonedFrom(start, ut.nt.sentAt(ut.began), ut.uu.Reasoning)
	call.ReasoningHidden = ut.first.hidesReasoning(provider.Responses, ut.uu.Reasoning)
	ut.uu.Tier = servedTierAt(provider.HostOf(ut.base), ut.uu.Tier)
	call.Flow = ut.first.flowFor(ut.uu.Reasoning)
	call.Usage, ut.served = ut.uu, ut.uu.Served
	errType := ""
	if ut.res.StatusCode >= 400 {
		// its words, the status in front when it said none: the log and
		// the Routing view show why, not just that
		call.Error = provider.APIError(ut.refusal, ut.res.Status)
		errType = provider.ErrorType(ut.refusal)
		if ut.relayedAcct != "" && failure(ut.res.StatusCode, ut.refusal) == failQuota {
			// the account it went out on refused the turn as out of its
			// allowance: read again now, so magpie takes the turns over
			// (codex.out) and the Codex app is told without a restart
			codexMayBeUsedUp(ut.relayedAcct)
		}
	} else if ut.r.Context().Err() != nil && !ut.sniff.whole() {
		// Codex went away mid-reply (Esc, a closed window): nobody
		// failed, and the row says it was canceled, as a routed turn's
		// does, not a clean 200 (#4866)
		call.Status, call.Error = canceled(ut.r.Context())
	} else if ut.sniff.failed != "" {
		// the backend's response.failed (or error event) under a 200:
		// what it said, as serve tells a routed reply's (#4866)
		call.Error, errType = ut.sniff.failed, ut.uu.ErrType
		restOver(replyread.StreamStatus(ut.sniff.failed), ut.res.Header, []byte(ut.sniff.failed))
	} else if said := codexStreamCut(ut.res, ut.sniff, ut.began, ut.r.Context()); said != "" {
		// the stream's bytes stopped mid-reply, no failure said and no
		// last event reached: the client still there hears it as the
		// stream's failure, not a bare EOF to puzzle over, and the row
		// says why instead of a clean 200 with no usage (#3377)
		call.Status, call.Error = http.StatusBadGateway, said
		// after a blank line, so a line the cut left half written can't
		// take the events streamError writes into its data (#2446, #2580)
		ut.w.Write([]byte("\n\n"))
		streamError(ut.w, provider.Responses, call.Model, call.Status, said)
	}
	if overload && call.Status < 400 && call.Error == "" {
		// answered: an overload after this is a new spell (restOverload)
		codexOverloadAnswered(ut.holdKey, modelOf(body0))
	}
	if line := codexEndedEarly(ut.res, ut.sniff, call.Model, callerOf(ut.r).agent, ut.began, ut.passed, ut.readErr, ut.writeErr, ut.r.Context()); line != "" {
		log.Print(line)
	}
	ut.live.finish(call.Status >= 400, ut.uu.Output)
	ut.end(call.Status, call.Error, ut.uu.Input+ut.uu.Output+ut.uu.CacheRead+ut.uu.CacheWrite, ut.uu.Output)
	call.Route = ut.tr.ID
	call.Masked = s.trace.maskedOf(ut.tr)
	s.record(call)
	servedProvider, servedAccount := codex.Served(ut.base, ut.r.Header, on)
	rec := usage.Record{RouteID: ut.tr.ID, Time: start, Agent: call.Agent,
		Provider: servedProvider, Host: provider.HostOf(ut.base), ProviderAccount: servedAccount, Model: call.Model,
		Requested: call.Model, Served: ut.served,
		Input: ut.uu.Input, Output: ut.uu.Output, CacheRead: ut.uu.CacheRead, CacheWrite: ut.uu.CacheWrite,
		Reasoning: ut.uu.Reasoning, Effort: ut.effort, Millis: call.Millis, Masking: maskingMs(ut.r.Context(), 0),
		// Codex's own sign-in: the request goes as Codex sent it
		TierAsked: bodyTier(provider.Responses, ut.body), TierSent: bodyTier(provider.Responses, ut.body), TierServed: ut.uu.Tier, TTFT: call.TTFT, FirstText: call.FirstText, FirstReasoning: call.FirstReasoning, ReasoningHidden: call.ReasoningHidden, Flow: call.Flow, Status: call.Status, Session: sessionOf(ut.r.Header), NativeSession: nativeSessionOf(ut.r.Header), Kind: call.Kind,
		RequestID: requestID(ut.res.Header), ResponseID: ut.uu.ResponseID, Endpoint: ut.r.URL.Path}
	failedWith(&rec, call.Status, call.Error, errType)
	if up := upBytesOf(ut.r.Context()); up != nil {
		rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
		rec.DownBytes = up.downOf()
		rec.UpParts = upParts(ut.sentPrompt, up)
	}
	appendUsage(ut.r, rec)
}

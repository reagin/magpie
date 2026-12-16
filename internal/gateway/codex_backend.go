package gateway

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/usage"
)

func (s *Server) codexBackend(w http.ResponseWriter, r *http.Request) {
	// Responses over a WebSocket, Codex's own way to its provider: each
	// turn is served as its POST is (responses_ws.go), and Codex sends
	// only a turn's new input after the reply it follows (#4058)
	if wire.WantsSocket(r) {
		if strings.TrimPrefix(r.URL.Path, codex.Path) == "/responses" && s.serveResponsesSocket(w, r) {
			return
		}
		http.Error(w, "magpie serves a WebSocket on "+codex.Path+"/responses alone", http.StatusUpgradeRequired)
		return
	}
	// the pool's accounts and their model lists say they are this Codex, or
	// newer: the backend serves a model only to a client that knows it
	provider.SawCodexClient(r.Header)
	rest := strings.TrimPrefix(r.URL.Path, codex.Path)
	// a turn of Codex's own is read to codexBodyLimit, one for a magpie
	// model held to the limit of every other route once it is named
	body, ok := s.readRequestBody(w, r, provider.Responses, s.codexLimitOf())
	if !ok {
		return
	}
	var err error
	switch {
	case r.Method == http.MethodGet && rest == "/models":
		s.codexModels(w, r)
		return
	case r.Method == http.MethodPost && (rest == "/images/generations" || rest == "/images/edits") && s.codexDrawsOnPool(w, r, rest, body):
		return
	case r.Method == http.MethodPost && rest == codex.AlphaSearchPath:
		// web.run on a magpie model is searched where the model is
		// served, never relayed on Codex's own sign-in; one of Codex's
		// own models goes through magpie's accounts when its turns do
		// (codexAccounts), else on as it came
		model := modelOf(body)
		if !strings.Contains(model, "/") {
			id, ok := codexAccounts(r, model)
			if !ok {
				break
			}
			body = codex.WithModel(body, id)
		}
		s.alphaSearchBody(w, r, body)
		return
	case r.Method == http.MethodPost && (rest == "/responses" || rest == "/responses/compact"):
		var model string
		body, model, err = requestModel(body)
		if err != nil {
			writeError(w, provider.Responses, 400, err.Error())
			return
		}
		// the route that shows it while it is held before routing names
		// it, as handle's and gemini's do (Jason on Discord: a held Codex
		// turn showed as no model, "magpie · 0 on")
		noteAsked(r.Context(), model)
		// normalize Codex's "fast" word before the configured tier override,
		// as /v1/responses does (handle.go)
		body = fastTier(body)
		// the service tier set for Codex, in place of the one it asked
		body = codexTiered(r, body, model)
		body = keyTiered(r, body, model)
		// a turn of the conversation's own: the model its side calls may
		// follow (codexFollowTo)
		meta := requestSessionMetadata(r.Header, body)
		kind := requestCallKind(r.Header, meta)
		// a subagent resume_agent brought back on its lead's model goes
		// back on the one it was spawned with (codexResumeTo)
		if to := s.codexResumeTo(r, agentOf(r), kind, model, meta); to != "" {
			body, model = codex.WithModel(body, to), to
		}
		s.codexLeads.saw(r, kind, model)
		// a thread's title, where Settings sends it (#705) — the request
		// still on Codex's own model, through its sign-in, when it says
		// nothing of them
		if rest == "/responses" {
			session := func() string { return s.codexSideSession(r, body) }
			if to := codexTitlesTo(r.Header, body, false, session); to != "" {
				s.codexTitle(w, r, body, to)
				return
			}
			if to := codexDescriptionsTo(r.Header, body, false, session); to != "" {
				s.codexDescription(w, r, body, to)
				return
			}
			if to := codexSummariesTo(r.Header, body, false, session); to != "" {
				s.codexSummary(w, r, body, to)
				return
			}
			if to := codexCommitsTo(r.Header, body, false, session); to != "" {
				s.codexCommit(w, r, body, to)
				return
			}
			if to := codexPredictionsTo(r.Header, body, false, session); to != "" {
				s.codexPrediction(w, r, body, to)
				return
			}
			// the app's prompt suggestions on the model set for them
			// (codexSuggestionsTo), the model asked kept for the trace
			if to := codexSuggestionsTo(r, agentOf(r), kind, model); to != "" {
				r = codex.WithSuggestionsAsked(r, model)
				body, model = codex.WithModel(body, to), to
			}
			// a subagent on one of Codex's own models, put on the model
			// set for Codex's subagents, a ChatGPT account's in magpie;
			// the request on the model asked for when it can't be, the
			// trace saying why (codexUpstreamOn, serve). With none set,
			// it stays on the model it was named. Set to the lead's model,
			// a subagent asking for any model goes on the lead's, one of
			// Codex's own through its sign-in too (codexSubagentPick)
			if !strings.Contains(model, "/") || provider.CodexSubagentModel() == providercodex.SubagentLead {
				pick := s.codexSubagentPick(r, agentOf(r), kind, model, body, true)
				r = codex.WithSubagentPick(r, pick)
				if pick.Moved() {
					body, model = codex.WithModel(body, pick.To), pick.To
				}
			}
			// spawn_agent names every model a subagent may be put on,
			// not only Codex's first five (Gearclickist on Discord)
			body = spawnAgentModels(r, body, model, true)
		}
		// one of Codex's own models the user disabled (#1867) is refused
		// here, never relayed to the ChatGPT backend; a magpie model is
		// refused by serve
		if !strings.Contains(model, "/") {
			if msg, off := codexNativeOff(model); off {
				writeError(w, provider.Responses, http.StatusForbidden, msg)
				return
			}
		}
		// The namespace owns the route even if a model is not in the catalog.
		// Unknown providers/groups must fail locally, never fall through to OpenAI.
		if strings.Contains(model, "/") {
			w.Header().Set("X-Models-Etag", codexcat.WithTag(codex.CachedListEtag(r), codex.ListTag()))
			r = r.WithContext(context.WithValue(r.Context(), codex.CatalogReply{}, true))
			most := s.bodyLimitOf()
			native := s.nativeCompactionFor(model)
			// a summary magpie asks for a thread over the limit (one of
			// inline images, #7938) goes with its images as a note and
			// long tool outputs clipped, when that brings it under: Codex
			// is told to compact, and the compaction was refused the same
			if int64(len(body)) > most && rest == "/responses" && !native {
				body = codex.SummaryUnder(body, most)
			}
			if int64(len(body)) > most {
				writeError(w, provider.Responses, http.StatusRequestEntityTooLarge, overLimit(most).Error()+
					"; this limit is for a magpie model, and one of Codex's own models takes up to "+sizeWord(s.codexLimitOf()))
				return
			}
			if rest == "/responses/compact" {
				writeError(w, provider.Responses, 400, "/responses/compact is not supported for Magpie models; use a compaction_trigger on /responses")
				return
			}
			if kind == "guardian" || codex.IsMemoryKind(kind) {
				// an auto-review or a memory call, at an effort the
				// model takes (codexSideEffort)
				body = codexSideEffort(body, model)
			}
			// a sealed subagent task goes to a ChatGPT account the model
			// or group has, or is turned away (serve, sealedReader)
			// a provider set to compact natively is asked Codex's own
			// compaction, and its sealed item goes back as it came (#1099)
			body, compact := codexInputAs(body, true, native)
			if compact {
				// a compaction magpie makes goes on the model set for it
				if to := codexCompactTo(r, model, native, s.nativeCompactionFor); to != "" {
					body = codex.WithModel(body, to)
				}
				s.codexCompact(w, r, body)
				return
			}
			s.serveAgent(w, r, provider.Responses, body)
			return
		}
		// the ChatGPT backend checks every item id as OpenAI does
		body = plainItemIDs(codex.BoundCallIDs(codex.CallItemIDs(body)))
		if rest == "/responses/compact" {
			// Codex compacts a thread before its first turn back on one of
			// its own models; the thread's reasoning from another vendor
			// goes, as it does from a turn: with its text in it, the
			// backend refuses the whole compaction over "input[n].content:
			// array too long", and Codex shows it as the turn's error
			// (jue on Discord). A summary magpie made goes as its text.
			body, _ = codexInput(body, false)
			// a compaction another provider sealed: the sign-in can't
			// read it, and nothing here can compact it but its writer
			if cp, foreign := foreignToSignin(body); foreign {
				writeError(w, provider.Responses, 400, checkpointError(model, cp))
				return
			}
			// a key held to some accounts (#905) may not spend the sign-in
			// compaction still relays on: refused as its turns are (#967),
			// with nothing asked of OpenAI — and refused when the sign-in
			// can't be shown to be the key's, switched off or gone
			on := compactOn(r, model)
			// a seal only its writer reads (#1099, #2271): a compact
			// carrying one magpie recorded the writer of is judged here —
			// the writer on in magpie answers it signed as the writer, a
			// gone writer is refused with the reason — not relayed to be
			// refused there (#2727)
			writer, gone, _ := sealedCompact(r, model, body)
			if writer != nil {
				on = writer
			}
			// the key's accounts are asked of the account the compact
			// goes to: the writer when it answers it, not the sign-in
			if who, held := compactSigninHeld(r, model, on); held {
				msg := compactHeldError(who, model)
				if writer != nil {
					msg = sealedCompactHeldError(who, model, writer)
				}
				writeError(w, provider.Responses, 403, msg)
				return
			}
			if gone != "" {
				writeError(w, provider.Responses, 400, gone)
				return
			}
			if on != nil {
				// signed as another account, the compact is held at that
				// account's usage cap as its turns are in serve: relayed
				// past serve, a conversation's compactions went on
				// spending a capped account to 100% (yalifesign on X)
				if msg, back, held := s.compactCapped(r.Context(), on, model, body, writer != nil); held {
					if d := time.Until(back); d > 0 {
						w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
					}
					writeError(w, provider.Responses, 429, msg)
					return
				}
				s.codexUpstreamOn(w, r, rest, body, on)
				return
			}
			break // preserve native compaction's existing passthrough
		}
		id, ok := codexAccounts(r, model)
		if !ok {
			id, ok = codexSealedFor(r, model, body)
		}
		if ok {
			// the codex/ in it is magpie's, not Codex's: Codex asked its
			// own model bare (codex.ProviderPicked)
			r = codex.ProviderPicked(r)
			// through magpie's accounts, Codex's compaction is the codex
			// provider's to decide as a magpie model's is: sealed natively
			// only with its native compaction on, as only the account that
			// sealed it can read it; off, magpie's summary, which any of
			// them reads (#2582, #2642: one of Codex's own models compacted
			// natively whatever the setting, and the conversation was held
			// to that account)
			body, compact := codexInputAs(codex.WithModel(body, id), true, s.nativeCompactionFor(id))
			if compact {
				s.codexCompact(w, r, body)
				return
			}
			s.serveAgent(w, r, provider.Responses, body)
			return
		}
		// a turn on Codex's own sign-in that masking would change goes
		// to the model the user set for that, as written, as one through
		// magpie's accounts does in serve (maskRouteFor)
		if to := codexMaskRoute(r, rest, body); to != "" {
			body, compact := codexInputAs(codex.WithModel(body, to), true, s.nativeCompactionFor(to))
			if compact {
				s.codexCompact(w, r, body)
				return
			}
			s.serveAgent(w, r, provider.Responses, body)
			return
		}
		body, _ = codexInput(body, false)
		// a compaction another provider sealed (Copilot's, native) is
		// never relayed to the sign-in, which can't read it: a call
		// beside the conversation goes without it, a turn is refused
		// with why, as one routed is (#1099; echo_ts: every auto-review
		// on codex-auto-review answered 400 invalid_encrypted_content)
		if cp, foreign := foreignToSignin(body); foreign {
			if !compactionAside(kind, model) {
				writeError(w, provider.Responses, 400, checkpointError(model, cp))
				return
			}
			if b, ok := withoutCompaction(body); ok {
				body = b
			}
		}
		if r.Header.Get(AccountHeader) != "" {
			// relayed as it came, it would go to Codex's own sign-in only
			writeError(w, provider.Responses, 400, AccountHeader+" names one of magpie's Codex accounts, and Codex isn't signed in to ChatGPT here with any on in magpie")
			return
		}
	}
	if r.Method == http.MethodPost && rest == "/responses" {
		withGatewaySession(w, r)
		var recorded, hooked func()
		w, recorded = recordConversation(w, r, provider.Responses, body)
		defer recorded()
		// and the tool loop it may be stuck in spends that sign-in's
		// allowance as it would a magpie model's
		var stopped bool
		if body, stopped = s.toolLoopGuard(w, r, provider.Responses, body); stopped {
			return
		}
		// Codex's own sign-in: the request hooks, not the middleware
		w, body, hooked = gatewayHooks(w, r, provider.Responses, body)
		defer hooked()
	}
	s.codexUpstream(w, r, rest, body)
}

// codexUpstream relays a request as it came, the sign-in included, to where
// Codex would have sent it.
// relayOnCredits says whether the account a turn is relayed on — on, or
// Codex's own sign-in when on is nil — goes on past its allowance on its
// credits, as its last reading says, and is let spend them (onCredits).
func relayOnCredits(on *provider.Provider) bool {
	if on != nil {
		return candidate{p: *on}.onCredits()
	}
	who, ok := provider.CodexSignedIn()
	if !ok {
		return false
	}
	a := allowances("codex")[who]
	return a.OnCredits() && provider.CodexCredits(who)
}

func (s *Server) codexUpstream(w http.ResponseWriter, r *http.Request, rest string, body []byte) {
	s.codexUpstreamOn(w, r, rest, body, nil)
}

// codexUpstreamOn is codexUpstream signed by the account on instead of
// Codex's own sign-in, when on isn't nil (compactOn).
func (s *Server) codexUpstreamOn(w http.ResponseWriter, r *http.Request, rest string, body []byte, on *provider.Provider) {
	// a gateway key's turn on Codex's own sign-in waits for its key's slot
	// here, outside serve (key_slots.go); its agent gone, nothing is sent
	if _, err := keySlot(r.Context()); err != nil {
		refuseKeySlot(w, r, handedOnOf(r), provider.Responses, err)
		return
	}
	start := time.Now()
	usage.Saw(agentOf(r))
	// Codex's own turns come here from the mux, not through serve: the
	// row written below sums this call's tries in its own context (#4456)
	r = r.WithContext(s.countBytes(r.Context()))
	w0, body0 := w, body // as they came, for the fallbacks (codexFallBack)
	// Claude's blocks magpie gave Codex (claudeseal) are Claude's alone:
	// to OpenAI each item is its summary, as before magpie carried them
	body = claude.WithoutSeals(body)
	base := provider.CodexBase
	if codex.APIKey(r.Header) && rest != "/models" {
		base = codex.APIBase
	}
	configured := on
	if configured == nil && base == provider.CodexBase && r.Method == http.MethodPost {
		configured, _ = provider.Find("codex")
	}
	retryInPlace := configured == nil || !configured.RetryInPlaceOff
	// the account ChatGPT limited till a time it named is not asked again
	// before it: Codex's retries are answered here (codexHolds)
	holdKey := ""
	if r.Method == http.MethodPost && (rest == "/responses" || rest == "/responses/compact") {
		holdKey = codex.HoldKey(base, on)
		h, ok := codexHeld(holdKey, start)
		if !ok && rest == "/responses" && base == provider.CodexBase && on == nil {
			// the model the backend said is overloaded, past the turn's
			// retries, rests on the one account (noteCodexOverload)
			h, ok = codexHeld(codex.OverKey(holdKey, modelOf(body0)), start)
		}
		if ok {
			if rest == "/responses" && base == provider.CodexBase && on == nil && s.codexFallsBack(r, body0) {
				// Codex's own sign-in held, and somewhere for the turn to
				// go on to: the fallbacks answer, as they did the refusal
				// that held it, not Codex handed that refusal again while
				// it lasts (riverleaf88 on X: the turn after went on to
				// the group no more, nor did the auto-review)
				s.codexFallBack(w0, r, body0, &keptAlive{proto: provider.Responses, told: start, streams: streamOf(body0)})
				return
			}
			s.writeCodexHeld(w, r, h, base, on, modelOf(body), start)
			return
		}
	}
	var maskedHits maskHits
	// the ChatGPT sign-in the user set to go unmasked, and its fallbacks
	// (codexFallBack masks for its own route), gets the turn as written
	// (isee1_1 on Discord); Codex's own API key is no account of magpie's
	sentWhole := base == provider.CodexBase && codexRouteUnmasked(on)
	if r.Method == http.MethodPost && !sentWhole {
		var unmask func()
		var err error
		to := provider.Provider{ID: "codex"} // the ChatGPT backend
		if on != nil {
			to = *on
		}
		w, body, unmask, maskedHits, err = redactedHits(maskedFor(r.Context(), to, "", false, nil), w, body)
		defer unmask()
		if err != nil {
			writeError(w, provider.Responses, maskStatus(err), err.Error())
			return
		}
	}
	if r.Method == http.MethodPost && rest == "/responses" && base == provider.CodexBase {
		// a replayed web search the request doesn't declare the tool for
		// is refused by the ChatGPT backend (#1270), as on an account's
		body = providercodex.DeclareSearch(body, strings.EqualFold(r.Header.Get("X-OpenAI-Internal-Codex-Responses-Lite"), "true"))
	}
	if r.Method == http.MethodPost && base == provider.CodexBase {
		// a call in the history by a name the backend refuses (another
		// provider's model wrote it) turned every turn and compaction
		// away, as on an account's (provider.CodexToolNames, wing3556)
		body = providercodex.ToolNames(body)
		// and a citation without the offsets the backend's schema wants,
		// another vendor's Responses reply's (Volcengine Ark's
		// url_citation) as Codex stored it, turned them away alike
		// (#4921)
		body = withoutOffsetlessCitations(body)
		// a client-written service_tier the ChatGPT backend refuses (such
		// as "flex", an OpenAI API billing tier) would 400 every turn of
		// the thread (#7793); keep only the tiers the backend takes,
		// matching provider.codexBody on /v1/responses
		body = codexTierTakenOut(body)
	}
	u := base + rest
	if r.URL.RawQuery != "" {
		u += "?" + r.URL.RawQuery
	}
	// Codex's turn on its own sign-in, the one account it has, with
	// nobody else to ask (codexAccounts): an overload of the backend's —
	// a busy status, or server_is_overloaded on a stream that has said
	// nothing yet (#1418), which Codex doesn't ask again for — is asked
	// again of it, as the accounts loop asks its last account, the same
	// bytes with the same sign-in, and then of the subscription's
	// fallbacks (夜松云 on Discord). One its vendor said is overloaded
	// past those retries rests the model on the account (restOver), and
	// the turns after it are answered from that rest (#9333)
	overload := r.Method == http.MethodPost && rest == "/responses" && base == provider.CodexBase && on == nil
	overRested := false
	// restOver rests the model after an overload the turn ends on, once
	restOver := func(status int, header http.Header, msg []byte) {
		if overload && !overRested && vendorOverloaded(status, msg) {
			overRested = true
			noteCodexOverload(holdKey, modelOf(body0), status, header, msg)
		}
	}
	streams := streamOf(body)
	kept := &keptAlive{proto: provider.Responses, told: start, streams: streams}
	busyAgain := 0     // times the turn was asked again for an overload
	var tried []string // what each of those said, for the request log
	// a turn goes in the Routing view's live trace as the others do, to
	// the one it can go to: Codex's own sign-in, or its key
	var tr *Route
	// where the try now going spent its time (TryNet): the request goes
	// out through magpie's own client, as a routed try's does, so the
	// Routing page says whose time a slow turn was here too
	nt := &netTrace{}
	first := firstToken{start: start} // the reply's first tokens (#196), counted as ms are
	served := ""                      // the model the reply says answered
	var uu ir.Usage
	metadata := requestSessionMetadata(r.Header, body)
	kind := requestCallKind(r.Header, metadata)
	var titleReply capturedBody // bounded; ordinary streams incur no copy
	captureTitle := false
	effort := "" // the reasoning Codex asked for, which goes on as it is
	var res *http.Response
	var refusal []byte // what OpenAI said, of a request it turned away
	// Non-turn endpoints have no live route or token sniffer, but a failure
	// still belongs in Usage Requests and Recent calls (#7547).
	end := func(status int, msg string, tokens, out int) {
		if status < 400 {
			return
		}
		call := Call{Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
			Provider: "openai", Agent: callerOf(r).agent, Kind: kind, Status: status,
			Millis: time.Since(start).Milliseconds(), Error: msg, headers: headerLogOf(r.Context())}
		s.record(call)
		servedProvider, servedAccount := codex.Served(base, r.Header, on)
		rec := usage.Record{Time: start, Agent: call.Agent, Provider: servedProvider, Host: provider.HostOf(base),
			ProviderAccount: servedAccount, Model: call.Model, Requested: call.Model, Millis: call.Millis,
			Masking: maskingMs(r.Context(), 0), Status: status, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header),
			Kind: kind, Endpoint: r.URL.Path}
		failedWith(&rec, status, msg, provider.ErrorType(refusal))
		if res != nil {
			rec.RequestID = requestID(res.Header)
		}
		if up := upBytesOf(r.Context()); up != nil {
			rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
			rec.DownBytes = up.downOf()
		}
		appendUsage(r, rec)
	}
	var sentPrompt *Prompt // what the body was made of, read at end (upParts)
	var tools *toolScan    // whether the reply calls a tool, for a turn's end
	var live *liveRow      // the reply counted as it reaches Codex (live.go)
	if rest != "/responses" {
		// no route of its own (a compaction, a memory): recorded alone
		noteMasked(r, "chat", maskedHits, sentOf(maskedHits, body), 0, "openai", modelOf(body))
		noteRulesAlone(r, maskedHits)
	}
	if rest == "/responses" {
		imageProvider := ""
		if !codex.APIKey(r.Header) {
			imageProvider = "codex"
		}
		who := "Codex's own sign-in"
		if base == codex.APIBase {
			who = "Codex's API key"
		}
		model := modelOf(body)
		kept.model = model // only a turn is kept alive (overload)
		effort = requestEffort(provider.Responses, body)
		// the service tier the body goes out at, on the route and on each
		// of its tries as the accounts loop's tries say it, so the Routing
		// page's row tells a /fast turn (priority) apart (Anotiaww on X)
		tier := bodyTier(provider.Responses, body)
		seat := Weighed{ID: "codex", Provider: "openai", Name: "OpenAI", Icon: "openai", Who: who, Kind: "account", Agent: "codex", Model: model}
		// whose sign-in it is, for the Routing page to find the account's
		// card on the Usage page by: what is left of it
		if p, ok := codex.RelayedAccount(base, r.Header, on); ok {
			seat.User = p.Account.User
		}
		link := s.titlePrompts.observe(r, body, metadata, kind, start)
		captureTitle = link != nil && isTitleKind(kind)
		turn, scan := agentTurnOf(r, kind)
		tools = scan
		// the window Codex holds the conversation to, not models.dev's
		// for the id, which is OpenAI's API's (netube on Discord: 922K
		// on Routing for a Codex Plus account's 272K), known as the turn
		// goes out (livePrompt)
		user := ""
		if on != nil && on.Account != nil {
			user = on.Account.User
		}
		window := cmp.Or(provider.CodexWindow(user, model), catalog.ContextOf(model))
		tr = s.trace.beginFor(r, Route{turn: turn, window: window, dirOf: dirOf(provider.Responses, body), tools: tools, imageTurn: drawingTurnID(metadata.Turn), imageCaller: codex.TurnKey(r, callerOf(r).agent), imageProvider: imageProvider, TitleLink: link, Time: start, Agent: callerOf(r).agent, Session: sessionOf(r.Header), Conv: convOf(r.Header, callerOf(r).agent, body, body), ParentSession: titleParentSession(r.Header, metadata, kind), Kind: kind, Model: model, Effort: effort, Tier: tier, Provider: "openai", Subagent: codex.SubagentPickOf(r),
			Order: []Weighed{seat}, Tries: []Try{{ID: seat.ID, Model: model, Effort: effort, Tier: tier, Start: start}}})
		noteChecked(r, sentWhole, maskedHits)
		if m := noteMasked(r, "chat", maskedHits, sentOf(maskedHits, body), tr.ID, "openai", model); m != nil {
			s.trace.update(tr, func(t *Route) { t.Masked = m })
		}
		first.onFirst = s.trace.firstContent(tr)
		live = liveBegin(inflightOf(r.Context()), model, provider.Responses)
		live.routed("openai", model)
		promptRead := s.inspectPrompt(tr, provider.Responses, body, body, sentWhole)
		end = func(status int, msg string, tokens, out int) {
			ms := time.Since(start).Milliseconds()
			ttft, text := first.ms()
			replyDigest := ""
			if captureTitle && status < 400 && msg == "" && !titleReply.truncated {
				replyDigest = titleReplyDigest(titleReply.buf.Bytes(), nil)
			}
			prompt := promptRead() // outside the trace's lock, which reading it takes
			sentPrompt = prompt
			s.trace.update(tr, func(t *Route) {
				// what masking took: magpie's own time isn't split here
				t.Masking = maskingMs(r.Context(), 0)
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
				sentAt := nt.sentAt(try.Start)
				try.FirstReasoning = first.reasonedFrom(try.Start, sentAt, uu.Reasoning)
				try.Net = nt.timing(try.Start, 0)
				t.ReasoningHidden = first.hidesReasoning(provider.Responses, uu.Reasoning)
				try.ReasoningHidden = t.ReasoningHidden
				t.Done, t.Status, t.Error, t.Millis, t.Tokens = true, status, msg, ms, tokens
				if t.TitleLink != nil && isTitleKind(kind) && status < 400 && msg == "" && !titleReply.truncated {
					link := *t.TitleLink
					link.Reply = replyDigest
					t.TitleLink = &link
				}
				t.Output, t.Reasoning, t.TTFT, t.FirstText = out, uu.Reasoning, ttft, text
				t.FirstReasoning = first.reasonedFrom(start, sentAt, uu.Reasoning)
				flow := first.flowFor(uu.Reasoning)
				t.Flow, try.Flow = flow, flow
				// what the reply said it ran at; the ChatGPT backend's
				// "auto"/"default" tell nothing (servedTierAt)
				try.TierServed = servedTierAt(provider.HostOf(base), uu.Tier)
				t.Usage = routeUsage("openai", model, "", uu, try.Tier, try.TierServed)
				if prompt != nil {
					t.Prompt = prompt.calibrated(promptCounted(t.Usage), window)
				}
				try.Served, try.Swapped = served, swapped(model, served)
				t.Served, t.Swapped = try.Served, try.Swapped
			})
		}
	}
	autoReset := false    // a Codex reset looked at, once
	creditsAsked := false // asked again onto the account's credits, once (relayOnCredits)
	resetNote := ""       // what spending it did, for the request log
	resets := 0           // times a large request ChatGPT closed on was asked again (#1628)
	sent := len(body)     // the bytes that went, compressed (provider.CodexCompressed)
	began := start        // when the try now going began
	// failWith tells Codex of a failure before any reply: as the stream's
	// error once it was sent the stream's headers while it waited
	failWith := func(status int, msg string) {
		if kept.sent {
			streamError(w, provider.Responses, kept.model, status, msg)
			return
		}
		writeError(w, provider.Responses, status, msg)
	}
	// handOn notes a try that failed for an overload, which the turn goes
	// on from, after wait: in the trace, and as a row handed on, as the
	// accounts loop notes one
	handOn := func(status int, msg string, wait time.Duration) {
		s.trace.update(tr, func(t *Route) {
			try := &t.Tries[len(t.Tries)-1]
			try.Done, try.Status, try.Error, try.Fail = true, status, msg, failOther
			try.Millis, try.Again = time.Since(try.Start).Milliseconds(), wait.Milliseconds()
			try.Net = nt.timing(try.Start, 0)
		})
		servedProvider, servedAccount := codex.Served(base, r.Header, on)
		rec := usage.Record{RouteID: tr.ID, Time: began, Agent: callerOf(r).agent, Provider: servedProvider, Host: provider.HostOf(base),
			ProviderAccount: servedAccount, Model: modelOf(body), Requested: modelOf(body), Effort: effort,
			Millis: time.Since(began).Milliseconds(), Status: status, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header),
			Kind: kind, Endpoint: r.URL.Path, HandedOn: true,
			TierAsked: bodyTier(provider.Responses, body), TierSent: bodyTier(provider.Responses, body)}
		failedWith(&rec, status, msg, "")
		appendUsage(r, rec)
		tried = append(tried, fmt.Sprintf("openai: %d %s", status, msg))
	}
	// handOut is handOn for a try the account was out for (codexAccountOut),
	// the trace saying why as a routed try's does
	handOut := func(status int, msg string, body []byte) {
		handOn(status, msg, 0)
		s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Fail = failure(status, body) })
	}
	// askAgain pauses wait, Codex kept alive meanwhile, for the turn to be
	// asked again; false when Codex went away in it
	askAgain := func(status int, msg string, wait time.Duration) bool {
		handOn(status, msg, wait)
		busyAgain++
		if !pauseAlive(r.Context(), w, kept, streams, start, wait, nil) {
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Gone = true })
			end(status, msg, 0, 0)
			return false
		}
		began, nt = time.Now(), &netTrace{}
		s.trace.update(tr, func(t *Route) {
			again := t.Tries[0]
			t.Tries = append(t.Tries, Try{ID: again.ID, Model: again.Model, Effort: again.Effort, Tier: again.Tier, Start: began})
		})
		first, titleReply = firstToken{start: start, onFirst: s.trace.firstContent(tr)}, capturedBody{}
		return true
	}
	var sniff *usageSniffer
	// how the last try's reply ended, for the log of one that ended early
	// (codexEndedEarly): the read of OpenAI's that failed, the write to
	// the client that did, and the bytes it was passed
	var readErr, writeErr error
	var passed int64
	relayedAcct := "" // magpie's ChatGPT account the turn went out on, if any
	if rest == "/responses" && base != codex.APIBase {
		// the account goes on its credits, its week used up: a reset it
		// spends by itself when the week runs out goes first
		// (resetBeforeCredits)
		if who, out, ok := s.resetBeforeCreditsOn(r.Context(), on); ok {
			autoReset = true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Reset = &AutoReset{Who: who, Text: out.Text()} })
			resetNote = "openai (" + who + "): used one of its resets by itself before its credits (" + out.Text() + ")"
		}
	}
	for {
		// the try's own, which a stream that failed before its reply ends
		// (holdWriter.stop)
		attempt, cancel := context.WithCancel(r.Context())
		defer cancel()
		for tries := 0; ; tries++ {
			// a request asked again within the try (a reset spent, a
			// dropped one, an item taken out) is its Before
			var asking, asked, wrote atomic.Int64
			traced := httptrace.WithClientTrace(attempt, nt.hooks(&asking, &asked, &wrote))
			// through the model's own proxy, when the user gave it one
			ctx := provider.ViaSignedInFor(traced, "codex", modelOf(body))
			if on != nil {
				ctx = on.Via(provider.WithModel(traced, on.ID, modelOf(body)))
			}
			req, err := http.NewRequestWithContext(ctx, r.Method, u, bytes.NewReader(body))
			if err != nil {
				failWith(502, err.Error())
				end(502, err.Error(), 0, 0)
				return
			}
			copyHeaders(req.Header, r.Header)
			if on != nil {
				// the account's own token and id in place of the sign-in's;
				// what Codex said it takes back stays as it said it
				accept := req.Header.Values("Accept")
				if err := on.Sign(ctx, req, provider.Responses, body); err != nil {
					msg := codex.Who("", on) + ": " + err.Error()
					writeError(w, provider.Responses, 502, msg)
					end(502, msg, 0, 0)
					return
				}
				// a sign-in its vendor revoked isn't sent again (#1793)
				if why, ok := provider.RevokedSignIn(on.Account, req); ok {
					writeError(w, provider.Responses, 401, why)
					end(401, why, 0, 0)
					return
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
			if rest == "/responses" && base == provider.CodexBase {
				// the model and tier the turn goes at, which magpie may
				// have changed from Codex's (codexTiered,
				// codexTierTakenOut), as Codex says them
				providercodex.RoutingHint(req.Header, body)
			}
			// the cookies the account's replies set (backend/codex/cookies.go)
			cookieAcct := ""
			if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
				cookieAcct = codex.TurnAccount(acct, req.Header)
			}
			codex.SendCookies(req, cookieAcct)
			// left to the transport, the reply comes back plain for the usage in it
			req.Header.Del("Accept-Encoding")
			// a turn to ChatGPT goes zstd-compressed again, as Codex sent it
			// before magpie read it (ylorn on X); an API key's goes plain
			sent = provider.CodexCompressed(req, body)
			// counted for the request's ledger row, as forwardOnce's are (#4456)
			sentUp(r.Context(), sent, len(body))
			res, err = s.client.Do(req)
			res = gotDown(r.Context(), res)
			if err == nil {
				codex.HeardCookies(cookieAcct, req, res)
			}
			if err != nil {
				msg := "OpenAI: " + err.Error()
				if retryInPlace && overload && busyAgain < lastRetries && codex.DroppedUnanswered(r.Context(), err) {
					// the connection closed with nothing of a reply (a
					// proxy's or ChatGPT's front's "EOF" on a fresh
					// connection, which Go doesn't send again by itself):
					// asked again after a moment on a new one, as the
					// accounts loop asks its last account again after the
					// same 502 (aetrox333 on Discord: gpt-6-luna failed
					// in 43ms every time, auto/gpt-6-luna never)
					if !askAgain(502, msg, retryPause<<busyAgain) {
						return
					}
					continue
				}
				if rest == "/responses" {
					msg = codex.Unreached(modelOf(body), err)
				}
				failWith(502, msg)
				end(502, msg, 0, 0)
				return
			}
			if on != nil {
				// one of magpie's accounts: a revoked sign-in shows on its
				// row, to sign in again (#1793)
				noteSignIn(ctx, on.Account, req, res)
			}
			if rest == "/responses" && res.StatusCode == http.StatusTooManyRequests {
				if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
					// what the refusal says of the account's credits, for
					// asking again on them below (codex.HeardCredits)
					codex.HeardCredits(acct, res.Header)
				}
			}
			if !creditsAsked && rest == "/responses" && base != codex.APIBase && res.StatusCode == http.StatusTooManyRequests && relayOnCredits(on) {
				// the account holds credits and was refused as out of its
				// allowance: ChatGPT may turn away the turn that uses the
				// window up before it spends them, and answers the next
				// on them (Zhenzhen on Discord). Asked again at once,
				// before a reset is looked at, rather than the turn ended
				creditsAsked = true
				msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(msg))
				if failure(res.StatusCode, msg) == failQuota {
					s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Credits = true })
					continue
				}
			}
			if !autoReset && rest == "/responses" && base != codex.APIBase && res.StatusCode == http.StatusTooManyRequests {
				// the account is out of its allowance: one it lets spend its
				// resets by itself, its week used up, spends one and is asked
				// again — nobody else is there to ask
				autoReset = true
				msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(msg))
				if failure(res.StatusCode, msg) == failQuota {
					if who, out, ok := s.autoResetSignedIn(r.Context()); ok {
						s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Reset = &AutoReset{Who: who, Text: out.Text()} })
						resetNote = "openai (" + who + "): used one of its resets by itself (" + out.Text() + ")"
						continue
					}
				}
			}
			if retryInPlace && rest == "/responses" && base != codex.APIBase && codex.EdgeMayDrop(res.StatusCode, sent) && resets < lastRetries {
				// ChatGPT closed the connection before answering a large
				// request, which often passes (#1628), or its front couldn't
				// retry one that large (#2034): asked again after a moment,
				// as the accounts loop asks its last one again
				head, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(head))
				if codex.EdgeSaidDrop(res.StatusCode, head) {
					wait := retryPause << resets
					resets++
					select {
					case <-time.After(wait):
						continue
					case <-r.Context().Done():
					}
				}
			}
			if retryInPlace && overload && busyAgain < lastRetries && res.StatusCode >= 400 {
				// the backend too busy for the turn, said as its status
				msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(msg))
				if codexBusy(res.StatusCode, msg) {
					if wait, ok := passing(res.StatusCode, res.Header, msg, busyAgain); ok {
						if !askAgain(res.StatusCode, provider.APIError(msg, res.Status), wait) {
							return
						}
						continue
					}
				}
			}
			if rest != "/responses" || tries >= 3 || (res.StatusCode != 400 && res.StatusCode != 404) {
				break
			}
			// an item OpenAI can't take — sealed by another account, or
			// another vendor's that it looks up and doesn't have — is taken
			// out and the rest asked again, rather than the conversation
			// stuck on it for good
			msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			res.Body = io.NopCloser(bytes.NewReader(msg))
			b, ok := withoutUnreadable(body, msg)
			if !ok {
				break
			}
			body = b
		}
		if rest == "/images/generations" || rest == "/images/edits" {
			if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
				// Codex's own drawing, relayed: the image window its reply
				// tells is the account's image row (#6412)
				heardCodexImage(acct, res.Header)
			}
		}
		if rest == "/responses" {
			if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
				// the windows the reply tells of the account it went out on
				// are kept as its usage, and a full one has it read again at
				// once, as a turn served through magpie's accounts has: with
				// Codex's sign-in the only account, every turn comes this way,
				// and the Codex app was moved off a used-up account only at
				// the next look, minutes on, Send greyed until it was
				// restarted (unsplashz on Discord)
				heardCodexLimits(r.Context(), acct, res)
				relayedAcct = acct.Account.User
			}
			// a web page or nothing at all, served 200, is the 502 it stands
			// for (#1012)
			res = notAnAPIReply(res, "OpenAI: ")
			if base != codex.APIBase {
				// still closed on after that: Codex is told what may help,
				// at the 503 it asks again for (#1628)
				res = codex.Dropped(res, sent)
			}
		}
		defer res.Body.Close()
		if base == codex.APIBase && res.StatusCode == http.StatusUnauthorized {
			// Codex signed in with an API key OpenAI refuses — often one a
			// relay issued, left in ~/.codex/auth.json — and one of Codex's own
			// models was picked, which goes out with Codex's own sign-in
			msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			refusal = msg
			writeError(w, provider.Responses, res.StatusCode, codex.KeyRefused(msg))
			if tr != nil {
				s.record(Call{Route: routeOf(tr), Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
					Provider: "openai", Agent: callerOf(r).agent, Status: res.StatusCode,
					Millis: time.Since(start).Milliseconds(), Error: res.Status, headers: headerLogOf(r.Context())})
			}
			said := res.Status
			if tr == nil {
				said = provider.APIError(msg, res.Status)
			}
			end(res.StatusCode, said, 0, 0)
			return
		}
		if (rest == "/responses" || rest == "/responses/compact") && res.StatusCode >= 400 {
			msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			refusal = msg
			res.Body = io.NopCloser(bytes.NewReader(msg))
			// its credits and resets looked at above, a 429 that names
			// when the account is back holds it till then (codexHolds)
			// (the most the user set a limit rests it: its account's, or
			// the Codex subscription's for Codex's own sign-in, #1421)
			var most time.Duration
			if configured != nil {
				most = configured.LimitRestMost()
			}
			noteCodexHold(holdKey, res.StatusCode, res.Header, msg, relayOnCredits(on), most)
			if codexBusy(res.StatusCode, msg) {
				restOver(res.StatusCode, res.Header, msg)
			}
			if overload && codexBusy(res.StatusCode, msg) && s.codexFallsBack(r, body) {
				// still too busy once asked again: the fallbacks answer
				said := provider.APIError(msg, res.Status)
				handOn(res.StatusCode, said, 0)
				end(res.StatusCode, said, 0, 0)
				s.codexFallBack(w0, r, body0, kept)
				return
			}
			if overload && codexAccountOut(res.StatusCode, msg) && s.codexFallsBack(r, body) {
				// the account out of its allowance (its credits and resets
				// looked at above): the fallbacks answer, as they do for a
				// turn through magpie's accounts, rather than Codex handed
				// the refusal (adorable_piglet on Discord)
				said := provider.APIError(msg, res.Status)
				handOut(res.StatusCode, said, msg)
				end(res.StatusCode, said, 0, 0)
				s.codexFallBack(w0, r, body0, kept)
				return
			}
			if said, ok := codexSaidNothing(rest, modelOf(body), codex.Who(base, on), res, msg); ok {
				// a failure with nothing said of it, which Codex shows as
				// "Unknown error" alone (#409), or a web page Codex shows
				// as its markup: said where the turn, or the compaction
				// (outrageous_piglet on Discord), went
				failWith(res.StatusCode, said)
				if tr != nil {
					s.record(Call{Route: routeOf(tr), Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
						Provider: "openai", Agent: callerOf(r).agent, Kind: callKind(r.Header), Status: res.StatusCode,
						Millis: time.Since(start).Milliseconds(), Error: said, headers: headerLogOf(r.Context())})
				}
				end(res.StatusCode, said, 0, 0)
				return
			}
		}
		// a stream that may still be asked again, or whose Codex has the
		// stream's headers already, goes through a holdWriter: the frames
		// before a reply held, its reasoning and text let through as they
		// come, an error before them held for the turn to be asked again
		out := w
		var hw *holdWriter
		if overload && streams && (busyAgain < lastRetries || kept.sent || s.codexFallsBack(r, body)) {
			hw = newHoldWriter(w, true)
			hw.alive, hw.streams, hw.ctx, hw.stop = kept, true, r.Context(), cancel
			// reasoning goes to Codex at once, as it always went
			hw.thinkingShown = true
			out = hw
		}
		for k, vs := range res.Header {
			if !codex.HopHeader(k) {
				out.Header()[k] = vs
			}
		}
		if hw != nil && res.StatusCode < 400 && res.Header.Get("Content-Type") == "" {
			// the ChatGPT backend streams without saying so: held as the
			// stream it is
			out.Header().Set("Content-Type", "text/event-stream")
		}
		codex.ModelsEtag(out.Header())
		out.WriteHeader(res.StatusCode)
		stopWatch := func() {}
		if hw != nil {
			stopWatch = hw.watch()
		}
		if rest == "/responses" {
			ct := res.Header.Get("Content-Type")
			if ct == "" && streams { // the ChatGPT backend streams without saying so
				ct = "text/event-stream"
			}
			sniff = newSniffer(provider.Responses, ct)
		}
		f, _ := out.(http.Flusher)
		buf := make([]byte, 32<<10)
		refusal = nil
		readErr, writeErr, passed = nil, nil, 0
		for {
			n, err := res.Body.Read(buf)
			if err != nil && err != io.EOF {
				readErr = err
			}
			if n > 0 {
				if captureTitle {
					titleReply.add(buf[:n])
				}
				if sniff != nil {
					sniff.write(buf[:n])
					first.see(buf[:n])
					tools.add(buf[:n])
				}
				if res.StatusCode >= 400 && len(refusal) < 8<<10 {
					refusal = append(refusal, buf[:n]...)
				}
				m, werr := out.Write(buf[:n])
				passed += int64(m)
				live.observe(buf[:m])
				if werr != nil {
					writeErr = werr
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
		if hw == nil {
			break
		}
		hw.settle()
		if hw.mayAskAgain() && hw.failure != 0 && !hw.refused && codexBusy(hw.failure, hw.errBody()) && r.Context().Err() == nil {
			// the backend too busy for the turn, said on its stream before
			// any of the reply (#1418)
			said := "OpenAI: " + string(hw.errBody())
			if wait, ok := passing(hw.failure, res.Header, hw.errBody(), busyAgain); retryInPlace && ok {
				res.Body.Close()
				if !askAgain(hw.failure, said, wait) {
					return
				}
				continue
			}
			restOver(hw.failure, res.Header, hw.errBody())
			if s.codexFallsBack(r, body) {
				res.Body.Close()
				handOn(hw.failure, said, 0)
				end(hw.failure, said, 0, 0)
				s.codexFallBack(w0, r, body0, kept)
				return
			}
		}
		if hw.mayAskAgain() && hw.failure != 0 && !hw.refused && codexAccountOut(hw.failure, hw.errBody()) && r.Context().Err() == nil && s.codexFallsBack(r, body) {
			// the account out of its allowance, said on its stream before
			// any of the reply: the fallbacks answer
			said := "OpenAI: " + string(hw.errBody())
			res.Body.Close()
			handOut(hw.failure, said, hw.errBody())
			end(hw.failure, said, 0, 0)
			s.codexFallBack(w0, r, body0, kept)
			return
		}
		hw.release()
		break
	}
	if sniff == nil {
		if res.StatusCode >= 400 {
			end(res.StatusCode, provider.APIError(refusal, res.Status), 0, 0)
		}
		return
	}
	call := Call{Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
		Provider: "openai", Agent: callerOf(r).agent, Kind: kind, Status: res.StatusCode,
		Millis: time.Since(start).Milliseconds(), Fallback: resetNote, headers: headerLogOf(r.Context())}
	if len(tried) > 0 {
		// the overloads it was asked again for, before the one that answered
		call.Fallback = strings.Join(append(tried, call.Fallback), "; ")
		call.Fallback = strings.TrimSuffix(call.Fallback, "; ")
	}
	call.TTFT, call.FirstText = first.ms()
	uu.Add(sniff.usage())
	call.FirstReasoning = first.reasonedFrom(start, nt.sentAt(began), uu.Reasoning)
	call.ReasoningHidden = first.hidesReasoning(provider.Responses, uu.Reasoning)
	uu.Tier = servedTierAt(provider.HostOf(base), uu.Tier)
	call.Flow = first.flowFor(uu.Reasoning)
	call.Usage, served = uu, uu.Served
	errType := ""
	if res.StatusCode >= 400 {
		// its words, the status in front when it said none: the log and
		// the Routing view show why, not just that
		call.Error = provider.APIError(refusal, res.Status)
		errType = provider.ErrorType(refusal)
		if relayedAcct != "" && failure(res.StatusCode, refusal) == failQuota {
			// the account it went out on refused the turn as out of its
			// allowance: read again now, so magpie takes the turns over
			// (codex.out) and the Codex app is told without a restart
			codexMayBeUsedUp(relayedAcct)
		}
	} else if r.Context().Err() != nil && !sniff.whole() {
		// Codex went away mid-reply (Esc, a closed window): nobody
		// failed, and the row says it was canceled, as a routed turn's
		// does, not a clean 200 (#4866)
		call.Status, call.Error = canceled(r.Context())
	} else if sniff.failed != "" {
		// the backend's response.failed (or error event) under a 200:
		// what it said, as serve tells a routed reply's (#4866)
		call.Error, errType = sniff.failed, uu.ErrType
		restOver(replyread.StreamStatus(sniff.failed), res.Header, []byte(sniff.failed))
	} else if said := codexStreamCut(res, sniff, began, r.Context()); said != "" {
		// the stream's bytes stopped mid-reply, no failure said and no
		// last event reached: the client still there hears it as the
		// stream's failure, not a bare EOF to puzzle over, and the row
		// says why instead of a clean 200 with no usage (#3377)
		call.Status, call.Error = http.StatusBadGateway, said
		// after a blank line, so a line the cut left half written can't
		// take the events streamError writes into its data (#2446, #2580)
		w.Write([]byte("\n\n"))
		streamError(w, provider.Responses, call.Model, call.Status, said)
	}
	if overload && call.Status < 400 && call.Error == "" {
		// answered: an overload after this is a new spell (restOverload)
		codexOverloadAnswered(holdKey, modelOf(body0))
	}
	if line := codexEndedEarly(res, sniff, call.Model, callerOf(r).agent, began, passed, readErr, writeErr, r.Context()); line != "" {
		log.Print(line)
	}
	live.finish(call.Status >= 400, uu.Output)
	end(call.Status, call.Error, uu.Input+uu.Output+uu.CacheRead+uu.CacheWrite, uu.Output)
	call.Route = tr.ID
	call.Masked = s.trace.maskedOf(tr)
	s.record(call)
	servedProvider, servedAccount := codex.Served(base, r.Header, on)
	rec := usage.Record{RouteID: tr.ID, Time: start, Agent: call.Agent,
		Provider: servedProvider, Host: provider.HostOf(base), ProviderAccount: servedAccount, Model: call.Model,
		Requested: call.Model, Served: served,
		Input: uu.Input, Output: uu.Output, CacheRead: uu.CacheRead, CacheWrite: uu.CacheWrite,
		Reasoning: uu.Reasoning, Effort: effort, Millis: call.Millis, Masking: maskingMs(r.Context(), 0),
		// Codex's own sign-in: the request goes as Codex sent it
		TierAsked: bodyTier(provider.Responses, body), TierSent: bodyTier(provider.Responses, body), TierServed: uu.Tier, TTFT: call.TTFT, FirstText: call.FirstText, FirstReasoning: call.FirstReasoning, ReasoningHidden: call.ReasoningHidden, Flow: call.Flow, Status: call.Status, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header), Kind: call.Kind,
		RequestID: requestID(res.Header), ResponseID: uu.ResponseID, Endpoint: r.URL.Path}
	failedWith(&rec, call.Status, call.Error, errType)
	if up := upBytesOf(r.Context()); up != nil {
		rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
		rec.DownBytes = up.downOf()
		rec.UpParts = upParts(sentPrompt, up)
	}
	appendUsage(r, rec)
}

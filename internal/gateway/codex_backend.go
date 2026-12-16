package gateway

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
)

func (s *Server) codexBackend(w http.ResponseWriter, r *http.Request) {
	bt := &backendTurn{s: s, w: w, r: r}
	// Responses over a WebSocket, Codex's own way to its provider: each
	// turn is served as its POST is (responses_ws.go), and Codex sends
	// only a turn's new input after the reply it follows (#4058)
	if wire.WantsSocket(bt.r) {
		if strings.TrimPrefix(bt.r.URL.Path, codex.Path) == "/responses" && s.serveResponsesSocket(bt.w, bt.r) {
			return
		}
		http.Error(bt.w, "magpie serves a WebSocket on "+codex.Path+"/responses alone", http.StatusUpgradeRequired)
		return
	}
	// the pool's accounts and their model lists say they are this Codex, or
	// newer: the backend serves a model only to a client that knows it
	provider.SawCodexClient(bt.r.Header)
	bt.rest = strings.TrimPrefix(bt.r.URL.Path, codex.Path)
	// a turn of Codex's own is read to codexBodyLimit, one for a magpie
	// model held to the limit of every other route once it is named
	var ok bool
	bt.body, ok = s.readRequestBody(bt.w, bt.r, provider.Responses, s.codexLimitOf())
	if !ok {
		return
	}
	switch {
	case bt.r.Method == http.MethodGet && bt.rest == "/models":
		s.codexModels(bt.w, bt.r)
		return
	case bt.r.Method == http.MethodPost && (bt.rest == "/images/generations" || bt.rest == "/images/edits") && s.codexDrawsOnPool(bt.w, bt.r, bt.rest, bt.body):
		return
	case bt.r.Method == http.MethodPost && bt.rest == codex.AlphaSearchPath:
		// web.run on a magpie model is searched where the model is
		// served, never relayed on Codex's own sign-in; one of Codex's
		// own models goes through magpie's accounts when its turns do
		// (codexAccounts), else on as it came
		model := modelOf(bt.body)
		if !strings.Contains(model, "/") {
			id, ok := codexAccounts(bt.r, model)
			if !ok {
				break
			}
			bt.body = codex.WithModel(bt.body, id)
		}
		s.alphaSearchBody(bt.w, bt.r, bt.body)
		return
	case bt.r.Method == http.MethodPost && (bt.rest == "/responses" || bt.rest == "/responses/compact"):
		if bt.named() {
			return
		}
		if bt.sideCalls() {
			return
		}
		if bt.turnedOff() {
			return
		}
		if bt.magpieModel() {
			return
		}
		if bt.ownModel() {
			return
		}
	}
	if bt.r.Method == http.MethodPost && bt.rest == "/responses" {
		withGatewaySession(bt.w, bt.r)
		var recorded, hooked func()
		bt.w, recorded = recordConversation(bt.w, bt.r, provider.Responses, bt.body)
		defer recorded()
		// and the tool loop it may be stuck in spends that sign-in's
		// allowance as it would a magpie model's
		var stopped bool
		if bt.body, stopped = s.toolLoopGuard(bt.w, bt.r, provider.Responses, bt.body); stopped {
			return
		}
		// Codex's own sign-in: the request hooks, not the middleware
		bt.w, bt.body, hooked = gatewayHooks(bt.w, bt.r, provider.Responses, bt.body)
		defer hooked()
	}
	s.codexUpstream(bt.w, bt.r, bt.rest, bt.body)
}

// backendTurn is one request codexBackend serves on Codex's backend path:
// what it was given, its body as read, and the model a turn names.
type backendTurn struct {
	// what codexBackend was given
	s *Server
	w http.ResponseWriter
	r *http.Request

	// set by codexBackend
	rest string
	body []byte

	// set by named
	model, kind string
	meta        sessionMetadata
}

// named reads the model a turn names, puts the body at the service tier
// set for it, and puts a subagent resume_agent brought back on its lead's
// model on the one it was spawned with.
func (bt *backendTurn) named() bool {
	s := bt.s
	var err error
	bt.body, bt.model, err = requestModel(bt.body)
	if err != nil {
		writeError(bt.w, provider.Responses, 400, err.Error())
		return true
	}
	// the route that shows it while it is held before routing names
	// it, as handle's and gemini's do (Jason on Discord: a held Codex
	// turn showed as no model, "magpie · 0 on")
	noteAsked(bt.r.Context(), bt.model)
	// normalize Codex's "fast" word before the configured tier override,
	// as /v1/responses does (handle.go)
	bt.body = fastTier(bt.body)
	// the service tier set for Codex, in place of the one it asked
	bt.body = codexTiered(bt.r, bt.body, bt.model)
	bt.body = keyTiered(bt.r, bt.body, bt.model)
	// a turn of the conversation's own: the model its side calls may
	// follow (codexFollowTo)
	bt.meta = requestSessionMetadata(bt.r.Header, bt.body)
	bt.kind = requestCallKind(bt.r.Header, bt.meta)
	// a subagent resume_agent brought back on its lead's model goes
	// back on the one it was spawned with (codexResumeTo)
	if to := s.codexResumeTo(bt.r, agentOf(bt.r), bt.kind, bt.model, bt.meta); to != "" {
		bt.body, bt.model = codex.WithModel(bt.body, to), to
	}
	s.codexLeads.saw(bt.r, bt.kind, bt.model)
	return false
}

// sideCalls sends a thread's title, description, summary, commit message
// and prediction where Settings sends them, and puts the app's
// suggestions and a subagent on the models set for them.
func (bt *backendTurn) sideCalls() bool {
	s := bt.s
	rest := bt.rest
	// a thread's title, where Settings sends it (#705) — the request
	// still on Codex's own model, through its sign-in, when it says
	// nothing of them
	if rest == "/responses" {
		session := func() string { return s.codexSideSession(bt.r, bt.body) }
		if to := codexTitlesTo(bt.r.Header, bt.body, false, session); to != "" {
			s.codexTitle(bt.w, bt.r, bt.body, to)
			return true
		}
		if to := codexDescriptionsTo(bt.r.Header, bt.body, false, session); to != "" {
			s.codexDescription(bt.w, bt.r, bt.body, to)
			return true
		}
		if to := codexSummariesTo(bt.r.Header, bt.body, false, session); to != "" {
			s.codexSummary(bt.w, bt.r, bt.body, to)
			return true
		}
		if to := codexCommitsTo(bt.r.Header, bt.body, false, session); to != "" {
			s.codexCommit(bt.w, bt.r, bt.body, to)
			return true
		}
		if to := codexPredictionsTo(bt.r.Header, bt.body, false, session); to != "" {
			s.codexPrediction(bt.w, bt.r, bt.body, to)
			return true
		}
		// the app's prompt suggestions on the model set for them
		// (codexSuggestionsTo), the model asked kept for the trace
		if to := codexSuggestionsTo(bt.r, agentOf(bt.r), bt.kind, bt.model); to != "" {
			bt.r = codex.WithSuggestionsAsked(bt.r, bt.model)
			bt.body, bt.model = codex.WithModel(bt.body, to), to
		}
		// a subagent on one of Codex's own models, put on the model
		// set for Codex's subagents, a ChatGPT account's in magpie;
		// the request on the model asked for when it can't be, the
		// trace saying why (codexUpstreamOn, serve). With none set,
		// it stays on the model it was named. Set to the lead's model,
		// a subagent asking for any model goes on the lead's, one of
		// Codex's own through its sign-in too (codexSubagentPick)
		if !strings.Contains(bt.model, "/") || provider.CodexSubagentModel() == providercodex.SubagentLead {
			pick := s.codexSubagentPick(bt.r, agentOf(bt.r), bt.kind, bt.model, bt.body, true)
			bt.r = codex.WithSubagentPick(bt.r, pick)
			if pick.Moved() {
				bt.body, bt.model = codex.WithModel(bt.body, pick.To), pick.To
			}
		}
		// spawn_agent names every model a subagent may be put on,
		// not only Codex's first five (Gearclickist on Discord)
		bt.body = spawnAgentModels(bt.r, bt.body, bt.model, true)
	}
	return false
}

// turnedOff refuses one of Codex's own models the user turned off, which
// is never relayed to the ChatGPT backend.
func (bt *backendTurn) turnedOff() bool {
	// one of Codex's own models the user disabled (#1867) is refused
	// here, never relayed to the ChatGPT backend; a magpie model is
	// refused by serve
	if !strings.Contains(bt.model, "/") {
		if msg, off := codexNativeOff(bt.model); off {
			writeError(bt.w, provider.Responses, http.StatusForbidden, msg)
			return true
		}
	}
	return false
}

// magpieModel serves a magpie model, one with a provider in its name,
// within the limit set for magpie's models: a compaction made by magpie
// or natively, a turn through serve.
func (bt *backendTurn) magpieModel() bool {
	s := bt.s
	rest := bt.rest
	// The namespace owns the route even if a model is not in the catalog.
	// Unknown providers/groups must fail locally, never fall through to OpenAI.
	if strings.Contains(bt.model, "/") {
		bt.w.Header().Set("X-Models-Etag", codexcat.WithTag(codex.CachedListEtag(bt.r), codex.ListTag()))
		bt.r = bt.r.WithContext(context.WithValue(bt.r.Context(), codex.CatalogReply{}, true))
		most := s.bodyLimitOf()
		native := s.nativeCompactionFor(bt.model)
		// a summary magpie asks for a thread over the limit (one of
		// inline images, #7938) goes with its images as a note and
		// long tool outputs clipped, when that brings it under: Codex
		// is told to compact, and the compaction was refused the same
		if int64(len(bt.body)) > most && rest == "/responses" && !native {
			bt.body = codex.SummaryUnder(bt.body, most)
		}
		if int64(len(bt.body)) > most {
			writeError(bt.w, provider.Responses, http.StatusRequestEntityTooLarge, overLimit(most).Error()+
				"; this limit is for a magpie model, and one of Codex's own models takes up to "+sizeWord(s.codexLimitOf()))
			return true
		}
		if rest == "/responses/compact" {
			writeError(bt.w, provider.Responses, 400, "/responses/compact is not supported for Magpie models; use a compaction_trigger on /responses")
			return true
		}
		if bt.kind == "guardian" || codex.IsMemoryKind(bt.kind) {
			// an auto-review or a memory call, at an effort the
			// model takes (codexSideEffort)
			bt.body = codexSideEffort(bt.body, bt.model)
		}
		// a sealed subagent task goes to a ChatGPT account the model
		// or group has, or is turned away (serve, sealedReader)
		// a provider set to compact natively is asked Codex's own
		// compaction, and its sealed item goes back as it came (#1099)
		body, compact := codexInputAs(bt.body, true, native)
		if compact {
			// a compaction magpie makes goes on the model set for it
			if to := codexCompactTo(bt.r, bt.model, native, s.nativeCompactionFor); to != "" {
				body = codex.WithModel(body, to)
			}
			s.codexCompact(bt.w, bt.r, body)
			return true
		}
		s.serveAgent(bt.w, bt.r, provider.Responses, body)
		return true
	}
	return false
}

// ownModel sends one of Codex's own models where magpie routes it: a
// compaction to the account that sealed it, a turn through magpie's
// accounts or to the model masking puts it on. What is left goes to
// Codex's own sign-in, refused when it carries another provider's
// compaction or names one of magpie's accounts.
func (bt *backendTurn) ownModel() bool {
	s := bt.s
	rest := bt.rest
	// the ChatGPT backend checks every item id as OpenAI does
	bt.body = plainItemIDs(codex.BoundCallIDs(codex.CallItemIDs(bt.body)))
	if rest == "/responses/compact" {
		// Codex compacts a thread before its first turn back on one of
		// its own models; the thread's reasoning from another vendor
		// goes, as it does from a turn: with its text in it, the
		// backend refuses the whole compaction over "input[n].content:
		// array too long", and Codex shows it as the turn's error
		// (jue on Discord). A summary magpie made goes as its text.
		bt.body, _ = codexInput(bt.body, false)
		// a compaction another provider sealed: the sign-in can't
		// read it, and nothing here can compact it but its writer
		if cp, foreign := foreignToSignin(bt.body); foreign {
			writeError(bt.w, provider.Responses, 400, checkpointError(bt.model, cp))
			return true
		}
		// a key held to some accounts (#905) may not spend the sign-in
		// compaction still relays on: refused as its turns are (#967),
		// with nothing asked of OpenAI — and refused when the sign-in
		// can't be shown to be the key's, switched off or gone
		on := compactOn(bt.r, bt.model)
		// a seal only its writer reads (#1099, #2271): a compact
		// carrying one magpie recorded the writer of is judged here —
		// the writer on in magpie answers it signed as the writer, a
		// gone writer is refused with the reason — not relayed to be
		// refused there (#2727)
		writer, gone, _ := sealedCompact(bt.r, bt.model, bt.body)
		if writer != nil {
			on = writer
		}
		// the key's accounts are asked of the account the compact
		// goes to: the writer when it answers it, not the sign-in
		if who, held := compactSigninHeld(bt.r, bt.model, on); held {
			msg := compactHeldError(who, bt.model)
			if writer != nil {
				msg = sealedCompactHeldError(who, bt.model, writer)
			}
			writeError(bt.w, provider.Responses, 403, msg)
			return true
		}
		if gone != "" {
			writeError(bt.w, provider.Responses, 400, gone)
			return true
		}
		if on != nil {
			// signed as another account, the compact is held at that
			// account's usage cap as its turns are in serve: relayed
			// past serve, a conversation's compactions went on
			// spending a capped account to 100% (yalifesign on X)
			if msg, back, held := s.compactCapped(bt.r.Context(), on, bt.model, bt.body, writer != nil); held {
				if d := time.Until(back); d > 0 {
					bt.w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
				}
				writeError(bt.w, provider.Responses, 429, msg)
				return true
			}
			s.codexUpstreamOn(bt.w, bt.r, rest, bt.body, on)
			return true
		}
		return false // preserve native compaction's existing passthrough
	}
	id, ok := codexAccounts(bt.r, bt.model)
	if !ok {
		id, ok = codexSealedFor(bt.r, bt.model, bt.body)
	}
	if ok {
		// the codex/ in it is magpie's, not Codex's: Codex asked its
		// own model bare (codex.ProviderPicked)
		bt.r = codex.ProviderPicked(bt.r)
		// through magpie's accounts, Codex's compaction is the codex
		// provider's to decide as a magpie model's is: sealed natively
		// only with its native compaction on, as only the account that
		// sealed it can read it; off, magpie's summary, which any of
		// them reads (#2582, #2642: one of Codex's own models compacted
		// natively whatever the setting, and the conversation was held
		// to that account)
		body, compact := codexInputAs(codex.WithModel(bt.body, id), true, s.nativeCompactionFor(id))
		if compact {
			s.codexCompact(bt.w, bt.r, body)
			return true
		}
		s.serveAgent(bt.w, bt.r, provider.Responses, body)
		return true
	}
	// a turn on Codex's own sign-in that masking would change goes
	// to the model the user set for that, as written, as one through
	// magpie's accounts does in serve (maskRouteFor)
	if to := codexMaskRoute(bt.r, rest, bt.body); to != "" {
		body, compact := codexInputAs(codex.WithModel(bt.body, to), true, s.nativeCompactionFor(to))
		if compact {
			s.codexCompact(bt.w, bt.r, body)
			return true
		}
		s.serveAgent(bt.w, bt.r, provider.Responses, body)
		return true
	}
	bt.body, _ = codexInput(bt.body, false)
	// a compaction another provider sealed (Copilot's, native) is
	// never relayed to the sign-in, which can't read it: a call
	// beside the conversation goes without it, a turn is refused
	// with why, as one routed is (#1099; echo_ts: every auto-review
	// on codex-auto-review answered 400 invalid_encrypted_content)
	if cp, foreign := foreignToSignin(bt.body); foreign {
		if !compactionAside(bt.kind, bt.model) {
			writeError(bt.w, provider.Responses, 400, checkpointError(bt.model, cp))
			return true
		}
		if b, ok := withoutCompaction(bt.body); ok {
			bt.body = b
		}
	}
	if bt.r.Header.Get(AccountHeader) != "" {
		// relayed as it came, it would go to Codex's own sign-in only
		writeError(bt.w, provider.Responses, 400, AccountHeader+" names one of magpie's Codex accounts, and Codex isn't signed in to ChatGPT here with any on in magpie")
		return true
	}
	return false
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
	ut := &upstreamTurn{s: s, w: w, r: r, rest: rest, body: body, on: on}
	if ut.begin() {
		return
	}
	if ut.held() {
		return
	}
	// the ChatGPT sign-in the user set to go unmasked, and its fallbacks
	// (codexFallBack masks for its own route), gets the turn as written
	// (isee1_1 on Discord); Codex's own API key is no account of magpie's
	ut.sentWhole = ut.base == provider.CodexBase && codexRouteUnmasked(on)
	if ut.r.Method == http.MethodPost && !ut.sentWhole {
		var unmask func()
		var err error
		to := provider.Provider{ID: "codex"} // the ChatGPT backend
		if on != nil {
			to = *on
		}
		ut.w, ut.body, unmask, ut.maskedHits, err = redactedHits(maskedFor(ut.r.Context(), to, "", false, nil), ut.w, ut.body)
		defer unmask()
		if err != nil {
			writeError(ut.w, provider.Responses, maskStatus(err), err.Error())
			return
		}
	}
	ut.fitBody()
	ut.overloadRest()
	ut.triesBegin()
	ut.callEnd()
	ut.beginRoute()
	ut.retrySetup()
	ut.resetFirst()
	for {
		// the try's own, which a stream that failed before its reply ends
		// (holdWriter.stop)
		ut.attempt, ut.cancel = context.WithCancel(ut.r.Context())
		defer ut.cancel()
		if ut.ask() {
			return
		}
		ut.heard()
		defer ut.res.Body.Close()
		if ut.refused() {
			return
		}
		ut.passReply()
		if ut.hw == nil {
			break
		}
		ut.hw.settle()
		if ut.hw.mayAskAgain() && ut.hw.failure != 0 && !ut.hw.refused && codexBusy(ut.hw.failure, ut.hw.errBody()) && ut.r.Context().Err() == nil {
			// the backend too busy for the turn, said on its stream before
			// any of the reply (#1418)
			said := "OpenAI: " + string(ut.hw.errBody())
			if wait, ok := passing(ut.hw.failure, ut.res.Header, ut.hw.errBody(), ut.busyAgain); ut.retryInPlace && ok {
				ut.res.Body.Close()
				if !ut.askAgain(ut.hw.failure, said, wait) {
					return
				}
				continue
			}
			ut.restOver(ut.hw.failure, ut.res.Header, ut.hw.errBody())
			if s.codexFallsBack(ut.r, ut.body) {
				ut.res.Body.Close()
				ut.handOn(ut.hw.failure, said, 0)
				ut.end(ut.hw.failure, said, 0, 0)
				s.codexFallBack(ut.w0, ut.r, ut.body0, ut.kept)
				return
			}
		}
		if ut.hw.mayAskAgain() && ut.hw.failure != 0 && !ut.hw.refused && codexAccountOut(ut.hw.failure, ut.hw.errBody()) && ut.r.Context().Err() == nil && s.codexFallsBack(ut.r, ut.body) {
			// the account out of its allowance, said on its stream before
			// any of the reply: the fallbacks answer
			said := "OpenAI: " + string(ut.hw.errBody())
			ut.res.Body.Close()
			ut.handOut(ut.hw.failure, said, ut.hw.errBody())
			ut.end(ut.hw.failure, said, 0, 0)
			s.codexFallBack(ut.w0, ut.r, ut.body0, ut.kept)
			return
		}
		ut.hw.release()
		break
	}
	if ut.sniff == nil {
		if ut.res.StatusCode >= 400 {
			ut.end(ut.res.StatusCode, provider.APIError(ut.refusal, ut.res.Status), 0, 0)
		}
		return
	}
	ut.record()
}

// upstreamTurn is one request codexUpstreamOn relays to where Codex would
// have sent it: what it was given, what each step works out for the steps
// after it, and what its tries share.
type upstreamTurn struct {
	// what codexUpstreamOn was given
	s    *Server
	w    http.ResponseWriter
	r    *http.Request
	rest string
	body []byte
	on   *provider.Provider

	// set by begin
	start        time.Time
	w0           http.ResponseWriter
	body0        []byte
	base         string
	configured   *provider.Provider
	retryInPlace bool

	// set by held
	holdKey string // what the account's hold is kept under (codex.HoldKey)

	// set by codexUpstreamOn
	sentWhole  bool
	maskedHits maskHits

	// set by fitBody
	u string

	// set by overloadRest
	overload bool
	restOver func(status int, header http.Header, msg []byte)

	// set by triesBegin
	streams  bool
	kept     *keptAlive
	nt       *netTrace
	first    firstToken
	metadata sessionMetadata
	kind     string

	// set by callEnd
	end func(status int, msg string, tokens int, out int)

	// set by beginRoute
	effort       string // the reasoning Codex asked for, which goes on as it is
	captureTitle bool
	tools        *toolScan // whether the reply calls a tool, for a turn's end

	// a turn goes in the Routing view's live trace as the others do, to
	// the one it can go to: Codex's own sign-in, or its key
	tr *Route

	live       *liveRow // the reply counted as it reaches Codex (live.go)
	sentPrompt *Prompt  // what the body was made of, read at end (upParts)

	// set by retrySetup
	sent       int
	began      time.Time
	failWith   func(status int, msg string)
	handOn     func(status int, msg string, wait time.Duration)
	handOut    func(status int, msg string, body []byte)
	askAgain   func(status int, msg string, wait time.Duration) bool
	busyAgain  int          // times the turn was asked again for an overload
	tried      []string     // what each of those said, for the request log
	titleReply capturedBody // bounded; ordinary streams incur no copy

	// set by resetFirst
	autoReset bool   // a Codex reset looked at, once
	resetNote string // what spending it did, for the request log

	// set by codexUpstreamOn: the try now going's own context, and the
	// cancel that ends it
	attempt context.Context
	cancel  context.CancelFunc

	// set by ask
	res          *http.Response
	creditsAsked bool // asked again onto the account's credits, once (relayOnCredits)
	resets       int  // times a large request ChatGPT closed on was asked again (#1628)

	// set by heard
	relayedAcct string // magpie's ChatGPT account the turn went out on, if any

	// set by refused
	refusal []byte // what OpenAI said, of a request it turned away

	// set by passReply
	hw    *holdWriter // holds the reply back while the turn may be asked again
	sniff *usageSniffer

	// how the last try's reply ended, for the log of one that ended early
	// (codexEndedEarly): the read of OpenAI's that failed, the write to
	// the client that did, and the bytes it was passed
	readErr, writeErr error
	passed            int64

	// set by record
	uu     ir.Usage
	served string // the model the reply says answered
}

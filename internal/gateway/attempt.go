package gateway

import (
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// refusedError is what the agent is told of a refusal by the vendor's
// safety filter, with nothing said before it (#248).
func refusedError(p provider.Provider, model, why string) string {
	return fmt.Sprintf("%s refused this request (%s) via %s", model, why, p.Name)
}

// sinceStart is a time d into a try that began before into the request,
// as ms from the request's start; 0 for none.
func sinceStart(before, d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return (before + d).Milliseconds()
}

// attempt sends a request to one provider. call.To stays empty when the
// provider has no endpoint to send it to.
func (s *Server) attempt(w http.ResponseWriter, r *http.Request, from provider.Protocol, p provider.Provider, model string, body []byte, call *Call) (int, string) {
	at := &attemptSend{s: s, w: w, r: r, from: from, p: p, model: model, body: body, call: call}
	// the try that answers is the one whose rate estimates the reply's
	// tokens (live.go), after a fallback another than the first
	liveOfInflight(inflightOf(at.r.Context())).routed(at.p.ID, unprefixed(at.model))
	// the tier the reply said, unknown where the vendor's word tells
	// nothing (servedTierAt)
	defer func() { call.Usage.Tier = servedThere(w, at.p, servedTierAt(at.p.VendorHost(), call.Usage.Tier)) }()
	// An answer on the Anthropic wire whose input held its cache is booked
	// with the cache counted once (cache_in_input.go). Deferred before
	// real, so it runs after it, on the vendor's own counts.
	defer func() {
		if call.To == provider.Anthropic {
			call.Usage = s.cacheOnce(at.p, at.model, from, at.body, call.Usage)
		}
	}()
	// What a plugin estimated (Usage.Estimated, plugins#1615) went to the
	// client with the reply; from here on the try's usage is what its
	// vendor counted alone, for the ledger, prices, routing and every other
	// reader of call.Usage
	defer func() { call.Usage = call.Usage.Real() }()
	at.fitBody()
	if at.ownWay() {
		return at.r0, at.r1
	}
	at.decide()
	if at.send() {
		return at.r0, at.r1
	}
	call.To = at.to[0]
	return s.translate(w, at.r, at.p, from, at.to[0], at.model, at.body, &call.Usage)
}

// attemptSend is one request sent to one provider: what attempt was
// given, as the steps fit it, and whether it is relayed as written or
// translated.
type attemptSend struct {
	// what attempt was given
	s     *Server
	w     http.ResponseWriter
	r     *http.Request
	from  provider.Protocol
	p     provider.Provider
	model string
	body  []byte
	call  *Call

	// what it returns, once a step ends it (answer)
	r0 int
	r1 string

	// set by decide
	relay  bool
	sealed bool

	// a web search offered is done by the provider, or by magpie for it,
	// which a relayed request can't. The request is translated on the
	// client's own API all the same, not on Chat: Codex offers web_search
	// on every turn, and on a provider serving Responses each went out as
	// Chat (#997, Xiaomi MiMo)
	ownAPI bool

	keep      bool
	compact   bool
	customOff func() bool
	itemsOff  func() bool

	// set by send
	to []provider.Protocol
}

// answer ends the attempt with the status and error attempt returns.
func (at *attemptSend) answer(r0 int, r1 string) bool {
	at.r0, at.r1 = r0, r1
	return true
}

// fitBody fits the body to where it goes, on each fallback apart: a side
// turn's tools left out, calls with no name or no result taken out, tool
// runs joined and call ids given.
func (at *attemptSend) fitBody() {
	from := at.from
	// Normalize for the actual destination, separately on each fallback.
	// A call naming no function, and its answer, go to nobody
	// (nameless_calls.go, #7565), relayed or translated.
	if from == provider.Responses {
		at.body = namelessItemsOut(at.body)
		// a side turn magpie answers by a model it chose (a title, a
		// description, a summary, a commit message, a prediction) offers
		// none of the thread's tools, which a model called or answered
		// with no message over (#6910, #9096); one sent in Codex's own
		// shape (a ChatGPT account, a relay taking it as sent) goes as
		// Codex sent it (sideToolsKept)
		if keep, side := codex.SideTools(at.r.Context()); side && !sideToolsKept(at.p, at.r.Header, at.model) {
			at.body = codexSideBody(at.body, keep)
		}
	}
	// Native ChatGPT accounts accept standalone tool outputs themselves.
	if from == provider.Responses && (at.p.Account == nil || at.p.Account.Agent != "codex") {
		at.body = wire.JoinToolRuns(at.body)
		at.body = orphanedToolOutputs(at.body)
	}
	// but not a call with no result after it: the ChatGPT backend refuses
	// it "No tool output found for function call <id>" as OpenAI's API
	// does, on every turn after (JiYiice on X, Pi on a ChatGPT account's
	// model). Codex sends every call answered, so its own request goes
	// byte for byte.
	if from == provider.Responses {
		at.body = wire.PairToolItems(at.body)
	}
	if from == provider.Chat {
		// a call kept with an empty id, which a strict upstream turns
		// the whole request away for (#2611); before the relay, the
		// translation and a plugin's fetch alike
		at.body = wire.ChatCallIDs(at.body)
		// a call naming no function, and its answer, by the ids just
		// given (nameless_calls.go, #7565)
		at.body = namelessChatCallsOut(at.body)
	}
	if from == provider.Gemini {
		at.body = geminiResultNamesOut(at.body)
	}
}

// ownWay refuses a previous response magpie doesn't hold for an account
// that drops it, settles the proxy and the model Auto picks, and sends
// the request of an account that has a way of its own: Claude Code's
// binary, Cursor's API.
func (at *attemptSend) ownWay() bool {
	s, w, from, call := at.s, at.w, at.from, at.call
	// a response the request named that magpie doesn't hold goes only to
	// a provider it is relayed to as written (prev_response.go): Claude's
	// and the ChatGPT backend's accounts drop it, as a translation does
	noteAnswered(at.r, "", "")
	if id := prevLost(at.r); id != "" && at.p.Account != nil && (at.p.Account.Agent == "claude" || at.p.Account.Agent == "codex") {
		return at.answer(writePrevNotFound(w, id))
	}
	// every request to the provider goes through its own proxy, if it has
	// one (#237), or the model's own (rigentei on X): Via reads the model
	// off the ctx, so it is said first
	at.r = at.r.WithContext(at.p.Via(provider.WithModel(at.r.Context(), at.p.ID, at.model)))
	// the reply says who answered it (#822)
	noteMember(w, at.r, at.p, at.model)
	// A Claude Code subscription must run through the genuine binary. Direct
	// OAuth HTTP requests are content-classified as third-party traffic when
	// they carry another agent's harness (Pi, OpenCode, and others).
	if at.p.Account != nil && at.p.Account.Agent == "claude" {
		call.To = provider.Anthropic
		// the user asked for no Claude request to leave while its way out
		// is in a region Anthropic doesn't list (egress.Hold): it goes no
		// further, and as a request that never left, nobody rests for it
		// and the next member is asked
		if err := egress.Hold(at.r.Context(), claude.Proxy(at.r.Context())); err != nil {
			msg := media.NameOnce(at.p, err.Error())
			return at.answer(writeError(w, from, http.StatusBadGateway, msg), msg)
		}
		return at.answer(s.serveClaudeSubscription(w, at.r, from, at.p, at.model, at.body, &call.Usage))
	}
	// Cursor's through the API its CLI talks to, with the CLI's sign-in
	// (gateway: a built-in here, cursor.go), without Claude Code's billing
	// line, which would make every turn's prompt a new one
	if at.p.Account != nil && at.p.Account.Agent == "cursor" {
		call.To = from
		own := at.body
		if from == provider.Anthropic {
			own = withoutBillingLine(at.body)
		}
		return at.answer(s.serveCursor(w, at.r, from, at.p, at.model, own, &call.Usage))
	}
	// Copilot's Auto (all a Student plan may pick) is asked which model it
	// picks, as Copilot's clients do, and the request goes to that model on
	// the APIs it is served on, with the session's token
	if at.model == copilot.Auto && at.p.Account != nil && at.p.Account.Agent == "copilot" {
		at.r = at.r.WithContext(copilot.WithAutoPrompt(at.r.Context(), lastUserText(from, at.body)))
	}
	if ctx, m, err := at.p.ResolveAuto(at.r.Context(), at.model); err != nil {
		msg := media.NameOnce(at.p, err.Error())
		return at.answer(writeError(w, from, 502, msg), msg)
	} else if m != at.model {
		// the model Auto picked, through its own proxy if it has one
		at.r, at.model = at.r.WithContext(at.p.Via(provider.WithModel(ctx, at.p.ID, m))), m
		noteMember(w, at.r, at.p, at.model)
	}
	// Mistral's Responses API, for a Studio key alone: the key's kind is
	// asked of whoami for a Responses request, as a Chat one asks it, and
	// a request with more images than Mistral takes goes on Chat, where
	// the oldest are left out (mistral_responses.go)
	if from == provider.Responses && at.p.MistralResponses() {
		at.p.MistralKindAsked(at.r.Context())
		if mistralImagesOver(at.body) {
			at.p.Responses = ""
		}
	}
	return false
}

// decide works out whether the request is relayed as written or
// translated, and whether on the client's own API: for a Claude model's
// cache marks, a search, the advisor, sealed arguments, a body the API
// only streams, custom tools or input items a model turned away, a
// compaction or a sealed task kept as it came.
func (at *attemptSend) decide() {
	s, from := at.s, at.from
	// a backend that only streams gets a non-streaming request translated
	// (the provider is always streamed on that path) rather than relayed,
	// except a plugin's on Responses, which is relayed streamed and given
	// back whole (gathers)
	relayable := slices.Contains(s.usable(at.p, at.model), from) && (at.p.Account == nil || !at.p.Account.Stream || streamOf(at.body) || gathers(at.p, from, at.body))
	at.relay = relayable
	// a subagent's task its lead sealed (#1109) is lost by a translation,
	// as a native compaction is (#1099): responsesParts reads an
	// agent_message's text and images alone, so the sealed body would be
	// dropped and the NEW_TASK header asked alone. Every downgrade below
	// leaves a sealed task with who can open it, as it came, or the request
	// fails saying so
	at.sealed = from == provider.Responses && codex.HasSealedAgentMessage(at.body)
	// a Claude model is asked on Messages whatever API the client spoke,
	// for the cache breakpoints the translation adds: OpenCode speaks Chat
	// for every model, and a relay drops cache_control on Chat, so every
	// turn was billed uncached (ReturnTrue on Discord, after #997)
	if at.relay && from != provider.Anthropic && at.p.OnMessages(at.model) && slices.Contains(s.usable(at.p, at.model), provider.Anthropic) {
		at.relay = false
	}
	// except a subagent's task its lead sealed (#1109): only the server
	// that sealed it reads it, and a translation would drop it; and Codex's
	// turn to a relay that takes it as Codex sent it (codexAsSent): the
	// translation merged the developer message into instructions, sent
	// apply_patch as a function, left web_search out and added
	// max_output_tokens, the shape such a relay turns away (maralica on
	// Discord). Its web_search goes to the relay as sent.
	if at.relay && searchedForIt(at.r.Context(), at.p, from, at.model, at.body) && !(at.sealed || codexAsSent(at.p, at.r.Header)) {
		at.relay, at.ownAPI = false, true
	}
	// Claude Code's advisor, which magpie runs for a model whose upstream
	// can't (advisor_serve.go): a relay would leave it out (advisorTools)
	if at.relay && advisedHere(at.r, at.p, from, from, at.model, at.body, wiresOf(at.r.Context())) {
		at.relay, at.ownAPI = false, true
	}
	// Copilot seals an argument the tools mark "encrypted" (spawn_agent's
	// message, MultiAgentV2) and then can't open what it sealed: the
	// subagent's turn came back "Encrypted function output content could
	// not be decrypted or decoded" (2026-10-17, a real account). Translated,
	// the marks are left out and the call goes back to Codex unsealed.
	if at.relay && from == provider.Responses && at.p.Account != nil && at.p.Account.Agent == "copilot" && wire.AsksSealing(at.body) {
		at.relay, at.ownAPI = false, true
	}
	// Zen's free models, and Go's own, are asked as OpenCode asks them
	// (zenfree.go)
	if at.p.OpenCodeShaped(at.model) {
		at.relay = false
	}
	// Factory's generate route always answers SSE, and droid sends no stream
	// field; a Gemini API is always asked streamGenerateContent
	// (upstreamPath). A client that asked for one JSON body is translated,
	// which reads that SSE and writes the JSON. Relaying it would hand the
	// client the data: lines under a 200. Vertex AI answers generateContent
	// whole, and a translation would drop what the client asked that magpie
	// doesn't read (its safetySettings, topK, schema, thinkingBudget 0)
	if at.relay && from == provider.Gemini && !streamOf(at.body) && !at.p.IsVertex() {
		at.relay = false
		// one asking an image's size or shape (imageConfig) is translated
		// on the provider's Gemini API, the only one that takes it, not on
		// the Chat API usable puts first, where the picture came at the
		// model's default size (#3820); any other goes to the first API
		// usable gives
		if fastjson.TopGet(at.body, "generationConfig").Get("imageConfig").IsObject() {
			at.ownAPI = true
		}
	}
	// a Qwen model that thinks gives one JSON body only with its thinking
	// off: DashScope turns the request away with "parameter.enable_thinking
	// must be set to false for non-streaming calls". One asked for whole is
	// asked streamed on Chat and given back whole, its thinking as the
	// model would have done it (ZekeXiao on X: a group's classifier on the
	// Qwen Token Plan, which magpie asks for one body)
	if at.relay && from == provider.Chat && !streamOf(at.body) && media.DashScope(at.p) {
		at.relay, at.ownAPI = false, true
	}
	// Codex's compaction trigger, or a compaction sealed where native
	// compaction is on, goes as it came: a translation would leave it out
	// (#1099)
	at.keep = s.keepsCompaction(from, at.p, at.model, at.body)
	// /responses/compact goes as it came to a provider that has the
	// route, or as Codex's trigger to an account that carries it
	// (responses_compact.go)
	at.compact = from == provider.Responses && wire.UnaryCompact(at.r)
	if at.compact {
		at.keep, relayable = true, s.compactsUnary(at.p, at.model)
		at.relay = relayable
	}
	// Codex's custom tools, to a model that turned them away before
	// (custom_tool.go, #2656): translated on the client's own API, which
	// offers them as functions
	// The body is read last: most tries go to a model that never turned
	// custom tools away, and reading a long Codex turn for them was a
	// decode of the whole conversation on every try (#8033).
	at.customOff = func() bool {
		if from != provider.Responses {
			return false
		}
		// Grok's, on Copilot's /responses in front of it: xAI takes no
		// custom tool (#3392), and Copilot's answer says no more than the
		// status — "422 Unprocessable Entity: Unprocessable Entity"
		// (#2951, #4374: six requests of one turn, all refused) — so
		// nothing tells magpie what to learn from. They go as functions
		// from the first ask.
		grok := at.p.Account != nil && at.p.Account.Agent == "copilot" && toolschema.GrokModel(at.model)
		// Mistral's, which takes functions alone, by its schema: any other
		// tool goes the same way (mistral_responses.go)
		if at.p.MistralResponses() {
			return mistralToolsOff(at.body)
		}
		if !grok && s.fits(at.p.ID, customToolRefused(at.model), from) {
			return false
		}
		return hasCustomTool(at.body)
	}
	if at.relay && !at.keep && at.customOff() {
		at.relay, at.ownAPI = false, true
	}
	// and input items a model turned away before (picture/kinds.go: a
	// subagent's agent_message to a server that knows OpenAI's first
	// items alone)
	// Mistral's takes those first items alone from the first ask
	// (mistral_responses.go)
	at.itemsOff = func() bool {
		return from == provider.Responses && !codex.InCompaction(at.r.Context()) && (at.p.MistralResponses() || !s.fits(at.p.ID, picture.InputKindsRefused(at.model), from)) && picture.HasOtherItem(at.body)
	}
	if at.relay && !at.keep && at.itemsOff() {
		at.relay, at.ownAPI = false, true
	}
	// and a backend that turned a request for one body away because it
	// only streams (stream_only.go) is asked streamed, translated
	streamOnly := (from == provider.Chat || from == provider.Responses) && !streamOf(at.body) && !s.fits(at.p.ID, streamOnlyRefused(at.model), from)
	if at.relay && !at.keep && streamOnly {
		at.relay, at.ownAPI = false, true
	}
	if (at.keep || at.sealed) && relayable {
		at.relay, at.ownAPI = true, false
	}
	// a plugin that wants the agent's request as it came is sent it
	// whatever magpie would have changed for it above: a search, an
	// advisor, a stream asked for (plugin_as_sent.go)
	if !at.relay && asSentFor(at.r.Context(), at.p, from) != nil && slices.Contains(s.usable(at.p, at.model), from) {
		at.relay, at.ownAPI = true, false
	}
}

// send relays the request, falling back to a translation when the model
// turned it away just now, refuses what a translation would lose, and
// works out the APIs a translation is asked on.
func (at *attemptSend) send() bool {
	s, w, from, call := at.s, at.w, at.from, at.call
	sealed, compact, customOff := at.sealed, at.compact, at.customOff
	itemsOff := at.itemsOff
	if at.relay {
		call.To = from
		// a web search magpie ran for the model, replayed to a provider
		// that runs none: left out, as a translation leaves it, since the
		// provider's own chat form answers it with nothing (wire.WithoutSearchCalls).
		// A relay Codex's turns go to as sent, and a native compaction,
		// keep what Codex sent.
		if from == provider.Responses && !at.keep && !searchesModel(at.p, from, at.model) && !codexAsSent(at.p, at.r.Header) {
			at.body = wire.WithoutSearchCalls(at.body)
		}
		status, msg, done := s.passthrough(w, at.r, at.p, from, at.model, at.body, &call.Usage)
		if done {
			return at.answer(status, msg)
		}
		// the model isn't served on the client's own API: speak another;
		// or it turned the custom tools away just now: speak it translated,
		// except a compaction or a sealed subagent task, which a
		// translation would leave out
		if customOff() || itemsOff() || !s.fits(at.p.ID, streamOnlyRefused(at.model), from) && !streamOf(at.body) {
			if at.keep || sealed {
				return at.answer(writeError(w, from, status, msg), msg)
			}
			at.ownAPI = true
		}
	}
	if at.keep {
		msg := fmt.Sprintf("%s doesn't serve %s on the Responses API, so Codex's native compaction can't be asked of it", at.p.Name, at.model)
		if compact {
			msg = wire.UnaryCompactError(at.model)
		}
		return at.answer(writeError(w, from, 400, msg), msg)
	}
	at.to = s.usable(at.p, at.model)
	if len(at.to) == 0 {
		// every API turned the model away: the one the user picked for it
		// is asked again, not the first the provider has a URL for, which
		// they said it isn't asked on (01huadalang: picked for Responses,
		// sent as chat after one refusal there)
		if proto, ok := at.p.ModelAPI(at.model); ok {
			at.to = []provider.Protocol{proto}
		} else {
			at.to = at.p.Speaks()
		}
	}
	if len(at.to) == 0 {
		msg := at.p.Name + " has no endpoint configured"
		return at.answer(writeError(w, from, 502, msg), msg)
	}
	if at.ownAPI && slices.Contains(at.to, from) && !firstElsewhere(at.p, at.model, from) {
		at.to = []provider.Protocol{from}
	}
	if id := prevLost(at.r); id != "" {
		return at.answer(writePrevNotFound(w, id))
	}
	return false
}

// firstElsewhere is whether model is best asked on an API other than
// from at p, which usable puts first: Responses for an OpenAI model on
// OpenAI's API, Messages for a Claude model where it is served.
func firstElsewhere(p provider.Provider, model string, from provider.Protocol) bool {
	return p.ResponsesFirst(model) && from != provider.Responses || p.MessagesFirst(model) && from != provider.Anthropic
}

// autoPicks is whether c is Copilot's Auto, which picks the model itself.
func autoPicks(c candidate) bool {
	return c.model == copilot.Auto && c.p.Account != nil && c.p.Account.Agent == "copilot"
}

// lastUserText is what the user said last (userSaid), which Copilot's Auto
// picks a model for — not a notice or reminder the agent put in after it.
func lastUserText(from provider.Protocol, body []byte) string {
	req, err := parse(from, body)
	if err != nil {
		return ""
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if m := req.Messages[i]; m.Role == "user" {
			if said := userSaid(m); said != "" {
				return said
			}
		}
	}
	return ""
}

// markOpenRouterSharedPool keeps an upstream routing fact in the held attempt,
// rather than exposing it as a response header.
func markOpenRouterSharedPool(w http.ResponseWriter) {
	if h, ok := w.(*holdWriter); ok {
		h.sharedPool = true
	}
}

// markAntigravityTurnsAway keeps in the held attempt that the account was
// asked with system, the system prompt Antigravity turns away, so a failure
// on it isn't held against the account, and the hint that says why.
func markAntigravityTurnsAway(w http.ResponseWriter, system string) {
	if h, ok := w.(*holdWriter); ok {
		h.turnedAway = true
		h.turnedAwayHint = antigravity.Hint(system)
	}
}

// markAntigravityRefused marks the attempt when what the account said is the
// refusal Antigravity answers such a system prompt with. said is what the
// failure said once the status is gone: the 429's body arrives with its 429,
// and the reply's own error event arrives with 200 from translate and only
// its message, the Code Assist decoder keeping neither its code nor its
// status. An error event of any other kind says something else and marks
// nothing.
// It says whether it marked it.
func markAntigravityRefused(w http.ResponseWriter, p provider.Provider, system, said string) bool {
	if said == "" || !antigravity.TurnedAway(accountAgent(p), system, said) {
		return false
	}
	markAntigravityTurnsAway(w, system)
	return true
}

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
	// the try that answers is the one whose rate estimates the reply's
	// tokens (live.go), after a fallback another than the first
	liveOfInflight(inflightOf(r.Context())).routed(p.ID, unprefixed(model))
	// the tier the reply said, unknown where the vendor's word tells
	// nothing (servedTierAt)
	defer func() { call.Usage.Tier = servedThere(w, p, servedTierAt(p.VendorHost(), call.Usage.Tier)) }()
	// An answer on the Anthropic wire whose input held its cache is booked
	// with the cache counted once (cache_in_input.go). Deferred before
	// real, so it runs after it, on the vendor's own counts.
	defer func() {
		if call.To == provider.Anthropic {
			call.Usage = s.cacheOnce(p, model, from, body, call.Usage)
		}
	}()
	// What a plugin estimated (Usage.Estimated, plugins#1615) went to the
	// client with the reply; from here on the try's usage is what its
	// vendor counted alone, for the ledger, prices, routing and every other
	// reader of call.Usage
	defer func() { call.Usage = call.Usage.Real() }()
	// Normalize for the actual destination, separately on each fallback.
	// A call naming no function, and its answer, go to nobody
	// (nameless_calls.go, #7565), relayed or translated.
	if from == provider.Responses {
		body = namelessItemsOut(body)
		// a side turn magpie answers by a model it chose (a title, a
		// description, a summary, a commit message, a prediction) offers
		// none of the thread's tools, which a model called or answered
		// with no message over (#6910, #9096); one sent in Codex's own
		// shape (a ChatGPT account, a relay taking it as sent) goes as
		// Codex sent it (sideToolsKept)
		if keep, side := codex.SideTools(r.Context()); side && !sideToolsKept(p, r.Header, model) {
			body = codexSideBody(body, keep)
		}
	}
	// Native ChatGPT accounts accept standalone tool outputs themselves.
	if from == provider.Responses && (p.Account == nil || p.Account.Agent != "codex") {
		body = wire.JoinToolRuns(body)
		body = orphanedToolOutputs(body)
	}
	// but not a call with no result after it: the ChatGPT backend refuses
	// it "No tool output found for function call <id>" as OpenAI's API
	// does, on every turn after (JiYiice on X, Pi on a ChatGPT account's
	// model). Codex sends every call answered, so its own request goes
	// byte for byte.
	if from == provider.Responses {
		body = wire.PairToolItems(body)
	}
	if from == provider.Chat {
		// a call kept with an empty id, which a strict upstream turns
		// the whole request away for (#2611); before the relay, the
		// translation and a plugin's fetch alike
		body = wire.ChatCallIDs(body)
		// a call naming no function, and its answer, by the ids just
		// given (nameless_calls.go, #7565)
		body = namelessChatCallsOut(body)
	}
	if from == provider.Gemini {
		body = geminiResultNamesOut(body)
	}
	// a response the request named that magpie doesn't hold goes only to
	// a provider it is relayed to as written (prev_response.go): Claude's
	// and the ChatGPT backend's accounts drop it, as a translation does
	noteAnswered(r, "", "")
	if id := prevLost(r); id != "" && p.Account != nil && (p.Account.Agent == "claude" || p.Account.Agent == "codex") {
		return writePrevNotFound(w, id)
	}
	// every request to the provider goes through its own proxy, if it has
	// one (#237), or the model's own (rigentei on X): Via reads the model
	// off the ctx, so it is said first
	r = r.WithContext(p.Via(provider.WithModel(r.Context(), p.ID, model)))
	// the reply says who answered it (#822)
	noteMember(w, r, p, model)
	// A Claude Code subscription must run through the genuine binary. Direct
	// OAuth HTTP requests are content-classified as third-party traffic when
	// they carry another agent's harness (Pi, OpenCode, and others).
	if p.Account != nil && p.Account.Agent == "claude" {
		call.To = provider.Anthropic
		// the user asked for no Claude request to leave while its way out
		// is in a region Anthropic doesn't list (egress.Hold): it goes no
		// further, and as a request that never left, nobody rests for it
		// and the next member is asked
		if err := egress.Hold(r.Context(), claude.Proxy(r.Context())); err != nil {
			msg := media.NameOnce(p, err.Error())
			return writeError(w, from, http.StatusBadGateway, msg), msg
		}
		return s.serveClaudeSubscription(w, r, from, p, model, body, &call.Usage)
	}
	// Cursor's through the API its CLI talks to, with the CLI's sign-in
	// (gateway: a built-in here, cursor.go), without Claude Code's billing
	// line, which would make every turn's prompt a new one
	if p.Account != nil && p.Account.Agent == "cursor" {
		call.To = from
		own := body
		if from == provider.Anthropic {
			own = withoutBillingLine(body)
		}
		return s.serveCursor(w, r, from, p, model, own, &call.Usage)
	}
	// Copilot's Auto (all a Student plan may pick) is asked which model it
	// picks, as Copilot's clients do, and the request goes to that model on
	// the APIs it is served on, with the session's token
	if model == copilot.Auto && p.Account != nil && p.Account.Agent == "copilot" {
		r = r.WithContext(copilot.WithAutoPrompt(r.Context(), lastUserText(from, body)))
	}
	if ctx, m, err := p.ResolveAuto(r.Context(), model); err != nil {
		msg := media.NameOnce(p, err.Error())
		return writeError(w, from, 502, msg), msg
	} else if m != model {
		// the model Auto picked, through its own proxy if it has one
		r, model = r.WithContext(p.Via(provider.WithModel(ctx, p.ID, m))), m
		noteMember(w, r, p, model)
	}
	// Mistral's Responses API, for a Studio key alone: the key's kind is
	// asked of whoami for a Responses request, as a Chat one asks it, and
	// a request with more images than Mistral takes goes on Chat, where
	// the oldest are left out (mistral_responses.go)
	if from == provider.Responses && p.MistralResponses() {
		p.MistralKindAsked(r.Context())
		if mistralImagesOver(body) {
			p.Responses = ""
		}
	}
	// a backend that only streams gets a non-streaming request translated
	// (the provider is always streamed on that path) rather than relayed,
	// except a plugin's on Responses, which is relayed streamed and given
	// back whole (gathers)
	relayable := slices.Contains(s.usable(p, model), from) && (p.Account == nil || !p.Account.Stream || streamOf(body) || gathers(p, from, body))
	relay := relayable
	// a subagent's task its lead sealed (#1109) is lost by a translation,
	// as a native compaction is (#1099): responsesParts reads an
	// agent_message's text and images alone, so the sealed body would be
	// dropped and the NEW_TASK header asked alone. Every downgrade below
	// leaves a sealed task with who can open it, as it came, or the request
	// fails saying so
	sealed := from == provider.Responses && codex.HasSealedAgentMessage(body)
	// a Claude model is asked on Messages whatever API the client spoke,
	// for the cache breakpoints the translation adds: OpenCode speaks Chat
	// for every model, and a relay drops cache_control on Chat, so every
	// turn was billed uncached (ReturnTrue on Discord, after #997)
	if relay && from != provider.Anthropic && p.OnMessages(model) && slices.Contains(s.usable(p, model), provider.Anthropic) {
		relay = false
	}
	// a web search offered is done by the provider, or by magpie for it,
	// which a relayed request can't. The request is translated on the
	// client's own API all the same, not on Chat: Codex offers web_search
	// on every turn, and on a provider serving Responses each went out as
	// Chat (#997, Xiaomi MiMo)
	ownAPI := false
	// except a subagent's task its lead sealed (#1109): only the server
	// that sealed it reads it, and a translation would drop it; and Codex's
	// turn to a relay that takes it as Codex sent it (codexAsSent): the
	// translation merged the developer message into instructions, sent
	// apply_patch as a function, left web_search out and added
	// max_output_tokens, the shape such a relay turns away (maralica on
	// Discord). Its web_search goes to the relay as sent.
	if relay && searchedForIt(r.Context(), p, from, model, body) && !(sealed || codexAsSent(p, r.Header)) {
		relay, ownAPI = false, true
	}
	// Claude Code's advisor, which magpie runs for a model whose upstream
	// can't (advisor_serve.go): a relay would leave it out (advisorTools)
	if relay && advisedHere(r, p, from, from, model, body, wiresOf(r.Context())) {
		relay, ownAPI = false, true
	}
	// Copilot seals an argument the tools mark "encrypted" (spawn_agent's
	// message, MultiAgentV2) and then can't open what it sealed: the
	// subagent's turn came back "Encrypted function output content could
	// not be decrypted or decoded" (2026-10-17, a real account). Translated,
	// the marks are left out and the call goes back to Codex unsealed.
	if relay && from == provider.Responses && p.Account != nil && p.Account.Agent == "copilot" && wire.AsksSealing(body) {
		relay, ownAPI = false, true
	}
	// Zen's free models, and Go's own, are asked as OpenCode asks them
	// (zenfree.go)
	if p.OpenCodeShaped(model) {
		relay = false
	}
	// Factory's generate route always answers SSE, and droid sends no stream
	// field; a Gemini API is always asked streamGenerateContent
	// (upstreamPath). A client that asked for one JSON body is translated,
	// which reads that SSE and writes the JSON. Relaying it would hand the
	// client the data: lines under a 200. Vertex AI answers generateContent
	// whole, and a translation would drop what the client asked that magpie
	// doesn't read (its safetySettings, topK, schema, thinkingBudget 0)
	if relay && from == provider.Gemini && !streamOf(body) && !p.IsVertex() {
		relay = false
		// one asking an image's size or shape (imageConfig) is translated
		// on the provider's Gemini API, the only one that takes it, not on
		// the Chat API usable puts first, where the picture came at the
		// model's default size (#3820); any other goes to the first API
		// usable gives
		if fastjson.TopGet(body, "generationConfig").Get("imageConfig").IsObject() {
			ownAPI = true
		}
	}
	// a Qwen model that thinks gives one JSON body only with its thinking
	// off: DashScope turns the request away with "parameter.enable_thinking
	// must be set to false for non-streaming calls". One asked for whole is
	// asked streamed on Chat and given back whole, its thinking as the
	// model would have done it (ZekeXiao on X: a group's classifier on the
	// Qwen Token Plan, which magpie asks for one body)
	if relay && from == provider.Chat && !streamOf(body) && media.DashScope(p) {
		relay, ownAPI = false, true
	}
	// Codex's compaction trigger, or a compaction sealed where native
	// compaction is on, goes as it came: a translation would leave it out
	// (#1099)
	keep := s.keepsCompaction(from, p, model, body)
	// /responses/compact goes as it came to a provider that has the
	// route, or as Codex's trigger to an account that carries it
	// (responses_compact.go)
	compact := from == provider.Responses && wire.UnaryCompact(r)
	if compact {
		keep, relayable = true, s.compactsUnary(p, model)
		relay = relayable
	}
	// Codex's custom tools, to a model that turned them away before
	// (custom_tool.go, #2656): translated on the client's own API, which
	// offers them as functions
	// The body is read last: most tries go to a model that never turned
	// custom tools away, and reading a long Codex turn for them was a
	// decode of the whole conversation on every try (#8033).
	customOff := func() bool {
		if from != provider.Responses {
			return false
		}
		// Grok's, on Copilot's /responses in front of it: xAI takes no
		// custom tool (#3392), and Copilot's answer says no more than the
		// status — "422 Unprocessable Entity: Unprocessable Entity"
		// (#2951, #4374: six requests of one turn, all refused) — so
		// nothing tells magpie what to learn from. They go as functions
		// from the first ask.
		grok := p.Account != nil && p.Account.Agent == "copilot" && toolschema.GrokModel(model)
		// Mistral's, which takes functions alone, by its schema: any other
		// tool goes the same way (mistral_responses.go)
		if p.MistralResponses() {
			return mistralToolsOff(body)
		}
		if !grok && s.fits(p.ID, customToolRefused(model), from) {
			return false
		}
		return hasCustomTool(body)
	}
	if relay && !keep && customOff() {
		relay, ownAPI = false, true
	}
	// and input items a model turned away before (picture/kinds.go: a
	// subagent's agent_message to a server that knows OpenAI's first
	// items alone)
	// Mistral's takes those first items alone from the first ask
	// (mistral_responses.go)
	itemsOff := func() bool {
		return from == provider.Responses && !codex.InCompaction(r.Context()) && (p.MistralResponses() || !s.fits(p.ID, picture.InputKindsRefused(model), from)) && picture.HasOtherItem(body)
	}
	if relay && !keep && itemsOff() {
		relay, ownAPI = false, true
	}
	// and a backend that turned a request for one body away because it
	// only streams (stream_only.go) is asked streamed, translated
	streamOnly := (from == provider.Chat || from == provider.Responses) && !streamOf(body) && !s.fits(p.ID, streamOnlyRefused(model), from)
	if relay && !keep && streamOnly {
		relay, ownAPI = false, true
	}
	if (keep || sealed) && relayable {
		relay, ownAPI = true, false
	}
	// a plugin that wants the agent's request as it came is sent it
	// whatever magpie would have changed for it above: a search, an
	// advisor, a stream asked for (plugin_as_sent.go)
	if !relay && asSentFor(r.Context(), p, from) != nil && slices.Contains(s.usable(p, model), from) {
		relay, ownAPI = true, false
	}
	if relay {
		call.To = from
		// a web search magpie ran for the model, replayed to a provider
		// that runs none: left out, as a translation leaves it, since the
		// provider's own chat form answers it with nothing (wire.WithoutSearchCalls).
		// A relay Codex's turns go to as sent, and a native compaction,
		// keep what Codex sent.
		if from == provider.Responses && !keep && !searchesModel(p, from, model) && !codexAsSent(p, r.Header) {
			body = wire.WithoutSearchCalls(body)
		}
		status, msg, done := s.passthrough(w, r, p, from, model, body, &call.Usage)
		if done {
			return status, msg
		}
		// the model isn't served on the client's own API: speak another;
		// or it turned the custom tools away just now: speak it translated,
		// except a compaction or a sealed subagent task, which a
		// translation would leave out
		if customOff() || itemsOff() || !s.fits(p.ID, streamOnlyRefused(model), from) && !streamOf(body) {
			if keep || sealed {
				return writeError(w, from, status, msg), msg
			}
			ownAPI = true
		}
	}
	if keep {
		msg := fmt.Sprintf("%s doesn't serve %s on the Responses API, so Codex's native compaction can't be asked of it", p.Name, model)
		if compact {
			msg = wire.UnaryCompactError(model)
		}
		return writeError(w, from, 400, msg), msg
	}
	to := s.usable(p, model)
	if len(to) == 0 {
		// every API turned the model away: the one the user picked for it
		// is asked again, not the first the provider has a URL for, which
		// they said it isn't asked on (01huadalang: picked for Responses,
		// sent as chat after one refusal there)
		if proto, ok := p.ModelAPI(model); ok {
			to = []provider.Protocol{proto}
		} else {
			to = p.Speaks()
		}
	}
	if len(to) == 0 {
		msg := p.Name + " has no endpoint configured"
		return writeError(w, from, 502, msg), msg
	}
	if ownAPI && slices.Contains(to, from) && !firstElsewhere(p, model, from) {
		to = []provider.Protocol{from}
	}
	if id := prevLost(r); id != "" {
		return writePrevNotFound(w, id)
	}
	call.To = to[0]
	return s.translate(w, r, p, from, to[0], model, body, &call.Usage)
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

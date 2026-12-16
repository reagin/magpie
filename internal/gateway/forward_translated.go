package gateway

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// forwardTranslated sends one translated, streaming request upstream. A
// provider can serve a model on some of its endpoints and not others —
// OpenAI's and Copilot's newest models answer only /responses, Copilot's
// Claude models only /chat/completions — so when it says the model isn't
// served on this one, the request is built again for the next endpoint it
// speaks, and the model is remembered there.
func (s *Server) forwardTranslated(ctx context.Context, p provider.Provider, to provider.Protocol, req *Request, model string, in http.Header) (*http.Response, provider.Protocol, error) {
	tt := &translatedTurn{ctx: ctx, p: p, to: to, req: req, model: model}
	tt.fitModel()
	// the names in force, read once however many endpoints the request is
	// built for below
	tt.wires = wiresOf(tt.ctx)
	tt.web = tt.req.WebSearch
	if tt.req.CacheKey == "" && ownCacheKey(tt.p) {
		tt.ownKey = cacheKeyOf(in, tt.req)
	}
	for {
		ty := &translatedTry{s: s, model: model, in: in, tt: tt}
		if ty.run() == translatedDone {
			break
		}
	}
	return tt.reply, tt.to, tt.failed
}

// translatedTurn is one request forwardTranslated sends: the request as
// fitted so far, the API it is built for, and what the upstream's
// refusals taught it on the way.
type translatedTurn struct {
	// what forwardTranslated was given
	ctx   context.Context
	p     provider.Provider
	to    provider.Protocol
	req   *Request
	model string

	// set by forwardTranslated
	wires map[string]string
	web   bool

	// the conversation's cache key given a provider that may need one when
	// the client named none (ownCacheKey); "" once it was left out for a
	// refusal
	ownKey string

	// set by its passes

	// the cache key was left out to see if it was what the upstream refused
	dropped bool

	// Codex's image tool was left out to see if it was (#949), and the
	// request with it, to go back to when it wasn't; tried once
	withImage  *Request
	imageTried bool

	// Gemini's thinking levels turned away this time (wire.GeminiRefusedLevel)
	levelsRefused []string

	// the request before #176 asked it without reasoning, and the tools
	// refusal that made it ask (toolsWithoutEffort): none turned away too,
	// that refusal is the answer (#2670)
	beforeOff    *Request
	toolsRefusal []byte
	offAsked     bool

	// a level the vendor turned away was asked again at one it takes
	// (effortClamp); once
	effortClamped bool

	// the reply limit was filled in, the client having named none
	// (fillsOutput)
	filledOutput bool

	// DeepSeek turned away our swapped web tools once; retry unswapped
	deepseekRetried bool

	// what a pass done with the request answers it with: the reply, or
	// the error that kept one from coming
	reply  *http.Response
	failed error
}

// fitModel puts the user's headers for the model on its requests, and
// fits the effort asked to what the model takes: none for reasoning
// turned off, nothing for a model that takes no ask, a level it has,
// Vertex AI's levels; another provider's Gemini signatures go.
func (tt *translatedTurn) fitModel() {
	model := tt.model
	// the headers the user gave the model, on p's requests for it
	tt.ctx = provider.WithModel(tt.ctx, tt.p.ID, model)
	if tt.req.ThinkOff && tt.req.Effort != "none" && slices.Contains(tt.p.Efforts(model), "none") {
		// the client turned reasoning off (Effort reads that as low), and
		// the model can stop thinking: asked for none (#899)
		r := *tt.req
		r.Effort, tt.req = "none", &r
	}
	if provider.Reasonless(tt.p.ID, model) {
		// the user said it takes no reasoning ask: built with none, not
		// even reasoning turned off (yuexian7 on Discord)
		r := *tt.req
		r.Effort, r.ThinkOff, r.Thinking, r.OutputEffort, tt.req = "", false, false, "", &r
	}
	if tt.req.Effort != "" {
		if e := fitFor(tt.p, model, tt.req.Effort); e != tt.req.Effort {
			r := *tt.req
			r.Effort, tt.req = e, &r
		}
	}
	// Gemini's signatures another provider gave go to none (ownSignatures)
	tt.req = ownSignatures(tt.req, tt.p.ID)
	if tt.p.IsVertex() && !provider.VertexPartner(model) && !provider.VertexClaude(model) {
		// Gemini's levels; a partner model on chat completions, and
		// Claude on Anthropic's Messages API, are sent their effort as
		// at any vendor of that API
		tt.req = vertexEffort(tt.req, tt.p.Efforts(model))
	}
}

// translatedTry is one pass of forwardTranslated's loop: the request
// built for the API it is on and sent, and the refusal read for what to
// change before it is built again.
type translatedTry struct {
	// from the loop around it
	s     *Server
	model string
	in    http.Header
	tt    *translatedTurn

	// set by buildBody
	upModel         string
	body            []byte
	err             error
	deepseekSwapped bool // DeepSeek's own web tools went for web_search (withDeepSeekWebTools)
	path            string

	// set by send
	res *http.Response
	b   []byte
}

// translatedEnd is how a step of a pass ends: going on with the pass,
// building the request again, or done with it.
type translatedEnd int

const (
	translatedOn    translatedEnd = iota // the pass goes on to its next step
	translatedAgain                      // the request is built and sent again
	translatedDone                       // the request has its answer
)

// run builds the request for the API it is on, sends it, and reports
// whether it is built again.
func (ty *translatedTry) run() translatedEnd {
	ty.fitRequest()
	ty.fitTier()
	ty.fitOutput()
	if e := ty.buildBody(); e != translatedOn {
		return e
	}
	if e := ty.send(); e != translatedOn {
		return e
	}
	if e := ty.retryFields(); e != translatedOn {
		return e
	}
	if e := ty.retryThinking(); e != translatedOn {
		return e
	}
	if e := ty.retryShapes(); e != translatedOn {
		return e
	}
	if e := ty.retryEffort(); e != translatedOn {
		return e
	}
	if e := ty.retryTools(); e != translatedOn {
		return e
	}
	if e := ty.retryOptional(); e != translatedOn {
		return e
	}
	if e := ty.nextAPI(); e != translatedOn {
		return e
	}
	return translatedAgain
}

// fitRequest fits the request to what the provider takes on this API and
// to what it turned away before: the hour's cache marks, Codex's image
// tool, tool schemas, web search, the cache key, the effort and thinking,
// a forced tool, structured output, sampling, a prefill, and Gemini's
// fields and levels.
func (ty *translatedTry) fitRequest() {
	s, model, tt := ty.s, ty.model, ty.tt
	if tt.req.hourMarks && !s.fits(tt.p.ID, hourMarksRefused, tt.to) {
		r := *tt.req
		r.hourMarks, tt.req = false, &r
	}
	if mayDropImageTool(tt.p) && !s.fits(tt.p.ID, imageToolRefused, tt.to) {
		tt.req, _ = withoutImageToolReq(tt.req)
	}
	// Anthropic's Messages are folded as they're built (objectSchema)
	if tt.to != provider.Anthropic && s.foldsRoots(tt.p, model, tt.to) {
		tt.req, _ = objectRootsReq(tt.req)
	}
	// a tool schema whose required is left null (required_null.go)
	if s.fillsRequired(tt.p, tt.to) {
		tt.req, _ = requiredFilledReq(tt.req)
	}
	// only a provider that searches by itself is asked to
	if want := tt.web && searchesFor(tt.p, tt.to, model, tt.req); want != tt.req.WebSearch {
		r := *tt.req
		r.WebSearch, tt.req = want, &r
	}
	if tt.ownKey != "" {
		// only Chat and Responses carry it
		want := ""
		if (tt.to == provider.Chat || tt.to == provider.Responses) && s.fits(tt.p.ID, cacheKeyField, tt.to) {
			want = tt.ownKey
		}
		if tt.req.CacheKey != want {
			r := *tt.req
			r.CacheKey, tt.req = want, &r
		}
	}
	if tt.req.CacheKey != "" && !s.fits(tt.p.ID, cacheKeyField, tt.to) {
		r := *tt.req
		r.CacheKey, tt.req = "", &r
	}
	if want := tt.to == provider.Responses && loadsInPlace(tt.p) && s.fits(tt.p.ID, additionalToolsItem, tt.to); want != tt.req.LoadedInPlace {
		r := *tt.req
		r.LoadedInPlace, tt.req = want, &r
	}
	if tt.req.OwnEffort && tt.req.Effort != "" && !s.fits(tt.p.ID, ownEffortField(model), tt.to) {
		r := *tt.req
		r.Effort, tt.req = "", &r
	}
	if offEffort(tt.req.Effort) && s.turnedAway(tt.p, model, tt.req.Effort, tt.to) {
		r := *tt.req
		r.Effort, tt.req = onEffort(tt.p, model), &r
	}
	if tt.req.Effort == provider.PersistentEffort && tt.to != provider.Responses {
		r := *tt.req
		r.Effort, tt.req = persistentOn(tt.p, model, tt.to), &r
	}
	if e := s.fitTaken(tt.p, model, tt.req.Effort); e != tt.req.Effort {
		// at a level the vendor said the model takes (effortClamp)
		r := *tt.req
		r.Effort, tt.req = e, &r
	}
	if e := s.fitTaken(tt.p, model, tt.req.OutputEffort); e != tt.req.OutputEffort {
		// and the effort sent beside no thinking
		r := *tt.req
		r.OutputEffort, tt.req = e, &r
	}
	if tt.to == provider.Anthropic && tt.req.ThinkOff && !s.fits(tt.p.ID, offRefused(model), tt.to) {
		tt.req = thinkingBackOn(tt.p, model, tt.req)
	}
	if tt.to != provider.Anthropic && (tt.req.ThinkOff || tt.req.Effort == "" || offEffort(tt.req.Effort)) && !s.fits(tt.p.ID, thinkingNeeded(model), tt.to) {
		// a model whose upstream said thinking must be enabled: asked
		// to reason at its least on Chat or Responses (Anthropic's
		// body is given thinking once built, below)
		tt.req = thinkingBackOn(tt.p, model, tt.req)
	}
	if forcesTool(tt.req.ToolChoice) && !s.fits(tt.p.ID, forcedRefused(model), tt.to) {
		tt.req = unforced(tt.req)
	}
	if tt.req.Format != nil && !s.fits(tt.p.ID, formatRefused(model), tt.to) {
		tt.req = tt.req.inSystem()
	} else if tt.req.Format != nil && tt.to != provider.Anthropic && !s.fits(tt.p.ID, schemaRefused(model), tt.to) {
		tt.req = tt.req.asObject()
	}
	if drop := s.samplingTurnedAway(tt.p.ID, model, samplingClass(tt.req.Effort)); len(drop) > 0 && (tt.req.Temp != nil || tt.req.TopP != nil) {
		// a sampling parameter the model turned away by name before
		// (samplingFields)
		r := *tt.req
		for _, f := range drop {
			switch f {
			case "temperature":
				r.Temp = nil
			case "top_p":
				r.TopP = nil
			}
		}
		tt.req = &r
	}
	if tt.req.LastIsTurn && !tt.req.Resume && tt.req.endsWithAssistant() && !s.fits(tt.p.ID, prefillRefused(model), tt.to) {
		// a model that takes no prefill is asked to answer after the
		// client's last, assistant, message (prefill.go, #1447)
		tt.req = tt.req.userLast()
	}
	if tt.to == provider.Anthropic && tt.p.IsBedrock() && tt.req.Metadata != nil {
		// not the plain id Bedrock checks metadata.user_id against (#176)
		r := *tt.req
		r.Metadata, tt.req = nil, &r
	}
	if want := tt.to == provider.Chat && wire.GeminiCompat(tt.p.VendorHost(), model) && s.fits(tt.p.ID, wire.ThinkingConfigRefused(model), tt.to); want != tt.req.GeminiCompat {
		r := *tt.req
		r.GeminiCompat, tt.req = want, &r
	}
	if refused := tt.to == provider.Chat && wire.GeminiCompat(tt.p.VendorHost(), model) && !s.fits(tt.p.ID, wire.GoogleFieldsRefused(model), tt.to); refused != tt.req.googleRefused {
		// a backend that said it takes no google field: its tool
		// calls go without Gemini's signatures (#7935)
		r := *tt.req
		r.googleRefused, tt.req = refused, &r
	}
	if tt.req.GeminiCompat {
		// Gemini 3 turns away a thinking level the model hasn't
		// (gemini-3.8-flash has no minimal): reasoning off goes at the
		// least it has, and an effort at the nearest, of the levels
		// not turned away before
		levels := s.geminiLevels(tt.p, model, tt.to)
		if tt.req.ThinkOff {
			if l := ir.FitEffort("minimal", levels); l != tt.req.OffLevel {
				r := *tt.req
				r.OffLevel, tt.req = l, &r
			}
		} else if e := ir.FitEffort(tt.req.Effort, levels); (slices.Contains(wire.Gemini4Levels, tt.req.Effort) || tt.req.Effort == "max") && e != tt.req.Effort {
			r := *tt.req
			r.Effort, tt.req = e, &r
		}
	}
}

// fitTier decides the service tier the request asks for and whether it
// goes in the provider's own field: the one the client asked, a plugin's
// or another magpie's for fast mode, and priority on a model the user
// said serves Fast.
func (ty *translatedTry) fitTier() {
	s, model, tt := ty.s, ty.model, ty.tt
	// the tier the client asked for goes to a provider the user added
	// by its address as it was asked (Request.Tier), and to another
	// magpie, which offered it and serves it as its own Codex would be
	// (#1234), and to a provider plugin, on its Chat or Responses, when
	// it is one the plugin says the model is served at (#2514)
	own := tt.p.Preset == "" && tt.p.Account == nil || tt.p.IsRemoteMagpie()
	if tt.p.IsPlugin() {
		// fast mode in Claude's words (speed "fast", a fast pick from
		// an agent on its API) is the priority tier, or ultrafast for
		// a pick sent Ultrafast, on a plugin that says the model is
		// served at it (Lovest on Discord)
		tier := tt.req.Tier
		if tier == "" && tt.req.Fast {
			tier = "priority"
			if tt.req.Ultrafast || isUltra(tt.ctx) {
				tier = "ultrafast"
			}
		}
		own = tier != "" && (tt.to == provider.Chat || tt.to == provider.Responses) && slices.Contains(provider.PluginTiers(tt.p, model), tier)
		if own && tier != tt.req.Tier {
			r := *tt.req
			r.Tier, tt.req = tier, &r
		}
	}
	if tt.p.IsRemoteMagpie() && tt.req.Tier == "" && tt.req.Fast && (tt.to == provider.Chat || tt.to == provider.Responses) {
		// fast mode in Claude's words (a fast pick from an agent on
		// its API, littlekk88 on Discord) is the tier another magpie
		// offers it at: priority, or ultrafast for a pick sent
		// Ultrafast where it offers that. Its Chat or Responses reads
		// service_tier alone
		tiers := provider.RemoteTiers(tt.p, model)
		tier := "priority"
		if (tt.req.Ultrafast || isUltra(tt.ctx)) && slices.Contains(tiers, "ultrafast") {
			tier = "ultrafast"
		}
		if slices.Contains(tiers, tier) {
			r := *tt.req
			r.Tier, tt.req = tier, &r
		}
	}
	if !own && (tt.to == provider.Chat || tt.to == provider.Responses) && provider.FastOffered(tt.p, model) {
		// a model the user said serves Fast (#8107), of a preset's
		// provider too: sent the priority tier as it was asked, or for
		// a pick or member sent fast, and no other
		own = tt.req.Tier == "priority" || tt.req.Tier == "" && isOwnFast(tt.ctx) && !isUltra(tt.ctx)
	}
	if own := own && s.fits(tt.p.ID, tierField, tt.to); own != tt.req.OwnTier {
		r := *tt.req
		r.OwnTier, tt.req = own, &r
	}
	// a member or pick the user sent fast on a provider they added is
	// asked for priority (ultrafast, sent Ultrafast) on its OpenAI API whatever API the agent
	// spoke (#1615); one that turned the field away isn't (own is
	// false then)
	if tt.req.OwnTier && tt.req.Tier == "" && isOwnFast(tt.ctx) && (tt.to == provider.Chat || tt.to == provider.Responses) {
		tier := "priority"
		if isUltra(tt.ctx) {
			tier = "ultrafast" // a member sent Ultrafast there
		}
		r := *tt.req
		r.Tier, tt.req = tier, &r
	}
	// a pick sent Ultrafast from an agent on Claude's API, whose words
	// for it are speed "fast" (#1954): on the ChatGPT backend alone
	// (buildResponses)
	if tt.req.Fast && !tt.req.Ultrafast && isUltra(tt.ctx) && tt.to == provider.Responses {
		r := *tt.req
		r.Ultrafast, tt.req = true, &r
	}
}

// fitOutput fills in the reply limit the client named none of, as the
// model's own, where the vendor may read none as less, unless it turned
// the one filled in away before.
func (ty *translatedTry) fitOutput() {
	s, model, tt := ty.s, ty.model, ty.tt
	// Anthropic's API needs a reply limit: one the client didn't name
	// is the model's own, not a flat 16384 (#1792, askedOutput). So on
	// a vendor's Chat or Responses, which may read none as less than
	// the model gives (fillsOutput), unless it turned the one filled
	// in away before
	if tt.req.MaxTokens <= 0 && fillsOutput(tt.p, tt.to) && (tt.to == provider.Anthropic || s.fits(tt.p.ID, outputFillRefused(model), tt.to)) {
		n := askedOutput(tt.p, model)
		if tt.to != provider.Anthropic {
			// the window holds the prompt and the reply together
			n = roomedOutput(n, contextOf(tt.p, model), estimate(tt.req))
		}
		if n > 0 {
			r := *tt.req
			r.MaxTokens, tt.req = n, &r
			tt.filledOutput = tt.to != provider.Anthropic
		}
	}
}

// buildBody builds the body for this API and fits it to the vendor: the
// billing line, thinking it needs, Mistral's, xAI's and DeepSeek's
// fields, item ids, the history's tools, the vendor's own name for the
// model, and the path it goes to.
func (ty *translatedTry) buildBody() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	// a relay's effort family goes as the id of the effort the
	// request was built at (effort_variants.go)
	ty.upModel = provider.UpstreamNameAsIn(tt.wires, tt.p.ID, model, tt.p.SentIDAt(model, tt.req.Effort))
	sent := tt.req
	if dropsBillingLine(tt.p, tt.to, model, ty.upModel) && claude.BillingHeader.MatchString(tt.req.System) {
		// Claude Code's billing line, which changes every turn, as the
		// first words of another API's prompt or a vendor's model's:
		// its prompt cache missed from the first byte (#1600,
		// billing_line.go)
		r := *tt.req
		r.System, sent = claude.WithoutBillingHeader(r.System), &r
	}
	ty.body, ty.err = buildFor(tt.p, tt.to, sent, model)
	if ty.err != nil {
		tt.reply, tt.failed = nil, ty.err
		return translatedDone
	}
	noteWireEffort(tt.ctx, tt.to, sent, model)
	if tt.to == provider.Anthropic && !s.fits(tt.p.ID, thinkingNeeded(model), tt.to) {
		// a model whose upstream said thinking must be enabled
		// (thinkingNeededRefusal): a request built thinking off, or
		// with none (a short one), goes thinking at the least budget
		if nb, ok := withThinkingEnabled(ty.body); ok {
			ty.body = nb
		}
	}
	if tt.to == provider.Chat && (tt.p.IsBedrock() || tt.p.IsAzure()) {
		ty.body = asCompletionTokens(ty.body)
	}
	if tt.to == provider.Chat && (tt.p.VendorPreset() == "mistral" || tt.p.VendorHost() == "api.mistral.ai") {
		// an earlier turn's reasoning, which the build replays in
		// reasoning_content for a model whose name says DeepSeek
		// wherever it is served (wire.ChatReplaysReasoning), and Mistral
		// turns that field away (#494): the thinking part it takes,
		// as the relayed route converts it. The Chat route alone had
		// it; every follow-up of a Codex tool loop was refused, 422
		// extra_forbidden (#4906)
		ty.body = wire.MistralThinking(ty.body)
		ty.body = picture.MistralLimit(ty.body)
	}
	if tt.to == provider.Responses && !keepsLoneNone(tt.p) {
		// the "none" buildResponses keeps for a request that turned
		// tools off with none declared goes to the Grok plugin alone,
		// which reads it before adding x_search and drops it before
		// Grok (0.1.18, #3110). Any other upstream was never sent it:
		// xAI turns it away (#378), and no other plugin's vendor has
		// been tried with it
		ty.body = withoutLoneToolChoice(ty.body)
	}
	if tt.to == provider.Responses && (codex.ValidatesItemIDs(tt.p) || !s.fits(tt.p.ID, codex.ItemIDsRefused(model), tt.to)) {
		// and the input items' ids go as an upstream that checks them
		// takes them, as a relayed one's do: the built request replays
		// upstream-minted ids, including Copilot's 420-character seals
		// (#4525, #5812), and another provider's call_ids can exceed
		// OpenAI's 64-character limit (#6941, IotXws97689 on X).
		// A call and its result are bounded alike only for known or
		// learned validators; other Responses upstreams may carry
		// opaque state in long call_ids, which must go back unchanged.
		ty.body = plainItemIDs(codex.BoundCallIDs(ty.body))
	}
	if tt.to == provider.Chat && tt.req.WebSearch && (tt.p.IsRemoteMagpie() || chatPluginSearches(tt.p)) {
		// the other magpie, or a chat plugin whose upstream searches, searches for it
		ty.body = fastjson.WithFields(ty.body, map[string]any{"web_search_options": map[string]any{}})
	}
	if tt.to == provider.Responses && !s.fits(tt.p.ID, idlessReasoningRefused(model), tt.to) {
		// a reasoning item without an id (a turn's text, or the " "
		// a step leads with for DeepSeek), to a channel that turned
		// one away before (idless_reasoning.go)
		ty.body = withoutIDlessReasoning(ty.body)
	}
	if !s.fits(tt.p.ID, historyToolsRefused, tt.to) {
		// a stub for each tool the history called and tools lacks,
		// to an upstream that turned such a call away before
		// (undeclared_tools.go)
		ty.body, _, _ = withHistoryTools(tt.to, ty.body)
	}
	// xAI's own API takes neither a sealed reasoning item's null
	// content nor a system turn in Messages (xai_body.go, #3392) —
	// the built body as the relayed one
	ty.body = xaiBody(tt.p, tt.to, ty.body)
	// Drop client-replayed srvtoolu_ card pairs before sending to
	// DeepSeek's Anthropic API (search_deepseek.go)
	ty.body = deepseekReplayedCardsOut(tt.p, tt.to, ty.body)
	// DeepSeek's own Anthropic API web tools when SearchFetch is on
	// (search_deepseek.go), sharing the passthrough rule after thinking
	// adjustments; skip if the client scoped web_search by domain
	if !sent.WebSearchScoped && !tt.deepseekRetried && s.fits(tt.p.ID, websearch.DeepSeekRefused(model), tt.to) && (ty.upModel == model || s.fits(tt.p.ID, websearch.DeepSeekRefused(ty.upModel), tt.to)) {
		ty.body, ty.deepseekSwapped = withDeepSeekWebTools(tt.ctx, tt.p, tt.to, ty.upModel, ty.body)
	}
	// a Gemini 3 or later on an Anthropic or Chat relay is asked a
	// thinking level, never a budget (gemini_level_body.go)
	ty.body = geminiLevelBody(tt.p, tt.to, model, ty.body)
	if tt.to == provider.CodeAssist && tt.p.Account != nil {
		// the envelope is named in there, where the id it carries is
		// known: on Antigravity that is the variant the effort picked,
		// not the model magpie knows. It is built from what goes
		// (sent), the billing line left out as for buildFor
		ty.body = codeAssistBody(tt.p, sent, model, tt.wires)
	} else if ty.upModel != model {
		// the vendor's own name for the model goes in the model field
		// and nowhere else: everything above shaped the request from
		// the model magpie knows, which is what those decisions are
		// about
		ty.body = fastjson.WithModel(ty.body, ty.upModel)
	}
	ty.path = upstreamPath(tt.p, tt.to, model, ty.upModel)
	if tt.req.Resume && tt.to == provider.Chat && chatPrefill(tt.p.VendorHost(), model) == "prefix" {
		// DeepSeek serves its prefix mode under /beta, beside the /v1
		// the base carries
		tt.p.Chat = strings.TrimSuffix(tt.p.Chat, "/v1")
		ty.path = "/beta" + ty.path
	}
	return translatedOn
}

// send sends the request, and a reply that worked tells what the refusal
// before it was about: the cache key, the image tool, DeepSeek's web
// tools. A refusal is read for the steps after it, unless the provider's
// errors are the client's.
func (ty *translatedTry) send() translatedEnd {
	s, model, in, tt := ty.s, ty.model, ty.in, ty.tt
	upModel := ty.upModel
	fctx := tt.ctx
	if tt.p.IsPlugin() && tt.req.Effort != "" {
		// the effort picked, which a plugin's model with variants is
		// told in X-Magpie-Effort: the body says only what Gemini's
		// thinkingConfig can, and loses minimal and xhigh
		fctx = provider.WithEffort(tt.ctx, tt.req.Effort)
	}
	// the name it goes out as, for ${modelProvider} and ${modelName}
	// in the user's headers (modelparts.go)
	fctx = provider.WithSentName(fctx, tt.p.ID, upModel)
	ty.res, ty.err = s.forward(fctx, tt.p, tt.to, model, ty.path, tt.p.Prepare(ty.body), in)
	if ty.err != nil || ty.res.StatusCode < 400 {
		if tt.dropped && ty.err == nil {
			// it was the key: not sent there again
			s.markUnfit(tt.p.ID, cacheKeyField, tt.to)
		}
		if tt.withImage != nil && ty.err == nil {
			// it was the image tool: not offered there again
			s.markUnfit(tt.p.ID, imageToolRefused, tt.to)
		}
		if tt.deepseekRetried && ty.err == nil {
			// DeepSeek turned away the swapped web tools: stay on web_search_20250305
			s.markUnfit(tt.p.ID, websearch.DeepSeekRefused(model), tt.to)
			if upModel != model {
				s.markUnfit(tt.p.ID, websearch.DeepSeekRefused(upModel), tt.to)
			}
		}
		tt.reply, tt.failed = ty.res, ty.err
		return translatedDone
	}
	if ty.deepseekSwapped && ty.res.StatusCode == http.StatusBadRequest {
		b, _ := io.ReadAll(io.LimitReader(ty.res.Body, 1<<20))
		ty.res.Body.Close()
		ty.res.Body = io.NopCloser(bytes.NewReader(b))
		if websearch.DeepSeekRefusal(ty.res.StatusCode, b) {
			tt.deepseekRetried = true
			return translatedAgain
		}
	}
	if tt.p.PassesErrors() {
		// its errors are the client's (errors=pass): not asked again
		tt.reply, tt.failed = ty.res, nil
		return translatedDone
	}
	ty.b, _ = io.ReadAll(io.LimitReader(ty.res.Body, 1<<20))
	ty.res.Body.Close()
	ty.res.Body = io.NopCloser(bytes.NewReader(ty.b))
	return translatedOn
}

// servesElsewhere reports whether p serves model on an API besides proto
// that hasn't turned it away.
func (s *Server) servesElsewhere(p provider.Provider, model string, proto provider.Protocol) bool {
	return slices.ContainsFunc(s.usable(p, model), func(x provider.Protocol) bool { return x != proto })
}

// additionalToolsItem is the Responses input item a deferred tool goes to
// the upstream in where a result loaded it (Request.LoadedInPlace); a
// provider that refused it is remembered under it in unfit.
const additionalToolsItem = "additional_tools"

// loadsInPlace is whether p's Responses API is sent a tool an Anthropic
// client's tool search loaded in an additional_tools item at the place it
// was loaded (#2660): OpenAI's own API with a key, whose tool search guide
// documents the item and that its tools load at the end of the context
// so the cached prefix is kept, and a provider the user said takes it
// (provider.Provider.AdditionalTools), and a ChatGPT (Codex) account:
// the ChatGPT backend takes the item where it was loaded, the model calls
// the tools in it, and the cached prefix is kept (#4738: 7680 tokens read
// from cache on each load where it read none with the tools moved up).
// Nothing else is, unless the user says so: xAI's Responses API answers
// 422 "unknown item type" (#350), and a relay, another vendor's sign-in
// or a plugin's vendor hasn't been tried. additional-tools=off
// (AdditionalToolsOff) turns the default off.
func loadsInPlace(p provider.Provider) bool {
	if p.AdditionalToolsOff {
		return false
	}
	if p.AdditionalTools {
		return true
	}
	if p.Account != nil {
		return p.Account.Agent == "codex"
	}
	h := p.VendorHost()
	return !p.IsPlugin() && !p.IsAzure() && (h == "api.openai.com" || strings.HasSuffix(h, ".api.openai.com"))
}

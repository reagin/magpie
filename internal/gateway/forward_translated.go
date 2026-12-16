package gateway

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// forwardTranslated sends one translated, streaming request upstream. A
// provider can serve a model on some of its endpoints and not others —
// OpenAI's and Copilot's newest models answer only /responses, Copilot's
// Claude models only /chat/completions — so when it says the model isn't
// served on this one, the request is built again for the next endpoint it
// speaks, and the model is remembered there.
func (s *Server) forwardTranslated(ctx context.Context, p provider.Provider, to provider.Protocol, req *Request, model string, in http.Header) (*http.Response, provider.Protocol, error) {
	// the headers the user gave the model, on p's requests for it
	ctx = provider.WithModel(ctx, p.ID, model)
	if req.ThinkOff && req.Effort != "none" && slices.Contains(p.Efforts(model), "none") {
		// the client turned reasoning off (Effort reads that as low), and
		// the model can stop thinking: asked for none (#899)
		r := *req
		r.Effort, req = "none", &r
	}
	if provider.Reasonless(p.ID, model) {
		// the user said it takes no reasoning ask: built with none, not
		// even reasoning turned off (yuexian7 on Discord)
		r := *req
		r.Effort, r.ThinkOff, r.Thinking, r.OutputEffort, req = "", false, false, "", &r
	}
	if req.Effort != "" {
		if e := fitFor(p, model, req.Effort); e != req.Effort {
			r := *req
			r.Effort, req = e, &r
		}
	}
	// Gemini's signatures another provider gave go to none (ownSignatures)
	req = ownSignatures(req, p.ID)
	if p.IsVertex() && !provider.VertexPartner(model) && !provider.VertexClaude(model) {
		// Gemini's levels; a partner model on chat completions, and
		// Claude on Anthropic's Messages API, are sent their effort as
		// at any vendor of that API
		req = vertexEffort(req, p.Efforts(model))
	}
	// the names in force, read once however many endpoints the request is
	// built for below
	wires := wiresOf(ctx)
	web := req.WebSearch
	// the cache key was left out to see if it was what the upstream refused
	dropped := false
	// the conversation's cache key given a provider that may need one when
	// the client named none (ownCacheKey); "" once it was left out for a
	// refusal
	ownKey := ""
	if req.CacheKey == "" && ownCacheKey(p) {
		ownKey = cacheKeyOf(in, req)
	}
	// Codex's image tool was left out to see if it was (#949), and the
	// request with it, to go back to when it wasn't; tried once
	var withImage *Request
	imageTried := false
	// Gemini's thinking levels turned away this time (wire.GeminiRefusedLevel)
	var levelsRefused []string
	// the request before #176 asked it without reasoning, and the tools
	// refusal that made it ask (toolsWithoutEffort): none turned away too,
	// that refusal is the answer (#2670)
	var beforeOff *Request
	var toolsRefusal []byte
	offAsked := false
	// a level the vendor turned away was asked again at one it takes
	// (effortClamp); once
	effortClamped := false
	// the reply limit was filled in, the client having named none
	// (fillsOutput)
	filledOutput := false
	// DeepSeek turned away our swapped web tools once; retry unswapped
	deepseekRetried := false
	for {
		if req.hourMarks && !s.fits(p.ID, hourMarksRefused, to) {
			r := *req
			r.hourMarks, req = false, &r
		}
		if mayDropImageTool(p) && !s.fits(p.ID, imageToolRefused, to) {
			req, _ = withoutImageToolReq(req)
		}
		// Anthropic's Messages are folded as they're built (objectSchema)
		if to != provider.Anthropic && s.foldsRoots(p, model, to) {
			req, _ = objectRootsReq(req)
		}
		// a tool schema whose required is left null (required_null.go)
		if s.fillsRequired(p, to) {
			req, _ = requiredFilledReq(req)
		}
		// only a provider that searches by itself is asked to
		if want := web && searchesFor(p, to, model, req); want != req.WebSearch {
			r := *req
			r.WebSearch, req = want, &r
		}
		if ownKey != "" {
			// only Chat and Responses carry it
			want := ""
			if (to == provider.Chat || to == provider.Responses) && s.fits(p.ID, cacheKeyField, to) {
				want = ownKey
			}
			if req.CacheKey != want {
				r := *req
				r.CacheKey, req = want, &r
			}
		}
		if req.CacheKey != "" && !s.fits(p.ID, cacheKeyField, to) {
			r := *req
			r.CacheKey, req = "", &r
		}
		if want := to == provider.Responses && loadsInPlace(p) && s.fits(p.ID, additionalToolsItem, to); want != req.LoadedInPlace {
			r := *req
			r.LoadedInPlace, req = want, &r
		}
		if req.OwnEffort && req.Effort != "" && !s.fits(p.ID, ownEffortField(model), to) {
			r := *req
			r.Effort, req = "", &r
		}
		if offEffort(req.Effort) && s.turnedAway(p, model, req.Effort, to) {
			r := *req
			r.Effort, req = onEffort(p, model), &r
		}
		if req.Effort == provider.PersistentEffort && to != provider.Responses {
			r := *req
			r.Effort, req = persistentOn(p, model, to), &r
		}
		if e := s.fitTaken(p, model, req.Effort); e != req.Effort {
			// at a level the vendor said the model takes (effortClamp)
			r := *req
			r.Effort, req = e, &r
		}
		if e := s.fitTaken(p, model, req.OutputEffort); e != req.OutputEffort {
			// and the effort sent beside no thinking
			r := *req
			r.OutputEffort, req = e, &r
		}
		if to == provider.Anthropic && req.ThinkOff && !s.fits(p.ID, offRefused(model), to) {
			req = thinkingBackOn(p, model, req)
		}
		if to != provider.Anthropic && (req.ThinkOff || req.Effort == "" || offEffort(req.Effort)) && !s.fits(p.ID, thinkingNeeded(model), to) {
			// a model whose upstream said thinking must be enabled: asked
			// to reason at its least on Chat or Responses (Anthropic's
			// body is given thinking once built, below)
			req = thinkingBackOn(p, model, req)
		}
		if forcesTool(req.ToolChoice) && !s.fits(p.ID, forcedRefused(model), to) {
			req = unforced(req)
		}
		if req.Format != nil && !s.fits(p.ID, formatRefused(model), to) {
			req = req.inSystem()
		} else if req.Format != nil && to != provider.Anthropic && !s.fits(p.ID, schemaRefused(model), to) {
			req = req.asObject()
		}
		if drop := s.samplingTurnedAway(p.ID, model, samplingClass(req.Effort)); len(drop) > 0 && (req.Temp != nil || req.TopP != nil) {
			// a sampling parameter the model turned away by name before
			// (samplingFields)
			r := *req
			for _, f := range drop {
				switch f {
				case "temperature":
					r.Temp = nil
				case "top_p":
					r.TopP = nil
				}
			}
			req = &r
		}
		if req.LastIsTurn && !req.Resume && req.endsWithAssistant() && !s.fits(p.ID, prefillRefused(model), to) {
			// a model that takes no prefill is asked to answer after the
			// client's last, assistant, message (prefill.go, #1447)
			req = req.userLast()
		}
		if to == provider.Anthropic && p.IsBedrock() && req.Metadata != nil {
			// not the plain id Bedrock checks metadata.user_id against (#176)
			r := *req
			r.Metadata, req = nil, &r
		}
		if want := to == provider.Chat && wire.GeminiCompat(p.VendorHost(), model) && s.fits(p.ID, wire.ThinkingConfigRefused(model), to); want != req.GeminiCompat {
			r := *req
			r.GeminiCompat, req = want, &r
		}
		if refused := to == provider.Chat && wire.GeminiCompat(p.VendorHost(), model) && !s.fits(p.ID, wire.GoogleFieldsRefused(model), to); refused != req.googleRefused {
			// a backend that said it takes no google field: its tool
			// calls go without Gemini's signatures (#7935)
			r := *req
			r.googleRefused, req = refused, &r
		}
		if req.GeminiCompat {
			// Gemini 3 turns away a thinking level the model hasn't
			// (gemini-3.8-flash has no minimal): reasoning off goes at the
			// least it has, and an effort at the nearest, of the levels
			// not turned away before
			levels := s.geminiLevels(p, model, to)
			if req.ThinkOff {
				if l := ir.FitEffort("minimal", levels); l != req.OffLevel {
					r := *req
					r.OffLevel, req = l, &r
				}
			} else if e := ir.FitEffort(req.Effort, levels); (slices.Contains(wire.Gemini4Levels, req.Effort) || req.Effort == "max") && e != req.Effort {
				r := *req
				r.Effort, req = e, &r
			}
		}
		// the tier the client asked for goes to a provider the user added
		// by its address as it was asked (Request.Tier), and to another
		// magpie, which offered it and serves it as its own Codex would be
		// (#1234), and to a provider plugin, on its Chat or Responses, when
		// it is one the plugin says the model is served at (#2514)
		own := p.Preset == "" && p.Account == nil || p.IsRemoteMagpie()
		if p.IsPlugin() {
			// fast mode in Claude's words (speed "fast", a fast pick from
			// an agent on its API) is the priority tier, or ultrafast for
			// a pick sent Ultrafast, on a plugin that says the model is
			// served at it (Lovest on Discord)
			tier := req.Tier
			if tier == "" && req.Fast {
				tier = "priority"
				if req.Ultrafast || isUltra(ctx) {
					tier = "ultrafast"
				}
			}
			own = tier != "" && (to == provider.Chat || to == provider.Responses) && slices.Contains(provider.PluginTiers(p, model), tier)
			if own && tier != req.Tier {
				r := *req
				r.Tier, req = tier, &r
			}
		}
		if p.IsRemoteMagpie() && req.Tier == "" && req.Fast && (to == provider.Chat || to == provider.Responses) {
			// fast mode in Claude's words (a fast pick from an agent on
			// its API, littlekk88 on Discord) is the tier another magpie
			// offers it at: priority, or ultrafast for a pick sent
			// Ultrafast where it offers that. Its Chat or Responses reads
			// service_tier alone
			tiers := provider.RemoteTiers(p, model)
			tier := "priority"
			if (req.Ultrafast || isUltra(ctx)) && slices.Contains(tiers, "ultrafast") {
				tier = "ultrafast"
			}
			if slices.Contains(tiers, tier) {
				r := *req
				r.Tier, req = tier, &r
			}
		}
		if !own && (to == provider.Chat || to == provider.Responses) && provider.FastOffered(p, model) {
			// a model the user said serves Fast (#8107), of a preset's
			// provider too: sent the priority tier as it was asked, or for
			// a pick or member sent fast, and no other
			own = req.Tier == "priority" || req.Tier == "" && isOwnFast(ctx) && !isUltra(ctx)
		}
		if own := own && s.fits(p.ID, tierField, to); own != req.OwnTier {
			r := *req
			r.OwnTier, req = own, &r
		}
		// a member or pick the user sent fast on a provider they added is
		// asked for priority (ultrafast, sent Ultrafast) on its OpenAI API whatever API the agent
		// spoke (#1615); one that turned the field away isn't (own is
		// false then)
		if req.OwnTier && req.Tier == "" && isOwnFast(ctx) && (to == provider.Chat || to == provider.Responses) {
			tier := "priority"
			if isUltra(ctx) {
				tier = "ultrafast" // a member sent Ultrafast there
			}
			r := *req
			r.Tier, req = tier, &r
		}
		// a pick sent Ultrafast from an agent on Claude's API, whose words
		// for it are speed "fast" (#1954): on the ChatGPT backend alone
		// (buildResponses)
		if req.Fast && !req.Ultrafast && isUltra(ctx) && to == provider.Responses {
			r := *req
			r.Ultrafast, req = true, &r
		}
		// Anthropic's API needs a reply limit: one the client didn't name
		// is the model's own, not a flat 16384 (#1792, askedOutput). So on
		// a vendor's Chat or Responses, which may read none as less than
		// the model gives (fillsOutput), unless it turned the one filled
		// in away before
		if req.MaxTokens <= 0 && fillsOutput(p, to) && (to == provider.Anthropic || s.fits(p.ID, outputFillRefused(model), to)) {
			n := askedOutput(p, model)
			if to != provider.Anthropic {
				// the window holds the prompt and the reply together
				n = roomedOutput(n, contextOf(p, model), estimate(req))
			}
			if n > 0 {
				r := *req
				r.MaxTokens, req = n, &r
				filledOutput = to != provider.Anthropic
			}
		}
		// a relay's effort family goes as the id of the effort the
		// request was built at (effort_variants.go)
		upModel := provider.UpstreamNameAsIn(wires, p.ID, model, p.SentIDAt(model, req.Effort))
		sent := req
		if dropsBillingLine(p, to, model, upModel) && claude.BillingHeader.MatchString(req.System) {
			// Claude Code's billing line, which changes every turn, as the
			// first words of another API's prompt or a vendor's model's:
			// its prompt cache missed from the first byte (#1600,
			// billing_line.go)
			r := *req
			r.System, sent = claude.WithoutBillingHeader(r.System), &r
		}
		body, err := buildFor(p, to, sent, model)
		if err != nil {
			return nil, to, err
		}
		noteWireEffort(ctx, to, sent, model)
		if to == provider.Anthropic && !s.fits(p.ID, thinkingNeeded(model), to) {
			// a model whose upstream said thinking must be enabled
			// (thinkingNeededRefusal): a request built thinking off, or
			// with none (a short one), goes thinking at the least budget
			if nb, ok := withThinkingEnabled(body); ok {
				body = nb
			}
		}
		if to == provider.Chat && (p.IsBedrock() || p.IsAzure()) {
			body = asCompletionTokens(body)
		}
		if to == provider.Chat && (p.VendorPreset() == "mistral" || p.VendorHost() == "api.mistral.ai") {
			// an earlier turn's reasoning, which the build replays in
			// reasoning_content for a model whose name says DeepSeek
			// wherever it is served (wire.ChatReplaysReasoning), and Mistral
			// turns that field away (#494): the thinking part it takes,
			// as the relayed route converts it. The Chat route alone had
			// it; every follow-up of a Codex tool loop was refused, 422
			// extra_forbidden (#4906)
			body = wire.MistralThinking(body)
			body = picture.MistralLimit(body)
		}
		if to == provider.Responses && !keepsLoneNone(p) {
			// the "none" buildResponses keeps for a request that turned
			// tools off with none declared goes to the Grok plugin alone,
			// which reads it before adding x_search and drops it before
			// Grok (0.1.18, #3110). Any other upstream was never sent it:
			// xAI turns it away (#378), and no other plugin's vendor has
			// been tried with it
			body = withoutLoneToolChoice(body)
		}
		if to == provider.Responses && (codex.ValidatesItemIDs(p) || !s.fits(p.ID, codex.ItemIDsRefused(model), to)) {
			// and the input items' ids go as an upstream that checks them
			// takes them, as a relayed one's do: the built request replays
			// upstream-minted ids, including Copilot's 420-character seals
			// (#4525, #5812), and another provider's call_ids can exceed
			// OpenAI's 64-character limit (#6941, IotXws97689 on X).
			// A call and its result are bounded alike only for known or
			// learned validators; other Responses upstreams may carry
			// opaque state in long call_ids, which must go back unchanged.
			body = plainItemIDs(codex.BoundCallIDs(body))
		}
		if to == provider.Chat && req.WebSearch && (p.IsRemoteMagpie() || chatPluginSearches(p)) {
			// the other magpie, or a chat plugin whose upstream searches, searches for it
			body = fastjson.WithFields(body, map[string]any{"web_search_options": map[string]any{}})
		}
		if to == provider.Responses && !s.fits(p.ID, idlessReasoningRefused(model), to) {
			// a reasoning item without an id (a turn's text, or the " "
			// a step leads with for DeepSeek), to a channel that turned
			// one away before (idless_reasoning.go)
			body = withoutIDlessReasoning(body)
		}
		if !s.fits(p.ID, historyToolsRefused, to) {
			// a stub for each tool the history called and tools lacks,
			// to an upstream that turned such a call away before
			// (undeclared_tools.go)
			body, _, _ = withHistoryTools(to, body)
		}
		// xAI's own API takes neither a sealed reasoning item's null
		// content nor a system turn in Messages (xai_body.go, #3392) —
		// the built body as the relayed one
		body = xaiBody(p, to, body)
		// Drop client-replayed srvtoolu_ card pairs before sending to
		// DeepSeek's Anthropic API (search_deepseek.go)
		body = deepseekReplayedCardsOut(p, to, body)
		// DeepSeek's own Anthropic API web tools when SearchFetch is on
		// (search_deepseek.go), sharing the passthrough rule after thinking
		// adjustments; skip if the client scoped web_search by domain
		deepseekSwapped := false
		if !sent.WebSearchScoped && !deepseekRetried && s.fits(p.ID, websearch.DeepSeekRefused(model), to) && (upModel == model || s.fits(p.ID, websearch.DeepSeekRefused(upModel), to)) {
			body, deepseekSwapped = withDeepSeekWebTools(ctx, p, to, upModel, body)
		}
		// a Gemini 3 or later on an Anthropic or Chat relay is asked a
		// thinking level, never a budget (gemini_level_body.go)
		body = geminiLevelBody(p, to, model, body)
		if to == provider.CodeAssist && p.Account != nil {
			// the envelope is named in there, where the id it carries is
			// known: on Antigravity that is the variant the effort picked,
			// not the model magpie knows. It is built from what goes
			// (sent), the billing line left out as for buildFor
			body = codeAssistBody(p, sent, model, wires)
		} else if upModel != model {
			// the vendor's own name for the model goes in the model field
			// and nowhere else: everything above shaped the request from
			// the model magpie knows, which is what those decisions are
			// about
			body = fastjson.WithModel(body, upModel)
		}
		path := upstreamPath(p, to, model, upModel)
		if req.Resume && to == provider.Chat && chatPrefill(p.VendorHost(), model) == "prefix" {
			// DeepSeek serves its prefix mode under /beta, beside the /v1
			// the base carries
			p.Chat = strings.TrimSuffix(p.Chat, "/v1")
			path = "/beta" + path
		}
		fctx := ctx
		if p.IsPlugin() && req.Effort != "" {
			// the effort picked, which a plugin's model with variants is
			// told in X-Magpie-Effort: the body says only what Gemini's
			// thinkingConfig can, and loses minimal and xhigh
			fctx = provider.WithEffort(ctx, req.Effort)
		}
		// the name it goes out as, for ${modelProvider} and ${modelName}
		// in the user's headers (modelparts.go)
		fctx = provider.WithSentName(fctx, p.ID, upModel)
		res, err := s.forward(fctx, p, to, model, path, p.Prepare(body), in)
		if err != nil || res.StatusCode < 400 {
			if dropped && err == nil {
				// it was the key: not sent there again
				s.markUnfit(p.ID, cacheKeyField, to)
			}
			if withImage != nil && err == nil {
				// it was the image tool: not offered there again
				s.markUnfit(p.ID, imageToolRefused, to)
			}
			if deepseekRetried && err == nil {
				// DeepSeek turned away the swapped web tools: stay on web_search_20250305
				s.markUnfit(p.ID, websearch.DeepSeekRefused(model), to)
				if upModel != model {
					s.markUnfit(p.ID, websearch.DeepSeekRefused(upModel), to)
				}
			}
			return res, to, err
		}
		if deepseekSwapped && res.StatusCode == http.StatusBadRequest {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			res.Body = io.NopCloser(bytes.NewReader(b))
			if websearch.DeepSeekRefusal(res.StatusCode, b) {
				deepseekRetried = true
				continue
			}
		}
		if p.PassesErrors() {
			// its errors are the client's (errors=pass): not asked again
			return res, to, nil
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if filledOutput && outputFieldRefused(res.StatusCode, b) {
			// the model's own limit, filled in, turned away (a list or
			// models.dev saying more than the vendor takes): asked again
			// naming none, as the client did, and so from then on
			log.Printf("gateway: %s turned away max tokens %d for %s (%d); asked naming none from now on", p.ID, req.MaxTokens, model, res.StatusCode)
			s.markUnfit(p.ID, outputFillRefused(model), to)
			r := *req
			r.MaxTokens, req, filledOutput = 0, &r, false
			continue
		}
		if to == provider.Responses && badRequest(res.StatusCode) && idlessReasoningRefusal.Match(failwords.Of(b)) &&
			s.fits(p.ID, idlessReasoningRefused(model), to) && !bytes.Equal(withoutIDlessReasoning(body), body) {
			// a reasoning item without an id turned away (a DeepSeek
			// channel's 422, idless_reasoning.go): asked again without
			// one, and so from then on
			log.Printf("gateway: %s turned away reasoning without an id for %s (%d); sent none from now on", p.ID, model, res.StatusCode)
			s.markUnfit(p.ID, idlessReasoningRefused(model), to)
			continue
		}
		if req.LoadedInPlace && refusesField(res.StatusCode, b, additionalToolsItem) && fastjson.BodyHas(body, `"`+additionalToolsItem+`"`) {
			// an upstream that turns the item away is asked again with the
			// loaded tools among the others, and not sent it again: the
			// prompt's prefix changes from here, as before #2660, and the
			// log says so rather than the cache seeming kept
			log.Printf("gateway: %s turned away additional_tools (%d); loaded tools go in tools from now on", p.ID, res.StatusCode)
			s.markUnfit(p.ID, additionalToolsItem, to)
			r := *req
			r.LoadedInPlace, req = false, &r
			continue
		}
		if req.hourMarks && to == provider.Anthropic && hourMarksRefusal(res.StatusCode, b) {
			// an upstream that turns the hour's cache marks away (a relay
			// that knows no ttl) is asked again with Anthropic's default
			// five minutes, and so from then on
			log.Printf("gateway: %s turned away 1h cache marks for %s (%d); marked for 5m from now on", p.ID, model, res.StatusCode)
			s.markUnfit(p.ID, hourMarksRefused, to)
			r := *req
			r.hourMarks, req = false, &r
			continue
		}
		if to == provider.Anthropic && res.StatusCode == http.StatusBadRequest &&
			wire.SamplingDeprecated.Match(b) && (req.Temp != nil || req.TopP != nil) {
			// a Claude by a name samplingAsTaken can't read refuses the
			// sampling a Chat or Responses client sent (#1454): asked once
			// more without it, as a relayed request is
			r := *req
			r.Temp, r.TopP = nil, nil
			req = &r
			continue
		}
		if ss := withReasoningSampling(p, to, body, refusedSampling(res.StatusCode, b, body)); len(ss) > 0 {
			// a sampling parameter the model turns away by name (Copilot's
			// Auto pick, plugins#2053): asked again without it, and so
			// from then on for this model alone (samplingFields)
			log.Printf("gateway: %s turned away %s for %s (%d); sent without it from now on", p.ID, strings.Join(ss, ", "), model, res.StatusCode)
			for _, f := range ss {
				s.markUnfit(p.ID, samplingFieldRefused(f, model, samplingClass(req.Effort)), to)
			}
			continue
		}
		if to == provider.Anthropic && req.ThinkOff && res.StatusCode == http.StatusBadRequest && refusesThinkingOff(b) {
			// a vendor's model that always thinks (GLM-5.3, #699) refuses
			// the thinking off a client asked for (#1636): asked again
			// thinking at its least, as it was before, and so from then on
			s.markUnfit(p.ID, offRefused(model), to)
			req = thinkingBackOn(p, model, req)
			continue
		}
		if res.StatusCode == http.StatusBadRequest && thinkingNeededRefusal.Match(b) && s.fits(p.ID, thinkingNeeded(model), to) {
			if _, off := withThinkingEnabled(body); to == provider.Anthropic && off || to != provider.Anthropic && (req.ThinkOff || req.Effort == "" || offEffort(req.Effort)) {
				// sent no thinking, or thinking off, which the upstream
				// takes the model only with (Claude Desktop's check, a
				// title): asked again thinking at its least, and so from
				// then on
				s.markThinkingNeeded(p, to, model, upModel)
				continue
			}
		}
		if req.GeminiCompat && res.StatusCode == http.StatusBadRequest {
			if l := wire.GeminiRefusedLevel(b); l != "" {
				// a thinking level the model hasn't, turned away: Gemini's
				// fields were taken (not refusesThinkingConfig), and the
				// model is asked again at the nearest level it has left,
				// and so from then on. One turned away again, with no
				// other left, goes back as it came.
				if slices.Contains(levelsRefused, l) {
					return res, to, nil
				}
				levelsRefused = append(levelsRefused, l)
				s.markUnfit(p.ID, levelRefused(model, l), to)
				continue
			}
		}
		if req.endsWithAssistant() && refusesPrefill(res.StatusCode, b) {
			// the model takes no prefill (#1447), remembered for it alone.
			// A conversation the client ended with the assistant's message
			// is asked again with a user turn after it; magpie's own
			// continuation of a cut reply isn't (streamTranslated)
			s.markUnfit(p.ID, prefillRefused(model), to)
			if req.LastIsTurn && !req.Resume {
				req = req.userLast()
				continue
			}
		}
		if req.GeminiCompat && fastjson.BodyHas(body, `"extra_body"`) && refusesThinkingConfig(res.StatusCode, b) {
			// Gemini's own fields turned away (a proxy that isn't in front
			// of Google after all, a backend behind a local router that
			// doesn't take google, or Google changing them): asked as
			// before, with reasoning_effort, and not sent them again for
			// this model
			s.markUnfit(p.ID, wire.ThinkingConfigRefused(model), to)
			if refusesGoogleFields(res.StatusCode, b) {
				// no google field at all, the signatures in tool calls
				// neither (#7935): asked again without them too
				s.markUnfit(p.ID, wire.GoogleFieldsRefused(model), to)
			}
			continue
		}
		if to == provider.Chat && !req.googleRefused && wire.GeminiCompat(p.VendorHost(), model) && fastjson.BodyHas(body, `"extra_content"`) && refusesGoogleFields(res.StatusCode, b) {
			// the tool calls' extra_content.google turned away on a turn
			// that sent no thinking_config to learn it from (#7935):
			// asked again without, and not sent it again for this model
			s.markUnfit(p.ID, wire.GoogleFieldsRefused(model), to)
			continue
		}
		if badRequest(res.StatusCode) && s.fits(p.ID, historyToolsRefused, to) {
			if _, names, toolless := withHistoryTools(to, body); len(names) > 0 && refusesHistoryTools(b, names, toolless) {
				// a history call to a tool the request doesn't declare,
				// or calls with no tools, turned away (pi's and T3 Code's
				// tool_search): asked again with a stub declared for each
				// such tool, and so from then on
				s.markUnfit(p.ID, historyToolsRefused, to)
				continue
			}
		}
		if badRequest(res.StatusCode) && rootUnionRefusal.Match(b) && s.fits(p.ID, rootUnionRefused(model), to) {
			if _, changed := objectRootsReq(req); changed {
				// a tool's parameters refused for a union at their root
				// (#1271): asked again with them folded to an object, and
				// so from then on
				s.markUnfit(p.ID, rootUnionRefused(model), to)
				continue
			}
		}
		if badRequest(res.StatusCode) && requiredNullRefusal.Match(b) && s.fits(p.ID, requiredNullRefused, to) {
			if _, changed := requiredFilledReq(req); changed {
				// a tool's schema refused for a required that is null
				// (required_null.go): asked again with them filled, and so
				// from then on
				s.markUnfit(p.ID, requiredNullRefused, to)
				continue
			}
		}
		if to == provider.Responses && badRequest(res.StatusCode) && codex.ItemIDRefusal(b) {
			// an input item's id or call_id turned away for its characters or
			// length by an unknown validator (a relay in front of OpenAI,
			// #5812): asked again with ids it takes, and so from then on —
			// the build above reads the refusal. With no id left to change,
			// the refusal is returned.
			if nb := plainItemIDs(codex.BoundCallIDs(body)); !bytes.Equal(nb, body) {
				s.markUnfit(p.ID, codex.ItemIDsRefused(model), to)
				continue
			}
		}
		if req.Format != nil && refusesFormat(res.StatusCode, b) {
			if to != provider.Anthropic && req.Format.Type == "json_schema" {
				// a schema turned away by an upstream that takes any
				// JSON object (DeepSeek; Xiaomi MiMo's Token Plan,
				// #2126): asked again for an object, the schema in the
				// system prompt, and so from then on
				s.markUnfit(p.ID, schemaRefused(model), to)
				req = req.asObject()
				continue
			}
			// structured output turned away by the model or the relay in
			// front of it (a schema Anthropic can't hold, an object
			// refused too): asked again with the format in the system
			// prompt, and so from then on
			s.markUnfit(p.ID, formatRefused(model), to)
			req = req.inSystem()
			continue
		}
		if !effortClamped {
			if _, ok := s.effortClamp(p, model, cmp.Or(req.Effort, req.OutputEffort), res.StatusCode, b); ok {
				// a level the vendor doesn't take on the model, turned
				// away with the ones it does: asked again once at the
				// nearest of those (fitTaken, above), and so from then on
				effortClamped = true
				continue
			}
		}
		if offEffort(req.Effort) && res.StatusCode == http.StatusBadRequest && (effortLevelsNamed.Match(b) || p.IsVertex() && wire.GeminiRefusedLevel(b) != "") {
			// reasoning turned off, which the model refuses naming the
			// levels it takes (Command Code's `expected one of "low"|…`
			// for Claude Code's auto mode classifier, #394), or Vertex AI
			// refuses minimal for: asked again at its lowest, and so from
			// then on
			s.markUnfit(p.ID, offRefused(model), to)
			if beforeOff != nil {
				// the none was #176's, for tools the upstream takes with no
				// reasoning on chat (#2670: a relay that names none and
				// refuses it): any other level is refused as the first
				// was, so the request isn't asked again at its lowest. The
				// tools refusal is the answer, which wrongEndpoint reads:
				// the provider has no other API to try, a group's next
				// member is asked (shapeRefused), and the agent is told the
				// Responses URL to set
				req, b = beforeOff, toolsRefusal
				beforeOff = nil
				res.Body = io.NopCloser(bytes.NewReader(b))
			} else {
				r := *req
				r.Effort, req = onEffort(p, model), &r
				continue
			}
		}
		if (req.Effort == "" || offEffort(req.Effort)) && beforeOff == nil && res.StatusCode == http.StatusBadRequest && needsReasoning(req.Effort, b) {
			// no reasoning effort, or none, turned away by a model that
			// needs one (a Codex title on a model other than its own
			// asks none, cybercaius on Discord): asked again once at its
			// lowest, low where its levels aren't known
			if offEffort(req.Effort) {
				s.markUnfit(p.ID, offRefused(model), to)
			}
			r := *req
			r.Effort, req = onEffort(p, model), &r
			continue
		}
		if req.OwnEffort {
			if refused, value := ownEffortRefused(res.StatusCode, b, req.Effort); refused {
				// the effort magpie added for auto mode's classifier
				// (fitAutoModeClassifier) turned away: none, by a model
				// that reasons, is asked again at low; any other refusal,
				// the field's, without it, as before. Remembered either way
				r := *req
				if value && offEffort(req.Effort) {
					s.markUnfit(p.ID, offRefused(model), to)
					r.Effort = onEffort(p, model)
				} else {
					s.markUnfit(p.ID, ownEffortField(model), to)
					r.Effort = ""
				}
				req = &r
				continue
			}
		}
		if res.StatusCode == http.StatusBadRequest && (wire.SignaturesReach(p, to, model) || to == provider.Chat && signsOwn(req, p.ID)) && wire.SignatureRefused.Match(b) {
			// a signature Google won't take (a client changed it, or
			// another provider gave it before magpie noted whose it was):
			// the calls waved through instead, for this request
			if r, had := withoutSignatures(req); had {
				req = r
				continue
			}
		}
		if forcesTool(req.ToolChoice) && res.StatusCode == http.StatusBadRequest && toolChoiceRefused.Match(b) {
			// a model that can't be made to call a tool (#668): asked
			// again with the call left to it, and so from then on
			s.markUnfit(p.ID, forcedRefused(model), to)
			req = unforced(req)
			continue
		}
		if to == provider.Chat && res.StatusCode == http.StatusBadRequest && req.Effort != "none" &&
			toolsWithoutEffort.Match(b) && !s.servesElsewhere(p, model, to) && !offAsked && !s.turnedAway(p, model, "none", to) {
			// tools with reasoning refused on chat, and no Responses API
			// to take them to: asked again without reasoning (#176). Once
			// none is known refused it isn't asked again (the loop would
			// take it up to the lowest level, refused the same): the
			// refusal goes on as one of the endpoint (#2670)
			beforeOff, toolsRefusal, offAsked = req, b, true
			r := *req
			r.Effort, req = "none", &r
			continue
		}
		if withImage != nil {
			// not the image tool: offered again, and the next guess tried
			req, withImage = withImage, nil
		} else if !imageTried && mayDropImageTool(p) && badRequest(res.StatusCode) && !wrongEndpoint(res.StatusCode, b) && !copilot.Refusal(b) {
			// a bare 400 over Codex's image tool, which a vendor's API
			// that can't take it gives (#949): asked again without it,
			// and not offered it again once that works
			if r, had := withoutImageToolReq(req); had {
				withImage, req, imageTried = req, r, true
				continue
			}
		}
		if req.OwnTier && req.Tier == "priority" && provider.FastOffered(p, model) && tierValueRefused(res.StatusCode, b) {
			// Fast on a model the user said serves it (#8107), turned away
			// by the upstream before any output: asked again once at the
			// usual speed, at the same effort, which the request's record
			// shows (sent without the tier it asked for). Not remembered:
			// the next request asks for Fast again, as the user said
			r := *req
			r.Tier, req = "", &r
			continue
		}
		if req.OwnTier && req.Tier != "" && slices.Contains(refusedOptional(res.StatusCode, b, body), tierField) {
			// the field turned away: asked again without it, and not sent
			// it again. A value it doesn't offer reaches the client as the
			// upstream said it, as on a relayed request
			s.markUnfit(p.ID, tierField, to)
			r := *req
			r.Tier, req = "", &r
			continue
		}
		// magpie's own key is what a refusal is about only when it says so:
		// another 400 is not asked again for it
		ownKeyKept := ownKey != "" && req.CacheKey == ownKey && !refusesField(res.StatusCode, b, cacheKeyField)
		if req.CacheKey != "" && !ownKeyKept && badRequest(res.StatusCode) && !wrongEndpoint(res.StatusCode, b) && !copilot.Refusal(b) {
			// a vendor that turns away fields it doesn't know is asked again
			// without the cache key, and not sent it again once that works —
			// at once when its error names the key; not every error does
			if refusesField(res.StatusCode, b, cacheKeyField) {
				s.markUnfit(p.ID, cacheKeyField, to)
			} else {
				dropped = true
			}
			ownKey = ""
			r := *req
			r.CacheKey, req = "", &r
			continue
		}
		dropped = false
		// Responses is asked first there only for what it tells of the
		// cache, not because the model needs it: a model the vendor doesn't
		// serve on it (404) is asked on Chat, as before #1578
		cacheOnly := to == provider.Responses && res.StatusCode == http.StatusNotFound && p.ResponsesTellsCache()
		if cacheOnly || wrongEndpoint(res.StatusCode, b) {
			s.markUnfit(p.ID, model, to)
		} else if s.noChannelElsewhere(p, model, to, res.StatusCode, b) {
			s.markNoChannel(p.ID, model, to)
		} else {
			return res, to, nil
		}
		s.markAPI(p.ID, to, res.StatusCode, b)
		next := s.usable(p, model)
		if len(next) == 0 {
			return res, to, nil
		}
		to, beforeOff = next[0], nil
	}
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

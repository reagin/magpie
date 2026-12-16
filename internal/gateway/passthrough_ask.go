package gateway

import (
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// nameModel reads the reply limit the client asked, before the body
// changes, and puts the provider's own name for the model in the body.
func (t *passTurn) nameModel() {
	p, proto, model := t.p, t.proto, t.model
	// the headers the user gave the model, on p's requests for it
	t.r = t.r.WithContext(provider.WithModel(t.r.Context(), p.ID, model))
	if proto == provider.Chat || proto == provider.Anthropic {
		t.capped = int(fastjson.TopGet(t.body, "max_tokens").Int())
		if t.capped == 0 && proto == provider.Chat {
			t.capped = int(fastjson.TopGet(t.body, "max_completion_tokens").Int())
		}
	} else if proto == provider.Responses {
		t.capped = int(fastjson.TopGet(t.body, "max_output_tokens").Int())
	}
	// a relay's effort family goes as the id of the effort asked
	// (effort_variants.go); any other model as magpie knows it
	t.upstream = provider.UpstreamNameAsIn(wiresOf(t.r.Context()), p.ID, model, p.SentIDAt(model, sentEffortIf(p, model, proto, t.body)))
	t.cuts = passthroughCuts(p, proto, model, t.upstream)
	if proto == provider.Anthropic && !wire.AnthropicModel.MatchString(model) && !provider.Reasonless(p.ID, model) &&
		!wire.AnthropicReplaysThinking(p.VendorHost(), model) && !wire.AnthropicReplaysThinking(p.VendorHost(), t.upstream) {
		t.body, t.relModel, t.billed = rewriteModelAndThinkingOffHeldCut(t.body, t.upstream, t.cuts)
	} else {
		t.body, t.relModel, t.billed = rewriteModelHeldCut(t.body, t.upstream, t.cuts)
	}
}

// shapeAsk fits what every API is sent and decides how the reply is
// asked: streamed for a client that asked for one body, gathered here, or
// as the agent asked it.
func (t *passTurn) shapeAsk() {
	p, proto := t.p, t.proto
	upstream := t.upstream
	// the name it goes out as, for ${modelProvider} and ${modelName} in
	// the user's headers (modelparts.go)
	t.r = t.r.WithContext(provider.WithSentName(t.r.Context(), p.ID, upstream))
	if proto == provider.Chat || proto == provider.Responses {
		t.body = withMistralCacheKey(p, t.r.Header, t.body)
	}
	if proto == provider.Responses {
		// Claude's blocks magpie gave a Responses client go back to Claude
		// alone; to this API the item is its summary, as before
		t.body = claude.WithoutSeals(t.body)
		// and Mistral's takes only the values its schema has room for
		// (mistral_responses.go)
		t.body = mistralResponsesFit(p, t.body)
	}
	// a Messages client that asked for one body, of a remote magpie:
	// asked streamed, so a proxy in front of it (a Cloudflare Tunnel's 524
	// at about 100s) sees the remote's keepalives while the model is
	// quiet, and the stream gathered into the body (gatherMessages, #8484).
	// So is magpie's searcher (searching, search.go's searchWith): a relay
	// that only streams wrote its search's server_tool_use and
	// web_search_tool_result blocks into a stream alone, and answered
	// stream:false with the text, so the pages found were lost (#8772);
	// others turn stream:false away or answer it with nothing
	t.wholeMessages = proto == provider.Anthropic && (p.IsRemoteMagpie() || searching(t.r.Context())) && !streamOf(t.body)
	if t.wholeMessages {
		t.body = fastjson.WithFields(t.body, map[string]any{"stream": true})
	}
	// a /responses/compact to an account is asked on /responses with
	// Codex's compaction_trigger, streamed, and gathered into the
	// response.compaction (responses_compact.go, #7285)
	t.byTrigger = proto == provider.Responses && wire.UnaryCompact(t.r) && wire.CompactsByTrigger(p)
	if gathers(p, proto, t.body) || t.byTrigger {
		t.gather = &gathered{h: http.Header{}, status: http.StatusOK, capped: int(fastjson.TopGet(t.body, "max_output_tokens").Int())}
		if t.byTrigger {
			t.gather.compact, t.gather.kept = true, wire.CompactKept(t.body)
			t.body = wire.WithCompactionTrigger(t.body)
		}
		t.body = fastjson.WithFields(t.body, map[string]any{"stream": true})
	}
	if proto == provider.Responses && codexAudioAccount(p) {
		// a sound in Chat's shape, in the shape Codex sends one
		// (codex_audio.go)
		t.body = codexAudio(t.body)
	}
	if !t.wholeMessages && t.gather == nil {
		// the reply the agent asked, so its own Accept goes with it
		// (accept_as_sent.go, #8954)
		t.r = t.r.WithContext(withAgentAccept(t.r.Context()))
	}
}

// responsesBody fits a Responses request to the provider: Codex's shape,
// its tool search, reasoning to replay and the item ids a relay checks.
func (t *passTurn) responsesBody() {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream, replay := t.upstream, t.replay
	if codexAsSent(p, t.r.Header) {
		// as Codex sent it, its model name alone swapped: a relay
		// that checks it is Codex's own turns away the shape fitted
		// for other backends (#1758)
		return
	}
	if p.RejectsTemperature(model) {
		// a model whose list refuses them (a plugin's temperature:
		// false, #2492), as the translation of one leaves them out
		t.body = withoutFields(t.body, "temperature", "top_p")
	}
	// Responses Lite's shape, its tools as an input item (#350) and its
	// reasoning context, goes only to OpenAI; anyone else is sent what
	// Codex sends a model that isn't Lite
	if !liteKept(p, proto, fromCodex(t.r.Header), modelOf(t.body)) {
		t.body = fromLite(t.body)
	}
	// only the ChatGPT backend runs Codex's tool search as Codex sends
	// it, and DeepSeek's own API for deepseek-flash (searchesAsSent).
	// Anyone else is sent it as a function, and one that takes an
	// additional_tools item the tools it found there, after its
	// result, so the tools and the earlier items keep the cached
	// prefix (tourweint on X)
	switch {
	case p.Account != nil && p.Account.Agent == "codex":
	case searchesAsSent(p, upstream) && s.fits(p.ID, clientSearchRefused, proto):
		t.searchAsSent = fastjson.BodyHas(t.body, `"`+wire.ToolSearch)
	default:
		t.searchInPlace = loadsInPlace(p) && s.fits(p.ID, additionalToolsItem, proto)
		t.body, t.searchFn = searchAsFunctionIn(t.body, t.searchInPlace)
	}
	t.body = forVendor(p, t.body, codex.AsksCompaction(t.r.Context()))
	// Ark takes web_search in the shape its docs give, and only the include
	// values it knows (websearch/ark.go)
	t.body = websearch.ForArk(p, t.body)
	if replay {
		// its reasoning goes back as text, never left out: DeepSeek
		// refuses a request without it (#1104)
		t.body = wire.WithReasoningText(t.body)
	} else {
		if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() || !s.fits(p.ID, codex.BareReasoningRefused(model), proto) {
			// reasoning magpie gave Codex, an id with nothing sealed in
			// it, which they'd look up and not find (#1008), nor does an
			// upstream that has turned it away before (#1044)
			t.body = codex.WithoutBareReasoning(t.body)
		}
		if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() || p.Account != nil && p.Account.Agent == "codex" || !s.fits(p.ID, codex.ReasoningTextRefused(model), proto) {
			// another vendor's reasoning with its text in it (a
			// routing group's DeepSeek turn), which OpenAI and the
			// ChatGPT backend take only empty, nor does an upstream
			// that has turned it away before (#1411)
			t.body = codex.WithoutReasoningText(t.body)
		}
		if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() || p.Account != nil && p.Account.Agent == "codex" || !s.fits(p.ID, codex.CitationOffsetRefused(model), proto) {
			// a citation another vendor's reply wrote without the
			// offsets OpenAI's schema wants (Volcengine Ark's
			// url_citation, #4921), which the ChatGPT backend
			// refuses the whole replay over, nor does an upstream
			// that has turned one away before
			t.body = withoutOffsetlessCitations(t.body)
		}
	}
	if !s.fits(p.ID, idlessReasoningRefused(model), proto) {
		// a reasoning item without an id, the " " a step leads with
		// for DeepSeek, to a channel that turned one away before
		// (idless_reasoning.go)
		t.body = withoutIDlessReasoning(t.body)
	}
	// a call's id with the marks magpie put on it for another API's
	// turn taken off (call_id_marks.go)
	t.body = ownCallIDsOut(p, proto, t.body)
	// Relays enforce OpenAI's item ID prefixes too, including during
	// compaction. call_id stays unchanged so tool outputs remain paired.
	t.body = codex.CallItemIDs(t.body)
	// and an item id with a character OpenAI's don't have, another
	// vendor's (Muse Spark's "rs_…:rs_…"), to an upstream that checks
	// them (echo_ts)
	if codex.ValidatesItemIDs(p) || !s.fits(p.ID, codex.ItemIDsRefused(model), proto) {
		t.body = plainItemIDs(codex.BoundCallIDs(t.body))
	}
	// xAI's API turns away a tool_choice with no tools beside it ("A
	// tool_choice was set on the request but no tools were specified"),
	// and Copilot's /responses, in front of it for Grok, with a bare
	// 400: Codex's compaction summary goes without its tools (#378).
	// Anywhere else it goes as asked, which a relay checking Codex's
	// shape wants (#292).
	if refusesLoneToolChoice(p) {
		t.body = withoutLoneToolChoice(t.body)
	}
	// Open Design's amr-link answers Codex's compaction summary, its
	// one request with no tools, 400 upstream_error: it is sent no
	// empty tools and no choice beside them (opendesign_tools.go)
	if openDesign(p) {
		t.body = withoutEmptyTools(t.body)
	}
}

// chatBody fits a Chat request to the provider: the message shapes a
// vendor turns away, Gemini's signatures and each vendor's own fields.
func (t *passTurn) chatBody() {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream := t.upstream
	if p.RejectsTemperature(model) {
		// a model whose list refuses them (a plugin's temperature:
		// false, #2492): a translation leaves them out (build), so
		// does the relay of one the provider understands as it came
		t.body = withoutFields(t.body, "temperature", "top_p")
	}
	t.body = developerAsSystem(t.body)
	// a content of text parts, which a vendor's server that takes a
	// string alone turns the whole request away for (Atria on Discord)
	t.body = wire.TextPartsAsString(t.body)
	// images that a tool put in its result, which some backends take
	// there only as text and turn the request away for (#8457)
	t.body = wire.ToolImagesFollowToolMessages(t.body)
	// a turn the client cut off before it said anything, which
	// DeepSeek and Kimi turn every later request away for (#2599)
	t.body = wire.SilentAssistantsOut(t.body)
	// a call no tool message answers, or an answer to no call, which
	// Kimi and OpenAI turn the whole request away for: what a fork
	// at an earlier turn or a stopped reply leaves (Paidaixinbao on X)
	t.body = wire.ToolPairsOut(t.body)
	if mistral := p.VendorPreset() == "mistral" || p.VendorHost() == "api.mistral.ai"; !mistral && (wire.ChatWantsReasoning(wire.BuildHost(p), model) || wire.ChatWantsReasoning(wire.BuildHost(p), upstream)) {
		// a tool call the client kept no thinking for, which DeepSeek
		// turns the whole request away for (#1462), and which an
		// official Moonshot or Kimi host asks back the same way
		t.body = wire.WithReasoningOnToolTurns(t.body)
	}
	// a client that took the gateway for an Ollama server (its
	// /api/tags and /api/show are answered in Ollama's shape) sends
	// Ollama's per-request options beside its Chat fields: Hermes
	// Agent's {"num_ctx": …} from /api/show's context length. No Chat
	// API reads them, Ollama's own /v1 included (its
	// ChatCompletionRequest has no options), and a strict one turns
	// the whole request away: Gemini's OpenAI-compatible API over a
	// name it doesn't know (#3097), Mistral with 422 extra_forbidden
	// (lijiho96940561 on X). Their runner settings have no place
	// there, as the Ollama route's own body builder judges
	// (ollamaChatBody), so no upstream is sent them
	t.body = withoutOllamaOptions(t.body)
	compat := wire.GeminiCompat(p.VendorHost(), model) && s.fits(p.ID, wire.GoogleFieldsRefused(model), proto)
	// Gemini's thought signatures, which came to the client in its
	// calls' ids, go back where Gemini wants them; another upstream
	// gets the calls' own ids (#687), and so does a Gemini-looking
	// route whose backend said it takes no google field (#7935)
	t.body = chatCallSignatures(t.body, compat, p.ID, true)
	// and the key of a Responses upstream's sealed reasoning, with what
	// is left of a signature magpie no longer has (call_id_marks.go)
	t.body = ownCallIDsOut(p, proto, t.body)
	if p.VendorPreset() == "mistral" || p.VendorHost() == "api.mistral.ai" {
		// an earlier turn's reasoning_content, which Mistral turns
		// away, as the thinking part it takes (#494)
		t.body = wire.MistralThinking(t.body)
		t.body = picture.MistralLimit(t.body)
	}
	if toolschema.IsKimi(p, proto) {
		// another vendor's reasoning_details (MiMo's, with a stream's
		// index in each entry), which Kimi turns away in any shape:
		// its thinking as the reasoning_content Kimi takes (#1765)
		t.body = wire.ReasoningDetailsAsContent(t.body)
	}
	if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() {
		// Qwen's switch and Kimi Code's (thinking: {type: …}), which
		// OpenAI turns away as arguments it doesn't know, and Azure
		// OpenAI as well
		t.body = withoutFields(t.body, "enable_thinking", "thinking")
	}
	if p.IsBedrock() || p.IsAzure() {
		// Azure's reasoning deployments (o4-mini, gpt-5) turn
		// max_tokens away as Bedrock's GPT models do
		t.body = asCompletionTokens(t.body)
	}
}

// geminiBody fits a Gemini request to the provider: whether it is asked
// whole, and the signatures and call ids only magpie gave.
func (t *passTurn) geminiBody() {
	p, proto := t.p, t.proto
	// the handler put stream in the body so serve can tell a
	// streamGenerateContent from a generateContent. droid's generate
	// body has no such field, and Factory ignores it.
	t.geminiWhole = !streamOf(t.body)
	t.body = withoutFields(t.body, "stream")
	// a signature another provider gave goes to none (ownSignatures)
	t.body = geminiBodySignatures(t.body, p.ID, true)
	// a call's id with the marks magpie put on it for another API's
	// turn taken off (call_id_marks.go)
	t.body = ownCallIDsOut(p, proto, t.body)
	if p.IsVertex() {
		// contents ending with the model's turn, which Vertex AI
		// turns away (#8872, prefill.go)
		t.body, _ = geminiUserLastBody(t.body)
	}
}

// anthropicBody fits a Messages request to the provider: call ids and
// pairs, Claude Code's advisor and billing line, and thinking as the
// model takes it.
func (t *passTurn) anthropicBody() {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream, cuts := t.upstream, t.cuts
	// what the client holds, taken before the upstream gets its own
	// call ids back below, and those given back to it (tool_use_ids.go,
	// #4910)
	t.toolSeen = clientToolUseIDs(t.body)
	t.body = saltedCallIDsBack(t.body)
	// and the marks magpie put on a call's id for another API's turn
	// taken off: the key of a Responses upstream's sealed reasoning
	// made Claude Code's ids 69 characters long, and a relay checking
	// them at 64 turned the whole turn away (smithereens on Discord,
	// call_id_marks.go)
	t.body = ownCallIDsOut(p, proto, t.body)
	// a call no result answers, or a result answering no call, which
	// Anthropic turns the whole request away for, and every later
	// one of the conversation with it (tool_blocks_paired.go); a
	// call naming no function, and its answer, first
	// (nameless_calls.go, #7565)
	// the cards magpie showed the client, of searches and fetches no
	// upstream ran or was offered, and those cards sent back as the
	// client's own calls (search_fetch_card.go), first
	t.body = toolBlocksPaired(namelessBlocksOut(ownCardsOut(t.body)))
	// Drop client-replayed srvtoolu_ card pairs (e.g. Kelivo's search_web /
	// web_fetch) before sending to DeepSeek's Anthropic API: DeepSeek
	// rejects srvtoolu_ client ids with 400, and keeping renamed pairs
	// makes DeepSeek imitate those undeclared tools (search_deepseek.go)
	t.body = deepseekReplayedCardsOut(p, proto, t.body)
	// Claude Code's advisor, named by magpie's id (advisor.go); its
	// calls' usage rows go by that id (advisorRows)
	t.advisor = advisorKeyModel(advisorNamed(t.r, advisorAsked(provider.Anthropic, t.body)))
	t.body = advisorTools(t.r, t.body, p, upstream, wiresOf(t.r.Context()), keyAllows(t.r, p))
	if p.IsBedrock() {
		// Claude Code's metadata.user_id, a JSON string these days, is
		// not the plain id Bedrock checks it against (#176)
		t.body = withoutFields(t.body, "metadata")
	}
	if cuts.billing && !t.billed {
		// Claude Code's billing line, which changes every turn, to a
		// vendor's model: its prompt cache missed from the first
		// byte (#1600, billing_line.go)
		t.body = withoutBillingLine(t.body)
	}
	if wire.AnthropicReplaysThinking(p.VendorHost(), model) || wire.AnthropicReplaysThinking(p.VendorHost(), upstream) {
		// a tool_use turn with no thinking, or Claude's redacted
		// thinking (a routing group's Claude turn), which DeepSeek
		// turns the whole request away for (#1611)
		t.body = wire.WithThinkingOnToolTurns(t.body)
	}
	if !wire.AnthropicModel.MatchString(model) && !provider.Reasonless(p.ID, model) {
		t.body, t.relThink = wire.ThinkingOffUnlessAskedHeld(t.body)
		// Claude Code's auto mode classifier, on a vendor's model that
		// may think whatever it is told (#250); a Claude model's request
		// goes as it was sent, safeguards and all
		t.body = autoModeClassifierBody(model, t.body)
	}
	if wire.OutputEffortAt(p.VendorHost(), model) {
		levels := p.Efforts(model)
		if len(levels) == 0 && p.VendorHost() == wire.DeepSeekHost {
			levels = wire.DeepseekEfforts
		}
		t.body = withOutputEffort(t.body, levels)
	}
	if !s.fits(p.ID, offRefused(model), proto) {
		// a model that refused thinking turned off before (below):
		// left to the model from the start, not refused again on
		// every request (auto mode's classifier asks on every action)
		if nb, ok := wire.WithoutThinkingOff(t.body); ok {
			t.body = nb
		}
	}
	if !s.fits(p.ID, thinkingNeeded(model), proto) {
		// a model whose upstream said thinking must be enabled (below):
		// sent thinking from the start, not refused on every request
		if nb, ok := withThinkingEnabled(t.body); ok {
			t.body = nb
		}
	}
}

// fitEffort fits the effort the agent asked to the model's levels and to
// the levels it turned away before.
func (t *passTurn) fitEffort() {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	// the effort as the agent sent it, fitted to the model's levels: Qoder's
	// permission check asks "none", which Command Code turns away; and
	// reasoning off at a level the model turned away before (below), at its
	// lowest
	asked := bodyEffort(proto, t.body)
	want := asked
	if strings.EqualFold(strings.TrimSpace(asked), provider.PersistentEffort) ||
		proto == provider.Responses && ir.ResponsesEffort(asked) == provider.PersistentEffort {
		want = provider.PersistentEffort
	}
	effort := s.fitTaken(p, model, fitFor(p, model, want))
	if offEffort(effort) && s.turnedAway(p, model, effort, proto) {
		effort = onEffort(p, model)
	}
	if effort == provider.PersistentEffort {
		effort = persistentOn(p, model, proto)
	}
	if asked != "" && effort != asked {
		t.body = withBodyEffort(proto, t.body, effort)
		// A learned refusal refitted this relayed try too: log the level
		// that leaves, as a translated retry does (noteWireEffort).
		if at, _ := t.r.Context().Value(wire.SentAtKey{}).(*wire.SentAt); at != nil {
			at.Effort, at.Set = effort, true
		}
	}
}

// choosePath is where on the provider the request goes.
func (t *passTurn) choosePath() {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream, byTrigger := t.upstream, t.byTrigger
	t.path = upstreamPath(p, proto, model, upstream)
	if proto == provider.Responses && wire.UnaryCompact(t.r) && !byTrigger {
		t.path += "/compact" // responses_compact.go
	}
	if proto == provider.Gemini && p.IsVertex() && t.geminiWhole {
		t.path = provider.VertexWholePath(upstream) // answered as one JSON body
	}
	if proto == provider.Anthropic && p.Account == nil && claudeCodeAsks(t.r) && t.r.URL.Query().Get("beta") == "true" {
		t.path += "?beta=true" // as Claude Code asks it
	}
	if proto != provider.Anthropic {
		t.body = s.withoutRefused(p.ID, proto, t.body)
	}
}

// dropRefused leaves out of the body what the upstream turned away
// before, fits it to the vendor's quirks, and notes the tool names a
// reply's calls go back under.
func (t *passTurn) dropRefused() {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream := t.upstream
	// a sampling parameter the model turned away by name before, on any
	// API, at this turn's reasoning (samplingFields)
	if drop := s.samplingTurnedAway(p.ID, model, samplingClass(bodyEffort(proto, t.body))); len(drop) > 0 {
		t.body = withoutFields(t.body, drop...)
	}
	// a member of Codex's passthrough the upstream turned away before
	// (passthrough_refused.go)
	t.body = s.withoutRefusedPassthrough(p.ID, proto, t.body)
	// a conversation the client ended with the assistant's message, to a
	// model that took no prefill before, is asked with a user turn after
	// it (prefill.go, #1447)
	t.turnAfter = (proto == provider.Chat || proto == provider.Responses) && !s.fits(p.ID, prefillRefused(model), proto)
	if t.turnAfter {
		t.body, _ = userLastBody(proto == provider.Chat, t.body)
	}
	// Codex's image tool, which a vendor that knows no namespaces turned
	// away before (#949)
	t.dropImage = proto == provider.Responses && mayDropImageTool(p)
	if t.dropImage && !s.fits(p.ID, imageToolRefused, proto) {
		t.body, _ = withoutImageTool(t.body)
	}
	// a tool with a union at its parameters' root, to an upstream that
	// takes none (object_root.go, #1271)
	if s.foldsRoots(p, model, proto) {
		t.body, _ = objectRootsBody(proto, t.body)
	}
	// a tool schema whose required is left null, to an upstream that
	// turned one away before (required_null.go)
	if s.fillsRequired(p, proto) {
		t.body = toolsRequiredFilled(t.body)
	}
	// a tool's strict, to an upstream that turned it away before
	// (strict_refused.go, #1980)
	if !s.fits(p.ID, toolStrictRefused, proto) {
		t.body, _ = withoutToolStrict(proto, t.body)
	}
	// a stub for each tool the history called and tools lacks, to an
	// upstream that turned such a call away before (undeclared_tools.go)
	if !s.fits(p.ID, historyToolsRefused, proto) {
		t.body, _, _ = withHistoryTools(proto, t.body)
	}
	// structured output an upstream turned away before (#2126): a schema
	// as any JSON object, or the format told in the system prompt alone
	if !s.fits(p.ID, formatRefused(model), proto) {
		t.body, _ = formatInBody(proto, t.body, false)
	} else if !s.fits(p.ID, schemaRefused(model), proto) {
		t.body, _ = formatInBody(proto, t.body, true)
	}
	// xAI's own API takes neither a sealed reasoning item's null content
	// nor a system turn in Messages (xai_body.go, #3392)
	t.body = xaiBody(p, proto, t.body)
	// DeepSeek's own Anthropic API runs web_search_20250305 as a plain search
	// without reading pages; swap in its own web tools when SearchFetch is on
	// and the request has no client tools (search_deepseek.go)
	t.preDeepSeek = t.body
	if s.fits(p.ID, websearch.DeepSeekRefused(model), proto) && (upstream == model || s.fits(p.ID, websearch.DeepSeekRefused(upstream), proto)) {
		t.body, t.deepseekSwapped = withDeepSeekWebTools(t.r.Context(), p, proto, upstream, t.body)
	}
	// a Gemini 3 or later on an Anthropic or Chat relay is asked a
	// thinking level, never a budget (gemini_level_body.go), and the log
	// says the level that went (wire.NoteSentLevel, #7400)
	t.body = geminiLevelBody(p, proto, model, t.body)
	t.body = geminiBudgetAsLevel(p, proto, model, upstream, t.body, !s.fits(p.ID, budgetRefused(model), proto))
	noteRelayedGemini(t.r.Context(), proto, model)
	if proto == provider.Responses && !sealsItsOwn(p) {
		t.named = namespacedIn(t.body)
	}
	if proto == provider.Responses && accountAgent(p) == "codex" {
		t.renamed = codexRenamedIn(t.body)
	}
}

// deltaInput sends a Responses request the new input alone, after the
// response the provider or another magpie keeps, when it has that
// response.
func (t *passTurn) deltaInput() {
	p, proto := t.p, t.proto
	// the new input alone, after the id the provider keeps the previous
	// response under, when it answered that one (prev_response.go)
	// and when not, the items it brought back without the ids that name
	// them where they were made, when that was another provider or key
	t.asSent, t.sentWhole, t.delta = t.body, t.body, false
	if proto == provider.Responses {
		t.sentWhole = prevElsewhere(t.r, p, t.body, false)
		if t.body, t.delta = prevDelta(t.r, p, t.body); !t.delta {
			t.body = t.sentWhole
		}
		// and to another magpie, which Codex's store false would leave
		// sent whole each turn: asked to keep it, and sent the input after
		// the turn it kept last (remote_delta.go)
		if t.remote = remoteTurnFor(t.r, p, t.body); !t.delta && t.remote != nil {
			t.r = t.r.WithContext(withKeepTurn(t.r.Context()))
			t.body, t.delta = t.remote.delta(t.body)
		}
	}
}

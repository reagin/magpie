package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/textcalls"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// passthrough relays a request the provider understands as-is, with the
// model name swapped for the provider's own. The token counts the reply
// carries are read on the way past into u. done is false, with nothing
// written, when the provider serves the model on another of its endpoints
// but not this one.
func (s *Server) passthrough(w http.ResponseWriter, r *http.Request, p provider.Provider, proto provider.Protocol, model string, body []byte, u *ir.Usage) (status int, msg string, done bool) {
	if a := asSentFor(r.Context(), p, proto); a != nil {
		// a plugin that wants the agent's request as it came
		// (plugin_as_sent.go)
		return s.relayAsSent(w, r, p, proto, model, a, u)
	}
	// the headers the user gave the model, on p's requests for it
	r = r.WithContext(provider.WithModel(r.Context(), p.ID, model))
	// the reply limit the client named, read before the body is rewritten:
	// a reply cut at its length that said nothing is a void to fail at
	// once, unless it was asked for little (#2972)
	capped := 0
	if proto == provider.Chat || proto == provider.Anthropic {
		capped = int(fastjson.TopGet(body, "max_tokens").Int())
		if capped == 0 && proto == provider.Chat {
			capped = int(fastjson.TopGet(body, "max_completion_tokens").Int())
		}
	} else if proto == provider.Responses {
		capped = int(fastjson.TopGet(body, "max_output_tokens").Int())
	}
	// a relay's effort family goes as the id of the effort asked
	// (effort_variants.go); any other model as magpie knows it
	upstream := provider.UpstreamNameAsIn(wiresOf(r.Context()), p.ID, model, p.SentIDAt(model, sentEffortIf(p, model, proto, body)))
	var relModel func()
	var billed bool
	cuts := passthroughCuts(p, proto, model, upstream)
	if proto == provider.Anthropic && !wire.AnthropicModel.MatchString(model) && !provider.Reasonless(p.ID, model) &&
		!wire.AnthropicReplaysThinking(p.VendorHost(), model) && !wire.AnthropicReplaysThinking(p.VendorHost(), upstream) {
		body, relModel, billed = rewriteModelAndThinkingOffHeldCut(body, upstream, cuts)
	} else {
		body, relModel, billed = rewriteModelHeldCut(body, upstream, cuts)
	}
	if relModel != nil {
		defer relModel()
	}
	// the name it goes out as, for ${modelProvider} and ${modelName} in
	// the user's headers (modelparts.go)
	r = r.WithContext(provider.WithSentName(r.Context(), p.ID, upstream))
	if proto == provider.Chat || proto == provider.Responses {
		body = withMistralCacheKey(p, r.Header, body)
	}
	if proto == provider.Responses {
		// Claude's blocks magpie gave a Responses client go back to Claude
		// alone; to this API the item is its summary, as before
		body = claude.WithoutSeals(body)
		// and Mistral's takes only the values its schema has room for
		// (mistral_responses.go)
		body = mistralResponsesFit(p, body)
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
	wholeMessages := proto == provider.Anthropic && (p.IsRemoteMagpie() || searching(r.Context())) && !streamOf(body)
	if wholeMessages {
		body = fastjson.WithFields(body, map[string]any{"stream": true})
	}
	// a client that asked for one body, of an account that only streams:
	// asked streamed, the stream read here (gathered)
	var gather *gathered
	// a /responses/compact to an account is asked on /responses with
	// Codex's compaction_trigger, streamed, and gathered into the
	// response.compaction (responses_compact.go, #7285)
	byTrigger := proto == provider.Responses && wire.UnaryCompact(r) && wire.CompactsByTrigger(p)
	if gathers(p, proto, body) || byTrigger {
		gather = &gathered{h: http.Header{}, status: http.StatusOK, capped: int(fastjson.TopGet(body, "max_output_tokens").Int())}
		if byTrigger {
			gather.compact, gather.kept = true, wire.CompactKept(body)
			body = wire.WithCompactionTrigger(body)
		}
		body = fastjson.WithFields(body, map[string]any{"stream": true})
	}
	if proto == provider.Responses && codexAudioAccount(p) {
		// a sound in Chat's shape, in the shape Codex sends one
		// (codex_audio.go)
		body = codexAudio(body)
	}
	if !wholeMessages && gather == nil {
		// the reply the agent asked, so its own Accept goes with it
		// (accept_as_sent.go, #8954)
		r = r.WithContext(withAgentAccept(r.Context()))
	}
	searchFn := false            // Codex's tool search sent as a function
	searchAsSent := false        // a client's tool search sent as it came (searchesAsSent)
	searchInPlace := false       // and as a function, what it found in additional_tools
	geminiWhole := false         // a Gemini client's generateContent
	var toolSeen map[string]bool // the call ids the client holds (tool_use_ids.go)
	advisor := ""                // magpie's id of the advisor model asked for
	// a model that wants its reasoning text back (#388, #1104)
	replay := proto == provider.Responses && (wire.ReplaysReasoning(model, p.VendorHost()) || wire.ReplaysReasoning(upstream, p.VendorHost()))
	switch proto {
	case provider.Responses:
		if codexAsSent(p, r.Header) {
			// as Codex sent it, its model name alone swapped: a relay
			// that checks it is Codex's own turns away the shape fitted
			// for other backends (#1758)
			break
		}
		if p.RejectsTemperature(model) {
			// a model whose list refuses them (a plugin's temperature:
			// false, #2492), as the translation of one leaves them out
			body = withoutFields(body, "temperature", "top_p")
		}
		// Responses Lite's shape, its tools as an input item (#350) and its
		// reasoning context, goes only to OpenAI; anyone else is sent what
		// Codex sends a model that isn't Lite
		if !liteKept(p, proto, fromCodex(r.Header), modelOf(body)) {
			body = fromLite(body)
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
			searchAsSent = fastjson.BodyHas(body, `"`+wire.ToolSearch)
		default:
			searchInPlace = loadsInPlace(p) && s.fits(p.ID, additionalToolsItem, proto)
			body, searchFn = searchAsFunctionIn(body, searchInPlace)
		}
		body = forVendor(p, body, codex.AsksCompaction(r.Context()))
		// Ark takes web_search in the shape its docs give, and only the include
		// values it knows (websearch/ark.go)
		body = websearch.ForArk(p, body)
		if replay {
			// its reasoning goes back as text, never left out: DeepSeek
			// refuses a request without it (#1104)
			body = wire.WithReasoningText(body)
		} else {
			if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() || !s.fits(p.ID, codex.BareReasoningRefused(model), proto) {
				// reasoning magpie gave Codex, an id with nothing sealed in
				// it, which they'd look up and not find (#1008), nor does an
				// upstream that has turned it away before (#1044)
				body = codex.WithoutBareReasoning(body)
			}
			if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() || p.Account != nil && p.Account.Agent == "codex" || !s.fits(p.ID, codex.ReasoningTextRefused(model), proto) {
				// another vendor's reasoning with its text in it (a
				// routing group's DeepSeek turn), which OpenAI and the
				// ChatGPT backend take only empty, nor does an upstream
				// that has turned it away before (#1411)
				body = codex.WithoutReasoningText(body)
			}
			if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() || p.Account != nil && p.Account.Agent == "codex" || !s.fits(p.ID, codex.CitationOffsetRefused(model), proto) {
				// a citation another vendor's reply wrote without the
				// offsets OpenAI's schema wants (Volcengine Ark's
				// url_citation, #4921), which the ChatGPT backend
				// refuses the whole replay over, nor does an upstream
				// that has turned one away before
				body = withoutOffsetlessCitations(body)
			}
		}
		if !s.fits(p.ID, idlessReasoningRefused(model), proto) {
			// a reasoning item without an id, the " " a step leads with
			// for DeepSeek, to a channel that turned one away before
			// (idless_reasoning.go)
			body = withoutIDlessReasoning(body)
		}
		// a call's id with the marks magpie put on it for another API's
		// turn taken off (call_id_marks.go)
		body = ownCallIDsOut(p, proto, body)
		// Relays enforce OpenAI's item ID prefixes too, including during
		// compaction. call_id stays unchanged so tool outputs remain paired.
		body = codex.CallItemIDs(body)
		// and an item id with a character OpenAI's don't have, another
		// vendor's (Muse Spark's "rs_…:rs_…"), to an upstream that checks
		// them (echo_ts)
		if codex.ValidatesItemIDs(p) || !s.fits(p.ID, codex.ItemIDsRefused(model), proto) {
			body = plainItemIDs(codex.BoundCallIDs(body))
		}
		// xAI's API turns away a tool_choice with no tools beside it ("A
		// tool_choice was set on the request but no tools were specified"),
		// and Copilot's /responses, in front of it for Grok, with a bare
		// 400: Codex's compaction summary goes without its tools (#378).
		// Anywhere else it goes as asked, which a relay checking Codex's
		// shape wants (#292).
		if refusesLoneToolChoice(p) {
			body = withoutLoneToolChoice(body)
		}
		// Open Design's amr-link answers Codex's compaction summary, its
		// one request with no tools, 400 upstream_error: it is sent no
		// empty tools and no choice beside them (opendesign_tools.go)
		if openDesign(p) {
			body = withoutEmptyTools(body)
		}
	case provider.Chat:
		if p.RejectsTemperature(model) {
			// a model whose list refuses them (a plugin's temperature:
			// false, #2492): a translation leaves them out (build), so
			// does the relay of one the provider understands as it came
			body = withoutFields(body, "temperature", "top_p")
		}
		body = developerAsSystem(body)
		// a content of text parts, which a vendor's server that takes a
		// string alone turns the whole request away for (Atria on Discord)
		body = wire.TextPartsAsString(body)
		// images that a tool put in its result, which some backends take
		// there only as text and turn the request away for (#8457)
		body = wire.ToolImagesFollowToolMessages(body)
		// a turn the client cut off before it said anything, which
		// DeepSeek and Kimi turn every later request away for (#2599)
		body = wire.SilentAssistantsOut(body)
		// a call no tool message answers, or an answer to no call, which
		// Kimi and OpenAI turn the whole request away for: what a fork
		// at an earlier turn or a stopped reply leaves (Paidaixinbao on X)
		body = wire.ToolPairsOut(body)
		if mistral := p.VendorPreset() == "mistral" || p.VendorHost() == "api.mistral.ai"; !mistral && (wire.ChatWantsReasoning(wire.BuildHost(p), model) || wire.ChatWantsReasoning(wire.BuildHost(p), upstream)) {
			// a tool call the client kept no thinking for, which DeepSeek
			// turns the whole request away for (#1462), and which an
			// official Moonshot or Kimi host asks back the same way
			body = wire.WithReasoningOnToolTurns(body)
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
		body = withoutOllamaOptions(body)
		compat := wire.GeminiCompat(p.VendorHost(), model) && s.fits(p.ID, wire.GoogleFieldsRefused(model), proto)
		// Gemini's thought signatures, which came to the client in its
		// calls' ids, go back where Gemini wants them; another upstream
		// gets the calls' own ids (#687), and so does a Gemini-looking
		// route whose backend said it takes no google field (#7935)
		body = chatCallSignatures(body, compat, p.ID, true)
		// and the key of a Responses upstream's sealed reasoning, with what
		// is left of a signature magpie no longer has (call_id_marks.go)
		body = ownCallIDsOut(p, proto, body)
		if p.VendorPreset() == "mistral" || p.VendorHost() == "api.mistral.ai" {
			// an earlier turn's reasoning_content, which Mistral turns
			// away, as the thinking part it takes (#494)
			body = wire.MistralThinking(body)
			body = picture.MistralLimit(body)
		}
		if toolschema.IsKimi(p, proto) {
			// another vendor's reasoning_details (MiMo's, with a stream's
			// index in each entry), which Kimi turns away in any shape:
			// its thinking as the reasoning_content Kimi takes (#1765)
			body = wire.ReasoningDetailsAsContent(body)
		}
		if strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() {
			// Qwen's switch and Kimi Code's (thinking: {type: …}), which
			// OpenAI turns away as arguments it doesn't know, and Azure
			// OpenAI as well
			body = withoutFields(body, "enable_thinking", "thinking")
		}
		if p.IsBedrock() || p.IsAzure() {
			// Azure's reasoning deployments (o4-mini, gpt-5) turn
			// max_tokens away as Bedrock's GPT models do
			body = asCompletionTokens(body)
		}
	case provider.Gemini:
		// the handler put stream in the body so serve can tell a
		// streamGenerateContent from a generateContent. droid's generate
		// body has no such field, and Factory ignores it.
		geminiWhole = !streamOf(body)
		body = withoutFields(body, "stream")
		// a signature another provider gave goes to none (ownSignatures)
		body = geminiBodySignatures(body, p.ID, true)
		// a call's id with the marks magpie put on it for another API's
		// turn taken off (call_id_marks.go)
		body = ownCallIDsOut(p, proto, body)
		if p.IsVertex() {
			// contents ending with the model's turn, which Vertex AI
			// turns away (#8872, prefill.go)
			body, _ = geminiUserLastBody(body)
		}
	case provider.Anthropic:
		// what the client holds, taken before the upstream gets its own
		// call ids back below, and those given back to it (tool_use_ids.go,
		// #4910)
		toolSeen = clientToolUseIDs(body)
		body = saltedCallIDsBack(body)
		// and the marks magpie put on a call's id for another API's turn
		// taken off: the key of a Responses upstream's sealed reasoning
		// made Claude Code's ids 69 characters long, and a relay checking
		// them at 64 turned the whole turn away (smithereens on Discord,
		// call_id_marks.go)
		body = ownCallIDsOut(p, proto, body)
		// a call no result answers, or a result answering no call, which
		// Anthropic turns the whole request away for, and every later
		// one of the conversation with it (tool_blocks_paired.go); a
		// call naming no function, and its answer, first
		// (nameless_calls.go, #7565)
		// the cards magpie showed the client, of searches and fetches no
		// upstream ran or was offered, and those cards sent back as the
		// client's own calls (search_fetch_card.go), first
		body = toolBlocksPaired(namelessBlocksOut(ownCardsOut(body)))
		// Drop client-replayed srvtoolu_ card pairs (e.g. Kelivo's search_web /
		// web_fetch) before sending to DeepSeek's Anthropic API: DeepSeek
		// rejects srvtoolu_ client ids with 400, and keeping renamed pairs
		// makes DeepSeek imitate those undeclared tools (search_deepseek.go)
		body = deepseekReplayedCardsOut(p, proto, body)
		// Claude Code's advisor, named by magpie's id (advisor.go); its
		// calls' usage rows go by that id (advisorRows)
		advisor = advisorKeyModel(advisorNamed(r, advisorAsked(provider.Anthropic, body)))
		body = advisorTools(r, body, p, upstream, wiresOf(r.Context()), keyAllows(r, p))
		if p.IsBedrock() {
			// Claude Code's metadata.user_id, a JSON string these days, is
			// not the plain id Bedrock checks it against (#176)
			body = withoutFields(body, "metadata")
		}
		if cuts.billing && !billed {
			// Claude Code's billing line, which changes every turn, to a
			// vendor's model: its prompt cache missed from the first
			// byte (#1600, billing_line.go)
			body = withoutBillingLine(body)
		}
		if wire.AnthropicReplaysThinking(p.VendorHost(), model) || wire.AnthropicReplaysThinking(p.VendorHost(), upstream) {
			// a tool_use turn with no thinking, or Claude's redacted
			// thinking (a routing group's Claude turn), which DeepSeek
			// turns the whole request away for (#1611)
			body = wire.WithThinkingOnToolTurns(body)
		}
		if !wire.AnthropicModel.MatchString(model) && !provider.Reasonless(p.ID, model) {
			var relThink func()
			body, relThink = wire.ThinkingOffUnlessAskedHeld(body)
			if relThink != nil {
				defer relThink()
			}
			// Claude Code's auto mode classifier, on a vendor's model that
			// may think whatever it is told (#250); a Claude model's request
			// goes as it was sent, safeguards and all
			body = autoModeClassifierBody(model, body)
		}
		if wire.OutputEffortAt(p.VendorHost(), model) {
			levels := p.Efforts(model)
			if len(levels) == 0 && p.VendorHost() == wire.DeepSeekHost {
				levels = wire.DeepseekEfforts
			}
			body = withOutputEffort(body, levels)
		}
		if !s.fits(p.ID, offRefused(model), proto) {
			// a model that refused thinking turned off before (below):
			// left to the model from the start, not refused again on
			// every request (auto mode's classifier asks on every action)
			if nb, ok := wire.WithoutThinkingOff(body); ok {
				body = nb
			}
		}
		if !s.fits(p.ID, thinkingNeeded(model), proto) {
			// a model whose upstream said thinking must be enabled (below):
			// sent thinking from the start, not refused on every request
			if nb, ok := withThinkingEnabled(body); ok {
				body = nb
			}
		}
	}
	// the effort as the agent sent it, fitted to the model's levels: Qoder's
	// permission check asks "none", which Command Code turns away; and
	// reasoning off at a level the model turned away before (below), at its
	// lowest
	asked := bodyEffort(proto, body)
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
		body = withBodyEffort(proto, body, effort)
		// A learned refusal refitted this relayed try too: log the level
		// that leaves, as a translated retry does (noteWireEffort).
		if at, _ := r.Context().Value(wire.SentAtKey{}).(*wire.SentAt); at != nil {
			at.Effort, at.Set = effort, true
		}
	}
	path := upstreamPath(p, proto, model, upstream)
	if proto == provider.Responses && wire.UnaryCompact(r) && !byTrigger {
		path += "/compact" // responses_compact.go
	}
	if proto == provider.Gemini && p.IsVertex() && geminiWhole {
		path = provider.VertexWholePath(upstream) // answered as one JSON body
	}
	if proto == provider.Anthropic && p.Account == nil && claudeCodeAsks(r) && r.URL.Query().Get("beta") == "true" {
		path += "?beta=true" // as Claude Code asks it
	}
	if proto != provider.Anthropic {
		body = s.withoutRefused(p.ID, proto, body)
	}
	// a sampling parameter the model turned away by name before, on any
	// API, at this turn's reasoning (samplingFields)
	if drop := s.samplingTurnedAway(p.ID, model, samplingClass(bodyEffort(proto, body))); len(drop) > 0 {
		body = withoutFields(body, drop...)
	}
	// a member of Codex's passthrough the upstream turned away before
	// (passthrough_refused.go)
	body = s.withoutRefusedPassthrough(p.ID, proto, body)
	// a conversation the client ended with the assistant's message, to a
	// model that took no prefill before, is asked with a user turn after
	// it (prefill.go, #1447)
	turnAfter := (proto == provider.Chat || proto == provider.Responses) && !s.fits(p.ID, prefillRefused(model), proto)
	if turnAfter {
		body, _ = userLastBody(proto == provider.Chat, body)
	}
	// Codex's image tool, which a vendor that knows no namespaces turned
	// away before (#949)
	dropImage := proto == provider.Responses && mayDropImageTool(p)
	if dropImage && !s.fits(p.ID, imageToolRefused, proto) {
		body, _ = withoutImageTool(body)
	}
	// a tool with a union at its parameters' root, to an upstream that
	// takes none (object_root.go, #1271)
	if s.foldsRoots(p, model, proto) {
		body, _ = objectRootsBody(proto, body)
	}
	// a tool schema whose required is left null, to an upstream that
	// turned one away before (required_null.go)
	if s.fillsRequired(p, proto) {
		body = toolsRequiredFilled(body)
	}
	// a tool's strict, to an upstream that turned it away before
	// (strict_refused.go, #1980)
	if !s.fits(p.ID, toolStrictRefused, proto) {
		body, _ = withoutToolStrict(proto, body)
	}
	// a stub for each tool the history called and tools lacks, to an
	// upstream that turned such a call away before (undeclared_tools.go)
	if !s.fits(p.ID, historyToolsRefused, proto) {
		body, _, _ = withHistoryTools(proto, body)
	}
	// structured output an upstream turned away before (#2126): a schema
	// as any JSON object, or the format told in the system prompt alone
	if !s.fits(p.ID, formatRefused(model), proto) {
		body, _ = formatInBody(proto, body, false)
	} else if !s.fits(p.ID, schemaRefused(model), proto) {
		body, _ = formatInBody(proto, body, true)
	}
	// xAI's own API takes neither a sealed reasoning item's null content
	// nor a system turn in Messages (xai_body.go, #3392)
	body = xaiBody(p, proto, body)
	// DeepSeek's own Anthropic API runs web_search_20250305 as a plain search
	// without reading pages; swap in its own web tools when SearchFetch is on
	// and the request has no client tools (search_deepseek.go)
	preDeepSeek := body
	deepseekSwapped := false
	if s.fits(p.ID, websearch.DeepSeekRefused(model), proto) && (upstream == model || s.fits(p.ID, websearch.DeepSeekRefused(upstream), proto)) {
		body, deepseekSwapped = withDeepSeekWebTools(r.Context(), p, proto, upstream, body)
	}
	// a Gemini 3 or later on an Anthropic or Chat relay is asked a
	// thinking level, never a budget (gemini_level_body.go), and the log
	// says the level that went (wire.NoteSentLevel, #7400)
	body = geminiLevelBody(p, proto, model, body)
	body = geminiBudgetAsLevel(p, proto, model, upstream, body, !s.fits(p.ID, budgetRefused(model), proto))
	noteRelayedGemini(r.Context(), proto, model)
	// a Grok subscription is given Codex's namespaced functions flat
	// (grokBody), and Zed's plugin likewise (ZedBody); a call to one goes
	// back under its namespace (#404). Any vendor asked as Codex sends it
	// has its namespaced calls read by Codex: one without the empty
	// encrypted_function_args list reads as sealed (#3183). OpenAI's own
	// API and a ChatGPT account answer the mark themselves, and their
	// replies go back as they came.
	var named map[string]ir.NamespacedTool
	if proto == provider.Responses && !sealsItsOwn(p) {
		named = namespacedIn(body)
	}
	// a ChatGPT account is given a declared tool whose name its backend
	// refuses under another; a call to it goes back by the agent's
	// (provider/codex/names.go)
	var renamed map[string]string
	if proto == provider.Responses && accountAgent(p) == "codex" {
		renamed = codexRenamedIn(body)
	}
	// the new input alone, after the id the provider keeps the previous
	// response under, when it answered that one (prev_response.go)
	// and when not, the items it brought back without the ids that name
	// them where they were made, when that was another provider or key
	asSent, sentWhole, delta := body, body, false
	var remote *remoteTurn
	if proto == provider.Responses {
		sentWhole = prevElsewhere(r, p, body, false)
		if body, delta = prevDelta(r, p, body); !delta {
			body = sentWhole
		}
		// and to another magpie, which Codex's store false would leave
		// sent whole each turn: asked to keep it, and sent the input after
		// the turn it kept last (remote_delta.go)
		if remote = remoteTurnFor(r, p, body); !delta && remote != nil {
			r = r.WithContext(withKeepTurn(r.Context()))
			body, delta = remote.delta(body)
		}
	}
	res, err := s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header)
	if err != nil {
		return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
	}
	if res.StatusCode == http.StatusBadRequest && (proto == provider.Chat || proto == provider.Gemini) && (wire.SignaturesReach(p, proto, upstream) || proto == provider.Chat && fastjson.BodyHasBytes(body, wire.ThoughtSignatureField)) {
		// a signature Google won't take (wire.SignatureRefused), one given
		// before magpie noted whose it was: asked again once without
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		google := proto == provider.Chat && wire.GeminiCompat(p.VendorHost(), model) && refusesGoogleFields(res.StatusCode, b)
		if google {
			// the calls' extra_content.google, which magpie put there,
			// turned away by a backend that takes no google field
			// (#7935): asked again without, and so from then on
			s.markUnfit(p.ID, wire.GoogleFieldsRefused(model), proto)
		}
		if wire.SignatureRefused.Match(b) || google {
			bare := geminiBodySignatures(body, p.ID, false)
			if google {
				bare = wire.WithoutGoogleExtra(body)
			} else if proto == provider.Chat {
				bare = chatCallSignatures(body, wire.GeminiCompat(p.VendorHost(), upstream), p.ID, false)
			}
			if !bytes.Equal(bare, body) {
				body = bare
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
			}
		}
	}
	if res.StatusCode == http.StatusBadRequest && (proto == provider.Gemini || proto == provider.Chat) && (fastjson.BodyHas(body, "hinkingBudget") || fastjson.BodyHas(body, "hinking_budget")) {
		// Some model IDs omit the generation. Learn from a budget refusal.
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if budgetRefusal.Match(b) {
			if next := geminiBudgetAsLevel(p, proto, model, upstream, body, true); !bytes.Equal(next, body) {
				s.markUnfit(p.ID, budgetRefused(model), proto)
				body = next
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
			}
		}
	}
	if (delta || proto == provider.Responses && (prevHeld(r) || prevClientWhole(r))) && (badRequest(res.StatusCode) || res.StatusCode == http.StatusNotFound) {
		// one it no longer holds: the conversation whole; and one another
		// of its resources made (prevForeign): the whole, with the items
		// magpie brought back naming nothing — or, for a conversation the
		// client replayed whole itself, the ids it echoes taken out
		// (#6320). Asked again once, and only with a body that differs.
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		next := body
		switch {
		case proto == provider.Responses && prevForeign(res.StatusCode, b):
			next = prevElsewhere(r, p, asSent, true)
		case delta && prevRefused(res.StatusCode, b):
			next = sentWhole
			if remote == nil && prevRelay(p) {
				prevDeltaIgnored(p, "turned away a turn")
			}
		}
		if !bytes.Equal(next, body) {
			body = next
			if delta && remote != nil {
				remote.refused()
			}
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
		}
	}
	if a := prevAskOf(r.Context()); delta && remote == nil && res.StatusCode == http.StatusOK && a != nil && a.upstreamID != "" &&
		prevRelay(p) && fastjson.TopGet(body, "previous_response_id").String() == a.upstreamID && !prevEchoed(res, a.upstreamID) {
		// a relay that answered the new input alone without saying it
		// followed the response named: dropped, the conversation lost,
		// so it is asked again whole (prevRelay)
		res.Body.Close()
		prevDeltaIgnored(p, "answered a turn without naming the response it followed")
		body = sentWhole
		if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
			return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
		}
	}
	if proto == provider.Responses {
		route := ""
		if prevKeptBy(p) && !storeOff(body) {
			route = prevRoute(p)
		}
		noteAnswered(r, route, prevRoute(p))
	}
	if deepseekSwapped && res.StatusCode == http.StatusBadRequest {
		// DeepSeek turned away our deepseek_web_search / deepseek_read_url
		// swap: retry once with the original unswapped request and remember
		// it if that succeeds (search_deepseek.go)
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if websearch.DeepSeekRefusal(res.StatusCode, b) {
			deepseekSwapped = false
			body = preDeepSeek
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
			if res.StatusCode < 400 {
				s.markUnfit(p.ID, websearch.DeepSeekRefused(model), proto)
				if upstream != model {
					s.markUnfit(p.ID, websearch.DeepSeekRefused(upstream), proto)
				}
			}
		}
	}
	if res.StatusCode >= 400 && p.PassesErrors() {
		// the user leaves its errors to the client (errors=pass): the
		// vendor's error goes as it came, and nothing is asked again in
		// another shape. Above, magpie only took back its own: a
		// signature it gave, the previous response it named
		defer res.Body.Close()
		u.RequestID = requestID(res.Header)
		status, msg := passError(w, p, proto, proto, res, u)
		return status, msg, true
	}
	// structured output turned away (Xiaomi MiMo's Token Plan takes no
	// json_schema, only text and json_object, #2126): a schema is asked
	// for as any JSON object with the schema in the system prompt, and if
	// that is turned away too the format is told there alone; each, once
	// it is taken, from then on. What the client asked for still reaches
	// the model, in words
	for _, object := range []bool{true, false} {
		if !badRequest(res.StatusCode) || bodyFormat(proto, body) == nil {
			break
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if !refusesFormat(res.StatusCode, b) {
			break
		}
		nb, ok := formatInBody(proto, body, object)
		if !ok {
			continue
		}
		mark := formatRefused(model)
		if object {
			mark = schemaRefused(model)
		}
		body = nb
		if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
			return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
		}
		if res.StatusCode < 400 {
			s.markUnfit(p.ID, mark, proto)
		}
	}
	// a history call to a tool the request doesn't declare, or calls with
	// no tools, turned away (pi's and T3 Code's tool_search,
	// undeclared_tools.go): asked once more with a stub declared for each
	// such tool, and so from then on
	if badRequest(res.StatusCode) && s.fits(p.ID, historyToolsRefused, proto) {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if nb, names, toolless := withHistoryTools(proto, body); len(names) > 0 && refusesHistoryTools(b, names, toolless) {
			body = nb
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
			if res.StatusCode < 400 {
				s.markUnfit(p.ID, historyToolsRefused, proto)
			}
		}
	}
	// a vendor that turns away the fields it doesn't know (Mistral's
	// extra_forbidden for OpenCode's store, #393) is asked again without
	// the optional ones it named, and not sent them again once that works
	var refused []string
	for proto != provider.Anthropic && badRequest(res.StatusCode) {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if searchAsSent && searchRefusal(res.StatusCode, b) {
			// a client's tool search turned away where it went as it came
			// (searchesAsSent): asked once more with it as a function, and
			// so from then on
			if nb, fn := searchAsFunctionIn(body, false); !bytes.Equal(nb, body) {
				searchAsSent, searchFn = false, fn
				refused = append(refused, clientSearchRefused)
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if searchInPlace && refusesField(res.StatusCode, b, additionalToolsItem) {
			// the tools a search found turned away in an additional_tools
			// item: asked once more with them in the tools, as before,
			// and so from then on; the prefix changes from here
			if nb, moved := loadedUp(body); moved {
				searchInPlace = false
				refused = append(refused, additionalToolsItem)
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if proto == provider.Responses && customToolRefusal.Match(failwords.Of(b)) && hasCustomTool(body) {
			// a custom tool turned away (DeepSeek's "Unsupported custom
			// tool: 'exec'", #2656): the request is translated on the same
			// API, its custom tools offered as functions (custom_tool.go),
			// and from then on
			res.Body.Close()
			s.markUnfit(p.ID, customToolRefused(model), proto)
			return res.StatusCode, providerError(p, res.Status, b), false
		}
		if proto == provider.Responses && !codex.InCompaction(r.Context()) && codex.InputKindWords.Match(b) && picture.HasOtherItem(body) {
			// an input item it has no type for turned away (a local
			// Qwen server's "Unsupported input item: agent_message",
			// picture/kinds.go): translated on the same API, and so from
			// then on. A compaction's summary ask has its own way on, the
			// conversation as text (codex.InputKindRefused)
			res.Body.Close()
			s.markUnfit(p.ID, picture.InputKindsRefused(model), proto)
			return res.StatusCode, providerError(p, res.Status, b), false
		}
		if gather == nil && refusesWhole(proto, body, b) {
			// a backend that only streams (stream_only.go): the request
			// is translated on the same API, which asks it streamed and
			// gives the client one body, and so from then on
			res.Body.Close()
			s.markUnfit(p.ID, streamOnlyRefused(model), proto)
			return res.StatusCode, providerError(p, res.Status, b), false
		}
		fs := refusedOptional(res.StatusCode, b, body)
		// and a sampling parameter the model turned away by name (Copilot's
		// Auto pick, plugins#2053), remembered for the model alone
		ss := withReasoningSampling(p, proto, body, refusedSampling(res.StatusCode, b, body))
		fs = append(fs, ss...)
		// and an earlier turn's thinking sent back inside messages, which
		// DeepSeek and Kimi want and a stricter vendor turns away (#494)
		var ms []string
		if proto == provider.Chat {
			ms = refusedInMessages(res.StatusCode, b, body)
		}
		if len(fs) == 0 && len(ms) == 0 && !turnAfter && refusesPrefill(res.StatusCode, b) {
			// the model takes no prefill (#1447: Volcengine's Agent Plan
			// for Codex's resumed reply): the conversation is asked once
			// more with a user turn after the assistant's message, and so
			// from then on
			if nb, ok := userLastBody(proto == provider.Chat, body); ok {
				turnAfter = true
				refused = append(refused, prefillRefused(model))
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && rootUnionRefusal.Match(b) {
			// a tool's parameters refused for a union at their root
			// (#1271): asked once more with them folded to an object
			if nb, changed := objectRootsBody(proto, body); changed {
				refused = append(refused, rootUnionRefused(model))
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && requiredNullRefusal.Match(b) {
			// a tool's schema refused for a required that is null
			// (required_null.go): asked once more with them filled
			if nb := toolsRequiredFilled(body); !bytes.Equal(nb, body) {
				refused = append(refused, requiredNullRefused)
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && toolStrictRefusal.Match(b) {
			// a tool's strict refused, OpenCode's "strict": false (#1980):
			// asked once more without it, and not sent it again
			if nb, changed := withoutToolStrict(proto, body); changed {
				refused = append(refused, toolStrictRefused)
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses {
			// a member of Codex's passthrough metadata the backend doesn't
			// know yet (passthrough_refused.go): asked once more without
			// it, and not sent it again
			if f, ok := refusedPassthrough(b); ok && s.fits(p.ID, passthroughRefused(f), proto) {
				if nb, had := withoutPassthrough(body, f); had {
					refused = append(refused, passthroughRefused(f))
					body = nb
					if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
						return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
					}
					continue
				}
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && !replay && refusesReasoningText(res.StatusCode, b, body) {
			// and reasoning with its text in it, which a relay in front
			// of OpenAI turns away as OpenAI does ("Invalid
			// 'input[n].content': array too long", #1411): asked once
			// more without it, and not sent it again
			if nb := codex.WithoutReasoningText(body); !bytes.Equal(nb, body) {
				refused = append(refused, codex.ReasoningTextRefused(model))
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && refusesInput(res.StatusCode, b) {
			// and reasoning with nothing sealed in it, which a relay in
			// front of OpenAI turns away as OpenAI does, naming only the
			// input (#1044): asked once more without it. A DeepSeek
			// model wants its reasoning back (#388), so it goes to every
			// other upstream until one refuses it, and is never asked
			// without it: that refusal is over something else, and the
			// mark would leave its reasoning out of every later request
			// (#1104).
			if nb := codex.WithoutBareReasoning(body); !replay && !bytes.Equal(nb, body) {
				refused = append(refused, codex.BareReasoningRefused(model))
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && idlessReasoningRefusal.Match(failwords.Of(b)) {
			// and a reasoning item without an id, which a DeepSeek
			// channel reads as neither a message nor a tool's result
			// (422 "Input tag 'reasoning' found using 'type' does not
			// match any of the expected tags", yyhhyyyyyy on X): asked
			// once more without it, and not sent one again
			if nb := withoutIDlessReasoning(body); !bytes.Equal(nb, body) {
				refused = append(refused, idlessReasoningRefused(model))
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && refusesCitationOffsets(res.StatusCode, b) {
			// and a citation without the offsets OpenAI's schema wants,
			// which the ChatGPT backend and the relays in front of it
			// turn the whole replay away over ("Missing required
			// parameter: 'input[n].content[m].annotations[k].start_index'",
			// #4921): asked once more without it, and not sent one again
			if nb := withoutOffsetlessCitations(body); !bytes.Equal(nb, body) {
				refused = append(refused, codex.CitationOffsetRefused(model))
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && codex.ItemIDRefusal(b) {
			// and an input item's id with a character OpenAI's don't
			// have, which a relay in front of OpenAI turns away as it
			// does (echo_ts): asked once more with ids it takes, and so
			// from then on
			if nb := plainItemIDs(codex.BoundCallIDs(body)); !bytes.Equal(nb, body) {
				refused = append(refused, codex.ItemIDsRefused(model))
				body = nb
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 {
			// and a bare 400 over Codex's image tool, which a vendor
			// that knows no namespaces gives (#949): asked once more
			// without it
			if !dropImage {
				break
			}
			nb, had := withoutImageTool(body)
			if !had {
				break
			}
			refused = append(refused, imageToolRefused)
			body = nb
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
			continue
		}
		for _, f := range fs {
			if slices.Contains(ss, f) {
				f = samplingFieldRefused(f, model, samplingClass(bodyEffort(proto, body)))
			}
			refused = append(refused, f)
		}
		body = withoutFields(body, fs...)
		for _, f := range ms {
			refused = append(refused, messageField(f))
		}
		body = wire.WithoutMessageReasoning(body, ms)
		if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
			return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
		}
	}
	if res.StatusCode < 400 {
		for _, f := range refused {
			s.markUnfit(p.ID, f, proto)
		}
	}
	offRetried := false
	if e := bodyEffort(proto, body); res.StatusCode == http.StatusBadRequest && (e == "none" || e == "minimal" || proto == provider.Chat && hasReasoningDisabled(body)) {
		// A model can refuse reasoning turned off. If it names its levels,
		// or Gemini the level it hasn't, try its lowest, and from then on;
		// if OpenRouter requires reasoning, leave the level to it.
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if gemini := wire.GeminiRefusedLevel(b) != ""; (e == "none" || e == "minimal") && (effortLevelsNamed.Match(b) || gemini) {
			refused := offRefused(model)
			if gemini || otherOffNamed[e].Match(b) {
				// the level turned away, not reasoning off: AI Studio
				// takes none from gemini-3.8-flash, not minimal, and
				// OpenAI lists none where gpt-5.1 turns minimal away
				refused = levelRefused(model, e)
			}
			s.markUnfit(p.ID, refused, proto)
			offRetried = true
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(withBodyEffort(proto, body, onEffort(p, model))), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
		} else if proto == provider.Chat && mandatoryReasoning.Match(b) {
			if nb, ok := withoutReasoningOff(body); ok {
				offRetried = true
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(nb), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
			}
		}
	}
	if e := bodyEffort(proto, body); res.StatusCode == http.StatusBadRequest && e != "" && !offEffort(e) {
		// a level the vendor doesn't take on the model, turned away with
		// the ones it does (effort_clamp.go): asked again once at the
		// nearest of those, and so from then on
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if to, ok := s.effortClamp(p, model, e, res.StatusCode, b); ok {
			if nb := withBodyEffort(proto, body, to); !bytes.Equal(nb, body) {
				body = nb
				if at, _ := r.Context().Value(wire.SentAtKey{}).(*wire.SentAt); at != nil {
					at.Effort, at.Set = to, true
				}
				if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(body), r.Header); err != nil {
					return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
				}
			}
		}
	}
	if e := bodyEffort(proto, body); res.StatusCode == http.StatusBadRequest && proto != provider.Anthropic && !offRetried && (e == "" || offEffort(e)) {
		// no reasoning effort, or none, turned away by a model that needs
		// one (a Codex title on a model other than its own asks none,
		// cybercaius on Discord): asked again once at its lowest, low
		// where its levels aren't known. Only that refusal: any other 400
		// goes back as it came
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if needsReasoning(e, b) {
			if offEffort(e) {
				s.markUnfit(p.ID, offRefused(model), proto)
			}
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(withModelEffort(proto, body, model, onEffort(p, model), p.Efforts(model))), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
		}
	}
	if proto == provider.Chat && res.StatusCode == http.StatusBadRequest && bodyEffort(proto, body) != "none" {
		// tools with reasoning refused on chat, and no Responses API to
		// take them to: asked again without reasoning (#176)
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if toolsWithoutEffort.Match(b) && !s.servesElsewhere(p, model, proto) && !s.turnedAway(p, model, "none", proto) {
			off, err := s.forward(r.Context(), p, proto, model, path, p.Prepare(withBodyEffort(proto, body, "none")), r.Header)
			if err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
			ob, _ := io.ReadAll(io.LimitReader(off.Body, 1<<20))
			off.Body.Close()
			off.Body = io.NopCloser(bytes.NewReader(ob))
			if off.StatusCode == http.StatusBadRequest && effortLevelsNamed.Match(ob) {
				// none refused too, naming the levels the model takes
				// (#2670): remembered, and not asked again, and the tools
				// refusal is the answer, which wrongEndpoint reads: no
				// other API left, a group's next member is asked, and the
				// agent is told the Responses URL to set
				s.markUnfit(p.ID, offRefused(model), proto)
				// the refusal is the reply, its headers the ones passed on
				heardReply(r.Context(), p, res)
			} else {
				res = off
			}
		}
	}
	if proto == provider.Anthropic && res.StatusCode == http.StatusBadRequest {
		// a model that always thinks refuses thinking turned off: asked
		// again with it left to the model, and so from then on
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		// Sonnet 5.5 by a name thinkingOffAsTaken doesn't know asks for
		// between_tools in place of disabled (#1454)
		if nb, ok := withBetweenTools(body); ok && wire.AsksBetweenTools.Match(b) {
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(nb), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
		} else if nb, ok := wire.WithoutThinkingOff(body); ok && refusesThinkingOff(b) {
			s.markUnfit(p.ID, offRefused(model), proto)
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(nb), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
		} else if nb, ok := withThinkingEnabled(body); ok && thinkingNeededRefusal.Match(b) {
			// thinking left out or off, turned away by an upstream that
			// takes the model only thinking (Claude Desktop's check, a
			// title): asked again thinking at the least budget, and so
			// from then on
			s.markThinkingNeeded(p, proto, model, upstream)
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(nb), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
		} else if nb, ok := withoutSampling(body); ok && wire.SamplingDeprecated.Match(b) {
			// a Claude by a name samplingAsTaken doesn't know refusing
			// temperature, top_p or top_k (#1454)
			if res, err = s.forward(r.Context(), p, proto, model, path, p.Prepare(nb), r.Header); err != nil {
				return writeError(w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true
			}
		}
	}
	defer res.Body.Close()
	u.RequestID = requestID(res.Header)
	if wholeMessages && res.StatusCode < 400 {
		// the stream a client that asked for one body was relayed
		// (wholeMessages), gathered into that body: the reply, or the
		// error its stream ended with as the status a JSON reply would
		// have had, and from here on either is read as one
		// (gather_messages.go)
		gb, sse := eventStream(res)
		if !sse {
			res.Body = io.NopCloser(gb)
		} else {
			message, status, err := gatherMessages(gb)
			if err != nil {
				msg := media.NameOnce(p, err.Error())
				if r.Context().Err() != nil {
					status = 499
				}
				return writeError(w, proto, status, msg), msg, true
			}
			res.StatusCode = status
			res.Status = strings.TrimSpace(strconv.Itoa(status) + " " + http.StatusText(status))
			res.ContentLength = int64(len(message))
			res.Header.Set("Content-Type", "application/json")
			res.Body = io.NopCloser(bytes.NewReader(message))
		}
	}
	if res.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		msg := explained(p, model, res, b)
		if s.noChannelElsewhere(p, model, proto, res.StatusCode, b) {
			s.markNoChannel(p.ID, model, proto)
			u.RequestID = ""
			return res.StatusCode, msg, false
		}
		if wrongEndpoint(res.StatusCode, b) {
			s.markUnfit(p.ID, model, proto)
			s.markAPI(p.ID, proto, res.StatusCode, b)
			if len(s.usable(p, model)) > 0 {
				u.RequestID = "" // another endpoint answers, with its own id
				return res.StatusCode, msg, false
			}
			msg += wrongAPINote(p, model, res, b)
		}
		if p.VendorPreset() == "openrouter" && failwords.OpenRouterSharedPool(b) {
			markOpenRouterSharedPool(w)
		}
		keepRetry(w.Header(), res.Header, b)
		u.ErrType = provider.ErrorType(b)
		if codex.OutRefusal(p, proto, res.StatusCode, b) {
			return writeCodexOut(w, res.Header, res.StatusCode, msg, b), msg, true
		}
		return writeVendorErrorFrom(w, proto, proto, p, res, msg, b), msg, true
	}
	if remote != nil && res.Header.Get(KeptTurnHeader) != "" {
		// the other magpie kept the turn: what it answered is kept here
		// once relayed, for the next turn's delta (remote_delta.go)
		var kept func()
		res.Body, kept = remote.tee(res.Body, res.Header.Get("Content-Type"))
		defer kept()
	}
	rd, sse := eventStream(res)
	client := w
	if gather != nil {
		w = gather
	}
	h := w.Header()
	for _, k := range []string{"Content-Type", "Request-Id", "X-Request-Id"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	if sse {
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
	}
	// a Chat reply asked whole is written once it has ended: whether it
	// was a void cut at its length (#2972) is told at its end, and the
	// error said in its place wants the status too
	wholeHold := proto == provider.Chat && !sse
	if !wholeHold {
		w.WriteHeader(res.StatusCode)
	}
	f, _ := w.(http.Flusher)
	sniff := newSniffer(proto, res.Header.Get("Content-Type"))
	if sse && gather == nil && endsAtProbeCap(proto, capped, true) {
		sniff.probe = &probeTail{proto: proto}
	}
	defer func() { u.Add(sniff.usage().AdvisedAs(advisor)) }()
	var tidy *chatTidy
	if proto == provider.Chat && sse {
		tidy = &chatTidy{object: p.Account != nil && p.Account.Agent == "copilot"}
	}
	// calls a model wrote into its text are made calls (textcalls)
	var written interface {
		Write([]byte) []byte
		Flush() []byte
	}
	if names := textcalls.ChatToolNames(body); proto == provider.Chat && sse && names != nil {
		written = &textcalls.Chat{Names: names}
	} else if proto == provider.Anthropic && names != nil {
		// a Messages reply, streamed or whole (textcalls/anthropic.go)
		written = &textcalls.Anthropic{Names: names, SSE: sse}
	} else if proto == provider.Responses && names != nil {
		// a Responses reply, streamed or whole (textcalls/relay.go)
		written = &textcalls.Responses{Names: names, SSE: sse, Seq: -1}
	} else if names := textcalls.GeminiToolNames(body); proto == provider.Gemini && names != nil {
		// a Gemini reply, streamed or whole (textcalls/relay.go)
		written = &textcalls.Gemini{Names: names, SSE: sse}
	}
	// a reply that came whole: JSON, or one under text/plain or no type
	// that eventStream found isn't a stream
	var whole *chatWhole
	if ct := res.Header.Get("Content-Type"); proto == provider.Chat && !sse && (strings.Contains(ct, "json") || ct == "" || strings.HasPrefix(ct, "text/plain")) {
		whole = &chatWhole{names: textcalls.ChatToolNames(body)}
	}
	var sigs *sigTidy
	if proto == provider.Chat && (sse || whole != nil || wire.GeminiCompat(p.VendorHost(), model)) {
		// a call a Chat upstream signed, Gemini's API or a relay serving
		// Gemini under any host (Mamba_asr on X): its id carries the
		// signature, which goes back to that upstream (chatCallSignatures).
		// A reply that is neither a stream nor held whole already
		// (chatWhole) isn't held for it, past Gemini's own
		sigs = &sigTidy{sse: sse, by: p.ID}
	} else if proto == provider.Gemini {
		// a Gemini client keeps the signatures itself: noted as p's
		sigs = &sigTidy{sse: sse, by: p.ID, native: true}
	}
	var search *searchTidy
	if searchFn && sse {
		search = &searchTidy{}
	}
	var spaces *nsTidy
	if named != nil || renamed != nil {
		spaces = &nsTidy{named: named, back: renamed, sse: sse}
	}
	// a reasoning item another vendor wrote with its text in it, in a reply
	// relayed as it came, made into one magpie could have (#2855): the
	// client stores what it is handed and replays it where OpenAI's rules
	// hold, on magpie or off it
	var made *reasoningTidy
	if proto == provider.Responses {
		made = &reasoningTidy{sse: sse}
	}
	// a model's 2500.0 in a call's arguments, which Codex turns away
	// (toolschema/grok_whole.go, #1431, #3152: Grok's models and muse-spark alike)
	var ints *toolschema.IntTidy
	if proto == provider.Responses || proto == provider.Chat || proto == provider.Anthropic {
		ints = &toolschema.IntTidy{Proto: proto, SSE: sse}
	}
	// a glm-5.3-flash* replica's CR stitched into a call's argument
	// fragments goes (tool_args_cr.go, #4256); any other model's reply
	// goes as it came
	var crArgs *crTidy
	if (proto == provider.Responses || proto == provider.Chat || proto == provider.Anthropic) && (glmFlash(model) || glmFlash(upstream)) {
		crArgs = &crTidy{proto: proto, sse: sse}
	}
	// a Gemini model's objects of any fields, asked for as JSON text, read
	// back in its calls (toolschema/gemini_free.go, #7363); after crArgs,
	// which drops what would keep the text from parsing
	var free *toolschema.FreeTidy
	if (proto == provider.Responses || proto == provider.Chat || proto == provider.Anthropic) && (toolschema.GeminiNamed(model) || toolschema.GeminiNamed(upstream)) {
		if tools := toolschema.FreeObjectPathsOf(body); len(tools) > 0 {
			free = &toolschema.FreeTidy{Proto: proto, SSE: sse, Tools: tools}
		}
	}
	// a message the upstream gave no phase gets one, as OpenAI's own
	// models' do (phase.go, #2437), and its output_text parts the
	// annotations list the AI SDK requires (output_text_shape.go); it
	// goes last, as it holds events back
	var phases *phaseTidy
	if proto == provider.Responses {
		phases = &phaseTidy{sse: sse}
	}
	// each item keeps the id it was added with (itemids.go): Copilot gives
	// it another in every event
	var ids *idTidy
	if proto == provider.Responses && sse {
		ids = &idTidy{}
	}
	// a thinking block with no signature, which a Messages client may read
	// as required (Grok Build), gets an empty one, as Anthropic's own
	// blocks start (thinking_signature.go)
	var thinkSigs *sigFieldTidy
	if proto == provider.Anthropic {
		thinkSigs = &sigFieldTidy{sse: sse}
	}
	// and a tool_use id the client has seen again is salted, so Claude
	// Code's Set of the session keeps both (#4910, tool_use_ids.go)
	var toolIDs *toolUseIDs
	if proto == provider.Anthropic {
		toolIDs = &toolUseIDs{seen: toolSeen, sse: sse}
	}
	// anything the backend says outside the Responses event enum (the
	// account's codex.* events, response.metadata, keepalive), which only
	// Codex has a name for (responses_enum.go); any other client gets the
	// reply without it
	var enumTidy *responsesEnumTidy
	if proto == provider.Responses && sse && !fromCodex(r.Header) && agentOf(r) != "codex" {
		enumTidy = &responsesEnumTidy{}
	}
	// out is what a filter let through, through ids, phases, toolIDs and
	// thinkSigs
	out := func(b []byte) []byte {
		if ids != nil {
			b = ids.write(b)
		}
		if phases != nil {
			b = phases.write(b)
		}
		if toolIDs != nil {
			b = toolIDs.write(b)
		}
		if thinkSigs != nil {
			b = thinkSigs.write(b)
		}
		return b
	}
	bufp := passBufs.Get().(*[]byte)
	defer putPassBuf(bufp)
	buf := *bufp
	var rerr error
	// atLine says whether what the client has ends a line, so what is
	// appended below begins one of its own: appended after a line still
	// pending, an event's name lands inside that line's data, and the
	// client reads one event it can't parse where the protocol's error was
	// meant (TestPassthroughStreamCutMidLine)
	atLine := true
	// pending is the line the upstream has begun but not ended: a stream
	// read stops there on a failure, and what of it went out already is
	// data the client's SSE parser dies on — a half event's JSON doesn't
	// parse — so the error event appended after it is never reached
	// (#2580: a stream Z.ai reset mid-line reached pi as "malformed
	// server-sent event JSON"). Only lines that ended go out as they
	// come; the half line waits for its rest, unheld puts it out when
	// the reply ends whole, and dropHalf throws it away when the failure
	// is appended, for no client can read it and the error is what there
	// is left to say
	var pending []byte
	// a Chat stream's tail, from the read whose chunk says why the reply
	// ended while nothing has been said in it: whether that end is a void
	// to fail at once (#2972) is told when the stream is over, and the
	// end itself goes out only then. And a Chat reply asked whole, held
	// for the same verdict.
	var heldTail []byte
	holdTail := false
	var heldBody []byte
	// a message_start that counts no prompt tells the request's estimate
	// (start_usage.go): Grok Build reads the prompt from it alone
	fill := startFillFor(proto, sse && gather == nil, body)
	write := func(b []byte) (int, error) {
		if wholeHold {
			if len(heldBody)+len(b) <= 8<<20 {
				heldBody = append(heldBody, b...)
				return len(b), nil
			}
			// more than we hold for a verdict: the reply goes as it came,
			// and no void is failed in it
			wholeHold = false
			w.WriteHeader(res.StatusCode)
			w.Write(heldBody)
			heldBody = nil
		}
		if !sse {
			if len(b) > 0 {
				atLine = b[len(b)-1] == '\n'
			}
			return w.Write(b)
		}
		if holdTail {
			heldTail = append(heldTail, b...)
			return len(b), nil
		}
		pending = append(pending, b...)
		i := bytes.LastIndexByte(pending, '\n')
		var err error
		if i >= 0 {
			lines := pending[:i+1]
			if fill != nil {
				lines = fill.lines(lines)
			}
			_, err = w.Write(lines)
			pending = pending[i+1:]
			atLine = true
		}
		return len(b), err
	}
	// unheld puts out the half line a whole reply ended inside: it goes
	// as it came, as a stream the upstream itself ended short
	unheld := func() {
		if len(pending) > 0 {
			w.Write(pending)
			pending = nil
		}
	}
	// dropHalf throws the line still pending away, unless it is a whole
	// event's data the upstream stopped short of ending (its JSON parses,
	// or [DONE]): that one is no half event, and goes out as before, with
	// apart putting the blank line after it
	dropHalf := func() {
		if l := bytes.TrimSpace(pending); bytes.HasPrefix(l, []byte("data:")) {
			if d := bytes.TrimSpace(l[5:]); string(d) == "[DONE]" || json.Valid(d) {
				unheld()
				atLine = false
				return
			}
		}
		pending = pending[:0]
		atLine = true
	}
	// apart is what goes before an event magpie appends: a blank line,
	// after the line still pending if the upstream's last write stopped
	// inside one
	apart := func() []byte {
		if atLine {
			return []byte("\n")
		}
		return []byte("\n\n")
	}
	for {
		n, err := rd.Read(buf)
		if n > 0 {
			sniff.write(buf[:n])
			if proto == provider.Chat && sse && gather == nil && sniff.u.Stop != "" && !sniff.tail.said() {
				// the reply's end is in this or a later read, and nothing
				// has been said in it: hold what follows for the void's
				// verdict (#2972). A reply that has said something is
				// never held: its cut is the truncation it always was.
				holdTail = true
			}
			if proto == provider.Chat && sse && gather == nil && sniff.ended && sniff.failed == "" && sniff.u.Stop == "" && sniff.tail.void() &&
				(sniff.tail.usage || !saysItsEnd(p, proto, upstream)) {
				// [DONE] with nothing before it, not even a finish_reason:
				// held, for the empty reply's error to go in its place
				// (chatTail.void), not after the end a client stops at
				holdTail = true
			}
			out := buf[:n]
			if tidy != nil {
				out = tidy.write(out)
			}
			// spaces before written: a whole reply (no sse) is held by the
			// first filter that takes it, and the call's namespace must be
			// worded for Codex before the text calls are read out of the
			// message items (#3183)
			if spaces != nil {
				out = spaces.write(out)
			}
			if written != nil {
				out = written.Write(out)
			}
			if whole != nil {
				out = whole.write(out)
			}
			if search != nil {
				out = search.write(out)
			}
			// crArgs before ints: ints runs on every reply now and holds
			// one that came whole to its own flush, which crArgs, after it,
			// would never see (#3152 beside #4256's glm-5.3-flash routes)
			if crArgs != nil {
				out = crArgs.write(out)
			}
			if free != nil {
				out = free.Write(out)
			}
			if made != nil {
				out = made.write(out)
			}
			if ints != nil {
				out = ints.Write(out)
			}
			if sigs != nil {
				out = sigs.write(out)
			}
			if ids != nil {
				out = ids.write(out)
			}
			if phases != nil {
				out = phases.write(out)
			}
			if toolIDs != nil {
				out = toolIDs.write(out)
			}
			if thinkSigs != nil {
				out = thinkSigs.write(out)
			}
			if enumTidy != nil {
				out = enumTidy.write(out)
			}
			if _, werr := write(out); werr != nil {
				return res.StatusCode, "", true
			}
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			rerr = err
			break
		}
	}
	// what's held at the end goes through the filters after the one
	// that held it
	sign := func(b []byte) []byte {
		if crArgs != nil {
			b = crArgs.write(b)
		}
		if free != nil {
			b = free.Write(b)
		}
		if made != nil {
			b = made.write(b)
		}
		if ints != nil {
			b = ints.Write(b)
		}
		if sigs != nil {
			b = sigs.write(b)
		}
		return out(b)
	}
	if tidy != nil {
		out := tidy.flush()
		if written != nil {
			out = append(written.Write(out), written.Flush()...)
		}
		write(sign(out))
	} else if written != nil {
		write(sign(written.Flush()))
	}
	if whole != nil {
		out := whole.flush()
		if spaces != nil {
			out = spaces.write(out)
		}
		write(sign(out))
	}
	if search != nil {
		out := search.flush()
		if spaces != nil {
			out = spaces.write(out)
		}
		write(sign(out))
	}
	if spaces != nil {
		write(sign(spaces.flush()))
	}
	if crArgs != nil {
		b := crArgs.flush()
		if free != nil {
			// free, after crArgs, holds what it can't say yet to its own
			// drain below
			b = free.Write(b)
		}
		if made != nil {
			// made holds a whole reply until its own drain below, as ints
			// does: a reply crArgs held to its end goes through it too
			b = made.write(b)
		}
		if ints != nil {
			// ints holds a whole reply until its own drain below, so the
			// tail ints has not seen goes through it here first
			b = ints.Write(b)
		}
		if sigs != nil {
			b = sigs.write(b)
		}
		write(out(b))
	}
	if free != nil {
		// past crArgs, drained above: what free held goes on through the
		// filters after it
		b := free.Flush()
		if made != nil {
			b = made.write(b)
		}
		if ints != nil {
			b = ints.Write(b)
		}
		if sigs != nil {
			b = sigs.write(b)
		}
		write(out(b))
	}
	if made != nil {
		// past crArgs, drained above: what made held goes on through the
		// filters after it only
		b := made.flush()
		if ints != nil {
			b = ints.Write(b)
		}
		if sigs != nil {
			b = sigs.write(b)
		}
		write(out(b))
	}
	if ints != nil {
		b := ints.Flush()
		if sigs != nil {
			b = sigs.write(b)
		}
		write(out(b))
	}
	if sigs != nil {
		write(out(sigs.flush()))
	}
	if ids != nil {
		b := ids.flush()
		if phases != nil {
			b = phases.write(b)
		}
		write(b)
	}
	if phases != nil {
		write(phases.flush())
	}
	if toolIDs != nil {
		// the salted tail goes on through thinkSigs, which holds a whole
		// reply until its own drain below
		b := toolIDs.flush()
		if thinkSigs != nil {
			b = thinkSigs.write(b)
		}
		write(b)
	}
	if thinkSigs != nil {
		write(thinkSigs.flush())
	}
	if enumTidy != nil {
		write(enumTidy.flush())
	}
	if sse {
		sniff.drain()
	} else {
		sniff.settleWhole()
	}
	if sniff.failedNamed != 0 {
		// the stream's error frame named its own status: the failure is
		// booked and rested as it (saidStatusHeader, #4855), while the
		// frame itself goes to the client as it came
		noteSaidStatus(w, sniff.failedNamed)
	}
	if gather != nil {
		// the gathered stream is read here, not by the client: it gets
		// every byte, a last line the upstream never ended included, as
		// sseio.Read reads an event that ends with the body
		unheld()
		cut := ""
		if rerr != nil && rerr != io.EOF {
			cut = cutMidReply(p.Name, rerr)
		}
		status, msg := gather.finish(client, p, sse, cut, sniff.failed)
		return status, msg, true
	}
	if sniff.probe != nil && !sniff.ended && sniff.failed == "" && sniff.u.Stop == "" &&
		(rerr == nil || rerr == io.EOF) && r.Context().Err() == nil {
		next := sniff.resp.next
		if rc, ok := written.(*textcalls.Responses); ok && int64(rc.Seq) >= next {
			next = int64(rc.Seq) + 1
		}
		if tail := sniff.probe.end(next, sniff.u); len(tail) > 0 {
			dropHalf()
			w.Write(append(apart(), tail...))
			if f != nil {
				f.Flush()
			}
			sniff.u.Stop = "length"
			return res.StatusCode, "", true
		}
	}
	if proto == provider.Chat && sse && sniff.failed == "" && sniff.u.Stop == "" && sniff.tail.void() &&
		(sniff.tail.usage || !saysItsEnd(p, proto, upstream)) &&
		(rerr == nil || rerr == io.EOF) && r.Context().Err() == nil {
		// a 200 that ended, [DONE] or not, having carried nothing — no
		// text, no call, no reasoning, no finish_reason — is no reply: an
		// empty one, as a translated Chat reply is (28b8244d4). Relayed
		// as it came, dsh read it as "Stream ended without
		// finish_reason" (@yuushabu_buyinn on X, Copilot's
		// gemini-4-hydrogen). The held end is dropped and the error said
		// in its place, [DONE] after: held, the try fails for the next
		// candidate as an empty reply, resting nobody; let through, the
		// client is told why its reply ended. Read before the Gemini
		// fill-in below, which gave such a reply a "stop" for its usage.
		// Where a reply says its end (saysItsEnd), one that counted no
		// usage either was cut, not empty: Command Code's killed worker
		// ends after its role chunk, told below as a cut
		msg := emptyReplyFailed(p.Name, sniff.u)
		// the line left pending is a usage frame's or [DONE]: dropped too
		holdTail, heldTail, pending = false, nil, nil
		w.Write(append(apart(), streamFailure(provider.Chat, msg)...))
		w.Write([]byte("data: [DONE]\n\n"))
		if f != nil {
			f.Flush()
		}
		return res.StatusCode, msg, true
	}
	// a Chat stream of Gemini's OpenAI-compatible API is whole only with
	// its finish_reason, [DONE] or not (saysItsEnd)
	unfinished := proto == provider.Chat && sniff.failed == "" && sniff.u.Stop == "" && saysItsEnd(p, proto, upstream)
	if fin := sniff.tail.finish(); sse && unfinished && fin != "" && (rerr == nil || rerr == io.EOF) && r.Context().Err() == nil {
		// only the finish_reason was lost, after the generation was done
		// (chatTail): the client gets it, and the reply is whole. The
		// event the upstream began and never ended has no rest coming:
		// dropped when it is nothing a client can parse (dropHalf)
		dropHalf()
		w.Write(append(apart(), "data: "+string(finishChunk(fin))+"\n\n"...))
		if !sniff.ended {
			w.Write([]byte("data: [DONE]\n\n"))
		}
		if f != nil {
			f.Flush()
		}
		sniff.u.Stop, unfinished = fin, false
	}
	if sse && r.Context().Err() == nil && (!sniff.whole() || unfinished) {
		// the upstream died mid-reply, or ended it short of its last
		// event: say so in the stream rather than end it as if whole,
		// which a client reads as a reply cut off for no reason (#370:
		// dsh's "stream ended before message_stop", not retried). A Chat
		// stream may end without [DONE] and be whole, so only a read that
		// failed counts there, Gemini's own aside; a Gemini one ends on a
		// candidate's finishReason (#1644).
		var failed string
		switch {
		case rerr != nil && rerr != io.EOF:
			failed = cutMidReply(p.Name, rerr)
		case proto == provider.Anthropic || proto == provider.Responses || proto == provider.Gemini || unfinished:
			failed = p.Name + ": " + errEndedShort.Error()
		}
		if failed != "" {
			// what is appended begins after a blank line, as an event of
			// its own (TestPassthroughStreamEndsOnLineEnd); the half
			// event the upstream left is dropped (#2580): a client
			// reading it dies on its JSON before the error is reached
			dropHalf()
			tail := sniff.resp
			if rc, ok := written.(*textcalls.Responses); ok && int64(rc.Seq) >= tail.next {
				// the stream's events were numbered again on their way
				// out: the failure follows the last the client got
				tail.next = int64(rc.Seq) + 1
			}
			tail.model = cmp.Or(sniff.served, model)
			w.Write(append(apart(), streamFailureAt(proto, failed, tail)...))
			if proto == provider.Chat && rerr != nil && rerr != io.EOF {
				// a Chat stream the upstream severed ends on [DONE] too: a
				// client that reads to it stops there and says the error it
				// read, instead of waiting on a connection that only
				// closes (#3197). One that ended cleanly ends at the error,
				// as a cut reply is not to end as if whole
				// (TestGeminiCompatRelayEndedShort).
				w.Write([]byte("data: [DONE]\n\n"))
			}
			if f != nil {
				f.Flush()
			}
			return res.StatusCode, failed, true
		}
	}
	if holdTail {
		if cutVoid(sniff.u.Stop, !sniff.tail.said(), sniff.u.Output, capped) &&
			codex.ReplyCheck(r.Context()) == nil {
			// a void cut at its length, and nothing the agent acts on in
			// it: the held end is dropped, the error said in its place,
			// [DONE] after — no reply that ended as it should with nothing
			// in it, and no ask again for the budget to burn twice (#2972)
			if capped <= 0 {
				s.noteVoid(p, model, sniff.u.Output)
			}
			msg := cutVoidFailed(p.Name, capped)
			dropHalf()
			w.Write(append(apart(), streamFailure(provider.Chat, msg)...))
			w.Write([]byte("data: [DONE]\n\n"))
			if f != nil {
				f.Flush()
			}
			return res.StatusCode, msg, true
		}
		// not a void, or a short probe's answer: the end goes as it came
		holdTail = false
		if _, err := write(heldTail); err != nil {
			return res.StatusCode, "", true
		}
		if f != nil {
			f.Flush()
		}
		heldTail = nil
	}
	if wholeHold {
		// the reply was held whole: its own words tell the verdict
		sniff.tail.see(heldBody)
		var v struct {
			Usage *cUsage `json:"usage"`
		}
		spent := 0
		if json.Unmarshal(heldBody, &v) == nil && v.Usage != nil {
			spent = v.Usage.CompletionTokens
		}
		if cutVoid(upstreamStop(heldBody), !sniff.tail.said(), spent, capped) &&
			codex.ReplyCheck(r.Context()) == nil {
			if capped <= 0 {
				s.noteVoid(p, model, spent)
			}
			msg := cutVoidFailed(p.Name, capped)
			return writeError(w, proto, 502, msg), msg, true
		}
		w.WriteHeader(res.StatusCode)
		w.Write(heldBody)
		heldBody = nil
	}
	if sse {
		unheld()
	}
	return res.StatusCode, sniff.failed, true
}

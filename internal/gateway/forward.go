package gateway

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/provider/opencode"
)

// forward sends a request to the provider. On Anthropic's messages, a
// provider that turns away betas it doesn't know by name (Bedrock's: 400
// Unexpected value(s) `x` for the `anthropic-beta` header) is asked again
// once without them, and they're left out for it from then on. An account's
// 403 or 400 it can mend (Provider.Retry) is asked again, a few times at most.
// A reply limit over the vendor's own is asked again within the limit the
// refusal names, and later requests are fitted to it (refitOverOutput).
func (s *Server) forward(ctx context.Context, p provider.Provider, to provider.Protocol, model, path string, body []byte, in http.Header) (res *http.Response, err error) {
	// the reply it returns says which of its headers go to the agent
	// (#4145), not one asked before it
	defer func() {
		if err == nil {
			heardReply(ctx, p, res)
			wire.NoteSentModel(ctx, p, res)
			notePluginShape(p, res)
			s.network.heardNet() // the network is up (offline.go)
			// a Remote magpie on a LAN answered (lan_reach.go)
			noteReach(p, true)
		}
	}()
	// a way of a key's request that asks outside serve's tries waits for
	// the key's slot here (key_slots.go); taken already, it goes on
	if _, err := keySlot(ctx); err != nil {
		return nil, err
	}
	if sendingAsSent(ctx) {
		// as the agent sent it, nothing refitted (plugin_as_sent.go)
		res, err = s.forwardAsSent(ctx, p, to, path, body, in)
		if err != nil {
			if q, ok := provider.SeekMoved(ctx, p, err); ok {
				p = q
				res, err = s.forwardAsSent(ctx, p, to, path, body, in)
			}
		}
		return res, err
	}
	if to == provider.Anthropic {
		// the thinking each try sent, for a refusal to be read against
		// (thinking_bound.go)
		ctx = withThinkingSent(ctx)
	}
	if p.ImageFilesAt(to) {
		// which images a try named by file (deepseek_files.go)
		ctx = context.WithValue(ctx, dsSentKey{}, &dsSent{})
	}
	// the reply limit a vendor turned a larger one away over (maxoutput.go)
	body = s.withinOutputCap(p, to, model, path, body)
	// the reasoning a client that doesn't keep it was given with its
	// calls, back on them (reasoning_recall.go); and this reply's
	// remembered for the next
	body = s.recalledReasoning(ctx, p, to, model, body)
	defer func() {
		if err == nil {
			s.tapReasoning(ctx, p, to, model, body, res)
		}
	}()
	if p.Flex && p.ArkFlexAt(to) {
		// whether a try put Ark's Flex in (ark_flex.go)
		ctx = context.WithValue(ctx, arkFlexKey{}, &arkFlexTry{})
	}
	res, err = s.forwardOnce(ctx, p, to, path, body, in)
	if err != nil {
		// a Remote magpie whose computer came back at another address
		// is asked there (provider's remote_moved.go)
		if q, ok := provider.SeekMoved(ctx, p, err); ok {
			p = q
			res, err = s.forwardOnce(ctx, p, to, path, body, in)
		}
		if err != nil && ctx.Err() == nil && connFailed.MatchString(err.Error()) && !failwords.ProxyDown.MatchString(err.Error()) {
			// nobody took the connection: a group passes it over on
			// this network until it is reachable again (lan_reach.go)
			noteReach(p, false)
		}
	}
	if err == nil && res.StatusCode >= 400 {
		// a file DeepSeek no longer holds: uploaded again, or the
		// images sent inline (deepseek_files.go). The file id was
		// magpie's, so this one is asked again whatever the provider's
		// errors setting
		res, err = s.dsRetryGone(ctx, p, to, path, body, in, res)
	}
	if err == nil && res.StatusCode >= 400 {
		// Flex, which magpie put in, turned away for the model: asked
		// again at the default tier (ark_flex.go), whatever the
		// provider's errors setting
		res, err = s.retryArkFlex(ctx, p, to, path, body, in, res)
	}
	if p.PassesErrors() {
		// its errors are the client's to deal with (errors=pass): asked
		// once, never again in another shape
		return res, err
	}
	if err == nil && res.StatusCode >= 400 {
		// a body over the provider's byte cap: asked again with its
		// oldest images left out, or said as a 413 (body_cap.go)
		res, err = s.refitOverCap(ctx, p, to, path, body, in, res)
	}
	if err == nil && res.StatusCode >= 400 {
		// more images than the model takes: asked again with its oldest
		// left out (image_cap.go)
		res, err = s.refitImageCap(ctx, p, to, path, body, in, res)
	}
	if err == nil && res.StatusCode >= 400 {
		// a reply limit over the vendor's own: asked again within it
		// (maxoutput.go)
		res, err = s.refitOverOutput(ctx, p, to, model, path, body, in, res)
	}
	if err == nil && mantleRoutes(p, to) {
		res, err = s.mantleReroute(ctx, p, to, path, body, in, res)
	}
	if err == nil {
		res, err = s.retryTokenField(ctx, p, to, path, body, in, res)
	}
	if err == nil && s.refuseThinkingBack(p, to, body, res) {
		// DeepSeek's model behind a name that doesn't say so, asking for
		// a tool turn's thinking another model's turn didn't leave
		// (thinking_back.go): asked once more with it filled in, the
		// thinking remembered for its calls first (a conversation moved
		// to a sibling model, K3.1 Pro to Highspeed, #9211)
		res.Body.Close()
		body = s.recalledReasoning(ctx, p, to, model, body)
		res, err = s.forwardOnce(ctx, p, to, path, body, in)
	}
	if err == nil && (res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest) && p.Retries() {
		// an account that can mend what the refusal names (a Factory org
		// the server won't take; a model Copilot's Auto picked that the
		// account is refused, for which Auto picks another) is asked again
		for range 3 {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			res.Body = io.NopCloser(bytes.NewReader(b))
			if !p.Retry(ctx, body, res.StatusCode, b) {
				break
			}
			if m := p.AutoNext(ctx); m != "" && !slices.Contains(s.usable(p, m), to) {
				// Auto's next pick isn't served on this API (gpt-4.1 on
				// chat alone, after gpt-5.3-codex on /responses, #256): the
				// refusal is passed on, and the request made again for it
				// on its own API (the candidates' loop)
				break
			}
			if res, err = s.forwardOnce(ctx, p, to, path, body, in); err != nil || res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusBadRequest {
				return res, err
			}
		}
	}
	// and what of Claude Code's newest asks it turns away (thinking.display
	// "updates", a turn's output_config in messages: anthropic_shapes.go),
	// each learned once, and the thinking blocks Claude says were signed
	// for another conversation or account (thinking_bound.go)
	for range 3 {
		if err != nil || to != provider.Anthropic || res.StatusCode != http.StatusBadRequest && res.StatusCode != http.StatusUnprocessableEntity {
			return res, err
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		sent := s.withoutRefusedShapes(p, body)
		betas := len(s.refuseBetas(p, b)) > 0
		shapes := s.refuseShapes(p, b, body)
		bound := s.refuseBoundThinking(ctx, p, b, sent)
		// thinking "enabled" turned away for a model that thinks
		// adaptively alone (thinking_needed.go)
		if adaptive := s.refuseEnabledThinking(p, b, body); !betas && !shapes && !bound && !adaptive {
			return res, nil
		}
		res, err = s.forwardOnce(ctx, p, to, path, body, in)
	}
	return res, err
}

// forwardOnce is one request to the provider, as forward makes it.
func (s *Server) forwardOnce(ctx context.Context, p provider.Provider, to provider.Protocol, path string, body []byte, in http.Header) (*http.Response, error) {
	reqCtx := ctx
	ctx = s.metered(p.Via(ctx), p, "")
	body = toolschema.DeepSeekPatterns(p, to, body)
	body = toolschema.GrokPatterns(p, to, body)
	body = toolschema.DeepSeekTokenField(p, to, body)
	body = s.chatTokenField(p, to, body)
	body = toolschema.OneOfAsAnyOf(p, to, body)
	body = toolschema.GeminiJSON(body)
	body = toolschema.CopilotGeminiFit(p, to, body)
	body = toolschema.CopilotGeminiShapes(p, to, body)
	body = toolschema.CopilotGrokFlat(p, to, body)
	body = toolschema.KimiEnumTypes(p, to, body)
	body = toolschema.KimiRefTypes(p, to, body)
	// tool schemas whose $refs loop where Vertex AI turns the request
	// away, broken (ref_loops.go, #9463)
	body = toolschema.GoogleRefLoops(to, body)
	body = toolschema.GeminiTypes(body, toolschema.CopilotGemini(p, body))
	body = kimiLockedSampling(p, to, body)
	body = clinePin(p, to, body)
	// the upstream provider the user picked for the model at OpenRouter
	// (openrouter_upstream.go)
	body = openRouterUpstream(ctx, p, to, path, body)
	body = picture.CodexFit(p, to, body)
	// no more images than the model refused more over (image_cap.go)
	body = s.withinImageCap(p, to, path, body)
	// the tool turns' thinking a provider's model asked for before
	// (thinking_back.go)
	body = s.withThinkingBack(p, to, body)
	// a Copilot account's sealed reasoning back on the tool turns it came
	// with (copilot_opaque.go)
	body = withCopilotOpaque(p, to, body)
	// DeepSeek's own API: inline images it holds for this key named by
	// file id, uploaded once (deepseek_files.go)
	body, byFile := s.withDeepSeekFiles(reqCtx, p, to, path, body)
	// under the byte cap the provider refused a larger request over,
	// its oldest images left out (body_cap.go)
	body = s.withinCap(p, to, path, body)
	if to == provider.Responses {
		// whatever the route, Claude's blocks never reach a Responses API
		body = claude.WithoutSeals(body)
	}
	if to == provider.Responses && !keepsAccessPrograms(p, in) {
		// Codex's Cyber program, relayed or built, goes to OpenAI alone
		// (#3172); before the user's own fields, which may name one
		body = codex.WithoutAccessPrograms(body)
	}
	if to == provider.Gemini && p.GeminiRelay() {
		if m := provider.GeminiPathModel(path); m != "" {
			body = fastjson.WithFields(body, map[string]any{"model": m})
		}
	} else if to == provider.Gemini && !p.FactoryGemini() {
		// the model is in a Gemini API's and Vertex AI's path
		// (upstreamPath), as Google's own SDK asks it; Factory's generate
		// route reads it from the body
		body = withoutFields(body, "model")
	}
	var betas []string
	if to == provider.Anthropic {
		body = s.bodyBetas(p, body)
		// what every path to an Anthropic endpoint sends, relayed or
		// built, with the model named as the vendor names it; before the
		// shapes a provider refused are taken out, as it asks a display
		// not for a model whose upstream said thinking must be "enabled"
		// (thinkingNeededRefusal): that type it keeps, unless its upstream
		// turned "enabled" away since (adaptiveNeededRefusal)
		body = s.thinkingAsTaken(p, body)
		// display is Claude's: pi-ai (DeepSeek Harness) asks it of every
		// model that reasons, and Alibaba Cloud's Qwen turns it away
		body = withoutForeignDisplay(body)
		body = s.withoutRefusedShapes(p, body)
		// the thinking blocks it refused as another conversation's
		// (thinking_bound.go), every route to it alike
		body = s.withoutRefusedThinking(p, body)
		// and those another vendor signed, to Claude (thinking_bound.go)
		body = s.withoutForeignThinking(p, body)
		if deferredOutUpFront(p, to, body) {
			// Claude Code's deferred-tool blocks, for which Kimi's
			// Anthropic endpoint turns the whole request away with a 400
			// that names nothing to learn from (#2042). DeepSeek's own
			// Anthropic endpoint now takes a tool_addition at no position
			// it can appear in (#5404, a 2026-11-05 check against
			// api.deepseek.com), so its blocks come out up front too,
			// not after a refusal taught it. OpenCode's
			// DeepSeek route hides the refusal behind a 422 "Endpoint
			// is unavailable."; other OpenCode models keep their blocks.
			body = wire.WithoutDeferredTools(body)
		}
		if wire.DeclaresDeferred(p, to) {
			// a plugin's provider, unless its config hook says its
			// upstream loads them in place (#7350): Devin's plugin writes
			// the tools into its vendor's prompt, where the placeholder
			// was a tool to call and a tool_reference said nothing
			body = withToolsDeclared(body)
		}
		body = thinkingOffAsTaken(body, path)
		body = samplingAsTaken(body, path)
		asked := askedBetas(in)
		if fastjson.TopGet(body, "speed").String() == "fast" && provider.HostOf(p.Base(to)) == "api.anthropic.com" {
			asked = append(slices.Clone(asked), claudeFastBeta) // a group's member sent fast
		}
		// auto mode's review goes to Claude alone (automode.go)
		betas, body = s.serverReview(p, asked, body)
		if byFile {
			betas = dsBeta(betas)
		}
	}
	// the conversation ${sessionId} and ${threadId} stand for in the
	// user's own fields and headers for the provider (conversation.go);
	// its Subagent is the request's Claude Code subagent, for
	// ${subagentId} in an extra body value (yetone/magpie#2937)
	conv := provider.Conversation{Session: cmp.Or(sessionOf(in), conversationID(in, body)), Subagent: subOf(in)}
	if p.AsksThread(ctx) {
		conv.Thread = threadOf(in, body)
	}
	ctx = provider.WithConversation(ctx, conv)
	// the agent's own headers the provider lists, which Sign passes on to
	// it alone (PassHeaders)
	ctx = provider.WithClientHeaders(ctx, p.ID, in)
	if !countsTokens(path) {
		// the user's own fields for the provider (#1604), last, so the
		// body is as it goes out when they fill in what it lacks, and
		// before it is signed
		extra := p.WithExtraBody(body, conv)
		if to == provider.Anthropic && !bytes.Equal(extra, body) {
			// a thinking budget the user's fields put in is fitted to a
			// model that thinks only adaptively as the agent's is, its
			// display to the provider
			extra = s.withoutRefusedShapes(p, s.thinkingAsTaken(p, extra))
		}
		// StepFun's step-5 asked for its reasoning where Chat clients
		// read it, unless the client or the user's fields chose (#8408)
		body = p.WithStepFunReasoningFormat(extra, to)
		// an OpenAI reasoning model's sampling, which it takes at effort
		// none alone, left out where OpenAI's rules run, and magpie's own
		// anywhere (reasoning_sampling.go)
		body = openAIReasoningSampling(p, to, body, ownSampling(ctx))
		// Ark's Flex tier, which the provider is set to, where the body
		// names no tier of its own (ark_flex.go)
		body = s.withArkFlex(ctx, p, to, path, body)
	}
	if !countsTokens(path) {
		// the tier it goes at, the user's own fields in it (#1784), and a
		// Gemini's thinking level as it goes (#7400)
		noteWireTier(ctx, to, body)
		wire.NoteSentLevel(ctx, p, to, body)
	}
	whole := false
	if p.AsksWhole() && !countsTokens(path) {
		// a provider asked for its replies whole (stream_off.go), before
		// Vertex's path says whether Claude streams
		path, body, whole = askedWhole(to, path, body)
	}
	if to == provider.Anthropic && p.IsVertex() {
		// Claude at the project, as Anthropic's Vertex SDK asks it: the
		// model and whether it streams in the path, anthropic_version in
		// the body; last, as the body goes out, and every route to it
		// alike (relayed, built, counted)
		at, b, ok := provider.VertexClaudeRequest(path, body)
		if !ok {
			return nil, errors.New("a request to Claude on Vertex AI names no model")
		}
		path, body = at, b
	}
	base := p.Base(to)
	// Go's own free models too (provider.OpenCodeShaped), at Go
	zenFree := p.OpenCodeShaped(fastjson.TopGet(body, "model").String())
	if zenFree {
		// Zen's free tier answers at OpenCode 2's paths alone (zenfree.go)
		base = provider.OpenCodeFreeURL(base, to)
	}
	if mantleRoutes(p, to) {
		// Bedrock Mantle serves each model under /v1 or /openai/v1
		// (mantle.go)
		m := fastjson.TopGet(body, "model").String()
		base = provider.MantleBase(base, m, !s.fits(p.ID, mantleRouteKey(m), to))
	}
	// a Mistral Vibe key's completion said to be Vibe's, as Vibe sends it,
	// so it is billed to the Vibe month (mistral_vibe.go); after the user's
	// own fields, whose metadata it joins
	target := base + path
	// one of Zen's free models an OpenCode Go key lists is asked at Zen's
	// free tier, signed with the user's key, as OpenCode holding the key
	// asks it, never at Go, which doesn't serve it (opencode_go_zen.go)
	if zenFree && to != provider.Gemini && p.ZenFreeOnGo(fastjson.TopGet(body, "model").String()) {
		if u := provider.ZenFreeOnGoURL(target, to); u != "" {
			target = u
		}
	}
	body = p.VibeAttributed(ctx, target, body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
	if err != nil {
		return nil, err
	}
	// the body goes once it is answered, not when a stream ends (#3383)
	provider.SetBody(req, body)
	if to == provider.Anthropic {
		noteThinkingSent(ctx, body)
	}
	defer provider.LetGo(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if whole {
		req.Header.Set("Accept", "application/json")
	} else {
		// the agent's own, on a body relayed in its own API
		// (accept_as_sent.go, #8954)
		agentAccept(ctx, in, req.Header)
	}
	// the agent's own where the provider passes it on, else magpie's
	// (#1851); a signed-in account's signing, a client the vendor serves
	// (OpenCode's, Cline's, Kilo's) and the user's own header put theirs
	// on after
	ua := agentUA(ctx, in)
	req.Header.Set("User-Agent", userAgentFor(p, ua))
	if v := mistralAffinity(p, in, conv.Session); v != "" {
		req.Header.Set(mistralAffinityHeader, v)
	}
	if to == provider.Anthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
		for _, h := range []string{"anthropic-version", "anthropic-beta"} {
			if v := in.Get(h); v != "" {
				req.Header.Set(h, v)
			}
		}
		if p.Account == nil && claudeCodeUA(ua) {
			// a relay that serves only Claude Code (#179: "only accessible
			// via the official Claude CLI") knows it by its own headers,
			// which go on as it sent them; its key to magpie never does.
			// Its User-Agent is the agent's (agentUA): from another
			// magpie, the one that magpie named, not magpie's own
			for k, vs := range in {
				if claudeCodeHeader(k) {
					req.Header[k] = slices.Clone(vs)
				}
			}
			req.Header.Set("User-Agent", ua)
		}
		if len(betas) > 0 {
			req.Header.Set("anthropic-beta", strings.Join(betas, ","))
		} else {
			req.Header.Del("anthropic-beta")
		}
	}
	if p.Account == nil && (to == provider.Responses || to == provider.Chat) && fromCodex(in) {
		// a relay that serves only Codex (Discord: "This account only
		// allows Codex official clients") knows it by its User-Agent,
		// originator and x-codex- headers, which go on as Codex sent them,
		// as they do when Codex talks to the relay itself; its key to
		// magpie never does. A test asked as Codex asks with them
		// (provider.TestAs)
		seen := http.Header{}
		lite := liteKept(p, to, true, modelOf(body))
		for k, vs := range in {
			if !lite && strings.EqualFold(k, liteHeader) {
				// the body left Lite (fromLite), so does its header
				continue
			}
			if codexClientHeader(k) {
				req.Header[k] = slices.Clone(vs)
				seen[k] = vs
			}
		}
		if ua != "" {
			// the agent's, as agentUA has it: from another magpie, the
			// one that magpie named, not magpie's own
			req.Header.Set("User-Agent", ua)
			seen.Set("User-Agent", ua)
		}
		if codexNamed(in) {
			provider.SawClient(provider.ClientCodex, seen)
		}
	}
	if p.IsRemoteMagpie() && codexTurnHeaders(in) {
		// to another magpie, what Codex says of the turn goes on as it
		// sent it (codex.Header), the session, window and turn metadata,
		// as it would had Codex asked that magpie itself: a Codex an app
		// runs under the app's own name (an ACP client's clientInfo, a
		// host's) is known there by them alone, and its Codex account
		// gets them (GokoShiki on Discord). Never a key or sign-in; the
		// Lite marker only where the body stays Lite
		lite := liteKept(p, to, fromCodex(in), modelOf(body))
		for k, vs := range in {
			if codex.Header(k) && (lite || !strings.EqualFold(k, liteHeader)) {
				req.Header[k] = slices.Clone(vs)
			}
		}
	}
	if p.Account == nil && biliProxied(req.URL.Path) {
		// a billion-context proxy put in front of the provider (#3052)
		// knows a cooperative plugin's session by its x-bili- headers,
		// which go on as the agent sent them: the plugin's name, the
		// conversation and the context window it serves. None of them is
		// a key. Only to a URL in bili's /bili/<upstream> form, the one
		// its README gives for a gateway: a vendor or a signed-in
		// account is never sent them.
		for k, vs := range in {
			if biliHeader(k) {
				req.Header[k] = slices.Clone(vs)
			}
		}
	}
	if opencode.URL(req.URL.String()) {
		if zenFree {
			// only what OpenCode 2.4.4 sends its gateway: an agent's own
			// headers (Claude Code's x-stainless-*, Codex's originator)
			// would mark the request as not OpenCode's (#3491)
			kept := http.Header{}
			for _, k := range []string{"Content-Type", "Anthropic-Version", "Anthropic-Beta"} {
				if v := req.Header.Values(k); len(v) > 0 {
					kept[k] = v
				}
			}
			req.Header = kept
		}
		// as OpenCode itself sends it, which Zen's free tier asks for,
		// with the conversation's own session, which Zen and Go route and
		// cache by and answer 400 without, from the folder the agent says
		// it works in; a subagent's as OpenCode sends a child session's
		session, parent := openCodeLineage(in, body)
		provider.OpenCodeClient(req.Header, session, parent, openCodeDir(factsOf(to, body).dir))
		if v := in.Get("x-opencode-project"); v != "" {
			// OpenCode's own, asking through magpie
			req.Header.Set("x-opencode-project", v)
		}
	}
	if p.IsCline() {
		// as Cline's desktop app sends it: its free models are 403'd
		// ("only available via Cline product surfaces") without
		provider.ClineClient(req.Header)
	}
	if p.IsKilo() {
		// as the Kilo CLI sends it, signed out when the provider has no
		// key: the gateway serves its free models to anyone
		provider.KiloClient(req.Header, p.Key, conversationID(in, body))
	}
	if p.Account != nil && p.Account.Agent == "codex" {
		// what Codex says about the request goes on as codexUpstream
		// relays it — a subagent's kind, the turn's metadata, a turn on
		// Luna Reserve — the account signing it being the pool's
		for k, vs := range in {
			if codex.Header(k) {
				req.Header[k] = slices.Clone(vs)
			}
		}
		// and the Codex client that sent it by its own name, the app's
		// "Codex Desktop" not magpie's codex_cli_rs, as a turn relayed to
		// its own sign-in goes; signing keeps it unless a client is set
		// in Settings (provider.keepCodexClient, AdamLin on Discord)
		if o, ua := in.Get("originator"), in.Get("User-Agent"); providercodex.OwnClient(o, ua) {
			req.Header.Set("originator", o)
			req.Header.Set("User-Agent", ua)
		}
	}
	if p.IsPlugin() {
		req.Header.Set(provider.ConversationHeader, conversationID(in, body))
		// the session and subagent the agent named, for a plugin that
		// keeps state per conversation (plugins#620)
		tellPluginSession(ctx, req.Header, in, body)
		tellWorkPlace(req.Header, to, body)
		// the agent it came from, here or through another magpie
		tellCaller(ctx, req.Header)
		req.Header.Del(provider.FallbackHeader)
		if hasFallback(ctx) {
			req.Header.Set(provider.FallbackHeader, "1")
		}
	}
	if p.IsRemoteMagpie() {
		// as magpie, whatever a copy above put on (Claude Code's or
		// Codex's own, #179): the other magpie takes X-Magpie-* — the
		// agent, the computer, the hops that stop a loop, the cache
		// lifetime, the agent's User-Agent — only from a magpie's request
		// (magpieAsks; linkaww)
		req.Header.Set("User-Agent", magpieUA())
		passOnCaller(ctx, req)
		passOnUA(req, ua)
		markSearching(ctx, req)
		if err := passOnHold(ctx, req, p); err != nil {
			return nil, err
		}
	}
	if err := p.Sign(ctx, req, to, body); err != nil {
		return nil, err
	}
	// a request to Zen's free tier is signed as OpenCode signs it: with
	// the OpenCode account signed in to in magpie, else the user's key,
	// and what OpenCode's Console gives either (x-opencode-org-id)
	// (opencode_account.go, opencode_console.go)
	provider.OpenCodeFreeAuth(req)
	// the turn's routing goes on to the account that was given it, as
	// Codex's own client sends it (codex_turnstate.go)
	turnAcct, turnOf := codex.TurnAccount(p, req.Header), ""
	if turnAcct != "" {
		turnOf = codexTurnOf(in, body)
	}
	if v := codex.TurnStateOf(in, turnAcct, turnOf); v != "" {
		req.Header.Set("X-Codex-Turn-State", v)
	}
	// and the backend's load-balancer pin and Cloudflare cookies the
	// account's replies set, as Codex's jar sends them (backend/codex/cookies.go)
	codex.SendCookies(req, turnAcct)
	// a sign-in its vendor revoked isn't sent again: the next member is
	// asked, and the agent told to sign in again (#1793)
	if why, ok := provider.RevokedSignIn(p.Account, req); ok {
		return revokedReply(req, why), nil
	}
	if to == provider.Anthropic {
		s.fitUserBetas(p, req.Header)
	}
	sent := len(body)
	// to another magpie, against a body it kept before (remote_dict.go)
	dict, dsent := sendDict(p, req, body)
	if dict != nil {
		sent = dsent
	}
	if p.Account != nil && p.Account.Agent == "codex" {
		// a turn goes zstd-compressed, as Codex's own client sends it;
		// sent plain, ChatGPT answered a 1.1 MB one 503 (ylorn on X)
		sent = provider.CodexCompressed(req, body)
	}
	if opencode.URL(req.URL.String()) {
		// gzipped, as OpenCode 2.4.3 and later send their gateway every
		// body: a plain one under 2.4's User-Agent is no OpenCode's
		// (opencode_gzip.go; CorrectRoad on X)
		sent = provider.OpenCodeCompressed(req, body)
	}
	// the bytes go on the wire whether the vendor answers or not, counted
	// for the request's ledger row (#4456)
	sentUp(ctx, sent, len(body))
	// a request asked again in the same ask (RetryOneAuth and the others
	// below) goes on the wire again too, as long as it went
	again := func(r *http.Request) (*http.Response, error) {
		n := sent
		if r.ContentLength > 0 {
			n = int(r.ContentLength)
		}
		sentUp(ctx, n, len(body))
		res, err := p.Do(s.client, r)
		return gotDown(ctx, res), err
	}
	res, err := p.Do(s.client, saidBody(p, req, body))
	// what comes back is counted as it is read, as what went is (#4456)
	res = gotDown(ctx, res)
	if dict != nil {
		// a body the other magpie couldn't decode goes again whole
		res, err = dict.after(req, res, err, again)
	}
	if err == nil && res.StatusCode >= 400 && opencode.URL(req.URL.String()) {
		logOpenCodeRefusal(p, req, res.StatusCode)
	}
	if err == nil && to == provider.Anthropic {
		// a vendor that takes the key in x-api-key or Authorization
		// alone, refusing both (Aloha on Discord): asked again with one
		res, err = provider.RetryOneAuth(p, req, res, again)
	}
	if err == nil && to == provider.Gemini {
		res, err = provider.RetryGeminiBearer(p, req, res, again)
	}
	if err == nil && to == provider.Chat {
		// a GLM Coding Plan's key at Zhipu's or Z.ai's pay-as-you-go
		// endpoint, refused there for want of a balance (1113): asked at
		// the plan's endpoint, and the provider moved there when it serves
		// it; else the refusal says what to change (@cleverpigo on X)
		res, err = provider.RetryZhipuCoding(p, req, res, again)
	}
	if err == nil && opencode.URL(req.URL.String()) {
		// one of Zen's free models whose key Zen's free tier turned away
		// as a key, asked again signed out (opencode_go_zen.go)
		res, err = provider.RetryZenFreePublic(p, to, req, res, again)
	}
	if err == nil && opencode.URL(req.URL.String()) {
		// a model OpenCode Go answers "Model is unavailable": one of Zen's
		// free models asked at Zen's free tier with the user's key, as
		// OpenCode holding it asks it; else the refusal says where it is
		// served (51bit.eth on Discord)
		res, err = provider.RetryOpenCodeFreeOnZen(p, to, req, res, again)
		if err == nil {
			// a 410 for a deprecated model names its replacement as
			// magpie serves it (plugins#1818)
			res = provider.OpenCodeReplacement(p, res)
		}
	}
	if err != nil {
		return res, err
	}
	// Cline's whole replies come in {success, data}; a web page or
	// nothing at all, served 200, is the 502 it stands for (#1012)
	// OpenCode's gateway refusing a request before the model was asked,
	// a 400 whose body is no error at all (#3740), is the 502 such a
	// fault of a moment stands for
	// Zhipu's and Z.ai's Responses API refuses a key 200 in the platform's
	// envelope: the 401 (or 429 …) it stands for, so the next key or
	// member is asked and the agent told why (@xanahopper on X)
	res = notAnAPIReply(clineUnwrapped(p, provider.ZhipuEnveloped(req, openCodeBareRefusal(req, res))), "")
	if to == provider.Chat || to == provider.Responses {
		// a relay's base typed without its /v1, answered with the relay's
		// web page: asked again under /v1, and the base set there when the
		// API answers; else the 502 says to add it (sarosaka1023 on X)
		if res, err = provider.RetryMissingV1(p, to, req, res, again); err != nil {
			return res, err
		}
	}
	if p.Account != nil && p.Account.Agent == "codex" {
		// a large request ChatGPT closed the connection on: asked again,
		// nobody resting for it, and said what may help (#1628)
		res = codex.Dropped(res, sent)
	}
	// what a Codex account's reply says it has used, for its cap (#1295)
	heardCodexLimits(ctx, p, res)
	codex.HeardTurnState(turnAcct, turnOf, res)
	codex.HeardCookies(turnAcct, req, res)
	// and a Copilot account's sealed reasoning, kept by its tool calls
	heardCopilotOpaque(p, to, body, res)
	noteSignIn(ctx, p.Account, req, res)
	if whole {
		// the stream it was asked as, built from the whole reply
		res = streamedWhole(to, res)
	}
	return res, nil
}

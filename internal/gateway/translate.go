package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/textcalls"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// cacheControlField is the mark a Messages client of Anthropic's puts on a
// block of its own.
var cacheControlField = []byte("cache_control")

// parseTranslated parses the request a translation rebuilds. An Anthropic
// request to an Anthropic-speaking upstream that carries cache_control of
// its own is read with its marks (#4571), so the rebuild can keep them
// where the client put them: a turn whose history only grew then reads
// the turn before at the boundary the client marked, instead of writing
// the whole history again. A set that fails the checks any Messages
// request must pass goes the default way, its marks dropped as before,
// not refused with a 400 the old translation never gave (#3835). Every
// other request is one bytes.Contains away from this, a scan next to the
// parse of the same body.
func parseTranslated(p provider.Provider, from, to provider.Protocol, body []byte, advised bool) (*Request, error) {
	if from == provider.Responses && oneCallARound(p) {
		// the searches magpie ran for agy-cli's model are left out: put
		// back as a call and its result (wire.SearchRoundsBack), a result
		// last in the history was read as the answer to a call agy-cli
		// holds live, and no call of its has a ws_… id, so the next turn
		// was refused 409 (#7264)
		body = wire.WithoutSearchCalls(body)
	}
	asSent := from == provider.Anthropic && to == provider.Anthropic && !wire.IsDeepSeekAnthropic(p, to)
	if from == provider.Anthropic && to == provider.Anthropic && fastjson.BodyHasBytes(body, cacheControlField) {
		if req, err := readAnthropicOpts(body, true, false, advised, asSent); err == nil {
			return afterParse(from, body, req)
		}
	}
	if asSent || advised && from == provider.Anthropic {
		req, err := readAnthropicOpts(body, false, false, advised, asSent)
		if err != nil {
			return nil, err
		}
		return afterParse(from, body, req)
	}
	return parseRequest(from, body, false, to == provider.Responses)
}

// translate serves a client API the provider lacks by speaking another
// one to it. The provider is always streamed; the client gets whichever
// it asked for.
func (s *Server) translate(w http.ResponseWriter, r *http.Request, p provider.Provider, from, to provider.Protocol, model string, body []byte, u *ir.Usage) (int, string) {
	// These clients cannot return a Responses reasoning item with a text answer.
	if from == provider.Chat || from == provider.Anthropic || from == provider.Gemini {
		r = r.WithContext(context.WithValue(r.Context(), codex.TranslatedSocketInputKey{}, true))
	}
	if from == provider.Responses && picture.HasUnportableCurrentImage(body) {
		msg := "input_image without image_url cannot be translated; send an image_url or use a native Responses route"
		return writeError(w, from, 400, msg), msg
	}
	// Claude Code's advisor, run by magpie for a model whose upstream
	// can't (advisor_serve.go)
	advised := advisedHere(r, p, from, to, model, body, wiresOf(r.Context()))
	request, err := parseTranslated(p, from, to, body, advised)
	if err != nil {
		return writeError(w, from, 400, err.Error()), err.Error()
	}
	if request.Advisor != "" {
		request.Advisor = advisorNamed(r, request.Advisor)
	}
	if request.WebSearch {
		// an API on which the provider searches by itself comes first;
		// without one, its model is given magpie's search. A searcher
		// asked for another model goes there too: on its first API
		// (DeepSeek's Chat) it had no search tool and answered from
		// nothing (#669)
		for _, t := range s.usable(p, model) {
			if searchesFor(p, t, model, request) && !magpieSearches(r.Context(), p) {
				if from == provider.Responses && (to == provider.Responses) != (t == provider.Responses) {
					request, err = parseTranslated(p, from, t, body, advised)
					if err != nil {
						return writeError(w, from, 400, err.Error()), err.Error()
					}
				}
				to = t
				break
			}
		}
	}
	// the carried reasoning this key or account refused in the
	// conversation (reasoning_carry.go, #4798)
	s.withoutRefusedCarry(r.Context(), p, request)
	// a glm-5.3-flash* replica's CR stitched into a call's arguments
	// (tool_args_cr.go, #4256)
	request.CR = glmServed(wiresOf(r.Context()), p, model)
	// a Gemini model's objects of any fields, sent as JSON text, read
	// back in its calls (toolschema/gemini_free.go, #7363)
	if toolschema.GeminiServed(wiresOf(r.Context()), p, model) {
		request.Free = toolschema.FreeObjectPaths(request.Tools)
	}
	// Grok's reasoning, carried in its calls' ids (reasoning_carry.go)
	askSealedReasoning(p, from, request)
	// a model's 2500.0 in a call's arguments, which Codex turns away, is
	// rewritten at the encoder and at render (toolschema/grok_whole.go, #1431,
	// #3152)
	if from == provider.Anthropic {
		// Claude Code's auto mode classifier, on a model that reasons
		// whatever it is told (#250)
		fitAutoModeClassifier(p, model, request)
	}
	var zen *zenReply
	if p.OpenCodeShaped(model) {
		zen = &zenReply{z: zenFreeTools(request)}
		zenPrompt(request, p, model)
		request.openCodeOut = p.OpenCodeOutput(model)
	}
	search := request.WebSearch && !searching(r.Context()) && canSearchFor(p) && (!searchesFor(p, to, model, request) || magpieSearches(r.Context(), p))
	if search || request.Advisor != "" {
		ask := antigravityRound(w, p, s.askTranslated(p, to, model, r.Header, w.Header()))
		if zen != nil {
			ask = zenRound(zen.z, ask)
		}
		if search {
			// a Kimi Code plan's own searches stay on it
			r = r.WithContext(websearch.SearchingOn(r.Context(), p))
		}
		return s.searchReply(w, r, from, p, request, u, ask, search)
	}
	if msg := unportableVideo(to, request); msg != "" {
		// told, not left out for the model to answer the words alone (#6135)
		return writeError(w, from, 400, msg), msg
	}
	stream := request.Stream
	request.Stream = true
	if stream {
		return s.streamTranslated(w, r, p, from, to, request, model, zen, u)
	}
	// asked whole of a provider the user added, as the client asked
	// (wholeAsAsked), unless its backend turned that away for the model
	whole := zen == nil && wholeAsAsked(p, to) && s.fits(p.ID, streamOnlyRefused(model), to)
	asked := p
	if whole {
		asked.StreamOff = true
	}
	res, actual, err := s.forwardTranslated(r.Context(), asked, to, request, model, r.Header)
	if err == nil && whole && badRequest(res.StatusCode) {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		if provider.StreamRequired(failwords.Of(b)) {
			// a backend that only streams: asked streamed, and so from
			// then on (stream_refused.go)
			s.markUnfit(p.ID, streamOnlyRefused(model), actual)
			res, actual, err = s.forwardTranslated(r.Context(), p, to, request, model, r.Header)
		}
	}
	if err != nil {
		return writeError(w, from, 502, media.NameOnce(p, err.Error())), err.Error()
	}
	defer res.Body.Close()
	u.RequestID = requestID(res.Header)
	if actual == provider.Gemini || actual == provider.CodeAssist {
		request.Free = nil
	}
	if res.StatusCode >= 400 && p.PassesErrors() {
		return passError(w, p, from, actual, res, u)
	}
	if res.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		msg := explained(p, model, res, b)
		if wrongEndpoint(res.StatusCode, b) {
			msg += wrongAPINote(p, model, res, b)
		}
		turnedAway := res.StatusCode == http.StatusTooManyRequests && antigravity.TurnedAway(accountAgent(p), request.System, string(b))
		if turnedAway {
			msg += " — " + antigravity.Hint(request.System)
			markAntigravityTurnsAway(w, request.System)
		}
		if p.VendorPreset() == "openrouter" && failwords.OpenRouterSharedPool(b) {
			markOpenRouterSharedPool(w)
		}
		keepRetry(w.Header(), res.Header, b)
		u.ErrType = provider.ErrorType(b)
		if turnedAway {
			u.ErrType = antigravity.TurnedAwayErrType
		}
		return writeVendorErrorFrom(w, from, actual, p, res, msg, b), msg
	}
	dec := s.carryReasoning(decoderFor(p, actual, request.Tools), from, actual, sealerIn(r.Context(), p))
	rd, sse := eventStream(res)
	if !sse {
		// the provider ignored stream:true; read the whole reply as one
		// event stream would be wrong, so give up cleanly
		b, _ := io.ReadAll(io.LimitReader(rd, 1<<20))
		msg := p.Name + " " + didNotStream + ": " + provider.APIError(b, "unexpected reply")
		return writeError(w, from, 502, msg), msg
	}
	// the agent is written the reply whole, which tells no first token:
	// it is timed off the vendor's stream as that comes, unless the
	// vendor gave it whole too (cameWhole)
	if h := holdOf(w); h != nil && !cameWhole(res) {
		rd = h.timedFrom(rd)
	}
	// a Gemini reply that says nothing is a failure, not a turn's end
	// (#667)
	empty := emptyFails(actual)
	// calls a model wrote into its text are made calls (textcalls)
	written := func(see func(ir.Event)) (func(ir.Event), func()) {
		names := textcalls.ToolNames(request.Tools)
		if names == nil {
			return see, func() {}
		}
		t := &textcalls.Translated{Names: names, See: see}
		return t.Event, t.Release
	}
	var col ir.Collector
	ended := false // the upstream said its reply ended
	spent := false // the reply spent some of its tokens (endsAtProbeCap)
	var tail chatTail
	var found websearch.Tally // the searches it ran by itself
	see, held := written(zenSee(zen, func(ev ir.Event) {
		spent = spent || spends(ev)
		col.Add(ev)
	}))
	err = sseio.Read(rd, func(_, data string) error {
		tail.see([]byte(data))
		found.See(actual, []byte(data))
		u.Add(ir.Usage{Upstream: upstreamOf([]byte(data)), Tier: upstreamTier([]byte(data)), Searches: found.Count()})
		ended = ended || replyEnds(actual, data, upstreamStop([]byte(data)))
		return dec(data, see)
	})
	// a Chat reply that carried nothing at all and no finish_reason, but
	// counted its usage, is an empty one (chatTail.void), not one whose
	// end alone was lost; one with no usage either is still a cut
	chatVoid := actual == provider.Chat && !ended && tail.void() && tail.usage
	if fin := tail.finish(); err == nil && !ended && actual == provider.Chat && fin != "" && !chatVoid && saysItsEnd(p, actual, model) {
		// Gemini's OpenAI-compatible API lost only the finish_reason
		// after its generation was done (chatTail)
		ended, err = true, dec(string(finishChunk(fin)), see)
	}
	held()
	if err != nil {
		// a partial answer is not an answer
		msg := media.NameOnce(p, err.Error())
		return writeError(w, from, 502, msg), msg
	}
	// a reply the vendor refused part way is no answer either: handed
	// whole, its words so far went as a finished turn and the refusal as
	// a failure after it, which rested the account (#3274). Nothing has
	// reached the client yet, so it is told the refusal, as it would be
	// with nothing said
	if col.Err != "" && !ir.SaidAnything(col.Result.Parts) && thinkingNeededRefusal.MatchString(col.Err) && s.fits(p.ID, thinkingNeeded(model), actual) {
		// the refusal of a request sent no thinking, carried in the
		// stream rather than as a 400 (forwardTranslated asks again for
		// that one): remembered, and asked once more, thinking
		s.markThinkingNeeded(p, actual, model, provider.UpstreamNameIn(wiresOf(r.Context()), p.ID, model))
		return s.translate(w, r, p, from, to, model, body, u)
	}
	if col.Err != "" && (!ir.SaidSomething(col.Result.Parts) || col.ErrSaid != nil) {
		said := col.Err
		if markAntigravityRefused(w, p, request.System, said) {
			said += " — " + antigravity.Hint(request.System)
			u.ErrType = antigravity.TurnedAwayErrType
		}
		if code := fastjson.TopGet(col.ErrSaid, "error").Get("code").String(); code != "" {
			e, _ := json.Marshal(map[string]string{"code": code, "message": col.Err})
			if note, ok := replyread.PolicyRefusal(e); ok {
				// the safety filter's: said beside the error, which loses
				// its code in Anthropic's shape, for settle to ask the next
				// account and rest nobody (#3274), as keepRetry notes a
				// status refusal
				w.Header().Set(refusedHeader, note)
			}
		}
		// a request the vendor refused in its stream is answered as
		// refused, with its code (magpie-releases#18); anything else is
		// the vendor failing, with the status its words would have come
		// with: a minute limit in a 200 stream is a 429, not a 502
		resetsOn(w, col.ErrResets)
		told := col.ErrSaid
		if col.ErrVendor != "" && !fastjson.TopGet(told, "error").Get("code").Exists() {
			// the vendor's own code for a failure of no request's fault,
			// as the same reply relayed says it (#9421)
			told, _ = json.Marshal(map[string]any{"error": map[string]string{"code": col.ErrVendor}})
		}
		return writeVendorError(w, from, cmp.Or(col.ErrStatus, replyread.StreamStatus(said)), media.NameOnce(p, said), told), said
	}
	if col.Err == "" && !ended && saysItsEnd(p, actual, model) && r.Context().Err() == nil && endsAtProbeCap(actual, request.MaxTokens, spent) {
		// a short probe's reply that stopped at its own small limit with
		// no end said (endsAtProbeCap, plugins#827): ended at its length,
		// as the vendor should have said
		col.Add(ir.Event{Kind: ir.KStop, Stop: "length"})
		ended = true
	}
	if col.Err == "" && !ended && !chatVoid && saysItsEnd(p, actual, model) && r.Context().Err() == nil {
		// an Anthropic stream that just stopped — no stop_reason, no
		// message_stop — or a Responses one with no response.completed is
		// a reply cut short, not a finished one, as a streaming client is
		// told (streamTranslated): handed whole, a non-streaming client
		// ends its turn a few words in, as if done. A Gemini one is told
		// by its finishReason (geminiEnds, #1643)
		msg := p.Name + ": " + errEndedShort.Error()
		return writeError(w, from, 502, msg), msg
	}
	// a Chat reply that said nothing and never gave a finish_reason is
	// empty too, as streamTranslated has it (28b8244d4)
	if (empty || repliesCounted(actual) && uncounted(col.Result.Usage) || cutVoidAt(actual) && col.Result.Stop == "") && !ir.SaidAnything(col.Result.Parts) && answersNothing(col.Result.Stop) {
		msg := emptyReplyFailed(p.Name, col.Result.Usage)
		return writeError(w, from, 502, msg), msg
	}
	if cutVoidAt(actual) && codex.ReplyCheck(r.Context()) == nil &&
		cutVoid(col.Result.Stop, !ir.SaidAnything(col.Result.Parts), col.Result.Usage.Output, request.MaxTokens) {
		// at once, asked again nowhere: a void's budget is spent, and a
		// second ask at the same max_tokens would mostly spend it twice
		// over before the error (#2972, its review). One that named no
		// limit was cut by the API's own default: the model is asked for
		// more from now on (noteVoid), this request again by the routing
		if request.MaxTokens <= 0 {
			s.noteVoid(p, model, col.Result.Usage.Output)
		}
		msg := cutVoidFailed(p.Name, request.MaxTokens)
		return writeError(w, from, 502, msg), msg
	}
	if zen != nil {
		zen.end(col.Add)
	}
	res2 := col.Finish()
	u.Add(res2.Usage)
	u.Add(ir.Usage{Served: res2.Model})
	res2.Usage.Searches = max(res2.Usage.Searches, u.Searches)
	out := renderUsage(from, res2, request, u)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	w.Write(out)
	return 200, col.Err
}

package gateway

import (
	"bytes"
	"cmp"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// retryFields asks again without a field the upstream turned away by
// name: the reply limit filled in, a reasoning item without an id,
// additional_tools, the hour's cache marks, and sampling.
func (ty *translatedTry) retryFields() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	res := ty.res
	if tt.filledOutput && outputFieldRefused(res.StatusCode, ty.b) {
		// the model's own limit, filled in, turned away (a list or
		// models.dev saying more than the vendor takes): asked again
		// naming none, as the client did, and so from then on
		log.Printf("gateway: %s turned away max tokens %d for %s (%d); asked naming none from now on", tt.p.ID, tt.req.MaxTokens, model, res.StatusCode)
		s.markUnfit(tt.p.ID, outputFillRefused(model), tt.to)
		r := *tt.req
		r.MaxTokens, tt.req, tt.filledOutput = 0, &r, false
		return translatedAgain
	}
	if tt.to == provider.Responses && badRequest(res.StatusCode) && idlessReasoningRefusal.Match(failwords.Of(ty.b)) &&
		s.fits(tt.p.ID, idlessReasoningRefused(model), tt.to) && !bytes.Equal(withoutIDlessReasoning(ty.body), ty.body) {
		// a reasoning item without an id turned away (a DeepSeek
		// channel's 422, idless_reasoning.go): asked again without
		// one, and so from then on
		log.Printf("gateway: %s turned away reasoning without an id for %s (%d); sent none from now on", tt.p.ID, model, res.StatusCode)
		s.markUnfit(tt.p.ID, idlessReasoningRefused(model), tt.to)
		return translatedAgain
	}
	if tt.req.LoadedInPlace && refusesField(res.StatusCode, ty.b, additionalToolsItem) && fastjson.BodyHas(ty.body, `"`+additionalToolsItem+`"`) {
		// an upstream that turns the item away is asked again with the
		// loaded tools among the others, and not sent it again: the
		// prompt's prefix changes from here, as before #2660, and the
		// log says so rather than the cache seeming kept
		log.Printf("gateway: %s turned away additional_tools (%d); loaded tools go in tools from now on", tt.p.ID, res.StatusCode)
		s.markUnfit(tt.p.ID, additionalToolsItem, tt.to)
		r := *tt.req
		r.LoadedInPlace, tt.req = false, &r
		return translatedAgain
	}
	if tt.req.hourMarks && tt.to == provider.Anthropic && hourMarksRefusal(res.StatusCode, ty.b) {
		// an upstream that turns the hour's cache marks away (a relay
		// that knows no ttl) is asked again with Anthropic's default
		// five minutes, and so from then on
		log.Printf("gateway: %s turned away 1h cache marks for %s (%d); marked for 5m from now on", tt.p.ID, model, res.StatusCode)
		s.markUnfit(tt.p.ID, hourMarksRefused, tt.to)
		r := *tt.req
		r.hourMarks, tt.req = false, &r
		return translatedAgain
	}
	if tt.to == provider.Anthropic && res.StatusCode == http.StatusBadRequest &&
		wire.SamplingDeprecated.Match(ty.b) && (tt.req.Temp != nil || tt.req.TopP != nil) {
		// a Claude by a name samplingAsTaken can't read refuses the
		// sampling a Chat or Responses client sent (#1454): asked once
		// more without it, as a relayed request is
		r := *tt.req
		r.Temp, r.TopP = nil, nil
		tt.req = &r
		return translatedAgain
	}
	if ss := withReasoningSampling(tt.p, tt.to, ty.body, refusedSampling(res.StatusCode, ty.b, ty.body)); len(ss) > 0 {
		// a sampling parameter the model turns away by name (Copilot's
		// Auto pick, plugins#2053): asked again without it, and so
		// from then on for this model alone (samplingFields)
		log.Printf("gateway: %s turned away %s for %s (%d); sent without it from now on", tt.p.ID, strings.Join(ss, ", "), model, res.StatusCode)
		for _, f := range ss {
			s.markUnfit(tt.p.ID, samplingFieldRefused(f, model, samplingClass(tt.req.Effort)), tt.to)
		}
		return translatedAgain
	}
	return translatedOn
}

// retryThinking asks again with thinking as the model takes it: on at its
// least when off or none is refused, or at a Gemini level it has left.
func (ty *translatedTry) retryThinking() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	upModel, res := ty.upModel, ty.res
	if tt.to == provider.Anthropic && tt.req.ThinkOff && res.StatusCode == http.StatusBadRequest && refusesThinkingOff(ty.b) {
		// a vendor's model that always thinks (GLM-5.3, #699) refuses
		// the thinking off a client asked for (#1636): asked again
		// thinking at its least, as it was before, and so from then on
		s.markUnfit(tt.p.ID, offRefused(model), tt.to)
		tt.req = thinkingBackOn(tt.p, model, tt.req)
		return translatedAgain
	}
	if res.StatusCode == http.StatusBadRequest && thinkingNeededRefusal.Match(ty.b) && s.fits(tt.p.ID, thinkingNeeded(model), tt.to) {
		if _, off := withThinkingEnabled(ty.body); tt.to == provider.Anthropic && off || tt.to != provider.Anthropic && (tt.req.ThinkOff || tt.req.Effort == "" || offEffort(tt.req.Effort)) {
			// sent no thinking, or thinking off, which the upstream
			// takes the model only with (Claude Desktop's check, a
			// title): asked again thinking at its least, and so from
			// then on
			s.markThinkingNeeded(tt.p, tt.to, model, upModel)
			return translatedAgain
		}
	}
	if tt.req.GeminiCompat && res.StatusCode == http.StatusBadRequest {
		if l := wire.GeminiRefusedLevel(ty.b); l != "" {
			// a thinking level the model hasn't, turned away: Gemini's
			// fields were taken (not refusesThinkingConfig), and the
			// model is asked again at the nearest level it has left,
			// and so from then on. One turned away again, with no
			// other left, goes back as it came.
			if slices.Contains(tt.levelsRefused, l) {
				tt.reply, tt.failed = res, nil
				return translatedDone
			}
			tt.levelsRefused = append(tt.levelsRefused, l)
			s.markUnfit(tt.p.ID, levelRefused(model, l), tt.to)
			return translatedAgain
		}
	}
	return translatedOn
}

// retryShapes asks again in a shape the upstream takes: a user turn after
// a prefill, without Gemini's own fields, the history's tools declared,
// tool schemas folded or filled in, item ids it takes, and structured
// output as it takes it.
func (ty *translatedTry) retryShapes() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	res := ty.res
	if tt.req.endsWithAssistant() && refusesPrefill(res.StatusCode, ty.b) {
		// the model takes no prefill (#1447), remembered for it alone.
		// A conversation the client ended with the assistant's message
		// is asked again with a user turn after it; magpie's own
		// continuation of a cut reply isn't (streamTranslated)
		s.markUnfit(tt.p.ID, prefillRefused(model), tt.to)
		if tt.req.LastIsTurn && !tt.req.Resume {
			tt.req = tt.req.userLast()
			return translatedAgain
		}
	}
	if tt.req.GeminiCompat && fastjson.BodyHas(ty.body, `"extra_body"`) && refusesThinkingConfig(res.StatusCode, ty.b) {
		// Gemini's own fields turned away (a proxy that isn't in front
		// of Google after all, a backend behind a local router that
		// doesn't take google, or Google changing them): asked as
		// before, with reasoning_effort, and not sent them again for
		// this model
		s.markUnfit(tt.p.ID, wire.ThinkingConfigRefused(model), tt.to)
		if refusesGoogleFields(res.StatusCode, ty.b) {
			// no google field at all, the signatures in tool calls
			// neither (#7935): asked again without them too
			s.markUnfit(tt.p.ID, wire.GoogleFieldsRefused(model), tt.to)
		}
		return translatedAgain
	}
	if tt.to == provider.Chat && !tt.req.googleRefused && wire.GeminiCompat(tt.p.VendorHost(), model) && fastjson.BodyHas(ty.body, `"extra_content"`) && refusesGoogleFields(res.StatusCode, ty.b) {
		// the tool calls' extra_content.google turned away on a turn
		// that sent no thinking_config to learn it from (#7935):
		// asked again without, and not sent it again for this model
		s.markUnfit(tt.p.ID, wire.GoogleFieldsRefused(model), tt.to)
		return translatedAgain
	}
	if badRequest(res.StatusCode) && s.fits(tt.p.ID, historyToolsRefused, tt.to) {
		if _, names, toolless := withHistoryTools(tt.to, ty.body); len(names) > 0 && refusesHistoryTools(ty.b, names, toolless) {
			// a history call to a tool the request doesn't declare,
			// or calls with no tools, turned away (pi's and T3 Code's
			// tool_search): asked again with a stub declared for each
			// such tool, and so from then on
			s.markUnfit(tt.p.ID, historyToolsRefused, tt.to)
			return translatedAgain
		}
	}
	if badRequest(res.StatusCode) && rootUnionRefusal.Match(ty.b) && s.fits(tt.p.ID, rootUnionRefused(model), tt.to) {
		if _, changed := objectRootsReq(tt.req); changed {
			// a tool's parameters refused for a union at their root
			// (#1271): asked again with them folded to an object, and
			// so from then on
			s.markUnfit(tt.p.ID, rootUnionRefused(model), tt.to)
			return translatedAgain
		}
	}
	if badRequest(res.StatusCode) && requiredNullRefusal.Match(ty.b) && s.fits(tt.p.ID, requiredNullRefused, tt.to) {
		if _, changed := requiredFilledReq(tt.req); changed {
			// a tool's schema refused for a required that is null
			// (required_null.go): asked again with them filled, and so
			// from then on
			s.markUnfit(tt.p.ID, requiredNullRefused, tt.to)
			return translatedAgain
		}
	}
	if tt.to == provider.Responses && badRequest(res.StatusCode) && codex.ItemIDRefusal(ty.b) {
		// an input item's id or call_id turned away for its characters or
		// length by an unknown validator (a relay in front of OpenAI,
		// #5812): asked again with ids it takes, and so from then on —
		// the build above reads the refusal. With no id left to change,
		// the refusal is returned.
		if nb := plainItemIDs(codex.BoundCallIDs(ty.body)); !bytes.Equal(nb, ty.body) {
			s.markUnfit(tt.p.ID, codex.ItemIDsRefused(model), tt.to)
			return translatedAgain
		}
	}
	if tt.req.Format != nil && refusesFormat(res.StatusCode, ty.b) {
		if tt.to != provider.Anthropic && tt.req.Format.Type == "json_schema" {
			// a schema turned away by an upstream that takes any
			// JSON object (DeepSeek; Xiaomi MiMo's Token Plan,
			// #2126): asked again for an object, the schema in the
			// system prompt, and so from then on
			s.markUnfit(tt.p.ID, schemaRefused(model), tt.to)
			tt.req = tt.req.asObject()
			return translatedAgain
		}
		// structured output turned away by the model or the relay in
		// front of it (a schema Anthropic can't hold, an object
		// refused too): asked again with the format in the system
		// prompt, and so from then on
		s.markUnfit(tt.p.ID, formatRefused(model), tt.to)
		tt.req = tt.req.inSystem()
		return translatedAgain
	}
	return translatedOn
}

// retryEffort asks again at a reasoning effort the model takes: the
// nearest level it named, its lowest for reasoning off, one at all for a
// model that needs it, or without the effort magpie added.
func (ty *translatedTry) retryEffort() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	res := ty.res
	if !tt.effortClamped {
		if _, ok := s.effortClamp(tt.p, model, cmp.Or(tt.req.Effort, tt.req.OutputEffort), res.StatusCode, ty.b); ok {
			// a level the vendor doesn't take on the model, turned
			// away with the ones it does: asked again once at the
			// nearest of those (fitTaken, above), and so from then on
			tt.effortClamped = true
			return translatedAgain
		}
	}
	if offEffort(tt.req.Effort) && res.StatusCode == http.StatusBadRequest && (effortLevelsNamed.Match(ty.b) || tt.p.IsVertex() && wire.GeminiRefusedLevel(ty.b) != "") {
		// reasoning turned off, which the model refuses naming the
		// levels it takes (Command Code's `expected one of "low"|…`
		// for Claude Code's auto mode classifier, #394), or Vertex AI
		// refuses minimal for: asked again at its lowest, and so from
		// then on
		s.markUnfit(tt.p.ID, offRefused(model), tt.to)
		if tt.beforeOff != nil {
			// the none was #176's, for tools the upstream takes with no
			// reasoning on chat (#2670: a relay that names none and
			// refuses it): any other level is refused as the first
			// was, so the request isn't asked again at its lowest. The
			// tools refusal is the answer, which wrongEndpoint reads:
			// the provider has no other API to try, a group's next
			// member is asked (shapeRefused), and the agent is told the
			// Responses URL to set
			tt.req, ty.b = tt.beforeOff, tt.toolsRefusal
			tt.beforeOff = nil
			res.Body = io.NopCloser(bytes.NewReader(ty.b))
		} else {
			r := *tt.req
			r.Effort, tt.req = onEffort(tt.p, model), &r
			return translatedAgain
		}
	}
	if (tt.req.Effort == "" || offEffort(tt.req.Effort)) && tt.beforeOff == nil && res.StatusCode == http.StatusBadRequest && needsReasoning(tt.req.Effort, ty.b) {
		// no reasoning effort, or none, turned away by a model that
		// needs one (a Codex title on a model other than its own
		// asks none, cybercaius on Discord): asked again once at its
		// lowest, low where its levels aren't known
		if offEffort(tt.req.Effort) {
			s.markUnfit(tt.p.ID, offRefused(model), tt.to)
		}
		r := *tt.req
		r.Effort, tt.req = onEffort(tt.p, model), &r
		return translatedAgain
	}
	if tt.req.OwnEffort {
		if refused, value := ownEffortRefused(res.StatusCode, ty.b, tt.req.Effort); refused {
			// the effort magpie added for auto mode's classifier
			// (fitAutoModeClassifier) turned away: none, by a model
			// that reasons, is asked again at low; any other refusal,
			// the field's, without it, as before. Remembered either way
			r := *tt.req
			if value && offEffort(tt.req.Effort) {
				s.markUnfit(tt.p.ID, offRefused(model), tt.to)
				r.Effort = onEffort(tt.p, model)
			} else {
				s.markUnfit(tt.p.ID, ownEffortField(model), tt.to)
				r.Effort = ""
			}
			tt.req = &r
			return translatedAgain
		}
	}
	return translatedOn
}

// retryTools asks again with tools the upstream takes: calls without
// Gemini's signatures, a tool call left to the model, tools without
// reasoning on chat, and without Codex's image tool.
func (ty *translatedTry) retryTools() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	res := ty.res
	if res.StatusCode == http.StatusBadRequest && (wire.SignaturesReach(tt.p, tt.to, model) || tt.to == provider.Chat && signsOwn(tt.req, tt.p.ID)) && wire.SignatureRefused.Match(ty.b) {
		// a signature Google won't take (a client changed it, or
		// another provider gave it before magpie noted whose it was):
		// the calls waved through instead, for this request
		if r, had := withoutSignatures(tt.req); had {
			tt.req = r
			return translatedAgain
		}
	}
	if forcesTool(tt.req.ToolChoice) && res.StatusCode == http.StatusBadRequest && toolChoiceRefused.Match(ty.b) {
		// a model that can't be made to call a tool (#668): asked
		// again with the call left to it, and so from then on
		s.markUnfit(tt.p.ID, forcedRefused(model), tt.to)
		tt.req = unforced(tt.req)
		return translatedAgain
	}
	if tt.to == provider.Chat && res.StatusCode == http.StatusBadRequest && tt.req.Effort != "none" &&
		toolsWithoutEffort.Match(ty.b) && !s.servesElsewhere(tt.p, model, tt.to) && !tt.offAsked && !s.turnedAway(tt.p, model, "none", tt.to) {
		// tools with reasoning refused on chat, and no Responses API
		// to take them to: asked again without reasoning (#176). Once
		// none is known refused it isn't asked again (the loop would
		// take it up to the lowest level, refused the same): the
		// refusal goes on as one of the endpoint (#2670)
		tt.beforeOff, tt.toolsRefusal, tt.offAsked = tt.req, ty.b, true
		r := *tt.req
		r.Effort, tt.req = "none", &r
		return translatedAgain
	}
	if tt.withImage != nil {
		// not the image tool: offered again, and the next guess tried
		tt.req, tt.withImage = tt.withImage, nil
	} else if !tt.imageTried && mayDropImageTool(tt.p) && badRequest(res.StatusCode) && !wrongEndpoint(res.StatusCode, ty.b) && !copilot.Refusal(ty.b) {
		// a bare 400 over Codex's image tool, which a vendor's API
		// that can't take it gives (#949): asked again without it,
		// and not offered it again once that works
		if r, had := withoutImageToolReq(tt.req); had {
			tt.withImage, tt.req, tt.imageTried = tt.req, r, true
			return translatedAgain
		}
	}
	return translatedOn
}

// retryOptional asks again without what magpie added that the upstream
// turned away: Fast at its usual speed, the tier field, and the cache
// key.
func (ty *translatedTry) retryOptional() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	res := ty.res
	if tt.req.OwnTier && tt.req.Tier == "priority" && provider.FastOffered(tt.p, model) && tierValueRefused(res.StatusCode, ty.b) {
		// Fast on a model the user said serves it (#8107), turned away
		// by the upstream before any output: asked again once at the
		// usual speed, at the same effort, which the request's record
		// shows (sent without the tier it asked for). Not remembered:
		// the next request asks for Fast again, as the user said
		r := *tt.req
		r.Tier, tt.req = "", &r
		return translatedAgain
	}
	if tt.req.OwnTier && tt.req.Tier != "" && slices.Contains(refusedOptional(res.StatusCode, ty.b, ty.body), tierField) {
		// the field turned away: asked again without it, and not sent
		// it again. A value it doesn't offer reaches the client as the
		// upstream said it, as on a relayed request
		s.markUnfit(tt.p.ID, tierField, tt.to)
		r := *tt.req
		r.Tier, tt.req = "", &r
		return translatedAgain
	}
	// magpie's own key is what a refusal is about only when it says so:
	// another 400 is not asked again for it
	ownKeyKept := tt.ownKey != "" && tt.req.CacheKey == tt.ownKey && !refusesField(res.StatusCode, ty.b, cacheKeyField)
	if tt.req.CacheKey != "" && !ownKeyKept && badRequest(res.StatusCode) && !wrongEndpoint(res.StatusCode, ty.b) && !copilot.Refusal(ty.b) {
		// a vendor that turns away fields it doesn't know is asked again
		// without the cache key, and not sent it again once that works —
		// at once when its error names the key; not every error does
		if refusesField(res.StatusCode, ty.b, cacheKeyField) {
			s.markUnfit(tt.p.ID, cacheKeyField, tt.to)
		} else {
			tt.dropped = true
		}
		tt.ownKey = ""
		r := *tt.req
		r.CacheKey, tt.req = "", &r
		return translatedAgain
	}
	return translatedOn
}

// nextAPI moves the request to the next API the provider speaks when this
// one doesn't serve the model, or ends with the refusal as the answer.
func (ty *translatedTry) nextAPI() translatedEnd {
	s, model, tt := ty.s, ty.model, ty.tt
	res := ty.res
	tt.dropped = false
	// Responses is asked first there only for what it tells of the
	// cache, not because the model needs it: a model the vendor doesn't
	// serve on it (404) is asked on Chat, as before #1578
	cacheOnly := tt.to == provider.Responses && res.StatusCode == http.StatusNotFound && tt.p.ResponsesTellsCache()
	if cacheOnly || wrongEndpoint(res.StatusCode, ty.b) {
		s.markUnfit(tt.p.ID, model, tt.to)
	} else if s.noChannelElsewhere(tt.p, model, tt.to, res.StatusCode, ty.b) {
		s.markNoChannel(tt.p.ID, model, tt.to)
	} else {
		tt.reply, tt.failed = res, nil
		return translatedDone
	}
	s.markAPI(tt.p.ID, tt.to, res.StatusCode, ty.b)
	next := s.usable(tt.p, model)
	if len(next) == 0 {
		tt.reply, tt.failed = res, nil
		return translatedDone
	}
	tt.to, tt.beforeOff = next[0], nil
	return translatedOn
}

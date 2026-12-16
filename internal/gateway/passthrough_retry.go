package gateway

import (
	"bytes"
	"io"
	"net/http"
	"slices"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// send asks the provider, and asks again once for what magpie itself sent
// that it turned away: a signature, a thinking budget, a previous
// response, DeepSeek's own web tools.
func (t *passTurn) send() bool {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream, preDeepSeek, asSent := t.upstream, t.preDeepSeek, t.asSent
	t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header)
	if t.err != nil {
		return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
	}
	if t.res.StatusCode == http.StatusBadRequest && (proto == provider.Chat || proto == provider.Gemini) && (wire.SignaturesReach(p, proto, upstream) || proto == provider.Chat && fastjson.BodyHasBytes(t.body, wire.ThoughtSignatureField)) {
		// a signature Google won't take (wire.SignatureRefused), one given
		// before magpie noted whose it was: asked again once without
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		google := proto == provider.Chat && wire.GeminiCompat(p.VendorHost(), model) && refusesGoogleFields(t.res.StatusCode, b)
		if google {
			// the calls' extra_content.google, which magpie put there,
			// turned away by a backend that takes no google field
			// (#7935): asked again without, and so from then on
			s.markUnfit(p.ID, wire.GoogleFieldsRefused(model), proto)
		}
		if wire.SignatureRefused.Match(b) || google {
			bare := geminiBodySignatures(t.body, p.ID, false)
			if google {
				bare = wire.WithoutGoogleExtra(t.body)
			} else if proto == provider.Chat {
				bare = chatCallSignatures(t.body, wire.GeminiCompat(p.VendorHost(), upstream), p.ID, false)
			}
			if !bytes.Equal(bare, t.body) {
				t.body = bare
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
			}
		}
	}
	if t.res.StatusCode == http.StatusBadRequest && (proto == provider.Gemini || proto == provider.Chat) && (fastjson.BodyHas(t.body, "hinkingBudget") || fastjson.BodyHas(t.body, "hinking_budget")) {
		// Some model IDs omit the generation. Learn from a budget refusal.
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if budgetRefusal.Match(b) {
			if next := geminiBudgetAsLevel(p, proto, model, upstream, t.body, true); !bytes.Equal(next, t.body) {
				s.markUnfit(p.ID, budgetRefused(model), proto)
				t.body = next
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
			}
		}
	}
	if (t.delta || proto == provider.Responses && (prevHeld(t.r) || prevClientWhole(t.r))) && (badRequest(t.res.StatusCode) || t.res.StatusCode == http.StatusNotFound) {
		// one it no longer holds: the conversation whole; and one another
		// of its resources made (prevForeign): the whole, with the items
		// magpie brought back naming nothing — or, for a conversation the
		// client replayed whole itself, the ids it echoes taken out
		// (#6320). Asked again once, and only with a body that differs.
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		next := t.body
		switch {
		case proto == provider.Responses && prevForeign(t.res.StatusCode, b):
			next = prevElsewhere(t.r, p, asSent, true)
		case t.delta && prevRefused(t.res.StatusCode, b):
			next = t.sentWhole
			if t.remote == nil && prevRelay(p) {
				prevDeltaIgnored(p, "turned away a turn")
			}
		}
		if !bytes.Equal(next, t.body) {
			t.body = next
			if t.delta && t.remote != nil {
				t.remote.refused()
			}
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
		}
	}
	if a := prevAskOf(t.r.Context()); t.delta && t.remote == nil && t.res.StatusCode == http.StatusOK && a != nil && a.upstreamID != "" &&
		prevRelay(p) && fastjson.TopGet(t.body, "previous_response_id").String() == a.upstreamID && !prevEchoed(t.res, a.upstreamID) {
		// a relay that answered the new input alone without saying it
		// followed the response named: dropped, the conversation lost,
		// so it is asked again whole (prevRelay)
		t.res.Body.Close()
		prevDeltaIgnored(p, "answered a turn without naming the response it followed")
		t.body = t.sentWhole
		if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
			return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
		}
	}
	if proto == provider.Responses {
		route := ""
		if prevKeptBy(p) && !storeOff(t.body) {
			route = prevRoute(p)
		}
		noteAnswered(t.r, route, prevRoute(p))
	}
	if t.deepseekSwapped && t.res.StatusCode == http.StatusBadRequest {
		// DeepSeek turned away our deepseek_web_search / deepseek_read_url
		// swap: retry once with the original unswapped request and remember
		// it if that succeeds (search_deepseek.go)
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if websearch.DeepSeekRefusal(t.res.StatusCode, b) {
			t.deepseekSwapped = false
			t.body = preDeepSeek
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
			if t.res.StatusCode < 400 {
				s.markUnfit(p.ID, websearch.DeepSeekRefused(model), proto)
				if upstream != model {
					s.markUnfit(p.ID, websearch.DeepSeekRefused(upstream), proto)
				}
			}
		}
	}
	return false
}

// retryFormat asks again for structured output and for history calls the
// upstream turned away, in a shape it takes, and from then on.
func (t *passTurn) retryFormat() bool {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	// structured output turned away (Xiaomi MiMo's Token Plan takes no
	// json_schema, only text and json_object, #2126): a schema is asked
	// for as any JSON object with the schema in the system prompt, and if
	// that is turned away too the format is told there alone; each, once
	// it is taken, from then on. What the client asked for still reaches
	// the model, in words
	for _, object := range []bool{true, false} {
		if !badRequest(t.res.StatusCode) || bodyFormat(proto, t.body) == nil {
			break
		}
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if !refusesFormat(t.res.StatusCode, b) {
			break
		}
		nb, ok := formatInBody(proto, t.body, object)
		if !ok {
			continue
		}
		mark := formatRefused(model)
		if object {
			mark = schemaRefused(model)
		}
		t.body = nb
		if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
			return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
		}
		if t.res.StatusCode < 400 {
			s.markUnfit(p.ID, mark, proto)
		}
	}
	// a history call to a tool the request doesn't declare, or calls with
	// no tools, turned away (pi's and T3 Code's tool_search,
	// undeclared_tools.go): asked once more with a stub declared for each
	// such tool, and so from then on
	if badRequest(t.res.StatusCode) && s.fits(p.ID, historyToolsRefused, proto) {
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if nb, names, toolless := withHistoryTools(proto, t.body); len(names) > 0 && refusesHistoryTools(b, names, toolless) {
			t.body = nb
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
			if t.res.StatusCode < 400 {
				s.markUnfit(p.ID, historyToolsRefused, proto)
			}
		}
	}
	return false
}

// retryFields asks again without the fields the vendor turned away by
// name, and leaves them out from then on once that works.
func (t *passTurn) retryFields() bool {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	replay, dropImage := t.replay, t.dropImage
	// a vendor that turns away the fields it doesn't know (Mistral's
	// extra_forbidden for OpenCode's store, #393) is asked again without
	// the optional ones it named, and not sent them again once that works
	var refused []string
	for proto != provider.Anthropic && badRequest(t.res.StatusCode) {
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if t.searchAsSent && searchRefusal(t.res.StatusCode, b) {
			// a client's tool search turned away where it went as it came
			// (searchesAsSent): asked once more with it as a function, and
			// so from then on
			if nb, fn := searchAsFunctionIn(t.body, false); !bytes.Equal(nb, t.body) {
				t.searchAsSent, t.searchFn = false, fn
				refused = append(refused, clientSearchRefused)
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if t.searchInPlace && refusesField(t.res.StatusCode, b, additionalToolsItem) {
			// the tools a search found turned away in an additional_tools
			// item: asked once more with them in the tools, as before,
			// and so from then on; the prefix changes from here
			if nb, moved := loadedUp(t.body); moved {
				t.searchInPlace = false
				refused = append(refused, additionalToolsItem)
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if proto == provider.Responses && customToolRefusal.Match(failwords.Of(b)) && hasCustomTool(t.body) {
			// a custom tool turned away (DeepSeek's "Unsupported custom
			// tool: 'exec'", #2656): the request is translated on the same
			// API, its custom tools offered as functions (custom_tool.go),
			// and from then on
			t.res.Body.Close()
			s.markUnfit(p.ID, customToolRefused(model), proto)
			return t.answer(t.res.StatusCode, providerError(p, t.res.Status, b), false)
		}
		if proto == provider.Responses && !codex.InCompaction(t.r.Context()) && codex.InputKindWords.Match(b) && picture.HasOtherItem(t.body) {
			// an input item it has no type for turned away (a local
			// Qwen server's "Unsupported input item: agent_message",
			// picture/kinds.go): translated on the same API, and so from
			// then on. A compaction's summary ask has its own way on, the
			// conversation as text (codex.InputKindRefused)
			t.res.Body.Close()
			s.markUnfit(p.ID, picture.InputKindsRefused(model), proto)
			return t.answer(t.res.StatusCode, providerError(p, t.res.Status, b), false)
		}
		if t.gather == nil && refusesWhole(proto, t.body, b) {
			// a backend that only streams (stream_only.go): the request
			// is translated on the same API, which asks it streamed and
			// gives the client one body, and so from then on
			t.res.Body.Close()
			s.markUnfit(p.ID, streamOnlyRefused(model), proto)
			return t.answer(t.res.StatusCode, providerError(p, t.res.Status, b), false)
		}
		fs := refusedOptional(t.res.StatusCode, b, t.body)
		// and a sampling parameter the model turned away by name (Copilot's
		// Auto pick, plugins#2053), remembered for the model alone
		ss := withReasoningSampling(p, proto, t.body, refusedSampling(t.res.StatusCode, b, t.body))
		fs = append(fs, ss...)
		// and an earlier turn's thinking sent back inside messages, which
		// DeepSeek and Kimi want and a stricter vendor turns away (#494)
		var ms []string
		if proto == provider.Chat {
			ms = refusedInMessages(t.res.StatusCode, b, t.body)
		}
		if len(fs) == 0 && len(ms) == 0 && !t.turnAfter && refusesPrefill(t.res.StatusCode, b) {
			// the model takes no prefill (#1447: Volcengine's Agent Plan
			// for Codex's resumed reply): the conversation is asked once
			// more with a user turn after the assistant's message, and so
			// from then on
			if nb, ok := userLastBody(proto == provider.Chat, t.body); ok {
				t.turnAfter = true
				refused = append(refused, prefillRefused(model))
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && rootUnionRefusal.Match(b) {
			// a tool's parameters refused for a union at their root
			// (#1271): asked once more with them folded to an object
			if nb, changed := objectRootsBody(proto, t.body); changed {
				refused = append(refused, rootUnionRefused(model))
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && requiredNullRefusal.Match(b) {
			// a tool's schema refused for a required that is null
			// (required_null.go): asked once more with them filled
			if nb := toolsRequiredFilled(t.body); !bytes.Equal(nb, t.body) {
				refused = append(refused, requiredNullRefused)
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && toolStrictRefusal.Match(b) {
			// a tool's strict refused, OpenCode's "strict": false (#1980):
			// asked once more without it, and not sent it again
			if nb, changed := withoutToolStrict(proto, t.body); changed {
				refused = append(refused, toolStrictRefused)
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses {
			// a member of Codex's passthrough metadata the backend doesn't
			// know yet (passthrough_refused.go): asked once more without
			// it, and not sent it again
			if f, ok := refusedPassthrough(b); ok && s.fits(p.ID, passthroughRefused(f), proto) {
				if nb, had := withoutPassthrough(t.body, f); had {
					refused = append(refused, passthroughRefused(f))
					t.body = nb
					if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
						return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
					}
					continue
				}
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && !replay && refusesReasoningText(t.res.StatusCode, b, t.body) {
			// and reasoning with its text in it, which a relay in front
			// of OpenAI turns away as OpenAI does ("Invalid
			// 'input[n].content': array too long", #1411): asked once
			// more without it, and not sent it again
			if nb := codex.WithoutReasoningText(t.body); !bytes.Equal(nb, t.body) {
				refused = append(refused, codex.ReasoningTextRefused(model))
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && refusesInput(t.res.StatusCode, b) {
			// and reasoning with nothing sealed in it, which a relay in
			// front of OpenAI turns away as OpenAI does, naming only the
			// input (#1044): asked once more without it. A DeepSeek
			// model wants its reasoning back (#388), so it goes to every
			// other upstream until one refuses it, and is never asked
			// without it: that refusal is over something else, and the
			// mark would leave its reasoning out of every later request
			// (#1104).
			if nb := codex.WithoutBareReasoning(t.body); !replay && !bytes.Equal(nb, t.body) {
				refused = append(refused, codex.BareReasoningRefused(model))
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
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
			if nb := withoutIDlessReasoning(t.body); !bytes.Equal(nb, t.body) {
				refused = append(refused, idlessReasoningRefused(model))
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && refusesCitationOffsets(t.res.StatusCode, b) {
			// and a citation without the offsets OpenAI's schema wants,
			// which the ChatGPT backend and the relays in front of it
			// turn the whole replay away over ("Missing required
			// parameter: 'input[n].content[m].annotations[k].start_index'",
			// #4921): asked once more without it, and not sent one again
			if nb := withoutOffsetlessCitations(t.body); !bytes.Equal(nb, t.body) {
				refused = append(refused, codex.CitationOffsetRefused(model))
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
				continue
			}
		}
		if len(fs) == 0 && len(ms) == 0 && proto == provider.Responses && codex.ItemIDRefusal(b) {
			// and an input item's id with a character OpenAI's don't
			// have, which a relay in front of OpenAI turns away as it
			// does (echo_ts): asked once more with ids it takes, and so
			// from then on
			if nb := plainItemIDs(codex.BoundCallIDs(t.body)); !bytes.Equal(nb, t.body) {
				refused = append(refused, codex.ItemIDsRefused(model))
				t.body = nb
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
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
			nb, had := withoutImageTool(t.body)
			if !had {
				break
			}
			refused = append(refused, imageToolRefused)
			t.body = nb
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
			continue
		}
		for _, f := range fs {
			if slices.Contains(ss, f) {
				f = samplingFieldRefused(f, model, samplingClass(bodyEffort(proto, t.body)))
			}
			refused = append(refused, f)
		}
		t.body = withoutFields(t.body, fs...)
		for _, f := range ms {
			refused = append(refused, messageField(f))
		}
		t.body = wire.WithoutMessageReasoning(t.body, ms)
		if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
			return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
		}
	}
	if t.res.StatusCode < 400 {
		for _, f := range refused {
			s.markUnfit(p.ID, f, proto)
		}
	}
	return false
}

// retryEffort asks again at a reasoning level the model takes, when it
// turned away the one sent.
func (t *passTurn) retryEffort() bool {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream := t.upstream
	offRetried := false
	if e := bodyEffort(proto, t.body); t.res.StatusCode == http.StatusBadRequest && (e == "none" || e == "minimal" || proto == provider.Chat && hasReasoningDisabled(t.body)) {
		// A model can refuse reasoning turned off. If it names its levels,
		// or Gemini the level it hasn't, try its lowest, and from then on;
		// if OpenRouter requires reasoning, leave the level to it.
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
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
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(withBodyEffort(proto, t.body, onEffort(p, model))), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
		} else if proto == provider.Chat && mandatoryReasoning.Match(b) {
			if nb, ok := withoutReasoningOff(t.body); ok {
				offRetried = true
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(nb), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
			}
		}
	}
	if e := bodyEffort(proto, t.body); t.res.StatusCode == http.StatusBadRequest && e != "" && !offEffort(e) {
		// a level the vendor doesn't take on the model, turned away with
		// the ones it does (effort_clamp.go): asked again once at the
		// nearest of those, and so from then on
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if to, ok := s.effortClamp(p, model, e, t.res.StatusCode, b); ok {
			if nb := withBodyEffort(proto, t.body, to); !bytes.Equal(nb, t.body) {
				t.body = nb
				if at, _ := t.r.Context().Value(wire.SentAtKey{}).(*wire.SentAt); at != nil {
					at.Effort, at.Set = to, true
				}
				if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(t.body), t.r.Header); t.err != nil {
					return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
				}
			}
		}
	}
	if e := bodyEffort(proto, t.body); t.res.StatusCode == http.StatusBadRequest && proto != provider.Anthropic && !offRetried && (e == "" || offEffort(e)) {
		// no reasoning effort, or none, turned away by a model that needs
		// one (a Codex title on a model other than its own asks none,
		// cybercaius on Discord): asked again once at its lowest, low
		// where its levels aren't known. Only that refusal: any other 400
		// goes back as it came
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if needsReasoning(e, b) {
			if offEffort(e) {
				s.markUnfit(p.ID, offRefused(model), proto)
			}
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(withModelEffort(proto, t.body, model, onEffort(p, model), p.Efforts(model))), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
		}
	}
	if proto == provider.Chat && t.res.StatusCode == http.StatusBadRequest && bodyEffort(proto, t.body) != "none" {
		// tools with reasoning refused on chat, and no Responses API to
		// take them to: asked again without reasoning (#176)
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		if toolsWithoutEffort.Match(b) && !s.servesElsewhere(p, model, proto) && !s.turnedAway(p, model, "none", proto) {
			off, err := s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(withBodyEffort(proto, t.body, "none")), t.r.Header)
			if err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, err.Error())), err.Error(), true)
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
				heardReply(t.r.Context(), p, t.res)
			} else {
				t.res = off
			}
		}
	}
	if proto == provider.Anthropic && t.res.StatusCode == http.StatusBadRequest {
		// a model that always thinks refuses thinking turned off: asked
		// again with it left to the model, and so from then on
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		t.res.Body.Close()
		t.res.Body = io.NopCloser(bytes.NewReader(b))
		// Sonnet 5.5 by a name thinkingOffAsTaken doesn't know asks for
		// between_tools in place of disabled (#1454)
		if nb, ok := withBetweenTools(t.body); ok && wire.AsksBetweenTools.Match(b) {
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(nb), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
		} else if nb, ok := wire.WithoutThinkingOff(t.body); ok && refusesThinkingOff(b) {
			s.markUnfit(p.ID, offRefused(model), proto)
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(nb), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
		} else if nb, ok := withThinkingEnabled(t.body); ok && thinkingNeededRefusal.Match(b) {
			// thinking left out or off, turned away by an upstream that
			// takes the model only thinking (Claude Desktop's check, a
			// title): asked again thinking at the least budget, and so
			// from then on
			s.markThinkingNeeded(p, proto, model, upstream)
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(nb), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
		} else if nb, ok := withoutSampling(t.body); ok && wire.SamplingDeprecated.Match(b) {
			// a Claude by a name samplingAsTaken doesn't know refusing
			// temperature, top_p or top_k (#1454)
			if t.res, t.err = s.forward(t.r.Context(), p, proto, model, t.path, p.Prepare(nb), t.r.Header); t.err != nil {
				return t.answer(writeError(t.w, proto, 502, media.NameOnce(p, t.err.Error())), t.err.Error(), true)
			}
		}
	}
	return false
}

package gateway

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// estimatedMoved are the built-ins that estimated a count, as their
// plugins do, moved or beside the built-in (kiro-plugin); Command Code's
// whatever its plan, as the plugin alone knows a Go key.
var estimatedMoved = []string{"cursor", "grok", "devin", "kiro", "qoder", "zed", "factory", "zcode", provider.CommandCodePlanID}

// decisionModelRefused is what a conversation or a token count asked of
// a decision model is told: it answers System One's questions alone.
func decisionModelRefused(model string) string {
	return fmt.Sprintf("%s only decides a routing group's model and effort; it holds no conversation", model)
}

// decisionGroupRefused is decisionModelRefused for a group of them.
func decisionGroupRefused(g provider.Group) string {
	return fmt.Sprintf("the routing group %s holds decision models: it only decides a routing group's model and effort, asked at /v1/systemone; it holds no conversation", g.Name)
}

// countTokens answers Anthropic's count_tokens: through the provider when
// it implements counting, else a rough estimate. A failed connection or
// limited key yields to the next key; other failures reach the client.
func (s *Server) countTokens(w http.ResponseWriter, r *http.Request) {
	body, ok := s.requestBody(w, r, provider.Anthropic)
	if !ok {
		return
	}
	// counted as the HEIC photos in it will be sent (picture/heic.go), their
	// base64 read as it will be sent (picture/base64.go)
	body = picture.HEICAsJPEG(provider.Anthropic, picture.StdBase64Body(provider.Anthropic, body))
	body = picture.BrokenAsText(provider.Anthropic, body)
	var err error
	var model string
	body, model, err = requestModel(body)
	if err != nil {
		writeError(w, provider.Anthropic, 400, err.Error())
		return
	}
	r = claudeBodySession(r, provider.Anthropic, body)
	r = withClone(r, provider.Anthropic, body)
	// counted as it will be sent: its tool exchange mended where it
	// doesn't pair (tool_blocks_paired.go), without a call naming no
	// function (nameless_calls.go)
	body = toolBlocksPaired(namelessBlocksOut(ownCardsOut(body)))
	named := unprefixed(model)
	stood := false // put on another model, as serve says it moved it
	if m := s.t3ThreadTo(r, model); m != "" {
		model = m // T3 Code's side call, on its thread's model
		stood = true
	}
	model, _ = askedAt(model) // counted as the model, whatever its effort
	id := unprefixed(model)
	if own, ok := ownFirst(r, agentOf(r), id); ok {
		id = own // counted where serve sends it
	} else if sid, ok := provider.AutoStandInFor(agentOf(r), id); ok {
		id = sid
	}
	pick := desktopSubagentPick(r, agentOf(r), named, id, body)
	if pick.Moved() {
		id = pick.To
		stood = true
	}
	p, model, ok := provider.Resolve(id)
	if !ok && provider.RelistForMissing(r.Context(), id) {
		// a plugin's list that left it out is read again, as serve reads it
		p, model, ok = provider.Resolve(id)
	}
	if !ok {
		// a claude-* id no list has is the Claude subscription's, as serve
		// takes it (provider.ClaudeUnlisted)
		p, model, ok = provider.ClaudeUnlisted(id)
	}
	// a gateway key held to some models (#882) counts no tokens on one it
	// may not use, as it would be refused serving it
	askedName := named
	if stood {
		askedName = id
	}
	if countHeld(w, r, provider.Anthropic, id, askedName) {
		return
	}
	// a routing group held to some accounts counts on one of them, or
	// the local estimate says the count, as for a key's (countOn)
	r = heldByGroupAt(r, id)
	// nor on one the user disabled (#1867), or left unticked unless the
	// user set it for the request (serve's moved)
	if countOff(w, r, provider.Anthropic, id, stood) {
		return
	}
	// nor on a decision model or a group of them, which hold no
	// conversation: refused as the request itself would be, not sent to
	// the vendor's count_tokens (coeo91 on Discord: OpenRouter refuses a
	// decisions model anywhere but its decisions endpoint)
	if ok && p.OnlyDecides(model) {
		writeError(w, provider.Anthropic, 400, decisionModelRefused(named))
		return
	}
	if g, _, isGroup := provider.FindGroup(id); !ok && isGroup && g.Decides() {
		writeError(w, provider.Anthropic, 400, decisionGroupRefused(g))
		return
	}
	// Count the same masked prompt that generation sends to the vendor,
	// and the one as written where generation sends that, masked only
	// then (#3973)
	if _, ms, isGroup := provider.FindGroup(id); !ok || !unredactedRoute(p, model, isGroup, ms) {
		if fp, before := maskedBefore(r); before {
			// masked by the magpie that passed it on (serve)
			r = withMaskedAs(r, fp)
		} else {
			rw, b, done, hits, err := redactedHits(maskedFor(r.Context(), p, model, isGroup, ms), w, body)
			if err != nil {
				writeError(w, provider.Anthropic, maskStatus(err), err.Error())
				return
			}
			// counted where generation goes: the model set for a request
			// masking would change, as written (maskRouteFor)
			if to := maskRouteFor(agentTurn(r), hits); to != "" {
				p, model, ok = provider.Resolve(to)
			} else {
				w, body = rw, b
				r = withMaskedAs(r, ownMaskedAs(r.Context()))
				defer done()
			}
		}
	}
	if level := desktopSubagentEffort(r, agentOf(r), body, pick); level != "" && ok && !provider.Reasonless(p.ID, model) {
		body = withFixedEffort(provider.Anthropic, body, fitLevel(level, p.Efforts(model)))
	}
	s.countOn(w, r, p, model, ok, body)
}

// countOn counts body's tokens for model on p, resolved when ok.
func (s *Server) countOn(w http.ResponseWriter, r *http.Request, p provider.Provider, model string, ok bool, body []byte) {
	// the headers the user gave the model, on its count as on its turns
	r = r.WithContext(provider.WithModel(r.Context(), p.ID, model))
	// the model's own system prompt is counted as it is sent
	if ok {
		body = withModelSystem(r, p, model, provider.Anthropic, body)
	}
	// Claude Subscription generations run through the Claude Code binary. Its
	// OAuth token must not take a direct HTTP side path just for token counting.
	if ok && p.Account != nil && (p.Account.Agent == "claude" || p.Account.Agent == "cursor" || p.Account.Agent == "grok" || p.Account.Agent == "devin" || p.Account.Agent == "kiro" || p.Account.Agent == "qoder" || p.Account.Agent == provider.QoderCNID || p.Account.Agent == "zed" || p.Account.Agent == "factory" || p.Account.Agent == "gemini" || p.Account.Agent == "antigravity" ||
		// ZCode itself never counts, and zcode.z.ai answers count_tokens
		// with an error every time: one more request its firewall weighs
		p.Account.Agent == "zcode") ||
		ok && p.IsPlugin() && (slices.Contains(estimatedMoved, p.ID) || slices.Contains(estimatedMoved, p.PluginProvider())) {
		req, err := parseAnthropic(body)
		if err != nil {
			writeError(w, provider.Anthropic, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"input_tokens": estimate(req)})
		return
	}
	var counts []candidate
	if ok {
		// Keep the provider's key order and cooldowns, but never count a
		// fallback model: it may use a different tokenizer.
		p = p.Alone()
		for _, c := range s.candidates(p, model, provider.Anthropic) {
			// A relay's OpenAI-only key can't count Anthropic tokens;
			// Vertex AI counts Claude's at the project (Base)
			if c.p.Base(provider.Anthropic) != "" && slices.Contains(s.usable(c.p, model), provider.Anthropic) {
				counts = append(counts, c)
			}
		}
		// the accounts or keys the calling key may not use are left out of
		// the counts too (#905): counted on one it may, and where it may
		// use none, the local estimate below says the count
		if who, held := accountHolds(r); held {
			counts = slices.DeleteFunc(counts, func(c candidate) bool { return !accountAllowed(who, c) })
		}
		// a count doesn't wait for room in a MaxRPM's minute: one with
		// none now is left out, and where none has room the estimate
		// below says the count (rpm.go)
		counts = slices.DeleteFunc(counts, func(c candidate) bool { return !s.rpms.free(c.who(), c.p.RPMLimit()) })
		// of those resting, only the one back soonest (#1799)
		counts = probeOne(counts)
		// a conversation that stays strictly where it is is counted
		// there, or by the estimate: Claude Code counts its memory files
		// again right after a compact, under the session's id, and a key
		// it never uses for the session was sent them (galaxy_huage on X)
		if p.Affinity == provider.AffinityStrict {
			counts = s.strictCounts(p.ID+"/"+model, r.Header, body, counts)
		}
	}
	// the names in force, read at most once however many candidates are
	// counted, and not at all where there are none
	wires := sync.OnceValue(func() map[string]string { return settings.Shared().Wires() })
	for i, c := range counts {
		// xAI's own API checks the tools and messages counted as it
		// checks a turn's (xai_body.go, #3392)
		counted := xaiBody(c.p, provider.Anthropic, fastjson.WithModel(body, provider.UpstreamNameAsIn(wires(), c.p.ID, model, c.p.SentIDAt(model, sentEffortIf(c.p, model, provider.Anthropic, body)))))
		// its calls' ids as the turn's go (call_id_marks.go, search_deepseek.go)
		counted = ownCallIDsOut(c.p, provider.Anthropic, counted)
		counted = deepseekReplayedCardsOut(c.p, provider.Anthropic, counted)
		// asked in Messages as it came, with the agent's own Accept
		// (accept_as_sent.go, #8954)
		res, err := s.forward(withAgentAccept(r.Context()), c.p, provider.Anthropic, model, "/v1/messages/count_tokens", counted, r.Header)
		if tooMany := (*errRPM)(nil); errors.As(err, &tooMany) {
			break // its minute filled since: nobody rests, the estimate answers
		}
		if err != nil {
			if r.Context().Err() == nil {
				s.restAfter(c, http.StatusBadGateway, nil, []byte(err.Error()))
				if i+1 < len(counts) {
					continue
				}
			}
			writeError(w, provider.Anthropic, 502, media.NameOnce(c.p, err.Error()))
			return
		}
		if res.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			if unsupportedCount(res.StatusCode, b) {
				break
			}
			if res.StatusCode == http.StatusTooManyRequests {
				s.restAfter(c, res.StatusCode, res.Header, b)
				if i+1 < len(counts) {
					continue
				}
			}
			keepRetryOut(w.Header(), res.Header, b)
			passReplyHeaders(w.Header(), c.p, res)
			writeError(w, provider.Anthropic, res.StatusCode, explained(c.p, model, res, b))
			return
		}
		defer res.Body.Close()
		passReplyHeaders(w.Header(), c.p, res)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
		return
	}
	req, err := parseAnthropic(body)
	if err != nil {
		writeError(w, provider.Anthropic, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"input_tokens": estimate(req)})
}

// Match the counting operation or the endpoint itself, not an unsupported
// image, model, API key or tool parameter mentioned in the same error.
var unsupportedCountWords = lazyre.New(`(?i)` +
	`^(unsupported|unimplemented|not (supported|implemented))$|` +
	`\b(count_tokens|counttokens|token counting|counting tokens) ((is )?not (supported|implemented)|is (unsupported|unimplemented))\b|` +
	`\b(unsupported|unimplemented|does not support|doesn't support) (count_tokens|counttokens|token counting|counting tokens)\b|` +
	`^(this |the )?(unsupported|unimplemented) (endpoint|api|method|operation)(:|$)|` +
	`^(this |the )?(endpoint|api|method|operation) ((is )?not (supported|implemented)|is (unsupported|unimplemented))\b|` +
	`(不支持|未实现)\s*(count_tokens|counttokens|token\s*计数|令牌计数)\s*(接口|功能)?\s*($|[，。,:：;；])|` +
	`(count_tokens|counttokens|token\s*计数|令牌计数)\s*(接口|功能)?\s*(暂|尚)?(不支持|未实现)\s*($|[，。,:：;；])|` +
	`^(该|此|本)?(端点|接口)\s*(暂|尚)?(不支持|未实现)\s*($|[，。,:：;；])`)

// unsupportedCount recognizes a missing optional endpoint. This says
// nothing about support for /messages itself.
func unsupportedCount(status int, body []byte) bool {
	switch status {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	case http.StatusBadRequest:
		return unsupportedCountWords.MatchString(strings.Trim(provider.APIError(body, ""), ": \t\r\n.。"))
	}
	return false
}

// estimate is a token count from sizes, for clients that ask before sending.
func estimate(req *Request) int {
	n := len(req.System)
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			n += len(p.Text) + len(p.Args) + len(p.Name)
		}
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description) + len(t.Schema)
	}
	return n / 4
}

// countsTokens is a path that only counts a request's tokens (Anthropic's
// count_tokens): no reply is asked, so a provider's extra body fields, for
// asking one, aren't sent there.
func countsTokens(path string) bool {
	return strings.Contains(path, "count_tokens")
}

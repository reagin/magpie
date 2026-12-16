package gateway

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// handle is the request path of one client API.
func (s *Server) handle(from provider.Protocol) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, ok := s.requestBody(w, r, from)
		if !ok {
			return
		}
		// the request as the agent sent it, for a plugin that wants it so
		// (plugin_as_sent.go), before anything below changes it
		asSent := keepAsSent(from, body)
		var err error
		var model string
		body, model, err = requestModel(body)
		if err != nil {
			writeError(w, from, 400, err.Error())
			return
		}
		noteAsked(r.Context(), model)
		// service_tier "fast", Codex's older word for its Fast, in the
		// word Codex sends it in (fastTier, Archivemylife on X)
		if from == provider.Responses || from == provider.Chat {
			body = fastTier(body)
		}
		// Qoder 1.1.82 and later name no session: the one of its own
		// session files the request holds the prompts of (qoder_session.go)
		r = qoderSession(r, from, body)
		// Claude Code's session as its body names it, in metadata.user_id,
		// when no header does (claude_user_session.go)
		r = claudeBodySession(r, from, body)
		// an agent in Claude Code's headers is named as itself
		// (claude_clones.go)
		r = withClone(r, from, body)
		// a Claude Code Message Thread magpie keeps no history for: sent
		// again whole, without it (message_threads.go, #2480)
		if from == provider.Anthropic && namesThread(body) {
			refuseThread(w)
			return
		}
		// a thread Codex started on magpie, on one of Codex's own models
		// magpie serves nothing for: on Codex's own sign-in, as the
		// ChatGPT backend's route sends it (codexOwnOffMagpie)
		if from == provider.Responses {
			if r2, why := codexOwnOffMagpie(r, body, model); r2 != nil {
				s.codexBackend(w, r2)
				return
			} else if why != "" {
				writeError(w, from, 404, why)
				return
			}
		}
		// Codex with magpie as its provider: spawn_agent names every
		// model a subagent may be put on, not only Codex's first five
		// (Gearclickist on Discord), Codex run by an app under the app's
		// own name too (LobeHub's app-server, @m0eaki on X)
		if from == provider.Responses && codexRuns(r) {
			body = spawnAgentModels(r, body, model, false)
		}
		// the service tier set for Codex, in place of the one it asked
		// (codexTiered)
		if from == provider.Responses && (fromCodex(r.Header) || agentOf(r) == "codex") {
			body = codexTiered(r, body, model)
		}
		// the service tier the gateway key is set to, over the client's
		// ask and the Codex setting (keyTiered)
		if from == provider.Responses || from == provider.Chat {
			body = keyTiered(r, body, model)
		}
		if from == provider.Chat {
			body = wire.ThinkingEffort(body)
			// OpenCode 1's promptCacheKey (#5468)
			body = wire.CacheKeyCamel(body)
			// a tool Pi adds during a conversation, in a message of its
			// own: in the request's tools for every route, the relay's
			// and every check that reads them (#2322)
			body = liftMessageTools(body)
			// a tool in MCP's, Anthropic's or Responses' shape, which
			// no Chat API takes, in the Chat shape for every route (#2622)
			body = wire.ShapeChatTools(body)
		}
		// Claude Code's headers, for a test asked as Claude Code to ask
		// with (provider.TestAs), whatever serves this model: a
		// subscription's, a Chat provider's or a translated one's request
		// never takes them on, and Claude Code may never be on a relay's
		// Messages model before the test is asked (neiko on Discord)
		if from == provider.Anthropic && claudeCodeAsks(r) {
			seen := http.Header{}
			for k, vs := range r.Header {
				if claudeCodeHeader(k) {
					seen[k] = vs
				}
			}
			// Claude Code's own, from another magpie too
			seen.Set("User-Agent", agentUA(r.Context(), r.Header))
			provider.SawClient(provider.ClientClaudeCode, seen)
		}
		// Codex with magpie as its provider asks for a thread's title
		// here (#743)
		if from == provider.Responses {
			// on the conversation's model, not the one the app chose
			// for it (codexSideTo)
			session := func() string { return s.codexSideSession(r, body) }
			if to := codexTitlesTo(r.Header, body, true, session); to != "" {
				s.codexTitle(w, r, body, to)
				return
			}
			if to := codexDescriptionsTo(r.Header, body, true, session); to != "" {
				s.codexDescription(w, r, body, to)
				return
			}
			if to := codexSummariesTo(r.Header, body, true, session); to != "" {
				s.codexSummary(w, r, body, to)
				return
			}
			if to := codexCommitsTo(r.Header, body, true, session); to != "" {
				s.codexCommit(w, r, body, to)
				return
			}
			if to := codexPredictionsTo(r.Header, body, true, session); to != "" {
				s.codexPrediction(w, r, body, to)
				return
			}
			// Codex compacts remotely, a compaction_trigger here, on a
			// provider table named "OpenAI" (CC Switch's relay tables,
			// which magpie points here, #1301): the summary is magpie's to
			// make, as on CodexPath, and magpie's summaries go back as text;
			// a provider set to compact natively is asked Codex's own (#1099)
			if fastjson.BodyHas(body, `"compaction`) {
				var compact bool
				if body, compact = codexInputAs(body, true, s.nativeCompactionFor(modelOf(body))); compact {
					s.codexCompact(w, r, body)
					return
				}
			}
		}
		// kept from here: a title, a compaction or another ask magpie
		// answers above isn't the agent's request
		s.serveAgent(w, withAsSent(r, asSent), from, body)
	}
}

// gemini serves /v1beta/models/{model}:{method}. The Gemini API keeps the
// model and the streaming choice in the URL; they move into the body so
// serve sees one shape.
func (s *Server) gemini(w http.ResponseWriter, r *http.Request) {
	call := r.PathValue("call")
	i := strings.LastIndex(call, ":") // model ids may hold a colon (ollama tags), methods never do
	if i < 0 {
		writeError(w, provider.Gemini, 404, "expected /v1beta/models/{model}:generateContent")
		return
	}
	model, method := call[:i], call[i+1:]
	body, ok := s.requestBody(w, r, provider.Gemini)
	if !ok {
		return
	}
	// one spelling, for what reads the body after — the images a model
	// that can't see is shown in words of (picture/picture.go) too (#934)
	body = wire.GeminiCamel(body)
	var err error
	if err := decodeRequest(body, &struct{}{}); err != nil {
		writeError(w, provider.Gemini, 400, err.Error())
		return
	}
	model, err = validateModel(model)
	if err != nil {
		writeError(w, provider.Gemini, 400, err.Error())
		return
	}
	noteAsked(r.Context(), model)
	var stream bool
	switch method {
	case "generateContent":
	case "streamGenerateContent":
		stream = true
	case "countTokens":
		// a gateway key held to some models (#882) counts no tokens on one
		// it may not use, as it would be refused serving it
		if countHeld(w, r, provider.Gemini, model, model) {
			return
		}
		if countOff(w, r, provider.Gemini, model, false) { // nor a disabled or unticked one (#1867)
			return
		}
		s.geminiCount(w, model, body)
		return
	default:
		writeError(w, provider.Gemini, 404, "unknown method "+method)
		return
	}
	s.serveAgent(w, r, provider.Gemini, fastjson.WithFields(body, map[string]any{"model": model, "stream": stream}))
}

// geminiCount unwraps generateContentRequest, if present, and estimates the
// original prompt locally; nothing is sent upstream or needs masking.
func (s *Server) geminiCount(w http.ResponseWriter, model string, body []byte) {
	var wrap struct {
		Inner json.RawMessage `json:"generateContentRequest"`
	}
	if fastjson.Decode(body, &wrap) == nil && len(wrap.Inner) > 0 {
		body = wrap.Inner
	}
	req, err := parseGemini(body)
	if err != nil {
		writeError(w, provider.Gemini, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"totalTokens": estimate(req)})
}

func (s *Server) geminiModels(w http.ResponseWriter, r *http.Request) {
	models := []map[string]any{}
	for _, e := range catalogFor(r) {
		// its description what its name doesn't say (#8645), not the
		// name again
		models = append(models, wire.GeminiModel(e.ID, e.Name, provider.ViaNote(e, e.Name)))
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

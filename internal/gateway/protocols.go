package gateway

import (
	"fmt"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// shownTo tells whether a client speaking from is shown anything of a
// card event: a search, a page read, the advisor, an image each have a
// place in some protocols only, and the others' encoders pass them by.
// TestShownToIsWhatEncodersDraw holds it to the encoders.
func shownTo(from provider.Protocol, ev ir.Event) bool {
	switch ev.Kind {
	case ir.KSearch:
		return from != provider.Chat
	case ir.KFetch, ir.KAdvice:
		return from != provider.Chat && from != provider.Responses && from != provider.Gemini
	case ir.KImage:
		return from == provider.Gemini
	}
	return true
}

func pathOf(proto provider.Protocol) string {
	switch proto {
	case provider.Chat:
		return "/chat/completions"
	case provider.Responses:
		return "/responses"
	case provider.CodeAssist:
		return "/v1internal:streamGenerateContent?alt=sse"
	case provider.Gemini:
		// Factory's generateContent; a Gemini API's and Vertex AI's paths
		// name the model (upstreamPath)
		return "/generate"
	}
	return "/v1/messages"
}

// upstreamPath is the path under p's base for proto a request for model
// goes to, sent as sent (the vendor's name for it): a Gemini API's names
// the model, and is always the stream, as Factory's generate route always
// answers one; any other API's is pathOf's. Vertex AI's names its
// publisher too (provider.VertexPath). A Gemini API whose headers carry
// the provider part of the name is asked for the rest of it
// (provider.GeminiURLModel).
func upstreamPath(p provider.Provider, proto provider.Protocol, model, sent string) string {
	if proto == provider.Gemini && p.IsVertex() {
		return provider.VertexPath(sent)
	}
	if proto == provider.Gemini && !p.FactoryGemini() {
		return provider.GeminiPath(p.GeminiURLModel(model, sent), true)
	}
	return pathOf(proto)
}

// parse is shared by translated routes and account/subscription backends.
// Only the allowlist contracts below promise a required callable function:
// other protocols have server, custom and MCP tools the IR cannot render.
func parse(proto provider.Protocol, body []byte) (*Request, error) {
	return parseIn(proto, body, false)
}

// parseIn is parse, for facts only as readResponses, readChat and
// readAnthropic say.
func parseIn(proto provider.Protocol, body []byte, facts bool) (*Request, error) {
	return parseRequest(proto, body, facts, false)
}

// parseRequest keeps native instruction messages for Responses-to-Responses
// turns. Routing facts and subscription backends keep their existing mapping.
func parseRequest(proto provider.Protocol, body []byte, facts, keepInstructions bool) (*Request, error) {
	var req *Request
	var err error
	switch proto {
	case provider.Chat:
		req, err = readChat(body, facts)
	case provider.Responses:
		req, err = readResponsesFor(body, facts, keepInstructions)
	case provider.Gemini:
		req, err = parseGemini(body)
	default:
		req, err = readAnthropic(body, false, facts)
	}
	if err != nil {
		return nil, err
	}
	return afterParse(proto, body, req)
}

// afterParse is what every parse of a client's request does after reading
// it, whichever reader read it (parseRequest, parseTranslated).
func afterParse(proto provider.Protocol, body []byte, req *Request) (*Request, error) {
	// a call's id may carry Gemini's thought signature (gemini_signature.go)
	unsignCalls(req)
	// and the sealed reasoning a Responses upstream gave before it
	// (reasoning_carry.go)
	unreasonCalls(req)
	// a call naming no function, which an upstream turns the whole
	// request away for, and its answer (nameless_calls.go, #7565)
	withoutNamelessCalls(req)
	req.LastIsTurn = proto == provider.Chat || proto == provider.Responses
	if req.ToolChoice == "required" && len(req.Tools) == 0 && !req.WebSearch && requiredAllowlist(proto, body) {
		return nil, fmt.Errorf("required tool choice has no callable tools after filtering")
	}
	return req, nil
}

func requiredAllowlist(proto provider.Protocol, body []byte) bool {
	switch proto {
	case provider.Chat:
		var q struct {
			ToolChoice struct {
				Type         string
				AllowedTools struct{ Mode string } `json:"allowed_tools"`
			} `json:"tool_choice"`
		}
		return fastjson.Decode(body, &q) == nil && q.ToolChoice.Type == "allowed_tools" && q.ToolChoice.AllowedTools.Mode == "required"
	case provider.Responses:
		var q struct {
			ToolChoice struct{ Type, Mode string } `json:"tool_choice"`
		}
		return fastjson.Decode(body, &q) == nil && q.ToolChoice.Type == "allowed_tools" && q.ToolChoice.Mode == "required"
	case provider.Gemini:
		var q struct {
			ToolConfig struct {
				FunctionCallingConfig struct {
					Mode                 string   `json:"mode"`
					AllowedFunctionNames []string `json:"allowedFunctionNames"`
				} `json:"functionCallingConfig"`
			} `json:"toolConfig"`
		}
		return fastjson.Decode(body, &q) == nil && strings.EqualFold(q.ToolConfig.FunctionCallingConfig.Mode, "ANY") && len(q.ToolConfig.FunctionCallingConfig.AllowedFunctionNames) > 0
	}
	return false
}

// buildFor is build for p: Vertex AI's Gemini request has the model in its
// path, and its own thinking and signatures (buildVertex).
func buildFor(p provider.Provider, proto provider.Protocol, r *Request, model string) ([]byte, error) {
	if proto == provider.Gemini && p.IsVertex() {
		return buildVertex(r, model)
	}
	if proto == provider.Responses && p.Account != nil && p.Account.Agent == "codex" && !r.instructionsKept {
		// the account's send shapes the instructions itself (codexBody):
		// the client's system rides first as a developer item and the
		// input's system items stand as developer ones, in place — the
		// fold would move them out of conversation order (#4632)
		c := *r
		c.instructionsKept = true
		r = &c
	}
	if !r.videoOff && anyPart(r, isVideo) && noVideo(p.ID, model) {
		// a video of an earlier turn, to a model that takes none, is told
		// of in words (#6135)
		c := *r
		c.videoOff = true
		r = &c
	}
	if (proto == provider.Anthropic && p.IsPlugin() || proto == provider.Responses && codexAudioAccount(p)) && anyPart(r, isAudio) && takesAudio(p.ID, model) {
		c := *r
		c.audioOn = true
		r = &c
	}
	if proto == provider.Chat && r.signer != p.ID {
		c := *r
		c.signer = p.ID
		r = &c
	}
	out, err := build(proto, r, model, wire.BuildHost(p), p.RejectsTemperature(model))
	if err == nil && proto == provider.Responses {
		// Mistral's takes only the values its schema has room for
		// (mistral_responses.go)
		out = mistralResponsesFit(p, out)
	}
	return out, err
}

func build(proto provider.Protocol, r *Request, model, host string, rejectTemp bool) ([]byte, error) {
	switch proto {
	case provider.Chat:
		return buildChat(r, model, host, rejectTemp), nil
	case provider.Responses:
		return buildResponses(r, model, host, rejectTemp), nil
	case provider.Gemini:
		return buildGemini(r, model)
	}
	replay := wire.AnthropicReplaysThinking(host, model)
	out := anthropicBody(r, model, host, replay)
	if replay {
		// a tool call with no thinking before it, which DeepSeek turns
		// the whole request away for (#1611)
		out = wire.WithThinkingOnToolTurns(out)
	}
	if r.Fast && host == "api.anthropic.com" && provider.ClaudeFast(model) {
		// Claude's fast mode, on the models that have it (its beta header
		// goes with it: forwardOnce)
		out = fastjson.WithFields(out, map[string]any{"speed": "fast"})
	}
	return out, nil
}

// decoderFor is decoder for p's replies. A plugin's Chat text is read as
// OpenCode reads it, as it came: the plugin knows its vendor and gives its
// reasoning apart, so a <think> at the head of its text is the model's
// words, not a block of thinking to take out (Qoder's, #2634).
//
// A ChatGPT account is given a declared tool whose name its backend
// refuses under another (provider.CodexToolName); the model's call to it
// comes back by the name the agent declared, from tools, the request's.
//
// Each Gemini thought signature the reply gives is noted as p's
// (signersNoted), so it goes back to p alone (ownSignatures).
func decoderFor(p provider.Provider, proto provider.Protocol, tools []ir.Tool) func(data string, emit func(ir.Event)) error {
	return signersNoted(decoderOf(p, proto, tools), p.ID)
}

func decoderOf(p provider.Provider, proto provider.Protocol, tools []ir.Tool) func(data string, emit func(ir.Event)) error {
	if proto == provider.Chat && p.IsPlugin() {
		d := &chatDecoder{past: true}
		return d.decode
	}
	dec := decoder(proto)
	if proto == provider.Responses && accountAgent(p) == "codex" {
		if back := codex.NamesBack(tools); back != nil {
			return func(data string, emit func(ir.Event)) error {
				return dec(data, func(ev ir.Event) {
					if n, ok := back[ev.Name]; ok {
						ev.Name = n
					}
					emit(ev)
				})
			}
		}
	}
	return dec
}

func decoder(proto provider.Protocol) func(data string, emit func(ir.Event)) error {
	switch proto {
	case provider.Chat:
		d := &chatDecoder{}
		return d.decode
	case provider.Responses:
		d := &responsesDecoder{}
		return d.decode
	case provider.CodeAssist, provider.Gemini:
		// Factory's generateContent is the same Gemini chunks, without
		// Code Assist's {response} wrapper, which the decoder also reads.
		d := &codeAssistDecoder{}
		return d.decode
	}
	d := &anthropicDecoder{server: map[int]bool{}, whole: map[int]bool{}}
	return d.decode
}

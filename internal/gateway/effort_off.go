package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// toolsWithoutEffort is a chat completions endpoint refusing function tools
// with reasoning, which it takes on Responses or with reasoning_effort
// "none": Bedrock's for its GPT models (#176: "Function tools with
// reasoning_effort are not supported for global.openai.gpt-6-luna in
// /v1/chat/completions. To use function tools, use /v1/responses or set
// reasoning_effort to 'none'.").
var toolsWithoutEffort = lazyre.New(`(?is)tools with reasoning_effort are not supported.*reasoning_effort to .?none`)

// effortRequired is an upstream turning a request away for asking no
// reasoning effort, or none, from a model that needs one: "reasoning
// effort is required", "missing required parameter: reasoning.effort",
// "this model requires a reasoning effort", "reasoning cannot be
// disabled". A refusal of a level the model hasn't, or of the field
// itself, is not one.
var effortRequired = lazyre.New(`(?i)reasoning[ _.]?effort\W+(?:is\s+)?(?:required|mandatory|missing)\b|(?:missing|requires?|needs?)\s+(?:a\s+|the\s+)?(?:required\s+)?(?:parameter\W+)?reasoning(?:[ _.]?effort)?\b|reasoning\s+is\s+(?:required|mandatory)\b|reasoning\W+(?:cannot|can't|can not)\s+be\s+(?:disabled|turned off)`)

// needsReasoning is b turning effort away as effortRequired does, or,
// for reasoning asked off (none, minimal), in the words of a model that
// always thinks (wire.AlwaysThinks), which name no levels: Kimi Code's K3.1
// Pro answers a Chat request's none "K3.1 Pro does not support disabled
// thinking mode" as its Messages endpoint does (#3739).
func needsReasoning(effort string, b []byte) bool {
	return effortRequired.Match(b) || offEffort(effort) && wire.AlwaysThinks.Match(failwords.Of(b))
}

// OpenRouter rejects an explicit reasoning-off request for some endpoints.
var mandatoryReasoning = lazyre.New(`(?i)reasoning is mandatory for this endpoint and cannot be disabled`)

// offSpelled is a client's effort spelled "off", which no OpenAI API
// takes: a client asking reasoning off by that word (plugins#334, raw
// reasoning_effort "off" to a Command Code DeepSeek fell back to its lowest
// level and still thought).
func offSpelled(e string) bool { return strings.EqualFold(strings.TrimSpace(e), "off") }

// offAsNone is a Chat or Responses body asking reasoning "off"
// (reasoning_effort, or reasoning.effort) asking for magpie's own off
// level, none, instead: what every check and route reads the effort by,
// and what ir.FitEffort fits to the model's own off level, or its least
// where it has none, as "none" asked is. A body with no such field goes
// as it came.
func offAsNone(from provider.Protocol, body []byte) []byte {
	if from != provider.Chat && from != provider.Responses || !saysOff(body) {
		return body
	}
	var v struct {
		ReasoningEffort *string                    `json:"reasoning_effort"`
		Reasoning       map[string]json.RawMessage `json:"reasoning"`
	}
	if fastjson.Decode(body, &v) != nil {
		return body
	}
	fields := map[string]any{}
	var e string
	if v.ReasoningEffort != nil && offSpelled(*v.ReasoningEffort) {
		fields["reasoning_effort"] = "none"
	}
	if fastjson.Decode(v.Reasoning["effort"], &e) == nil && offSpelled(e) {
		v.Reasoning["effort"] = json.RawMessage(`"none"`)
		fields["reasoning"] = v.Reasoning
	}
	if len(fields) == 0 {
		return body
	}
	return fastjson.WithFields(body, fields)
}

// saysOff is whether body has an effort field valued "off" anywhere,
// looked for without parsing it: serve looks at every request's body,
// however large, and only one naming off is parsed (offAsNone).
func saysOff(body []byte) bool {
	key := []byte(`effort"`)
	for rest := body; ; {
		i := fastjson.BodyIndexBytes(rest, key)
		if i < 0 {
			return false
		}
		rest = rest[i+len(key):]
		v := bytes.TrimLeft(rest, " \t\r\n")
		if v, ok := bytes.CutPrefix(v, []byte(":")); ok {
			v = bytes.TrimLeft(v, " \t\r\n")
			if s, ok := bytes.CutPrefix(v, []byte(`"`)); ok {
				if j := bytes.IndexByte(s, '"'); j >= 0 && offSpelled(string(s[:j])) {
					return true
				}
			}
		}
	}
}

// offEffort is an effort turning reasoning off, or as near off as asked.
func offEffort(e string) bool { return e == "none" || e == "minimal" }

// onEffort is the lowest level offered with reasoning on, or low when none
// are known. A catalog's minimal must not be picked again after off was
// refused; the catalog itself stays as it was.
func onEffort(p provider.Provider, model string) string {
	levels := slices.DeleteFunc(slices.Clone(p.Efforts(model)), offEffort)
	return ir.FitEffort("low", levels)
}

// geminiLevels are the thinking levels model is asked at on Gemini's
// OpenAI-compatible API, less those it turned away before (turnedAway):
// its own, or Gemini 3's / Gemini 4's where they aren't known or none of
// its own is left.
func (s *Server) geminiLevels(p provider.Provider, model string, to provider.Protocol) []string {
	left := func(levels []string) []string {
		return slices.DeleteFunc(slices.Clone(levels), func(l string) bool {
			return s.turnedAway(p, model, l, to)
		})
	}
	if levels := left(p.Efforts(model)); len(levels) > 0 {
		return levels
	}
	if wire.GeminiGeneration(strings.ToLower(model)) >= 4 {
		return left(wire.Gemini4Levels)
	}
	return left(wire.Gemini3Levels)
}

// offRefused is how unfit remembers a provider refusing reasoning turned
// off for model.
func offRefused(model string) string { return "reasoning off\x00" + model }

// levelRefused is how unfit remembers Gemini turning away thinking level
// for model.
func levelRefused(model, level string) string { return "thinking level\x00" + model + "\x00" + level }

// turnedAway says model turned level away before: Gemini that level
// (levelRefused), or, for none and minimal, a provider refusing reasoning
// off as a whole (offRefused).
func (s *Server) turnedAway(p provider.Provider, model, level string, proto provider.Protocol) bool {
	return !s.fits(p.ID, levelRefused(model, level), proto) || offEffort(level) && !s.fits(p.ID, offRefused(model), proto)
}

// forcedRefused is how unfit remembers a provider refusing a tool_choice
// that forces a call (a named tool, or required) for model.
func forcedRefused(model string) string { return "tool forced\x00" + model }

// forcesTool reports whether a tool_choice forces a call.
func forcesTool(choice string) bool {
	return choice == "required" || strings.HasPrefix(choice, "name:")
}

// toolChoiceRefused is a model turning a forced tool_choice away. Claude
// Opus 5.5, Sonnet 5.5 and Fable 5.1 answer any {type:"tool"} or
// {type:"any"} with `tool_choice: type "tool" and "any" are not supported
// for this model.`, on Anthropic's API and OpenRouter alike, whatever the
// schema; and a vendor that holds the forced tool to strict mode instead
// answers `tools.N.custom: For 'object' type, 'additionalProperties' must
// be explicitly set to false` (#668), which Anthropic says only of a
// strict tool, and magpie sends none.
var toolChoiceRefused = lazyre.New(`(?i)tool_choice\W+type\W+tool\W+and\W+any\W+are not supported|tools\.\d+\.custom\W+for\W+object\W+type\W+additionalProperties\W+must be explicitly set to false`)

// unforced is req with its forced tool_choice left to the model: a named
// tool is the only one offered, as the Claude subscription's bridge does,
// and required becomes auto.
func unforced(req *Request) *Request {
	r := *req
	if name, ok := strings.CutPrefix(r.ToolChoice, "name:"); ok {
		r.Tools = slices.DeleteFunc(slices.Clone(r.Tools), func(t ir.Tool) bool { return t.Name != name })
	}
	r.ToolChoice = "auto"
	return &r
}

// effortLevelsNamed is an error that lists the reasoning levels a model
// takes, as one refusing "none" does: Command Code's `expected one of
// "low"|"medium"|"high"|"xhigh"|"max"`.
var effortLevelsNamed = lazyre.New(`(?i)\blow\b\W+(?:medium|high)\b`)

// streamEffortRefused is a held stream's refusal of this off level, not an
// account failure that happens to name the same levels. Some relays name
// no status, so streamStatus's default 502 is allowed only without one.
func streamEffortRefused(status int, body []byte, effort string) bool {
	if !offEffort(effort) || status != http.StatusBadRequest && status != http.StatusBadGateway || !effortLevelsNamed.Match(body) {
		return false
	}
	if named := namedStatusOf(body); named != 0 && named != http.StatusBadRequest {
		return false
	}
	level := noneQuoted
	if effort == "minimal" {
		level = otherOffNamed["none"]
	}
	return streamEffortDenied.Match(body) && (reasoningLevelNamed.Match(body) || level.Match(body))
}

var streamEffortDenied = lazyre.New(`(?i)\b(?:unsupported|invalid)\b|\bnot supported\b|\bexpected one of\b`)

var reasoningLevelNamed = lazyre.New(`(?i)\breasoning[_. -]*effort\b|\bthinking[_. -]*(?:level|mode)\b`)

// otherOffNamed is, for one level of reasoning off, the other named in an
// error: one refusing that level and listing the other among those taken
// (OpenAI's "'minimal' is not supported with the 'gpt-5.1' model.
// Supported values are: 'none', 'low', 'medium', and 'high'."). The level is
// matched quoted, as errors listing levels quote them (in JSON a double
// quote comes escaped), so a "None" in a sentence isn't it.
var otherOffNamed = map[string]*lazyre.RE{
	"none":    lazyre.New(`(?i)['"]minimal\\?['"]`),
	"minimal": noneQuoted,
}

// noneQuoted is reasoning effort none named in an error, quoted, as
// errors listing levels quote them (in JSON a double quote comes escaped).
var noneQuoted = lazyre.New(`(?i)['"]none\\?['"]`)

// bodyEffort is the reasoning effort a Chat or Responses request asks for,
// or an Anthropic one in its output_config, or a Gemini one in its
// generationConfig's thinkingConfig. A Responses request that
// changed it mid-thread asks for its last configuration_update's
// (effortUpdated).
func bodyEffort(proto provider.Protocol, body []byte) string {
	var v struct {
		ReasoningEffort string `json:"reasoning_effort"`
		Reasoning       *struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		OutputConfig *struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
	}
	if fastjson.Decode(body, &v) != nil {
		return ""
	}
	switch {
	case proto == provider.Chat:
		return v.ReasoningEffort
	case proto == provider.Responses:
		if e := effortUpdated(body); e != "" {
			return e
		}
		if v.Reasoning != nil {
			return v.Reasoning.Effort
		}
	case proto == provider.Anthropic && v.OutputConfig != nil:
		return v.OutputConfig.Effort
	case proto == provider.Gemini:
		return wire.GeminiBodyEffort(body)
	}
	return ""
}

// withBodyEffort asks a Chat, Responses or Anthropic request for effort
// instead, keeping the rest of its reasoning settings. Anthropic's is
// output_config.effort, which Claude Desktop sends at any of low…max
// whatever the model takes.
func withBodyEffort(proto provider.Protocol, body []byte, effort string) []byte {
	switch proto {
	case provider.Anthropic:
		var v struct {
			OutputConfig map[string]any `json:"output_config"`
		}
		if fastjson.Decode(body, &v) != nil || v.OutputConfig == nil {
			return body
		}
		v.OutputConfig["effort"] = effort
		return fastjson.WithFields(body, map[string]any{"output_config": v.OutputConfig})
	case provider.Chat:
		return fastjson.WithFields(body, map[string]any{"reasoning_effort": effort})
	case provider.Responses:
		if effortUpdated(body) != "" {
			// The last thread update can name an effort on its own.
			return withEffortUpdated(body, effort)
		}
		var v struct {
			Reasoning map[string]any `json:"reasoning"`
		}
		if fastjson.Decode(body, &v) != nil || v.Reasoning == nil {
			return body
		}
		v.Reasoning["effort"] = effort
		return fastjson.WithFields(body, map[string]any{"reasoning": v.Reasoning})
	}
	return body
}

func hasReasoningDisabled(body []byte) bool {
	_, ok := withoutReasoningOff(body)
	return ok
}

// withoutReasoningOff removes only explicit Chat reasoning-off settings.
// Leaving the effort to the model avoids guessing which nonzero level it
// accepts when OpenRouter says reasoning is mandatory.
func withoutReasoningOff(body []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if fastjson.Decode(body, &fields) != nil {
		return nil, false
	}
	changed := false
	var effort string
	if fastjson.Decode(fields["reasoning_effort"], &effort) == nil && strings.EqualFold(effort, "none") {
		delete(fields, "reasoning_effort")
		changed = true
	}
	var reasoning map[string]json.RawMessage
	if fastjson.Decode(fields["reasoning"], &reasoning) == nil && reasoning != nil {
		var enabled bool
		if fastjson.Decode(reasoning["enabled"], &enabled) == nil && !enabled {
			delete(reasoning, "enabled")
			changed = true
		}
		if fastjson.Decode(reasoning["effort"], &effort) == nil && strings.EqualFold(effort, "none") {
			delete(reasoning, "effort")
			changed = true
		}
		if len(reasoning) == 0 {
			delete(fields, "reasoning")
		} else if changed {
			fields["reasoning"], _ = json.Marshal(reasoning)
		}
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(fields)
	return out, err == nil
}

// withoutFields drops fields the vendor refuses to see: Qoder asks every
// model for Qwen's enable_thinking, which OpenAI turns away as an
// unrecognized argument.
// asCompletionTokens asks a chat request's reply length as
// max_completion_tokens in place of max_tokens, as Bedrock's OpenAI
// endpoint takes it: its GPT models turn max_tokens away (#176).
func asCompletionTokens(body []byte) []byte {
	if !fastjson.BodyHas(body, `"max_tokens"`) {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if dec.Decode(&m) != nil {
		return body
	}
	n, ok := m["max_tokens"]
	if !ok {
		return body
	}
	delete(m, "max_tokens")
	if _, has := m["max_completion_tokens"]; !has {
		m["max_completion_tokens"] = n
	}
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

func withoutFields(body []byte, fields ...string) []byte {
	found := false
	for _, f := range fields {
		found = found || fastjson.BodyHas(body, `"`+f+`"`)
	}
	if !found {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return body
	}
	for _, f := range fields {
		delete(m, f)
	}
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

// keepsLoneNone is whether p is sent the lone tool_choice "none" a
// request that turned tools off with none declared keeps (#3110): only the
// Grok plugin, which reads it and leaves it out before Grok itself.
func keepsLoneNone(p provider.Provider) bool {
	return p.PluginProvider() == "grok" && !refusesLoneToolChoice(p)
}

// refusesLoneToolChoice is whether p's Responses API turns away a
// tool_choice with no tools beside it: xAI's, and Copilot's /responses in
// front of it for Grok (#378).
func refusesLoneToolChoice(p provider.Provider) bool {
	return p.VendorHost() == "api.x.ai" || p.Account != nil && p.Account.Agent == "copilot"
}

// withoutLoneToolChoice leaves out a tool_choice sent with no tools; with
// none to choose from it says nothing.
func withoutLoneToolChoice(body []byte) []byte {
	if !fastjson.BodyHas(body, `"tool_choice"`) {
		return body
	}
	var q struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if fastjson.Decode(body, &q) != nil || len(q.Tools) > 0 {
		return body
	}
	return withoutFields(body, "tool_choice")
}

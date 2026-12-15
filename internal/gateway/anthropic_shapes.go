package gateway

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// Claude Code (2.1.288) asks Anthropic's API for what its newest models
// take and a relay may not know yet (Keenc on Discord: CHCP and a Vertex
// relay answered 400 for each):
//
//   - thinking.display "updates" (and "highlights"), where a relay that
//     checks the field takes only "summarized" and "omitted": "thinking.
//     adaptive.display: Input should be 'summarized', 'omitted'";
//   - the effort of each turn, as output_config on a {role: "system"}
//     message inside messages: "messages.1.output_config: Extra inputs are
//     not permitted". OpenRouter's Anthropic endpoint takes it as a
//     configuration_update and refuses that on DeepSeek and GLM:
//     "Mid-conversation reasoning effort (configuration_update) is not
//     supported on z-ai/glm-5.3-flash-20260826" (#3696).
//
// Claude Code mends either after the 400, once per conversation, sending
// the request again without it; every new conversation asks again, and a
// relay's refusal is an error in magpie's log each time. magpie mends it
// itself instead: the provider that refused is asked again at once without
// it, and is not sent it again while magpie runs. A provider that takes
// them (Anthropic's own API, a relay passing them on) is sent them as the
// agent wrote them.
//
// Command Code's Provider API turns away a {role: "system"} message inside
// messages at all, the empty one that only carries a turn's effort too:
// "Invalid input at messages.1.role" (#1407). Another relay takes a system
// message with text but not that empty one: "messages.1: system content must
// contain at least one block" (esc4u_official on X). A refusal that names a
// message by its index, in any words, where that message as sent
// (sentShapes) is a system one and no shape below explains it, marks system
// messages refused; one naming a user or assistant message marks nothing. A
// provider that refuses one is sent the text of those before the first
// reply (Claude Code's environment) at the end of the top-level system,
// those after it where they stood, and an empty one left out.
//
// Command Code's Anthropic endpoint refuses the top-level thinking field
// with "Invalid input at thinking", naming no part of it: a display other
// than summarized or omitted (Claude Code's "updates") goes first, and the
// whole field only when that was not it. A provider that refuses one is
// asked again without it, and sent it so from then on (wire.ShapeDisplayNew,
// wire.ShapeThinking).
//
// Copilot's Messages API turns away auto mode's `safeguards` (automode.go)
// on its Claude models: 400 "safeguards: Extra inputs are not permitted"
// (#1756, claude-opus-5.5). A provider that refuses it is sent none, and
// Claude Code, finding no safeguard_results, reviews its actions locally
// or, where Anthropic has turned its local classifier off, asks for
// approval (automode.go).
//
// Claude Code's deferred tools (ToolSearch, MCP tools that come and go)
// put blocks of their own in a message: {"type":"tool_addition","tool":
// {"type":"tool_reference","name":…}} (or a tool_definition) when a tool
// is loaded, a tool_removal when one goes, and a tool_reference. DeepSeek's
// Anthropic endpoint took a tool_addition naming a tool once (10-14), but
// takes one at no position now: "`tool_addition` blocks can only be in
// `system` messages", and a system message's with "unknown variant
// `tool_addition`, expected `text`" (#5404, checked against
// api.deepseek.com on 2026-11-05), so its blocks come out before the
// first ask (wire.IsDeepSeekAnthropic). A provider that refuses one is sent
// none of them from then on (wire.WithoutDeferredTools); Kimi, whose 400
// names nothing, is never sent them (forwardOnce, #2042). OpenCode's
// DeepSeek route also names nothing: 422 "Endpoint is unavailable.".
//
// ToolSearch's answer is a tool_result whose content is tool_reference
// blocks alone — or, in newer builds, the loaded tool's definition itself,
// which an endpoint that refuses the blocks refuses there too: DeepSeek's
// 422 "unknown variant `tool_definition`, expected `tool_reference`"
// (#5404). It goes as the reference, its definition on the request's tools
// list (wire.WithoutDeferredTools). OpenDesign's Anthropic endpoint can't read
// a references-only one: 422 "Failed
// to deserialize the JSON body into the target type: messages[4]: missing
// field `content`" (#2124), while it takes the same result with a text block
// beside the references. A provider that refuses one is sent each such
// result with a text block first, saying which tools are loaded, in the
// words a translated route tells a model (stringOrText); the references and
// the tool_use/tool_result pairing stay.
//
// An endpoint that reads only text and images in a tool_result refuses the
// references themselves: "DeepSeek V4.1 supports text and image content
// only; got 'tool_reference'" (emilochen on X, Claude Code to a DeepSeek
// V4.1 behind an Anthropic-compatible URL). A provider whose 400 names
// tool_reference, other than as what it expected, while the request holds
// one in a tool_result is sent each reference as the text a translated
// route tells a model (wire.ToolLoadedText), and the tools they named without
// defer_loading, so the model still sees what ToolSearch loaded
// (wire.WithRefsAsText). A translated route (Chat, Responses, Gemini) already
// carries them as that text (stringOrText).
//
// Command Code's Anthropic endpoint names no block at all: a tool_reference
// in a tool_result is 400 "Invalid input at messages.72.content" (#7833,
// kongk0ng, whose analysis this follows), with or without text beside it.
// A refusal of messages.N.content is read against message N of the body as
// sent (system messages moved to the top, deferred blocks left out): a
// tool_result there holding a reference marks the references refused, and
// a deferred block there (or a tool_definition in a tool_result, the newer
// ToolSearch answer) marks the deferred blocks refused. A message N with
// neither is over something else, and the 400 goes back as it came.

// refuseShapes notes what of body the provider turned away in errBody, a
// 400's; true when body has something to leave out on the next try.
func (s *Server) refuseShapes(p provider.Provider, errBody, body []byte) bool {
	fresh := false
	named := false // a refusal one of the shapes below explains
	mark := func(key string) {
		named = true
		if s.fits(p.ID, key, provider.Anthropic) {
			s.markUnfit(p.ID, key, provider.Anthropic)
			fresh = true
		}
	}
	// the display as forwardOnce sends it: a budget turned adaptive asks one
	if d := gjson.GetBytes(s.thinkingAsTaken(p, body), "thinking.display"); d.Exists() {
		if wire.DisplayRefused.Match(errBody) {
			mark(wire.ShapeDisplay)
		} else if wire.DisplayValueRefused.Match(errBody) && !wire.KnownDisplay(d.String()) {
			mark(wire.ShapeDisplayNew)
		}
	}
	// the top-level field itself, named in no more words (Command Code's
	// "Invalid input at thinking"): a display it doesn't know goes first,
	// the rest of the field only when that was not it. A provider with a
	// shape that explains the refusal (a display's own words, a turn's
	// effort) keeps it.
	if !named && wire.ThinkingRefused.Match(errBody) {
		sent := s.withoutRefusedShapes(p, s.thinkingAsTaken(p, body))
		if th := fastjson.TopGet(sent, "thinking"); th.Exists() {
			if d := th.Get("display"); d.Exists() && !wire.KnownDisplay(d.String()) && s.fits(p.ID, wire.ShapeDisplayNew, provider.Anthropic) {
				mark(wire.ShapeDisplayNew)
			} else {
				mark(wire.ShapeThinking)
			}
		}
	}
	if wire.TurnEffortRefused.Match(errBody) && wire.HasTurnEffort(body) {
		mark(wire.ShapeTurnEffort)
	}
	if wire.SafeguardsRefused.Match(errBody) && fastjson.TopGet(body, "safeguards").Exists() {
		mark(wire.ShapeSafeguards)
	}
	if wire.DeferredRefused.Match(errBody) && wire.HasDeferredTools(body) {
		mark(wire.ShapeDeferred)
	}
	if wire.RefsOnlyRefused.Match(errBody) && wire.HasRefsOnlyResult(body) {
		mark(wire.ShapeRefsOnly)
	}
	if wire.RefsRefused(errBody) {
		// the references in a tool_result themselves; one a deferred
		// block's refusal names, while such blocks are still sent, is
		// that refusal's
		sent := s.sentShapes(p, body)
		if wire.HasResultRefs(sent) && !(wire.DeferredRefused.Match(errBody) && wire.HasDeferredTools(sent)) {
			mark(wire.ShapeRefs)
		}
	}
	// a role refused at a message that is a system one, counted in the
	// messages as they were sent; a refusal naming a user or assistant
	// message is over something else
	if m := wire.TurnRoleRefused.FindSubmatch(errBody); m != nil {
		if gjson.GetBytes(s.sentShapes(p, body), "messages."+string(m[1])+".role").String() == "system" {
			mark(wire.ShapeTurnSystem)
		}
	}
	// a message's content refused as a whole, naming no block (Command
	// Code, #7833): what of Claude Code's own blocks that message holds
	// as sent. One naming a block in it ("messages.2.content.0: unexpected
	// `tool_use_id`") is about that block.
	if m := wire.TurnContentRefused.FindSubmatch(errBody); m != nil {
		msg := gjson.GetBytes(s.sentShapes(p, body), "messages."+string(m[1]))
		if wire.MsgRefs(msg) {
			mark(wire.ShapeRefs)
		}
		if wire.MsgDeferred(msg) {
			mark(wire.ShapeDeferred)
		}
	}
	// any other refusal naming a message that is a system one as sent, in
	// whatever words ("messages.1: system content must contain at least one
	// block", esc4u_official on X, over the empty one that carries a turn's
	// effort): system messages go on top. One the shapes above explain
	// (messages.1.output_config refused, a deferred block in it) is theirs,
	// and one naming a user or assistant message is over something else.
	if !named {
		if m := wire.TurnRefused.FindSubmatch(errBody); m != nil {
			i := string(m[1]) + string(m[2])
			if gjson.GetBytes(s.sentShapes(p, body), "messages."+i+".role").String() == "system" {
				mark(wire.ShapeTurnSystem)
			}
		}
	}
	return fresh
}

// sentShapes is body as forwardOnce sends p it, as far as the shapes go:
// what p refused before left out, and the deferred blocks out up front
// where they always are, so a refusal's message index counts the
// messages p was sent.
func (s *Server) sentShapes(p provider.Provider, body []byte) []byte {
	sent := s.withoutRefusedShapes(p, body)
	if deferredOutUpFront(p, provider.Anthropic, sent) {
		sent = wire.WithoutDeferredTools(sent)
	}
	if wire.DeclaresDeferred(p, provider.Anthropic) {
		sent = withToolsDeclared(sent)
	}
	return sent
}

// withoutRefusedShapes is body as the provider takes it, leaving out what
// it has refused before.
func (s *Server) withoutRefusedShapes(p provider.Provider, body []byte) []byte {
	if !s.fits(p.ID, wire.ShapeDeferred, provider.Anthropic) {
		body = wire.WithoutDeferredTools(body)
	}
	if !s.fits(p.ID, wire.ShapeRefs, provider.Anthropic) {
		body = wire.WithRefsAsText(body)
	}
	if !s.fits(p.ID, wire.ShapeRefsOnly, provider.Anthropic) {
		body = wire.WithRefsSaid(body)
	}
	if !s.fits(p.ID, wire.ShapeTurnSystem, provider.Anthropic) {
		body = wire.WithSystemOnTop(body)
	}
	if !s.fits(p.ID, wire.ShapeSafeguards, provider.Anthropic) && fastjson.TopGet(body, "safeguards").Exists() {
		body = withoutFields(body, "safeguards")
	}
	if !s.fits(p.ID, wire.ShapeThinking, provider.Anthropic) {
		body = withoutFields(body, "thinking")
	}
	if !fastjson.BodyHas(body, `"display"`) && !fastjson.BodyHas(body, `"output_config"`) {
		return body
	}
	if d := fastjson.TopGet(body, "thinking").Get("display"); d.Exists() {
		all := !s.fits(p.ID, wire.ShapeDisplay, provider.Anthropic)
		if all || !wire.KnownDisplay(d.String()) && !s.fits(p.ID, wire.ShapeDisplayNew, provider.Anthropic) {
			body = wire.WithDisplay(body, all)
		}
	}
	if !s.fits(p.ID, wire.ShapeTurnEffort, provider.Anthropic) {
		body = wire.WithoutTurnEffort(body)
	}
	return body
}

// withoutForeignDisplay is body without thinking.display when its model
// isn't a Claude. display says how Claude shows its thinking (summarized,
// omitted), and only Anthropic's models read it; pi-ai, DeepSeek Harness's
// client, asks display "summarized" with the budget of every model it
// takes to reason, and Alibaba Cloud's Anthropic endpoint (Bailian, its
// Coding Plan) turned the request away with a 400 for a Qwen model
// (StudyingPython on X). A model named as a Claude however a relay spells
// it (wire.ClaudeVersionOf), or with "claude" anywhere in its name, keeps the
// display it was asked, and so does a body that names no model. The
// user's own fields for the provider go on after this, so a display they
// put there themselves is sent.
func withoutForeignDisplay(body []byte) []byte {
	if !fastjson.BodyHas(body, `"display"`) || !fastjson.TopGet(body, "thinking").Get("display").Exists() {
		return body
	}
	if !foreignDisplay(modelOf(body)) {
		return body
	}
	return wire.WithDisplay(body, true)
}

func foreignDisplay(model string) bool {
	_, _, claude := wire.ClaudeVersionOf(model)
	return !claude && model != "" && !strings.Contains(strings.ToLower(model), "claude")
}

// withToolsDeclared is body with Claude Code's deferred tools declared, as
// a translated route declares them: every tool on the list without
// defer_loading, the placeholder left out, a definition carried inline (a
// tool_addition's, a ToolSearch answer's) on the list, the deferred-tool
// blocks out, and a tool_result's tool_reference as the text saying the
// tool is loaded (wire.ToolLoadedText). Each tool a search loads changes the
// list, as it does on a Chat route. A body with none is sent as it was.
func withToolsDeclared(body []byte) []byte {
	body = wire.WithRefsAsText(wire.WithoutDeferredTools(body))
	if !fastjson.BodyHas(body, `"defer_loading"`) && !fastjson.BodyHas(body, `"`+wire.PlaceholderTool+`"`) {
		return body
	}
	var v struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(body, &v) != nil || len(v.Tools) == 0 {
		return body
	}
	tools := make([]json.RawMessage, 0, len(v.Tools))
	changed := false
	for _, t := range v.Tools {
		if fastjson.TopGet(t, "name").String() == wire.PlaceholderTool {
			changed = true
			continue
		}
		if !fastjson.TopGet(t, "defer_loading").Exists() {
			tools = append(tools, t)
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(t, &m) != nil {
			return body
		}
		delete(m, "defer_loading")
		nt, err := fastjson.MarshalPlain(m)
		if err != nil {
			return body
		}
		tools = append(tools, nt)
		changed = true
	}
	if !changed {
		return body
	}
	if len(tools) == 0 {
		// only the placeholder was offered: no tools at all, and no
		// tool_choice naming one
		return withoutFields(body, "tools", "tool_choice")
	}
	return fastjson.WithFields(body, map[string]any{"tools": tools})
}

// deferredOutUpFront is a provider sent no deferred-tool block from the
// first ask (wire.WithoutDeferredTools), as forwardOnce sends it: Kimi's
// Anthropic endpoint turns the whole request away with a 400 that names
// nothing to learn from (#2042), DeepSeek's own takes a tool_addition at
// no position (#5404), and OpenCode's DeepSeek route hides the refusal
// behind a 422 "Endpoint is unavailable.".
func deferredOutUpFront(p provider.Provider, to provider.Protocol, body []byte) bool {
	return toolschema.IsKimi(p, to) || wire.IsDeepSeekAnthropic(p, to) || p.IsOpenCode() && strings.Contains(strings.ToLower(modelOf(body)), "deepseek")
}

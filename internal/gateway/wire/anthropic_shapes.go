package wire

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// The refusals, remembered in unfit under the provider's id as betas are.
const (
	ShapeDisplayNew = "shape:thinking.display=new" // a display other than summarized or omitted
	ShapeDisplay    = "shape:thinking.display"     // display at all
	ShapeThinking   = "shape:thinking"             // the top-level field itself
	ShapeTurnEffort = "shape:messages[].output_config"
	ShapeTurnSystem = "shape:messages[].role=system"
	ShapeSafeguards = "shape:safeguards"
	ShapeDeferred   = "shape:messages[].content[].tool_addition"
	ShapeRefsOnly   = "shape:tool_result.content=tool_reference"
	ShapeRefs       = "shape:tool_result.content[].tool_reference"
)

var (
	DisplayValueRefused = lazyre.New(`thinking\.(?:adaptive|enabled)\.display:? Input should be`)
	DisplayRefused      = lazyre.New(`thinking\.(?:adaptive|enabled)\.display:? Extra inputs are not permitted`)
	// a refusal of the whole top-level field, naming none of it: Command
	// Code's "Invalid input at thinking", over an adaptive display it
	// doesn't know ("updates") or a field it takes in no shape
	ThinkingRefused    = lazyre.New(`\bInvalid input at thinking(?:$|[^.\[\w])`)
	TurnEffortRefused  = lazyre.New(`messages\.\d+\.output_config:? Extra inputs are not permitted|Mid-conversation reasoning effort \(configuration_update\) is not supported`)
	TurnRoleRefused    = lazyre.New(`messages\.(\d+)\.role\b`)
	TurnContentRefused = lazyre.New(`messages\.(\d+)\.content(?:$|[^.\[\w])`)
	SafeguardsRefused  = lazyre.New(`\bsafeguards:? Extra inputs are not permitted`)
	DeferredRefused    = lazyre.New("messages\\[\\d+\\]\\.content: unknown variant `(?:tool_addition|tool_removal|tool_definition|tool_reference)`")
	RefsOnlyRefused    = lazyre.New("missing field `content`")
	// a refusal of tool_reference in words, not in a request echoed back
	// (no brace between); RefsRefused leaves out one that names it as what
	// was expected (DeepSeek's "expected `tool_reference`" is about a
	// tool_definition)
	refsNamed    = lazyre.New(`(?i)\b(?:got|unknown|unsupported|not supported|invalid|unexpected|not allowed|not permitted|does ?n[o']t support|cannot|can't)\b[^\n{}]{0,40}\btool_reference\b|\btool_reference\b[^\n{}]{0,40}\b(?:not supported|unsupported|not allowed|not permitted|invalid)`)
	refsExpected = lazyre.New("(?i)expected [`'\"\\\\]*tool_reference\\b")
	// any refusal naming a message by its index: "messages.1: system content
	// must contain at least one block", "messages[1].content…"
	TurnRefused = lazyre.New(`\bmessages(?:\.(\d+)|\[(\d+)\])`)
)

// KnownDisplay is a thinking.display every Anthropic endpoint has taken.
func KnownDisplay(d string) bool { return d == "summarized" || d == "omitted" }

// MsgRefs is a message with a tool_result holding a tool_reference.
func MsgRefs(m gjson.Result) bool {
	found := false
	m.Get("content").ForEach(func(_, b gjson.Result) bool {
		found = b.Get("type").String() == "tool_result" && holdsRef(b.Get("content"))
		return !found
	})
	return found
}

// MsgDeferred is a message with a deferred-tool block, or a tool_result
// holding a tool_definition (HasDeferredTools, for one message).
func MsgDeferred(m gjson.Result) bool {
	found := false
	m.Get("content").ForEach(func(_, b gjson.Result) bool {
		found = DeferredBlock(b.Get("type").String()) ||
			b.Get("type").String() == "tool_result" && strings.Contains(b.Get("content").Raw, `"tool_definition"`)
		return !found
	})
	return found
}

// WithDisplay is body with thinking.display left out, or (not all) only a
// value beyond summarized and omitted: "highlights" as "summarized", the
// thinking still shown; "updates", or any other, left out, as Claude Code
// itself sends it again.
func WithDisplay(body []byte, all bool) []byte {
	var v struct {
		Thinking map[string]any `json:"thinking"`
	}
	if json.Unmarshal(body, &v) != nil || v.Thinking == nil {
		return body
	}
	d, _ := v.Thinking["display"].(string)
	switch {
	case all:
		delete(v.Thinking, "display")
	case KnownDisplay(d):
		return body
	case d == "highlights":
		v.Thinking["display"] = "summarized"
	default:
		delete(v.Thinking, "display")
	}
	return fastjson.WithFields(body, map[string]any{"thinking": v.Thinking})
}

// HasTurnEffort is a request with an output_config on one of its messages.
func HasTurnEffort(body []byte) bool {
	if !fastjson.BodyHas(body, `"output_config"`) {
		return false
	}
	found := false
	fastjson.GetIn(body, "messages").ForEach(func(_, m gjson.Result) bool {
		found = m.Get("output_config").Exists()
		return !found
	})
	return found
}

// WithoutTurnEffort is body without the per-turn effort on its messages, as
// Claude Code sends it once refused: a system message that carried nothing
// else goes with it. The request's own output_config, the effort of the
// turn now asked, stays.
func WithoutTurnEffort(body []byte) []byte {
	if !HasTurnEffort(body) {
		return body
	}
	var v struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	out := make([]json.RawMessage, 0, len(v.Messages))
	for _, raw := range v.Messages {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			out = append(out, raw)
			continue
		}
		if _, ok := m["output_config"]; !ok {
			out = append(out, raw)
			continue
		}
		delete(m, "output_config")
		if r := fastjson.TopGet(raw, "role").String(); r == "system" && EmptyContent(fastjson.TopGet(raw, "content")) {
			continue
		}
		b, err := fastjson.MarshalPlain(m)
		if err != nil {
			return body
		}
		out = append(out, b)
	}
	return fastjson.WithFields(body, map[string]any{"messages": out})
}

// WithSystemOnTop is body with no system message inside messages: the text
// of each goes, in order, at the end of the top-level system, and one with
// none (a turn's effort alone) is left out. The other messages stay as they
// were sent.
func WithSystemOnTop(body []byte) []byte {
	if !fastjson.BodyHas(body, `"system"`) {
		return body
	}
	var v struct {
		System   json.RawMessage   `json:"system"`
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	var moved []any // text blocks for the top-level system
	out := make([]json.RawMessage, 0, len(v.Messages))
	for _, raw := range v.Messages {
		if fastjson.TopGet(raw, "role").String() != "system" {
			out = append(out, raw)
			continue
		}
		c := fastjson.TopGet(raw, "content")
		switch {
		case c.Type == gjson.String && c.String() != "":
			moved = append(moved, map[string]any{"type": "text", "text": c.String()})
		case c.IsArray():
			for _, b := range c.Array() {
				if b.Get("type").String() == "text" && b.Get("text").String() != "" {
					moved = append(moved, json.RawMessage(b.Raw))
				}
			}
		}
	}
	if len(out) == len(v.Messages) {
		return body
	}
	fields := map[string]any{"messages": out}
	if len(moved) > 0 {
		var top []any
		var s string
		var blocks []json.RawMessage
		switch {
		case json.Unmarshal(v.System, &s) == nil:
			if s != "" {
				top = append(top, map[string]any{"type": "text", "text": s})
			}
		case json.Unmarshal(v.System, &blocks) == nil:
			for _, b := range blocks {
				top = append(top, b)
			}
		}
		fields["system"] = append(top, moved...)
	}
	return fastjson.WithFields(body, fields)
}

// EmptyContent is a message's content with nothing in it: missing, "", or
// [] (or text blocks with no text).
func EmptyContent(c gjson.Result) bool {
	switch {
	case !c.Exists() || c.Type == gjson.Null:
		return true
	case c.Type == gjson.String:
		return c.String() == ""
	case c.IsArray():
		empty := true
		c.ForEach(func(_, b gjson.Result) bool {
			empty = b.Get("type").String() == "text" && b.Get("text").String() == ""
			return empty
		})
		return empty
	}
	return false
}

// DeferredBlock is a message block of Claude Code's deferred tools.
func DeferredBlock(typ string) bool {
	return typ == "tool_addition" || typ == "tool_removal" || typ == "tool_reference"
}

// HasDeferredTools is a request with a deferred-tool block in a message's
// content, or with a tool_definition in a tool_result's — the ToolSearch
// answer of newer Claude Code builds, which an endpoint that refuses the
// blocks refuses there too (#5404). A tool_reference inside a tool_result
// (ToolSearch's older answer) is not one.
func HasDeferredTools(body []byte) bool {
	if !fastjson.BodyHas(body, `"tool_addition"`) && !fastjson.BodyHas(body, `"tool_removal"`) && !fastjson.BodyHas(body, `"tool_reference"`) && !fastjson.BodyHas(body, `"tool_definition"`) {
		return false
	}
	found := false
	fastjson.GetIn(body, "messages").ForEach(func(_, m gjson.Result) bool {
		found = MsgDeferred(m)
		return !found
	})
	return found
}

// WithoutDeferredTools is body without the deferred-tool blocks in its
// messages, and without a message they leave empty. Definitions carried
// only inline join the request's own tools list; a definition already on
// that list wins. A tool_result's tool_reference stays: it is
// the tool's answer, and Kimi and DeepSeek take it. A tool_definition in
// a tool_result's content (a ToolSearch answer carrying the definition
// itself, #5404) joins the tools as its block goes as the reference a
// tool_result takes. A body with none is sent as it was.
func WithoutDeferredTools(body []byte) []byte {
	if !HasDeferredTools(body) {
		return body
	}
	var v struct {
		Messages []json.RawMessage `json:"messages"`
		Tools    []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	have := make(map[string]bool, len(v.Tools))
	for _, tool := range v.Tools {
		have[fastjson.TopGet(tool, "name").String()] = true
	}
	tools := v.Tools
	out := make([]json.RawMessage, 0, len(v.Messages))
	for _, raw := range v.Messages {
		c := fastjson.TopGet(raw, "content")
		if !c.IsArray() {
			out = append(out, raw)
			continue
		}
		var kept []json.RawMessage
		changed := false
		for _, b := range c.Array() {
			if b.Get("type").String() == "tool_addition" && b.Get("tool.type").String() == "tool_definition" {
				def := b.Get("tool.definition")
				if name := def.Get("name"); def.IsObject() && name.Type == gjson.String && name.String() != "" && !have[name.String()] {
					tools = append(tools, json.RawMessage(def.Raw))
					have[name.String()] = true
				}
			}
			if b.Get("type").String() == "tool_result" && strings.Contains(b.Get("content").Raw, `"tool_definition"`) {
				// a ToolSearch answer carrying the definition itself: the
				// definition joins the tools and the block goes as the
				// reference the result takes (#5404)
				if fixed, added := resultDefinitionRef(b, have); fixed != nil {
					tools = append(tools, added...)
					kept = append(kept, fixed)
					changed = true
					continue
				}
			}
			if !DeferredBlock(b.Get("type").String()) {
				kept = append(kept, json.RawMessage(b.Raw))
			}
		}
		if !changed && len(kept) == len(c.Array()) {
			out = append(out, raw)
			continue
		}
		if len(kept) == 0 {
			continue // it said only that tools came or went
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return body
		}
		content, err := fastjson.MarshalPlain(kept)
		if err != nil {
			return body
		}
		m["content"] = content
		b, err := fastjson.MarshalPlain(m)
		if err != nil {
			return body
		}
		out = append(out, b)
	}
	fields := map[string]any{"messages": out}
	if len(tools) != len(v.Tools) {
		fields["tools"] = tools
	}
	return fastjson.WithFields(body, fields)
}

// resultDefinitionRef is a tool_result whose content carries a
// tool_definition, the ToolSearch answer of newer Claude Code builds: each
// definition joins the request's tools (have dedupes by name) and the
// block goes back as the tool_reference a tool_result's content takes.
// DeepSeek's Anthropic endpoint refuses the definition there with
// "unknown variant `tool_definition`, expected `tool_reference`", and a
// reference only once the tool is on the tools list (#5404, a 2026-11-05
// check against api.deepseek.com). nil when the result can't be read, or
// a definition in it has no name: it goes as it came.
func resultDefinitionRef(b gjson.Result, have map[string]bool) (json.RawMessage, []json.RawMessage) {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(b.Raw), &m) != nil {
		return nil, nil
	}
	content := b.Get("content")
	if !content.IsArray() {
		return nil, nil
	}
	var added []json.RawMessage
	items := make([]json.RawMessage, 0, len(content.Array()))
	for _, item := range content.Array() {
		if item.Get("type").String() != "tool_definition" {
			items = append(items, json.RawMessage(item.Raw))
			continue
		}
		def := item.Get("definition")
		name := def.Get("name").String()
		if name == "" {
			return nil, nil // a definition without a name: the result goes as it came
		}
		if def.IsObject() && !have[name] {
			added = append(added, json.RawMessage(def.Raw))
			have[name] = true
		}
		ref, err := fastjson.MarshalPlain(map[string]string{"type": "tool_reference", "tool_name": name})
		if err != nil {
			return nil, nil
		}
		items = append(items, ref)
	}
	cb, err := fastjson.MarshalPlain(items)
	if err != nil {
		return nil, nil
	}
	m["content"] = cb
	out, err := fastjson.MarshalPlain(m)
	if err != nil {
		return nil, nil
	}
	return out, added
}

// ToolLoadedText is what a model is told of a tool ToolSearch loaded, where
// the tool_reference that names it can't go as it is.
func ToolLoadedText(name string) string {
	return "Tool " + name + " is loaded and can be called now."
}

// ToolRefs are the tools a tool_result's content names in tool_reference
// blocks, as Claude Code's ToolSearch answers, in their order.
func ToolRefs(content json.RawMessage) []string {
	if !fastjson.BodyHas(content, `"tool_reference"`) {
		return nil
	}
	var names []string
	gjson.ParseBytes(content).ForEach(func(_, b gjson.Result) bool {
		if n := b.Get("tool_name").String(); b.Get("type").String() == "tool_reference" && n != "" {
			names = append(names, n)
		}
		return true
	})
	return names
}

// refsOnly is a tool_result's content that is tool_reference blocks and
// nothing else, as ToolSearch answers.
func refsOnly(c gjson.Result) bool {
	if !c.IsArray() || len(c.Array()) == 0 {
		return false
	}
	only := true
	c.ForEach(func(_, b gjson.Result) bool {
		only = b.Get("type").String() == "tool_reference"
		return only
	})
	return only
}

// HasRefsOnlyResult is a request with a tool_result holding only
// tool_reference blocks.
func HasRefsOnlyResult(body []byte) bool {
	if !fastjson.BodyHas(body, `"tool_reference"`) {
		return false
	}
	found := false
	fastjson.GetIn(body, "messages").ForEach(func(_, m gjson.Result) bool {
		m.Get("content").ForEach(func(_, b gjson.Result) bool {
			found = b.Get("type").String() == "tool_result" && refsOnly(b.Get("content"))
			return !found
		})
		return !found
	})
	return found
}

// WithRefsSaid is body with a text block first in each tool_result that
// holds only tool_reference blocks, naming the tools they load; the
// references stay after it. A body with none is sent as it was.
func WithRefsSaid(body []byte) []byte {
	if !HasRefsOnlyResult(body) {
		return body
	}
	var v struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	out := make([]json.RawMessage, 0, len(v.Messages))
	for _, raw := range v.Messages {
		c := fastjson.TopGet(raw, "content")
		if !c.IsArray() {
			out = append(out, raw)
			continue
		}
		changed := false
		blocks := make([]json.RawMessage, 0, len(c.Array()))
		for _, b := range c.Array() {
			rc := b.Get("content")
			if b.Get("type").String() != "tool_result" || !refsOnly(rc) {
				blocks = append(blocks, json.RawMessage(b.Raw))
				continue
			}
			var said []string
			for _, r := range rc.Array() {
				said = append(said, ToolLoadedText(r.Get("tool_name").String()))
			}
			content := []any{map[string]any{"type": "text", "text": strings.Join(said, "\n")}}
			for _, r := range rc.Array() {
				content = append(content, json.RawMessage(r.Raw))
			}
			var m map[string]json.RawMessage
			if json.Unmarshal([]byte(b.Raw), &m) != nil {
				return body
			}
			cb, err := fastjson.MarshalPlain(content)
			if err != nil {
				return body
			}
			m["content"] = cb
			nb, err := fastjson.MarshalPlain(m)
			if err != nil {
				return body
			}
			blocks = append(blocks, nb)
			changed = true
		}
		if !changed {
			out = append(out, raw)
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return body
		}
		cb, err := fastjson.MarshalPlain(blocks)
		if err != nil {
			return body
		}
		m["content"] = cb
		nb, err := fastjson.MarshalPlain(m)
		if err != nil {
			return body
		}
		out = append(out, nb)
	}
	return fastjson.WithFields(body, map[string]any{"messages": out})
}

// RefsRefused is a refusal that names tool_reference other than as what
// the endpoint expected.
func RefsRefused(errBody []byte) bool {
	if !fastjson.BodyHas(errBody, "tool_reference") {
		return false
	}
	return refsNamed.Match(refsExpected.ReplaceAll(errBody, nil))
}

// HasResultRefs is a request with a tool_reference block in a
// tool_result's content.
func HasResultRefs(body []byte) bool {
	if !fastjson.BodyHas(body, `"tool_reference"`) {
		return false
	}
	found := false
	fastjson.GetIn(body, "messages").ForEach(func(_, m gjson.Result) bool {
		found = MsgRefs(m)
		return !found
	})
	return found
}

// holdsRef is a tool_result's content with a tool_reference block in it.
func holdsRef(c gjson.Result) bool {
	if !c.IsArray() || !strings.Contains(c.Raw, `"tool_reference"`) {
		return false
	}
	found := false
	c.ForEach(func(_, b gjson.Result) bool {
		found = b.Get("type").String() == "tool_reference"
		return !found
	})
	return found
}

// WithRefsAsText is body with each tool_reference block in a tool_result's
// content as a text block saying the tool is loaded (ToolLoadedText), and
// the tools they name without defer_loading, offered from the start as the
// endpoint can't load them by reference. The tool_use/tool_result pairing
// stays. A body with none is sent as it was.
func WithRefsAsText(body []byte) []byte {
	if !HasResultRefs(body) {
		return body
	}
	var v struct {
		Messages []json.RawMessage `json:"messages"`
		Tools    []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	named := map[string]bool{}
	out := make([]json.RawMessage, 0, len(v.Messages))
	for _, raw := range v.Messages {
		c := fastjson.TopGet(raw, "content")
		if !c.IsArray() {
			out = append(out, raw)
			continue
		}
		changed := false
		blocks := make([]json.RawMessage, 0, len(c.Array()))
		for _, b := range c.Array() {
			rc := b.Get("content")
			if b.Get("type").String() != "tool_result" || !holdsRef(rc) {
				blocks = append(blocks, json.RawMessage(b.Raw))
				continue
			}
			content := make([]json.RawMessage, 0, len(rc.Array()))
			for _, r := range rc.Array() {
				if r.Get("type").String() != "tool_reference" {
					content = append(content, json.RawMessage(r.Raw))
					continue
				}
				name := r.Get("tool_name").String()
				if name == "" {
					continue // names nothing to say
				}
				named[name] = true
				t, err := fastjson.MarshalPlain(map[string]string{"type": "text", "text": ToolLoadedText(name)})
				if err != nil {
					return body
				}
				content = append(content, t)
			}
			var m map[string]json.RawMessage
			if json.Unmarshal([]byte(b.Raw), &m) != nil {
				return body
			}
			cb, err := fastjson.MarshalPlain(content)
			if err != nil {
				return body
			}
			m["content"] = cb
			nb, err := fastjson.MarshalPlain(m)
			if err != nil {
				return body
			}
			blocks = append(blocks, nb)
			changed = true
		}
		if !changed {
			out = append(out, raw)
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return body
		}
		cb, err := fastjson.MarshalPlain(blocks)
		if err != nil {
			return body
		}
		m["content"] = cb
		nb, err := fastjson.MarshalPlain(m)
		if err != nil {
			return body
		}
		out = append(out, nb)
	}
	fields := map[string]any{"messages": out}
	toolsChanged := false
	tools := make([]json.RawMessage, 0, len(v.Tools))
	for _, t := range v.Tools {
		if !named[fastjson.TopGet(t, "name").String()] || !fastjson.TopGet(t, "defer_loading").Exists() {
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
		toolsChanged = true
	}
	if toolsChanged {
		fields["tools"] = tools
	}
	return fastjson.WithFields(body, fields)
}

// PlaceholderTool is the tool Claude Code keeps on the list while tool
// search is on: "Reserved placeholder that keeps deferred tool loading
// active; never call this tool.", marked defer_loading. Only an endpoint
// that loads tools in place reads it so.
const PlaceholderTool = "DeferredToolPlaceholder"

// DeclaresDeferred is a provider sent Claude Code's deferred tools
// declared (withToolsDeclared) on its Anthropic API: a plugin's whose
// config hook doesn't say its upstream takes them in place (#7350). A
// plugin speaks Messages to magpie whatever its vendor reads, and one
// that writes the tools into its vendor's prompt (Devin's) is never
// refused for them, so no refusal could teach magpie.
func DeclaresDeferred(p provider.Provider, to provider.Protocol) bool {
	return to == provider.Anthropic && p.IsPlugin() && !p.PluginTakesDeferred()
}

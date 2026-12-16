package wire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/grok"
)

type AnthropicBlock struct {
	Type string `json:"type"`
	// text
	Text string `json:"text,omitempty"`
	// image
	Source *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type,omitempty"`
		Data      string `json:"data,omitempty"`
		URL       string `json:"url,omitempty"`
	} `json:"source,omitempty"`
	// tool_use
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	// tool_result
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	// thinking
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`
	// a prompt-cache breakpoint: the prompt up to here is cached
	CacheControl map[string]string `json:"cache_control,omitempty"`
	// Sealed: a redacted_thinking block as Anthropic wrote it, which goes
	// back as it came (Part.Sealed, #1445)
	Sealed json.RawMessage `json:"-"`
}

// MarshalJSON writes a thinking block's text even when it is empty.
// Messages requires the field: a signed block with no text (Claude Code's
// thinking when its display is omitted) sent without it is refused,
// "messages.N.content.0.thinking.thinking: Field required" (#1447). Every
// other block keeps its omitempty fields.
func (b AnthropicBlock) MarshalJSON() ([]byte, error) {
	type plain AnthropicBlock
	if len(b.Sealed) > 0 {
		return b.Sealed, nil
	}
	if b.Type != "thinking" {
		return json.Marshal(plain(b))
	}
	// a thinking block always says its signature, empty for one magpie
	// sends unsigned (NoReasoning, or a turn's thinking replayed): the
	// Messages API schema has it as a string, and OpenRouter's endpoint
	// turns a block without one away (#2883)
	return json.Marshal(struct {
		plain
		Thinking  string `json:"thinking"`
		Signature string `json:"signature"`
	}{plain(b), b.Thinking, b.Signature})
}

// Ephemeral marks a prompt-cache breakpoint.
var Ephemeral = map[string]string{"type": "ephemeral"}

type AnthropicRequest struct {
	Model        string          `json:"model"`
	System       json.RawMessage `json:"system,omitempty"`
	CacheControl json.RawMessage `json:"cache_control,omitempty"`
	Messages     []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Type         string          `json:"type,omitempty"`
		Name         string          `json:"name"`
		Description  string          `json:"description,omitempty"`
		InputSchema  json.RawMessage `json:"input_schema,omitempty"`
		Strict       bool            `json:"strict,omitempty"`
		CacheControl json.RawMessage `json:"cache_control,omitempty"`
		DeferLoading bool            `json:"defer_loading,omitempty"`
		// an advisor's (advisor_20260301): the model it runs on
		Model string `json:"model,omitempty"`
		// a web_search tool's domain restrictions
		AllowedDomains []string `json:"allowed_domains,omitempty"`
		BlockedDomains []string `json:"blocked_domains,omitempty"`
	} `json:"tools,omitempty"`
	ToolChoice *struct {
		Type                   string `json:"type"`
		Name                   string `json:"name,omitempty"`
		DisableParallelToolUse bool   `json:"disable_parallel_tool_use,omitempty"`
	} `json:"tool_choice,omitempty"`
	MaxTokens     int      `json:"max_tokens"`
	Temperature   *float64 `json:"temperature,omitempty"`
	TopP          *float64 `json:"top_p,omitempty"`
	StopSequences []string `json:"stop_sequences,omitempty"`
	Stream        bool     `json:"stream,omitempty"`
	Thinking      *struct {
		Type         string `json:"type"`
		BudgetTokens int    `json:"budget_tokens,omitempty"`
	} `json:"thinking,omitempty"`
	OutputConfig *struct {
		Effort string `json:"effort,omitempty"`
		Format *struct {
			Type   string          `json:"type"`
			Schema json.RawMessage `json:"schema"`
		} `json:"format,omitempty"`
	} `json:"output_config,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
	Speed      string          `json:"speed,omitempty"` // "fast": Claude's fast mode
	Safeguards json.RawMessage `json:"safeguards,omitempty"`
}

func AnthropicFactBlocksInto(out []ir.Part, arr []byte) ([]ir.Part, bool) {
	base := len(out)
	for ei := fastjson.SkipSpace(arr, 1); ei < len(arr) && arr[ei] != ']'; {
		es := ei
		ei = fastjson.SkipValue(arr, ei)
		el := arr[es:ei]
		if len(el) == 0 || bytes.Equal(el, []byte("null")) {
			goto nextElem
		}
		if el[0] != '{' {
			return out[:base], false
		}
		{
			var typ, textRaw, sourceRaw []byte
			for ki := fastjson.SkipSpace(el, 1); ki < len(el) && el[ki] != '}'; {
				ks := ki
				ki = fastjson.SkipString(el, ki)
				k := el[ks:ki]
				ki = fastjson.SkipSpace(el, ki)
				ki = fastjson.SkipSpace(el, ki+1) // ':'
				vs := ki
				ki = fastjson.SkipValue(el, ki)
				v := el[vs:ki]
				if len(v) == 0 {
					return out[:base], false
				}
				switch {
				case fastjson.KeyIs(k, "type"):
					if v[0] != '"' && v[0] != 'n' {
						return out[:base], false
					}
					if s, sok := fastjson.StringBytes(v); sok {
						typ = s
					}
				case fastjson.KeyIs(k, "text"):
					if v[0] != '"' && v[0] != 'n' {
						return out[:base], false
					}
					textRaw = v
				case fastjson.KeyIs(k, "source"):
					if v[0] != '{' && v[0] != 'n' {
						return out[:base], false
					}
					sourceRaw = v
				case fastjson.KeyIs(k, "id"), fastjson.KeyIs(k, "name"), fastjson.KeyIs(k, "tool_use_id"),
					fastjson.KeyIs(k, "thinking"), fastjson.KeyIs(k, "signature"):
					if v[0] != '"' && v[0] != 'n' {
						return out[:base], false
					}
				case fastjson.KeyIs(k, "is_error"):
					if v[0] != 't' && v[0] != 'f' && v[0] != 'n' {
						return out[:base], false
					}
				case fastjson.KeyIs(k, "cache_control"):
					if v[0] != '{' && v[0] != 'n' {
						return out[:base], false
					}
				case fastjson.KeyIs(k, "input"), fastjson.KeyIs(k, "content"):
				case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "text"),
					fastjson.IsFoldOnlyKey(k, "source"), fastjson.IsFoldOnlyKey(k, "id"),
					fastjson.IsFoldOnlyKey(k, "name"), fastjson.IsFoldOnlyKey(k, "tool_use_id"),
					fastjson.IsFoldOnlyKey(k, "thinking"), fastjson.IsFoldOnlyKey(k, "signature"),
					fastjson.IsFoldOnlyKey(k, "is_error"), fastjson.IsFoldOnlyKey(k, "cache_control"):
					return out[:base], false
				}
				ki = fastjson.SkipSpace(el, ki)
				if ki >= len(el) || el[ki] != ',' {
					break
				}
				ki = fastjson.SkipSpace(el, ki+1)
			}
			var srcType, srcData, srcURL []byte
			if len(sourceRaw) > 0 && sourceRaw[0] == '{' {
				for si := fastjson.SkipSpace(sourceRaw, 1); si < len(sourceRaw) && sourceRaw[si] != '}'; {
					ss := si
					si = fastjson.SkipString(sourceRaw, si)
					k := sourceRaw[ss:si]
					si = fastjson.SkipSpace(sourceRaw, si)
					si = fastjson.SkipSpace(sourceRaw, si+1) // ':'
					vs := si
					si = fastjson.SkipValue(sourceRaw, si)
					v := sourceRaw[vs:si]
					if len(v) == 0 {
						return out[:base], false
					}
					switch {
					case fastjson.KeyIs(k, "type"):
						if v[0] != '"' && v[0] != 'n' {
							return out[:base], false
						}
						if s, sok := fastjson.StringBytes(v); sok {
							srcType = s
						}
					case fastjson.KeyIs(k, "media_type"):
						if v[0] != '"' && v[0] != 'n' {
							return out[:base], false
						}
					case fastjson.KeyIs(k, "data"):
						if v[0] != '"' && v[0] != 'n' {
							return out[:base], false
						}
						srcData = v
					case fastjson.KeyIs(k, "url"):
						if v[0] != '"' && v[0] != 'n' {
							return out[:base], false
						}
						srcURL = v
					case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "media_type"),
						fastjson.IsFoldOnlyKey(k, "data"), fastjson.IsFoldOnlyKey(k, "url"):
						return out[:base], false
					}
					si = fastjson.SkipSpace(sourceRaw, si)
					if si >= len(sourceRaw) || sourceRaw[si] != ',' {
						break
					}
					si = fastjson.SkipSpace(sourceRaw, si+1)
				}
			}
			switch string(typ) {
			case "text":
				var t string
				if len(textRaw) > 0 && textRaw[0] == '"' {
					var sok bool
					if t, sok = fastjson.FactStringView(textRaw); !sok {
						return out[:base], false
					}
				}
				out = append(out, ir.Part{Kind: ir.Text, Text: t, Block: true})
			case "image":
				if len(sourceRaw) > 0 && sourceRaw[0] == '{' {
					out = append(out, ir.Part{Kind: ir.Image, Block: true})
				}
			case "video":
				if len(sourceRaw) > 0 && sourceRaw[0] == '{' {
					src := srcData
					if !fastjson.StringNonEmpty(src) {
						src = srcURL
					}
					if fastjson.DataNonEmpty(src) {
						out = append(out, ir.Part{Kind: ir.File, Block: true})
					}
				}
			case "document":
				if len(sourceRaw) > 0 && sourceRaw[0] == '{' {
					switch {
					case string(srcType) == "text":
						var t string
						if len(srcData) > 0 && srcData[0] == '"' {
							var sok bool
							if t, sok = fastjson.FactStringView(srcData); !sok {
								return out[:base], false
							}
						}
						out = append(out, ir.Part{Kind: ir.Text, Text: t, Block: true})
					case string(srcType) == "base64" && fastjson.StringNonEmpty(srcData):
						out = append(out, ir.Part{Kind: ir.File, Block: true})
					case fastjson.StringNonEmpty(srcURL):
						out = append(out, ir.Part{Kind: ir.File, Block: true})
					}
				}
			case "tool_result":
				out = append(out, ir.Part{Kind: ir.ToolResult})
			}
		}
	nextElem:
		ei = fastjson.SkipSpace(arr, ei)
		if ei >= len(arr) || arr[ei] != ',' {
			break
		}
		ei = fastjson.SkipSpace(arr, ei+1)
	}
	return out, true
}

// TurnEffort is the last effort a message of an Anthropic request carries
// in its own output_config; "" when none does.
func TurnEffort(body []byte) string {
	if !fastjson.BodyHas(body, `"output_config"`) {
		return ""
	}
	last := ""
	for _, e := range gjson.GetBytes(body, "messages.#.output_config.effort").Array() {
		if v := ir.EffortOf(e.String()); v != "" {
			last = v
		}
	}
	return last
}

// ThinkingOffUnlessAsked says thinking is off when the request doesn't
// mention it. That is what Anthropic's API assumes, but DeepSeek and other
// vendors' Anthropic endpoints think by default, so Claude Code's requests
// for a session title, sent without thinking, spent their tokens thinking.
const ThinkingOffSuffix = `"thinking":{"type":"disabled"}}`

func ThinkingOffUnlessAsked(body []byte) []byte {
	out, _ := thinkingOffWithLong(body, false)
	return out
}

func ThinkingOffUnlessAskedHeld(body []byte) ([]byte, func()) {
	out, pre := thinkingOffWithLong(body, true)
	if pre == nil {
		return out, nil
	}
	return out, fastjson.HoldScoped(out, pre)
}

func thinkingOffWithLong(body []byte, keepLong bool) ([]byte, *fastjson.LongFacts) {
	var oldMembers []fastjson.Span
	if len(body) >= fastjson.MemoMin {
		valid, members := fastjson.LongBody(body)
		if !valid || members == nil {
			return body, nil
		}
		oldMembers = members
		lead := fastjson.SkipSpace(body, 0)
		raw := body[lead:]
		for _, m := range members {
			if fastjson.KeyIs(raw[m.K0:m.K1], "thinking") {
				return body, nil
			}
		}
	} else {
		_, found, ok := fastjson.TopMember(body, "thinking")
		if !ok || found {
			return body, nil
		}
	}
	// added at the end, the rest left byte for byte as the agent sent it
	b := bytes.TrimRight(body, " \t\r\n")
	if len(b) < 2 || b[len(b)-1] != '}' {
		return fastjson.WithFields(body, map[string]any{"thinking": map[string]any{"type": "disabled"}}), nil
	}
	needComma := len(oldMembers) > 0
	if oldMembers == nil {
		needComma = len(bytes.TrimSpace(b[:len(b)-1])) > 1
	}
	extra := len(ThinkingOffSuffix)
	if needComma {
		extra++
	}
	out := make([]byte, 0, len(b)-1+extra)
	out = append(out, b[:len(b)-1]...)
	if needComma {
		out = append(out, ',')
	}
	kStart := len(out)
	out = append(out, ThinkingOffSuffix...)
	if keepLong && oldMembers != nil {
		lead := fastjson.SkipSpace(out, 0)
		ks := kStart - lead
		ke := ks + len(`"thinking"`)
		vs := ke + 1 // ':'
		ve := len(out) - 1 - lead
		members := make([]fastjson.Span, len(oldMembers)+1)
		copy(members, oldMembers)
		members[len(oldMembers)] = fastjson.Span{K0: ks, K1: ke, V0: vs, V1: ve}
		return out, &fastjson.LongFacts{N: len(out), Valid: true, Members: members}
	}
	return out, nil
}

// AnthropicReplaysThinking is whether model, served by host's Messages
// API, wants a thinking block on every assistant turn that calls a tool:
// DeepSeek's Anthropic endpoint, thinking (its default, and when asked),
// refuses a tool_use turn with none, "The `content[].thinking` in the
// thinking mode must be passed back to the API", and turns
// redacted_thinking away as a block it doesn't know (422), checked against
// api.deepseek.com/anthropic on 2026-10-11 (#1611). It takes Claude's
// signed thinking, its own, one with no signature and a space.
func AnthropicReplaysThinking(host, model string) bool {
	if host == "api.anthropic.com" || AnthropicModel.MatchString(model) {
		return false
	}
	return strings.Contains(host, "deepseek") || strings.Contains(strings.ToLower(model), "deepseek")
}

// WithThinkingOnToolTurns gives each assistant message of a Messages
// request that has a tool_use, or that answers tool results alone (DeepSeek
// refuses that one too, checked 2026-10-12, #1822), and no thinking block
// one holding NoReasoning, and turns a redacted_thinking block (Claude's, sealed, which
// DeepSeek can't read) into that too, or leaves it out when the message
// has thinking already, for AnthropicReplaysThinking. A Claude Code routing
// group that falls from Claude to DeepSeek sends both (#1611). Every other
// message, and a body with nothing to change, goes byte for byte.
func WithThinkingOnToolTurns(body []byte) []byte {
	if !fastjson.BodyHas(body, `"tool_use"`) && !fastjson.BodyHas(body, `"redacted_thinking"`) {
		return body
	}
	var q map[string]json.RawMessage
	var msgs []json.RawMessage
	if fastjson.DecodeView(body, &q) != nil || fastjson.DecodeView(q["messages"], &msgs) != nil {
		return body
	}
	space := noReasoningBlock()
	var edits map[int]thinkingTurnEdit
	// afterTool: the message before is the user's tool results alone
	afterTool := false
	for i, raw := range msgs {
		var m map[string]json.RawMessage
		var role string
		var blocks []json.RawMessage
		if fastjson.DecodeView(raw, &m) != nil || fastjson.DecodeView(m["role"], &role) != nil {
			afterTool = false
			continue
		}
		if role != "assistant" {
			afterTool = fastjson.DecodeView(m["content"], &blocks) == nil && len(blocks) > 0 &&
				!slices.ContainsFunc(blocks, func(b json.RawMessage) bool {
					var t struct {
						Type string `json:"type"`
					}
					return fastjson.DecodeView(b, &t) != nil || t.Type != "tool_result"
				})
			continue
		}
		after := afterTool
		afterTool = false
		if fastjson.DecodeView(m["content"], &blocks) != nil {
			continue
		}
		var out []json.RawMessage
		thought, called := false, false
		for j, b := range blocks {
			var t struct {
				Type string `json:"type"`
			}
			fastjson.DecodeView(b, &t)
			switch t.Type {
			case "thinking":
				thought = true
			case "tool_use":
				called = true
			case "redacted_thinking":
				if out == nil {
					out = append(make([]json.RawMessage, 0, len(blocks)), blocks[:j]...)
				}
				if thought {
					continue
				}
				b, thought = space, true
			}
			if out != nil {
				out = append(out, b)
			}
		}
		if (called || after) && !thought {
			out = make([]json.RawMessage, 1, len(blocks)+1)
			out[0] = space
			out = append(out, blocks...)
		}
		if out == nil {
			continue
		}
		if edits == nil {
			edits = make(map[int]thinkingTurnEdit)
		}
		edits[i] = thinkingTurnEdit{fields: m, content: out}
	}
	if len(edits) == 0 {
		return body
	}
	// Allow for the inserted blocks and HTML escaping in the final buffer.
	size := len(body) + len(edits)*(len(space)+1)
	for _, c := range []string{"<", ">", "&", "\u2028", "\u2029"} {
		size += (6 - len(c)) * bytes.Count(body, []byte(c))
	}
	out, ok := writeThinkingTurns(make([]byte, 0, size), q, msgs, edits)
	if !ok {
		return body
	}
	return out
}

var noReasoningBlock = sync.OnceValue(func() json.RawMessage {
	b, _ := json.Marshal(AnthropicBlock{Type: "thinking", Thinking: NoReasoning})
	return b
})

type thinkingTurnEdit struct {
	fields  map[string]json.RawMessage
	content []json.RawMessage
}

// writeThinkingTurns writes the same sorted keys, compact values and HTML
// escapes as json.Marshal. The original raw values and edited content blocks
// go directly into the final request buffer.
func writeThinkingTurns(dst []byte, top map[string]json.RawMessage, msgs []json.RawMessage, edits map[int]thinkingTurnEdit) ([]byte, bool) {
	return appendThinkingObject(dst, top, "messages", func(dst []byte) ([]byte, bool) {
		dst = append(dst, '[')
		for i, raw := range msgs {
			if i > 0 {
				dst = append(dst, ',')
			}
			var ok bool
			if edit, changed := edits[i]; changed {
				dst, ok = appendThinkingObject(dst, edit.fields, "content", func(dst []byte) ([]byte, bool) {
					dst = append(dst, '[')
					for j, block := range edit.content {
						if j > 0 {
							dst = append(dst, ',')
						}
						if dst, ok = fastjson.AppendRaw(dst, block, true); !ok {
							return nil, false
						}
					}
					return append(dst, ']'), true
				})
			} else {
				dst, ok = fastjson.AppendRaw(dst, raw, true)
			}
			if !ok {
				return nil, false
			}
		}
		return append(dst, ']'), true
	})
}

func appendThinkingObject(dst []byte, fields map[string]json.RawMessage, replaced string, appendList func([]byte) ([]byte, bool)) ([]byte, bool) {
	var buf [8]string
	keys := buf[:0]
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	dst = append(dst, '{')
	for i, key := range keys {
		if i > 0 {
			dst = append(dst, ',')
		}
		var ok bool
		if dst, ok = fastjson.AppendKey(dst, key, true); !ok {
			return nil, false
		}
		dst = append(dst, ':')
		if key == replaced {
			dst, ok = appendList(dst)
		} else {
			dst, ok = fastjson.AppendRaw(dst, fields[key], true)
		}
		if !ok {
			return nil, false
		}
	}
	return append(dst, '}'), true
}

// AnthropicModel is one of Anthropic's own models, which think only when asked,
// so a request for one is left as the agent sent it.
var AnthropicModel = lazyre.New(`(?i)(?:^|[/.:-])claude-`)

// AlwaysThinks is a vendor refusing to turn a model's thinking off: Z.ai's
// GLM-5.3 answers 1210, "…always engages in thinking…", or, in Chinese
// (ZCode's GLM-5.3-Flash), "该模型始终支持思考，不可关闭" (#699); DashScope's
// own glm-5.3 answers "The value of the enable_thinking parameter is
// restricted to True." MiniMax's MiniMax-M3.1-Flash-Preview answers
// "…requires adaptive thinking; thinking.type="disabled" (including
// reasoning.effort=none) is not allowed (2013)", and Volcengine Ark's
// glm-5.3 "thinking.type `disabled` is not supported by this model"
// (#1141). Kimi Code (China)'s K3.1 answers "…does not support disabled
// thinking mode" (#3739).
var AlwaysThinks = lazyre.New(`(?i)always engages in thinking|thinking (?:can ?not|can't) be (?:disabled|turned off)|enable_thinking[^"]{0,60}restricted to true|始终(?:支持|开启|启用)?思考|思考[^"]{0,20}(?:不可|无法|不能)关闭|requires adaptive thinking\W+thinking\.type\W+disabled\W+\(including reasoning\.effort=none\) is not allowed|thinking\.type \x60disabled\x60 is not supported by this model|does not support disabled thinking mode`)

// ThinksOnlyWhenAsked is a model that takes thinking turned off on the
// Messages API whatever its levels: one of Anthropic's own (AnthropicModel,
// or a relay's opus-5.5). Another vendor's model there takes it off only
// when none is among its levels; without it, it always thinks, and GLM-5.3
// turns thinking disabled away (#699).
func ThinksOnlyWhenAsked(model string) bool {
	return AnthropicModel.MatchString(model) || claudeVersion.MatchString(strings.ToLower(model))
}

// WithoutThinkingOff is body with its thinking left to the model, when it
// says thinking is off; false when it doesn't.
func WithoutThinkingOff(body []byte) ([]byte, bool) {
	var q map[string]json.RawMessage
	var th struct {
		Type string `json:"type"`
	}
	if fastjson.Decode(body, &q) != nil || fastjson.Decode(q["thinking"], &th) != nil || th.Type != "disabled" {
		return nil, false
	}
	delete(q, "thinking")
	out, err := fastjson.Marshal(q)
	return out, err == nil
}

// claudeVersion finds the family's version in a Claude model id however a
// relay spells it: claude-opus-4-6, claude-opus-5, anthropic.claude-sonnet-4.6-v1,
// a relay's opus-5.5, claude-fable-5-1, or the old order, claude-3-7-sonnet.
var claudeVersion = lazyre.New(`(?:^|[^a-z0-9])(?:claude-)?(?:opus|sonnet|haiku|fable|mythos)-(\d{1,2})(?:[-.](\d{1,2}))?(?:[^0-9]|$)|claude-(\d+)(?:[-.](\d))?-(?:opus|sonnet|haiku)`)

// AdaptiveOnly is a Claude model from 4.6 on, which thinks adaptively:
// claude-opus-5-5 refuses thinking.type=enabled with a budget ("requires
// adaptive thinking"), as do Fable and Mythos 5 and 5.1, whose adaptive
// thinking is always on, so how hard it thinks goes in output_config.effort.
func AdaptiveOnly(model string) bool {
	major, minor, ok := ClaudeVersionOf(model)
	return ok && (major > 4 || major == 4 && minor >= 6)
}

// ClaudeTakesEffort is a Claude that takes output_config.effort, with
// thinking on or not, without a beta header: every Claude from 4.6 on
// (platform.claude.com/docs/en/build-with-claude/effort: effort applies
// to every output token, with or without thinking). Opus 4.5 takes it
// only under its effort beta, and older ones turn it away, so they are
// sent none they weren't sent before.
func ClaudeTakesEffort(model string) bool { return AdaptiveOnly(model) }

// NoXhigh is a Claude that thinks only adaptively but has no xhigh effort,
// Opus and Sonnet 4.6, so it is asked max in its place. Every later one
// takes xhigh (platform.claude.com/docs/en/build-with-claude/effort), and
// max there spends without limit.
func NoXhigh(model string) bool {
	major, minor, ok := ClaudeVersionOf(model)
	return ok && major == 4 && minor == 6
}

// ClaudeVersionOf is a Claude model's version as claudeVersion reads it;
// ok is false for a model it doesn't read as a Claude.
func ClaudeVersionOf(model string) (major, minor int, ok bool) {
	m := claudeVersion.FindStringSubmatch(strings.ToLower(model))
	if m == nil {
		return 0, 0, false
	}
	v := m[1:3]
	if m[3] != "" {
		v = m[3:5]
	}
	major, _ = strconv.Atoi(v[0])
	minor, _ = strconv.Atoi(v[1])
	return major, minor, true
}

// WithAdaptiveThinking is an Anthropic request as a model that thinks only
// adaptively takes it: thinking.type=enabled with a budget — sent by an
// agent that doesn't know the model (its name in magpie, an alias, or a
// group's member, mapped to the vendor's later), or by magpie fitting an
// effort to it — goes as thinking.type=adaptive, with the budget as the
// effort it is nearest in output_config.effort unless one is there (Keenc
// on Discord: claude-opus-5-5 answered 400). Read off the model the body
// is sent with, the vendor's own name; any other request, older Claudes'
// included, goes as it came, and "disabled" stays. The thinking enabled
// shows (display "summarized" by default) is still shown: Opus 4.7 and
// later leave it out of adaptive thinking unless asked (#1485), so it is
// asked for unless the request names its own display. A provider that
// refuses display has it taken out after (withoutRefusedShapes).
func WithAdaptiveThinking(body []byte) []byte {
	if !AdaptiveOnly(fastjson.TopGet(body, "model").String()) {
		return body
	}
	return AsAdaptive(body)
}

// AsAdaptive is body's thinking "enabled" made adaptive as WithAdaptiveThinking
// makes it, whatever the model's name: for a model its upstream said takes
// thinking adaptively alone (adaptiveNeededRefusal).
func AsAdaptive(body []byte) []byte {
	th := fastjson.TopGet(body, "thinking")
	if th.Get("type").String() != "enabled" {
		return body
	}
	thinking := map[string]any{"type": "adaptive", "display": "summarized"}
	if d := th.Get("display"); d.Exists() {
		thinking["display"] = d.Value()
	}
	fields := map[string]any{"thinking": thinking}
	// a level a turn's message carries is the one asked: a top-level effort
	// made of the budget would be read first by the next magpie, and by
	// parseAnthropicRequest, over it (a High asked as 31999 went on as max;
	// DIYgod on X)
	if fastjson.TopGet(body, "output_config").Get("effort").String() == "" && TurnEffort(body) == "" {
		if e := ir.EffortOfBudget(int(th.Get("budget_tokens").Int())); e != "" {
			if e == "xhigh" {
				e = "max" // a budget can't tell xhigh from max (ir.BudgetOf), and 4.6 has no xhigh
			}
			oc, _ := fastjson.TopGet(body, "output_config").Value().(map[string]any)
			if oc == nil {
				oc = map[string]any{}
			}
			oc["effort"] = e
			fields["output_config"] = oc
		}
	}
	return fastjson.WithFields(body, fields)
}

// claudeLine finds a Claude model's family and version however a relay
// spells it: claude-sonnet-5-5, claude-sonnet-5.5, a relay's sonnet-5.5,
// Bedrock's anthropic.claude-sonnet-5-5-v1:0, Vertex's
// claude-sonnet-5-5@20261001, claude-fable-5-1.
var claudeLine = lazyre.New(`(?:^|[^a-z0-9])(?:claude-)?(opus|sonnet|haiku|fable|mythos)-(\d{1,2})(?:[-.](\d{1,2}))?(?:[^0-9]|$)`)

// thinkingOff is how a Claude model takes thinking turned off.
type thinkingOff int

const (
	offUnknown      thinkingOff = iota // not a model these rules know: as sent
	OffTaken                           // thinking.type=disabled at any effort
	OffUpToHigh                        // disabled at effort high or below: Opus 5, Haiku 5.5
	OffBetweenTools                    // disabled refused, between_tools asked for: Sonnet 5.5
	OffNever                           // thinking can't be turned off: Opus 5.5, Fable 5, Mythos 5
)

// ThinkingOffOf is how model takes thinking turned off, from Anthropic's
// own rules: Sonnet 5.5 answers disabled with 400 "To turn thinking off on
// this model, send "thinking": {"type": "between_tools"}…" and takes
// between_tools at effort high or below; Opus 5.5 and the Fable and
// Mythos models refuse disabled at every effort, so thinking is left out
// (they think adaptively); Opus 5 and Haiku 5.5 refuse it at xhigh and
// max. Every other Claude takes it as sent, and between_tools on none of
// them. A model of a later line than these is offUnknown, left as sent.
func ThinkingOffOf(model string) thinkingOff {
	m := claudeLine.FindStringSubmatch(strings.ToLower(model))
	if m == nil {
		return offUnknown
	}
	major, _ := strconv.Atoi(m[2])
	minor, _ := strconv.Atoi(m[3])
	family := m[1]
	switch {
	case family == "fable" || family == "mythos":
		if major == 5 {
			return OffNever
		}
	case major < 5:
		return OffTaken
	case major == 5 && minor == 0:
		if family == "opus" {
			return OffUpToHigh
		}
		return OffTaken // Sonnet 5, Haiku 5
	case major == 5 && minor == 5:
		switch family {
		case "sonnet":
			return OffBetweenTools
		case "opus":
			return OffNever
		case "haiku":
			return OffUpToHigh
		}
	}
	return offUnknown
}

// AsksBetweenTools is Sonnet 5.5's answer to thinking turned off, asking
// for between_tools: "To turn thinking off on this model, send "thinking":
// {"type": "between_tools"} instead of {"type": "disabled"}" as relays
// pass it on (#1454), or the API's "Use "thinking.type.between_tools" for
// the lowest thinking setting".
var AsksBetweenTools = lazyre.New(`(?i)between_tools\W+instead of|use\W+thinking\.type\.between_tools`)

// ThinkingOffRefused is a Claude refusing thinking turned off at any
// effort, as Opus 5.5 does: ""thinking.type.disabled" is not supported for
// this model. Use "thinking.type.adaptive"…".
var ThinkingOffRefused = lazyre.New(`(?i)thinking\.type\.disabled\W+is not supported`)

// SamplingRefused is a Claude that answers temperature, top_p or top_k
// with a 400, by Anthropic's rules: Opus 4.7, 4.8, 5 and 5.5, Fable 5 and
// Mythos 5 refuse them at any value; Sonnet 5 and 5.5 refuse a value but
// their default; Haiku 5.5 takes only temperature 1 and top_p 0.99, never
// both, and no top_k ("`temperature` is deprecated for this model", #1454).
// Left out, each model samples at its default. Older Claudes, Haiku 4.5
// and Opus 4.6 among them, take all three; a later line than these is
// left as sent.
func SamplingRefused(model string) bool {
	m := claudeLine.FindStringSubmatch(strings.ToLower(model))
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[2])
	minor, _ := strconv.Atoi(m[3])
	switch m[1] {
	case "fable", "mythos":
		return major == 5
	case "opus":
		return major == 4 && minor >= 7 || major == 5 && (minor == 0 || minor == 5)
	case "sonnet":
		return major == 5 && (minor == 0 || minor == 5)
	case "haiku":
		return major == 5 && minor == 5
	}
	return false
}

func HasSampling(body []byte) bool {
	return fastjson.TopGet(body, "temperature").Exists() || fastjson.TopGet(body, "top_p").Exists() || fastjson.TopGet(body, "top_k").Exists()
}

// SamplingDeprecated is a Claude refusing a sampling parameter, as Haiku
// 5.5 does: "`temperature` is deprecated for this model." (and `top_p`,
// `top_k`), or an upstream in OpenAI's words, as Copilot answers its Auto
// pick: "Unsupported parameter: 'temperature' is not supported with this
// model." (plugins#2053).
var SamplingDeprecated = lazyre.New("(?i)\\b(?:temperature|top_p|top_k)`?\\W+is (?:deprecated|not supported) (?:for|with) this model")

// AdaptiveThinking is AdaptiveOnly for agents told how to ask a model: a
// Claude that takes thinking.type=adaptive and an effort, never a budget.
func AdaptiveThinking(model string) bool { return AdaptiveOnly(model) }

// EffortInOutputConfig is a model that takes how hard it thinks from
// output_config.effort, beside thinking turned on, as ZCode asks it: Z.ai's
// GLM-5.2 and GLM-5.3 on their Anthropic endpoints. A budget alone leaves
// them at their own default. MiniMax's MiniMax-M3.1-Flash and its
// -Preview, which think at low…max (MiniMax Code's catalog: forced_on),
// are asked the same way as MiniMax Code asks them: a budget alone gave
// medium to max one budget under an 8192 cap, so the level was lost
// (shin4 on plugins#316).
//
// GPT models are asked so too, on whatever Messages endpoint serves them (a
// relay the user set up): a relay that maps Messages onto OpenAI reads the
// level from output_config.effort, and a budget alone left every request at
// its default, medium (zxz8009195489 on Discord, 2026-11-04).
var EffortInOutputConfig = lazyre.New(`(?i)glm-5\.[23](?:$|[-.:/\[])|minimax-m3\.1-flash(?:$|[-.:/\[])|(?:^|[^a-z0-9])gpt-\d`)

// DeepSeekHost is DeepSeek's own API, whose Anthropic endpoint
// (api.deepseek.com/anthropic) takes the effort in output_config.
const DeepSeekHost = provider.DeepSeekHost

// IsDeepSeekAnthropic is whether the request goes to DeepSeek's own
// Anthropic endpoint, whose shape is checked against the host, not the
// preset: a "deepseek" provider pointed at another host is that host's
// shape, and it learns from that endpoint's refusals as any other does.
func IsDeepSeekAnthropic(p provider.Provider, to provider.Protocol) bool {
	return provider.HostOf(p.Base(to)) == DeepSeekHost
}

// DeepseekEfforts are the levels DeepSeek's models think at: its thinking
// guide maps minimal to low, medium and xhigh to high, and ultra to max.
// A budget a client sent is fitted to them when the model's own list is
// unknown, so 32000 (max, as ir.BudgetOf gives it) asks max, not xhigh,
// which DeepSeek would read as high.
var DeepseekEfforts = []string{"low", "high", "max"}

// OutputEffortAt is EffortInOutputConfig for a model at host: those
// models anywhere, and every model on DeepSeek's own endpoint. DeepSeek's
// Anthropic API docs (api-docs.deepseek.com/guides/anthropic_api, read
// 2026-10-23) list thinking as "Supported (budget_tokens is ignored)" and
// output_config as "Only effort is supported", and its thinking guide
// (guides/thinking_mode) names output_config.effort as the Anthropic
// format's effort control: a budget alone left DSH's low and max at
// DeepSeek's default, high (#3298). Another host serving a DeepSeek model
// is not covered by those docs and goes as it did.
func OutputEffortAt(host, model string) bool {
	return host == DeepSeekHost || EffortInOutputConfig.MatchString(model)
}

// AdaptiveWithEffort is, for agents told how to ask a model, one of
// EffortInOutputConfig's that takes thinking adaptive with its level in
// output_config.effort: Z.ai's GLM-5.2 and GLM-5.3 (tried live on GLM-5.3,
// 10-24: max thought about three times high's). An agent whose budget
// can't say max (pi-ai clamps it to high's) asks them so. MiniMax's
// M3.1-Flash isn't, until it is tried (#3496).
func AdaptiveWithEffort(model string) bool { return glmOutputEffort.MatchString(model) }

// glmOutputEffort is EffortInOutputConfig's Z.ai half.
var glmOutputEffort = lazyre.New(`(?i)glm-5\.[23](?:$|[-.:/\[])`)

// ImageBlock is an image as an Anthropic block: inline, or by its URL.
func ImageBlock(p ir.Part) AnthropicBlock {
	b := AnthropicBlock{Type: "image"}
	b.Source = &struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type,omitempty"`
		Data      string `json:"data,omitempty"`
		URL       string `json:"url,omitempty"`
	}{}
	if p.URL != "" && p.Data == "" {
		b.Source.Type, b.Source.URL = "url", p.URL
	} else {
		b.Source.Type, b.Source.MediaType, b.Source.Data = "base64", p.MediaType, p.Data
	}
	return b
}

// AnthropicMessage is one message of a request built for a Messages upstream.
type AnthropicMessage struct {
	Role    string           `json:"role"`
	Content []AnthropicBlock `json:"content"`
}

// InterruptedTool is what an unanswered call gets, as PairToolMessages and
// PairToolItems make for the Chat and Responses paths.
const InterruptedTool = "[The result of this tool call is unavailable: the turn was interrupted.]"

// PairToolBlocks mends the tool exchange of a request built for a Messages
// upstream, as PairToolMessages does for a Chat one (#554) and
// PairToolItems for a relayed Responses request (#1341): Anthropic refuses
// a tool_use the next message's tool_results don't answer ("`tool_use` ids
// were found without `tool_result` blocks immediately after") and a
// tool_result naming a call it never saw ("unexpected `tool_use_id` found
// in `tool_result` blocks") — an interrupted turn or a client that dropped
// its calls leaves both behind, and a relay serving Claude over Messages
// passes the refusal on. A call left unanswered gets a synthetic result in
// the user message that follows, or one of its own where none does; an
// answer to no call becomes a text block, keeping what it said. A
// well-formed exchange is built exactly as it was.
func PairToolBlocks(msgs []AnthropicMessage) []AnthropicMessage {
	out := make([]AnthropicMessage, 0, len(msgs))
	var pending []string          // the calls of the assistant message in hand
	open := map[string]bool{}     // which of them stand
	answered := map[string]bool{} // pending calls a result answered

	// synthetic is a call's missing result
	synthetic := func(id string) AnthropicBlock {
		c, _ := json.Marshal(InterruptedTool)
		return AnthropicBlock{Type: "tool_result", ToolUseID: id, Content: c, IsError: true}
	}
	// closeExchange answers the calls still open and ends the exchange
	closeExchange := func() {
		var blocks []AnthropicBlock
		for _, id := range pending {
			if !answered[id] {
				blocks = append(blocks, synthetic(id))
			}
		}
		if len(blocks) > 0 {
			out = append(out, AnthropicMessage{Role: "user", Content: blocks})
		}
		pending, open, answered = nil, map[string]bool{}, map[string]bool{}
	}
	for _, m := range msgs {
		if m.Role == "system" {
			out = append(out, m)
			continue
		}
		if m.Role == "assistant" {
			closeExchange()
			for _, b := range m.Content {
				if b.Type == "tool_use" {
					pending = append(pending, b.ID)
					open[b.ID] = true
				}
			}
			// words written after a call go before it (callsLast): a
			// Responses turn's message item after its function_call
			m.Content = blocksCallsLast(m.Content)
			out = append(out, m)
			continue
		}
		var kept, rest []AnthropicBlock
		for _, b := range m.Content {
			if b.Type != "tool_result" {
				rest = append(rest, b)
				continue
			}
			if !open[b.ToolUseID] {
				// answers no call of the exchange in hand — one another
				// request carried, that closed already, or never there
				rest = append(rest, resultSaid(b)...)
				continue
			}
			if answered[b.ToolUseID] {
				continue // a second answer: the first stands
			}
			answered[b.ToolUseID] = true
			kept = append(kept, b)
		}
		for _, id := range pending {
			if !answered[id] {
				kept = append(kept, synthetic(id))
			}
		}
		out = append(out, AnthropicMessage{Role: "user", Content: append(kept, rest...)})
		pending, open, answered = nil, map[string]bool{}, map[string]bool{}
	}
	closeExchange()
	return out
}

// blocksCallsLast is callsLast for a built message's blocks: the ones
// after its first call that are neither a call nor thinking go before
// that call, an empty text block left out; blocks with none such come
// back as they are.
func blocksCallsLast(blocks []AnthropicBlock) []AnthropicBlock {
	var head, calls []AnthropicBlock
	called, moved := false, false
	for _, b := range blocks {
		switch {
		case b.Type == "tool_use":
			called = true
			calls = append(calls, b)
		case !called:
			head = append(head, b)
		case b.Type == "thinking" || b.Type == "redacted_thinking":
			calls = append(calls, b)
		default:
			moved = true
			if b.Type == "text" && strings.TrimSpace(b.Text) == "" {
				continue
			}
			head = append(head, b)
		}
	}
	if !moved {
		return blocks
	}
	return append(head, calls...)
}

// resultSaid is what a tool_result that answers no call keeps: its text as
// a text block, its images beside it as they came.
func resultSaid(b AnthropicBlock) []AnthropicBlock {
	var s string
	if len(b.Content) > 0 && json.Unmarshal(b.Content, &s) == nil {
		if strings.TrimSpace(s) == "" {
			s = "Tool result received."
		}
		return []AnthropicBlock{{Type: "text", Text: s}}
	}
	var blocks []AnthropicBlock
	if len(b.Content) > 0 && json.Unmarshal(b.Content, &blocks) == nil && len(blocks) > 0 {
		return blocks
	}
	return []AnthropicBlock{{Type: "text", Text: "Tool result received."}}
}

// FullInput says whether a tool_use start's input is the call's own: an
// object with something in it.
func FullInput(in json.RawMessage) bool {
	var m map[string]any
	return fastjson.Decode(in, &m) == nil && len(m) > 0
}

// AnthropicCounts is a plugin's private count of a reply's tokens, in Anthropic's
// names (aUsage's Estimated and Deferred).
type AnthropicCounts struct {
	InputTokens              int                     `json:"input_tokens"`
	OutputTokens             int                     `json:"output_tokens"`
	CacheReadInputTokens     int                     `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int                     `json:"cache_creation_input_tokens"`
	CacheCreation            *AnthropicCacheCreation `json:"cache_creation,omitempty"`
}

// Usage is c as magpie counts, nil when it counts nothing.
func (c *AnthropicCounts) Usage() *ir.Usage {
	if c == nil {
		return nil
	}
	u := ir.Usage{Input: max(c.InputTokens, 0), Output: max(c.OutputTokens, 0),
		CacheRead: max(c.CacheReadInputTokens, 0), CacheWrite: max(c.CacheCreationInputTokens, 0)}
	if cc := c.CacheCreation; cc != nil {
		m5, h := max(cc.Ephemeral5m, 0), max(cc.Ephemeral1h, 0)
		u.CacheWrite = max(u.CacheWrite, m5+h)
		u.CacheWrite1h = min(h, u.CacheWrite)
	}
	if u == (ir.Usage{}) {
		return nil
	}
	return &u
}

func AnthropicCountsOf(u *ir.Usage) *AnthropicCounts {
	if u == nil || u.Input+u.Output+u.CacheRead+u.CacheWrite == 0 {
		return nil
	}
	out := &AnthropicCounts{InputTokens: u.Input, OutputTokens: u.Output,
		CacheReadInputTokens: u.CacheRead, CacheCreationInputTokens: u.CacheWrite}
	if h := min(u.CacheWrite1h, u.CacheWrite); h > 0 {
		out.CacheCreation = &AnthropicCacheCreation{Ephemeral5m: u.CacheWrite - h, Ephemeral1h: h}
	}
	return out
}

// AnthropicIteration is one entry of usage.iterations: "message" for the
// executor's own sampling, "advisor_message" for an advisor call, with
// the model that ran it.
type AnthropicIteration struct {
	Type                     string                  `json:"type"`
	Model                    string                  `json:"model,omitempty"`
	InputTokens              int                     `json:"input_tokens"`
	OutputTokens             int                     `json:"output_tokens"`
	CacheReadInputTokens     int                     `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int                     `json:"cache_creation_input_tokens"`
	CacheCreation            *AnthropicCacheCreation `json:"cache_creation,omitempty"`
}

type AnthropicCacheCreation struct {
	Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
	Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
}

type AnthropicOutputDetails struct {
	ThinkingTokens int `json:"thinking_tokens"`
}

type AnthropicServerToolUse struct {
	WebSearchRequests int `json:"web_search_requests"`
}

func StopFromAnthropic(s string) string {
	switch s {
	case "max_tokens", "model_context_window_exceeded":
		// the second is Claude 4.5+ running into its context window
		// before max_tokens: the reply is cut short all the same
		return "length"
	case "tool_use",
		// an Anthropic-shaped relay in front of another vendor's model,
		// passing on OpenAI's reasons as they came (蓝猫 on Discord)
		"tool_calls", "function_call":
		return "tool"
	case "length":
		return "length"
	case "refusal", "content_filter", "content-filter":
		return "filter"
	}
	return "stop"
}

func stopToAnthropic(s string) string {
	switch s {
	case "length":
		return "max_tokens"
	case "tool":
		return "tool_use"
	case "filter":
		return "refusal"
	}
	return "end_turn"
}

// AnthropicStopOf is the reply's Messages stop_reason and stop_sequence: a
// Messages reason the shared Stop vocabulary folds (stop_sequence,
// pause_turn, model_context_window_exceeded) comes back as it was, unless
// a later event or a tool call read from the text changed the ending.
// Other APIs' finish reasons get the usual Messages mapping.
func AnthropicStopOf(res ir.Result) (string, *string) {
	stop := stopToAnthropic(res.Stop)
	switch res.AnthropicStop {
	case "stop_sequence", "pause_turn", "model_context_window_exceeded":
		if StopFromAnthropic(res.AnthropicStop) == res.Stop {
			stop = res.AnthropicStop
		}
	}
	if stop == "stop_sequence" {
		return stop, res.StopSequence
	}
	return stop, nil
}

// AnthropicID is a reply's id as Anthropic's API gives one, msg_…: an
// OpenAI-shaped upstream's chatcmpl-… (a plugin's provider, a relay) reads
// as a built-in's does.
func AnthropicID(id string) string {
	if id == "" {
		return "msg_" + NewID()
	}
	if strings.HasPrefix(id, "msg_") {
		return id
	}
	return "msg_" + strings.TrimPrefix(id, "chatcmpl-")
}

// Anthropic's Messages API, and Claude Code with it, takes a tool_use id
// only of [A-Za-z0-9_-]: Claude Code drops a call whose id has another
// character, and the turn fails "could not be parsed" (#1304). Other
// vendors' ids can have one (Devin's "Bash:0#a65b…", a plugin's or a
// relay's), so a call's id goes to an Anthropic client as AnthropicOutID
// makes it, and an id that comes back in the client's request is turned
// back by anthropicInID, so the upstream that made the call gets its own
// id on the next turn. An id that is already
// safe goes both ways byte for byte, and Devin's "dv_…" ids, safe already,
// are not encoded twice.
const AnthropicIDMark = "mp_"

func AnthropicOutID(id string) string {
	if id == "" {
		return id
	}
	return SafeCallID(AnthropicIDMark, id)
}

// SafeCallID is id as one of [A-Za-z0-9_-] only: an id with another
// character, or one beginning with mark, is mark and its base64url, which
// RawCallID turns back; any other id is itself. It keeps no state, so an
// id comes back the same from any request, after any restart.
func SafeCallID(mark, id string) string {
	if SafeIDChars.MatchString(id) && !strings.HasPrefix(id, mark) {
		return id
	}
	return mark + base64.RawURLEncoding.EncodeToString([]byte(id))
}

// RawCallID is the id SafeCallID was given for id, or id itself when
// SafeCallID didn't make it.
func RawCallID(mark, id string) string {
	if !strings.HasPrefix(id, mark) || !SafeIDChars.MatchString(id) {
		return id
	}
	raw, err := base64.RawURLEncoding.DecodeString(id[len(mark):])
	if err != nil || len(raw) == 0 || !utf8.Valid(raw) || SafeCallID(mark, string(raw)) != id {
		return id
	}
	return string(raw)
}

var SafeIDChars = lazyre.New(`^[A-Za-z0-9_-]+$`)

// CitedBlocks are the text blocks of text said after a search, as the
// stream's sayCited makes them.
func CitedBlocks(c *websearch.Citer, text string) []any {
	var blocks []any
	var open map[string]any // the last text block, while it may go on
	cited := false
	say := func(t string, cites []map[string]any, tail bool) {
		switch {
		case len(cites) > 0:
			open = map[string]any{"type": "text", "text": t, "citations": cites}
			blocks = append(blocks, open)
			cited = true
			return
		case tail && open != nil, open != nil && !cited:
			open["text"] = open["text"].(string) + t
			return
		}
		open = map[string]any{"type": "text", "text": t}
		blocks = append(blocks, open)
		cited = false
	}
	c.Feed(text, say)
	c.Flush(say)
	return blocks
}

// SearchResultBlock is a web_search_tool_result block of the pages a
// search found.
func SearchResultBlock(id string, hits []ir.Hit) map[string]any {
	results := []map[string]any{}
	for _, h := range hits {
		// never the searcher's encrypted_content: it is sealed for the
		// vendor that searched, and the client would send it to another
		var age any
		if h.PageAge != "" {
			age = h.PageAge
		}
		results = append(results, map[string]any{"type": "web_search_result", "title": h.Title, "url": h.URL,
			"encrypted_content": "", "page_age": age})
	}
	return map[string]any{"type": "web_search_tool_result", "tool_use_id": id, "content": results}
}

// idSeq keeps ids made within one tick of the clock apart: Windows'
// clock moves in steps of up to 15.6ms and macOS's in microseconds, so
// the parallel calls of one Gemini chunk all got the same id.
var idSeq atomic.Uint32

// IDClock is where NewID reads the time; a test holds it still to stand in
// for a coarse clock.
var IDClock = time.Now

func NewID() string {
	return fmt.Sprintf("%x%08x", IDClock().UnixNano(), idSeq.Add(1))
}

// ObjectSchema is a tool's input schema with no anyOf, oneOf or allOf at
// its root, which Anthropic's API refuses ("input_schema does not support
// oneOf, allOf, or anyOf at the top level"): Codex's codex_app
// automation_update has one, and Claude models behind Factory answered 400
// to every request offering it (#646). A schema that has none is sent as
// it came.
func ObjectSchema(schema json.RawMessage) json.RawMessage {
	if !fastjson.BodyHas(schema, `Of"`) {
		return schema
	}
	var m map[string]any
	if fastjson.Decode(schema, &m) != nil || !grok.ObjectRoot(m) {
		return schema
	}
	b, err := json.Marshal(m)
	if err != nil {
		return schema
	}
	return b
}

// StopDetails is a reply's stop_details, or nil when it had none.
func StopDetails(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

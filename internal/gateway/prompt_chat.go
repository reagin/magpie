package gateway

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

func (b *promptBuilder) chatCompletions(body []byte) bool {
	var req struct {
		Messages []struct {
			Role       string          `json:"role"`
			Content    json.RawMessage `json:"content"`
			ToolCallID string          `json:"tool_call_id"`
			// Reasoning: a string, read only for its size unless the
			// pieces are kept (chatReasoningCounted)
			Reasoning json.RawMessage `json:"reasoning_content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
		Tools []json.RawMessage `json:"tools"`
		Model string            `json:"model"`
	}
	if fastjson.DecodeView(body, &req) != nil {
		return false
	}
	b.from, b.model = provider.Chat, req.Model
	for _, t := range req.Tools {
		b.responsesTool(t)
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "system", "developer":
			for _, p := range responsesContent(m.Content) {
				b.systemText(p.text, "prompt")
			}
		case "user":
			parts := responsesContent(m.Content)
			if slices.ContainsFunc(parts, func(p rPart) bool { return p.image || userSays(p.text) }) {
				b.newTurn()
			}
			for _, p := range parts {
				if p.image {
					b.add(PartFiles, "image", "image", b.partImage(p), imgPiece(p.src))
					continue
				}
				b.userText(p.text)
			}
		case "tool", "function":
			if !b.keep {
				if n, size, ok := chatTextsCounted(m.Content, true); ok {
					b.result(m.ToolCallID, n, PromptPiece{Role: "result", Size: size})
					continue
				}
			}
			n := 0
			var texts []string
			for _, p := range responsesContent(m.Content) {
				if p.image {
					b.add(PartFiles, "image", "image", b.partImage(p), imgPiece(p.src))
					continue
				}
				n += tokensOf(p.text)
				texts = append(texts, p.text)
			}
			b.result(m.ToolCallID, n, txt("result", strings.Join(texts, "\n")))
		default:
			// its reasoning, what it said and its calls, a piece each
			if !b.chatReasoning(m.Reasoning) {
				return false
			}
			b.chatSaid(m.Content)
			for _, c := range m.ToolCalls {
				args := []byte(c.Function.Arguments) // one copy for both
				b.calls[c.ID] = callOf(c.Function.Name, args)
				b.chat(tokensOf(c.Function.Name)+tokensOf(c.Function.Arguments), rawPiece("call", c.Function.Name, args))
			}
		}
	}
	return true
}

// chatReasoning adds a Chat assistant message's reasoning_content, raw:
// counted off the JSON when only sizes are read, its text when the pieces
// are kept. false when it is no string, as decoding it into one failed.
func (b *promptBuilder) chatReasoning(raw json.RawMessage) bool {
	raw = fastjson.Trim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	if !b.keep {
		if n, size, ok := tokensAndLenJSONString(raw); ok {
			b.chat(n, PromptPiece{Role: "thinking", Size: size})
			return true
		}
	}
	var think string
	if fastjson.DecodeView(raw, &think) != nil {
		return false
	}
	b.chat(tokensOf(think), txt("thinking", think))
	return true
}

// chatSaid adds what a Chat assistant message said: every part's text,
// a newline between them.
func (b *promptBuilder) chatSaid(content json.RawMessage) {
	if !b.keep {
		if n, size, ok := chatTextsCounted(content, false); ok {
			b.chat(n, PromptPiece{Role: "assistant", Size: size})
			return
		}
	}
	n := 0
	var texts []string
	for _, p := range responsesContent(content) {
		n += tokensOf(p.text)
		texts = append(texts, p.text)
	}
	b.chat(n, txt("assistant", strings.Join(texts, "\n")))
}

// chatTextsCounted is the tokens and bytes of a Chat message's content as
// responsesContent reads it, every part's text joined by a newline,
// counted off the JSON as sent: decoding each text into a string of its
// own, only to count it, was a copy of every tool result and answer of
// the conversation on every request (a quarter of what a long Chat
// request allocated). ok is false where only decoding can say (partsCounted).
func chatTextsCounted(c json.RawMessage, images bool) (tokens, size int, ok bool) {
	var stack [16]partCount
	parts, ok := partsCounted(c, images, stack[:0])
	if !ok {
		return 0, 0, false
	}
	for _, p := range parts {
		tokens += p.tokens
		size += p.size
	}
	if len(parts) > 1 {
		size += len(parts) - 1
	}
	return tokens, size, true
}

// partCount is one content part's text, counted: its tokens and its length.
type partCount struct{ tokens, size int }

// partsCounted is each part of a content responsesContent reads, its text
// counted off the JSON, appended to parts: one for a string or null, one a
// part for a list of objects. ok is false where only decoding can say: no
// content at all, a shape other than those, a field of another type or
// spelled in another case, and, with images, an image part, which is
// counted apart.
func partsCounted(c json.RawMessage, images bool, parts []partCount) (_ []partCount, ok bool) {
	c = fastjson.Trim(c)
	switch {
	case len(c) == 0:
		return parts, false
	case string(c) == "null":
		return append(parts, partCount{}), true
	case c[0] == '"':
		n, l, ok := tokensAndLenJSONString(c)
		return append(parts, partCount{n, l}), ok
	case c[0] != '[' || (!fastjson.ValidWithin(c) && !fastjson.Valid(c)):
		return parts, false
	}
	ok = true
	fastjson.EachElement(c, func(el []byte) bool {
		if len(el) == 0 || el[0] != '{' {
			ok = false
			return false
		}
		var typ, text []byte
		fastjson.EachMember(el, func(k, v []byte) bool {
			switch {
			case fastjson.KeyIs(k, "type"):
				typ, ok = fastjson.StringBytes(v)
			case fastjson.KeyIs(k, "text"):
				text = nil
				if string(v) != "null" {
					text, ok = v, len(v) > 0 && v[0] == '"'
				}
			case fastjson.KeyIs(k, "detail"):
				ok = string(v) == "null" || len(v) > 0 && v[0] == '"'
			case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "text"), fastjson.IsFoldOnlyKey(k, "detail"), fastjson.IsFoldOnlyKey(k, "image_url"):
				ok = false
			}
			return ok
		})
		if !ok {
			return false
		}
		if images {
			if t := string(typ); t == "input_image" || t == "input_file" || t == "image_url" {
				ok = false
				return false
			}
		}
		var pc partCount
		if text != nil {
			pc.tokens, pc.size, ok = tokensAndLenJSONString(text)
			if !ok {
				return false
			}
		}
		parts = append(parts, pc)
		return true
	})
	return parts, ok
}

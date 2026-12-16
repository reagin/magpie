package gateway

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

func (b *promptBuilder) responses(body []byte) bool {
	var req struct {
		Instructions json.RawMessage   `json:"instructions"`
		Input        json.RawMessage   `json:"input"`
		Tools        []json.RawMessage `json:"tools"`
		Previous     string            `json:"previous_response_id"`
		Model        string            `json:"model"`
	}
	if fastjson.DecodeView(body, &req) != nil {
		return false
	}
	b.from, b.model = provider.Responses, req.Model
	b.held = req.Previous != ""
	var ins string
	if fastjson.DecodeView(req.Instructions, &ins) == nil && ins != "" {
		b.systemText(ins, "prompt")
	}
	for _, t := range req.Tools {
		b.responsesTool(t)
	}
	var s string
	if fastjson.DecodeView(req.Input, &s) == nil {
		b.newTurn()
		b.userText(s)
		return true
	}
	items, _ := fastjson.InputList(req.Input)
	for _, it := range items {
		b.responsesItem(it)
	}
	return true
}

func (b *promptBuilder) responsesTool(t json.RawMessage) {
	var d struct {
		Type     string            `json:"type"`
		Name     string            `json:"name"`
		Tools    []json.RawMessage `json:"tools"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	_ = fastjson.DecodeView(t, &d)
	name := d.Name
	if name == "" && d.Function != nil {
		name = d.Function.Name
	}
	if name == "" {
		name = d.Type // web_search, image_generation…
	}
	if d.Type == "namespace" || len(d.Tools) > 0 {
		// a namespace of tools: Codex's own functions one by one, any other
		// as one, as an MCP server's
		if name == "functions" {
			for _, x := range d.Tools {
				b.responsesTool(x)
			}
			return
		}
		// an MCP server's namespace is named as its tools are, mcp__<server>…;
		// Codex's own (clock, collaboration…) aren't MCP
		tag := "namespace"
		if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
			tag, name = "mcp", strings.TrimRight(strings.SplitN(rest, "__", 2)[0], "_")
		}
		b.add(PartTools, name, tag, rawTokens(t), rawPiece("tool", name, t))
		if p := b.parts[PartTools][itemKeyPair{tag: tag, name: name}]; p != nil {
			p.N += len(d.Tools) - 1
		}
		return
	}
	b.tool(name, rawTokens(t), t)
}

func (b *promptBuilder) responsesItem(raw json.RawMessage) {
	var it struct {
		Type      string            `json:"type"`
		Role      string            `json:"role"`
		Content   json.RawMessage   `json:"content"`
		CallID    string            `json:"call_id"`
		Name      string            `json:"name"`
		Arguments string            `json:"arguments"`
		Input     string            `json:"input"`
		Output    json.RawMessage   `json:"output"`
		Tools     []json.RawMessage `json:"tools"`
		Summary   []struct {
			Text string `json:"text"`
		} `json:"summary"`
		// Encrypted: a string, read for its length alone (sealedLen)
		Encrypted json.RawMessage `json:"encrypted_content"`
		Action    json.RawMessage `json:"action"`
	}
	if fastjson.DecodeView(raw, &it) != nil {
		return
	}
	sealed, ok := sealedLen(it.Encrypted)
	if !ok {
		return // no string: the item was not read, as decoding it failed
	}
	if it.Type == "" && it.Role != "" {
		it.Type = "message"
	}
	switch it.Type {
	case "additional_tools":
		for _, t := range it.Tools {
			b.responsesTool(t)
		}
	case "message":
		if !b.keep && it.Role != "system" && it.Role != "developer" && it.Role != "user" {
			// what the assistant said, a piece a part, counted off the JSON
			var stack [16]partCount
			if parts, ok := partsCounted(it.Content, false, stack[:0]); ok {
				for _, p := range parts {
					b.chat(p.tokens, PromptPiece{Role: "assistant", Size: p.size})
				}
				return
			}
		}
		parts := responsesContent(it.Content)
		switch it.Role {
		case "system", "developer":
			for _, p := range parts {
				b.systemText(p.text, "prompt")
			}
		case "user":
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
		default:
			for _, p := range parts {
				b.chat(tokensOf(p.text), txt("assistant", p.text))
			}
		}
	case "reasoning":
		n := 0
		var said []string
		for _, s := range it.Summary {
			n += tokensOf(s.Text)
			said = append(said, s.Text)
		}
		n += sealedTokens(sealed)
		pc := txt("thinking", strings.Join(said, "\n\n"))
		if sealed > 0 {
			pc.Size = sealed
		}
		b.chat(n, pc)
	case "function_call", "custom_tool_call", "local_shell_call", "tool_search_call":
		input := []byte(it.Arguments)
		if it.Type == "custom_tool_call" {
			input = []byte(it.Input)
		}
		if it.Type == "local_shell_call" {
			input = it.Action
		}
		b.calls[it.CallID] = callOf(it.Name, input)
		b.chat(tokensOf(it.Name)+(len(input)+3)/4, rawPiece("call", it.Name, input))
	case "function_call_output", "custom_tool_call_output", "local_shell_call_output", "tool_search_output":
		if it.Type == "tool_search_output" {
			for _, t := range it.Tools {
				b.responsesTool(t)
			}
		}
		if !b.keep {
			if n, size, ok := chatTextsCounted(it.Output, true); ok {
				b.result(it.CallID, n, PromptPiece{Role: "result", Size: size})
				return
			}
		}
		n := 0
		var s string
		if fastjson.DecodeView(it.Output, &s) == nil {
			n = tokensOf(s)
		} else {
			var texts []string
			for _, p := range responsesContent(it.Output) {
				if p.image {
					b.add(PartFiles, "image", "image", b.partImage(p), imgPiece(p.src))
					continue
				}
				n += tokensOf(p.text)
				texts = append(texts, p.text)
			}
			s = strings.Join(texts, "\n")
		}
		b.result(it.CallID, n, txt("result", s))
	case "compaction", "compaction_summary":
		b.add(PartChat, "compacted", "compacted", rawTokens(raw), sealedPiece(len(raw)))
	default:
		b.chat(rawTokens(raw), rawPiece("", it.Type, raw))
	}
}

// sealedLen is the length of a reasoning item's encrypted_content, the
// string raw, read off the JSON: decoding it was a copy of every sealed
// item of the conversation (KBs of base64 each, one a step on Codex) on
// every request, only for its length. ok is false when raw is no string,
// as decoding it into one failed.
func sealedLen(raw json.RawMessage) (int, bool) {
	raw = fastjson.Trim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return 0, true
	}
	if _, n, ok := tokensAndLenJSONString(raw); ok {
		return n, true
	}
	var s string
	if fastjson.DecodeView(raw, &s) != nil {
		return 0, false
	}
	return len(s), true
}

type rPart struct {
	text   string
	image  bool
	src    json.RawMessage // an image's image_url
	detail string          // a Responses image's detail, beside its image_url
	file   bool            // an input_file: a document, not a picture
}

// partImage is what a Responses or Chat image part takes; a file at the
// estimate for a picture.
func (b *promptBuilder) partImage(p rPart) int {
	if p.file {
		return imageTokens
	}
	return b.image(p.detail, p.src)
}

// sourceTokens is what an Anthropic image or document block takes: a
// document at the estimate for a picture.
func (b *promptBuilder) sourceTokens(typ string, src []byte) int {
	if typ != "image" {
		return imageTokens
	}
	return b.image("", src)
}

func responsesContent(c json.RawMessage) []rPart {
	var s string
	if fastjson.DecodeView(c, &s) == nil {
		return []rPart{{text: s}}
	}
	var ps []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		ImageURL json.RawMessage `json:"image_url"`
		Detail   string          `json:"detail"`
	}
	_ = fastjson.DecodeView(c, &ps)
	out := make([]rPart, 0, len(ps))
	for _, p := range ps {
		out = append(out, rPart{text: p.Text, image: p.Type == "input_image" || p.Type == "input_file" || p.Type == "image_url", src: p.ImageURL,
			detail: p.Detail, file: p.Type == "input_file"})
	}
	return out
}

// sealedTokens is what a reasoning item sealed in encrypted_content stands
// for, by the length of its base64: about 3.2 KB of it is there whatever
// the reasoning was, then about 13 bytes a reasoning token. Measured on
// 1259 Codex steps that sealed one item each, against the reasoning tokens
// the step reported: 3176 + 13.4 a token on gpt-6-sol, 3278 + 12.5 on
// gpt-6.2-sol. Read as its bytes over four, an item of 90 reasoning tokens
// was taken for about 830, and a long agent turn, an item a step, for
// nearly twice the prompt the vendor counted (tangcuyu on Discord: Alma on
// auto/gpt-6.2-astra, 294K live against 164K counted).
func sealedTokens(n int) int {
	const envelope, perToken = 3200, 13
	if n <= envelope {
		return 0
	}
	return (n - envelope + perToken - 1) / perToken
}

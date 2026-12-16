package gateway

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

type rawBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Data      string          `json:"data"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	Source    json.RawMessage `json:"source"`
}

// blocksOfIn reads content without reflection. When view is true, plain ASCII
// string fields alias c's bytes and must not outlive the caller's body slice.
func blocksOfIn(c json.RawMessage, view bool) []rawBlock {
	trimmed := fastjson.Trim(c)
	if len(trimmed) == 0 {
		return nil
	}
	readStr := fastjson.Unquote
	if view {
		readStr = fastjson.FactStringView
	}
	if trimmed[0] == '"' {
		if s, ok := readStr(trimmed); ok {
			return []rawBlock{{Type: "text", Text: s}}
		}
		return nil
	}
	if trimmed[0] != '[' || (!fastjson.ValidWithin(trimmed) && !fastjson.Valid(trimmed)) {
		return nil
	}
	bs := make([]rawBlock, 0, 2)
	fallback := false
	fastjson.EachElement(trimmed, func(el []byte) bool {
		if len(el) == 0 || bytes.Equal(el, []byte("null")) {
			bs = append(bs, rawBlock{})
			return true
		}
		if el[0] != '{' {
			fallback = true
			return false
		}
		var rb rawBlock
		fastjson.EachMember(el, func(k, v []byte) bool {
			if len(v) == 0 {
				fallback = true
				return false
			}
			switch {
			case fastjson.KeyIs(k, "type"):
				if v[0] == '"' {
					rb.Type, _ = readStr(v)
				} else if v[0] != 'n' {
					fallback = true
					return false
				}
			case fastjson.KeyIs(k, "text"):
				if v[0] == '"' {
					rb.Text, _ = readStr(v)
				} else if v[0] != 'n' {
					fallback = true
					return false
				}
			case fastjson.KeyIs(k, "thinking"):
				if v[0] == '"' {
					rb.Thinking, _ = readStr(v)
				} else if v[0] != 'n' {
					fallback = true
					return false
				}
			case fastjson.KeyIs(k, "data"):
				if v[0] == '"' {
					rb.Data, _ = readStr(v)
				} else if v[0] != 'n' {
					fallback = true
					return false
				}
			case fastjson.KeyIs(k, "id"):
				if v[0] == '"' {
					rb.ID, _ = readStr(v)
				} else if v[0] != 'n' {
					fallback = true
					return false
				}
			case fastjson.KeyIs(k, "name"):
				if v[0] == '"' {
					rb.Name, _ = readStr(v)
				} else if v[0] != 'n' {
					fallback = true
					return false
				}
			case fastjson.KeyIs(k, "input"):
				rb.Input = v
			case fastjson.KeyIs(k, "tool_use_id"):
				if v[0] == '"' {
					rb.ToolUseID, _ = readStr(v)
				} else if v[0] != 'n' {
					fallback = true
					return false
				}
			case fastjson.KeyIs(k, "content"):
				rb.Content = v
			case fastjson.KeyIs(k, "source"):
				rb.Source = v
			case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "text"),
				fastjson.IsFoldOnlyKey(k, "thinking"), fastjson.IsFoldOnlyKey(k, "data"),
				fastjson.IsFoldOnlyKey(k, "id"), fastjson.IsFoldOnlyKey(k, "name"),
				fastjson.IsFoldOnlyKey(k, "input"), fastjson.IsFoldOnlyKey(k, "tool_use_id"),
				fastjson.IsFoldOnlyKey(k, "content"), fastjson.IsFoldOnlyKey(k, "source"):
				fallback = true
				return false
			}
			return true
		})
		if fallback {
			return false
		}
		bs = append(bs, rb)
		return true
	})
	if fallback {
		var slow []rawBlock
		_ = fastjson.DecodeView(c, &slow)
		return slow
	}
	return bs
}

func (b *promptBuilder) anthropic(body []byte) bool {
	var req struct {
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []json.RawMessage `json:"tools"`
		Model string            `json:"model"`
	}
	if fastjson.DecodeView(body, &req) != nil {
		return false
	}
	b.from, b.model = provider.Anthropic, req.Model
	view := !b.keep
	for _, s := range blocksOfIn(req.System, view) {
		if strings.HasPrefix(s.Text, "x-anthropic-billing-header") {
			b.add(PartSystem, "billing", "", tokensOf(s.Text), txt("system", s.Text))
			continue
		}
		b.systemText(s.Text, "prompt")
	}
	for _, t := range req.Tools {
		var name string
		if len(t) > 0 && t[0] == '{' {
			if nv, ok := fastjson.MemberOf(t, "name"); ok && len(nv) > 2 && nv[0] == '"' {
				if view {
					name, _ = fastjson.FactStringView(nv)
				} else {
					name, _ = fastjson.Unquote(nv)
				}
			}
		}
		b.tool(name, rawTokens(t), t)
	}
	for _, m := range req.Messages {
		if view && m.Role == "assistant" && b.anthropicAssistantFast(m.Role, m.Content) {
			continue
		}
		if view && m.Role == "user" && b.anthropicUserResultsFast(m.Content) {
			continue
		}
		bs := blocksOfIn(m.Content, view)
		switch m.Role {
		case "system", "developer":
			for _, x := range bs {
				b.systemText(x.Text, "harness")
			}
			continue
		case "user":
			// a message that answers tool calls goes on with the turn;
			// one where the user says something begins one
			results := slices.ContainsFunc(bs, func(x rawBlock) bool { return x.Type == "tool_result" })
			if !results && slices.ContainsFunc(bs, func(x rawBlock) bool { return x.Type == "text" && userSays(x.Text) }) {
				b.newTurn()
			}
		}
		for _, x := range bs {
			b.anthropicBlock(m.Role, x)
		}
	}
	return true
}

func (b *promptBuilder) anthropicToolResultCounts(content json.RawMessage) (tokens, textBytes, textCount int, ok bool) {
	trimmed := fastjson.Trim(content)
	if len(trimmed) == 0 {
		return 0, 0, 0, true
	}
	if trimmed[0] == '"' {
		tk, bl, tok := tokensAndLenJSONString(trimmed)
		if !tok {
			return 0, 0, 0, false
		}
		return tk, bl, 1, true
	}
	if trimmed[0] != '[' || (!fastjson.ValidWithin(trimmed) && !fastjson.Valid(trimmed)) {
		return 0, 0, 0, false
	}
	// Check for any image/document/fold-only block before emitting side effects.
	ok = true
	fastjson.EachElement(trimmed, func(el []byte) bool {
		if len(el) == 0 || bytes.Equal(el, []byte("null")) {
			textCount++
			return true
		}
		if el[0] != '{' {
			ok = false
			return false
		}
		var typ, textRaw []byte
		fastjson.EachMember(el, func(k, v []byte) bool {
			switch {
			case fastjson.KeyIs(k, "type"):
				if len(v) > 0 && v[0] == '"' {
					if s, sok := fastjson.StringBytes(v); sok {
						typ = s
					} else {
						ok = false
						return false
					}
				}
			case fastjson.KeyIs(k, "text"):
				if len(v) > 0 && v[0] == '"' {
					textRaw = v
				} else if !bytes.Equal(v, []byte("null")) {
					ok = false
					return false
				}
			case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "text"), fastjson.IsFoldOnlyKey(k, "source"):
				ok = false
				return false
			}
			return true
		})
		if !ok || string(typ) == "image" || string(typ) == "document" {
			ok = false
			return false
		}
		if len(textRaw) > 0 {
			tk, bl, tok := tokensAndLenJSONString(textRaw)
			if !tok {
				ok = false
				return false
			}
			tokens += tk
			textBytes += bl
		}
		textCount++
		return true
	})
	return tokens, textBytes, textCount, ok
}

func (b *promptBuilder) anthropicAssistantFast(role string, content json.RawMessage) bool {
	trimmed := fastjson.Trim(content)
	if len(trimmed) == 0 {
		return true
	}
	if trimmed[0] == '"' {
		tk, bl, ok := tokensAndLenJSONString(trimmed)
		if !ok {
			return false
		}
		b.chat(tk, PromptPiece{Role: role, Size: bl})
		return true
	}
	if trimmed[0] != '[' || (!fastjson.ValidWithin(trimmed) && !fastjson.Valid(trimmed)) {
		return false
	}
	// Fast validation + emit: abort only before mutating by checking shape only when needed.
	type fastItem struct {
		typ      string
		raw      []byte
		id, name string
		input    json.RawMessage
		source   json.RawMessage
		tk, size int
	}
	var stack [8]fastItem
	items := stack[:0]
	ok := true
	fastjson.EachElement(trimmed, func(el []byte) bool {
		if len(el) == 0 || bytes.Equal(el, []byte("null")) {
			items = append(items, fastItem{})
			return true
		}
		if el[0] != '{' {
			ok = false
			return false
		}
		var typ, textRaw, thinkRaw, dataRaw, idRaw, nameRaw, inputRaw, sourceRaw []byte
		fastjson.EachMember(el, func(k, v []byte) bool {
			switch {
			case fastjson.KeyIs(k, "type"):
				if len(v) > 0 && v[0] == '"' {
					if s, sok := fastjson.StringBytes(v); sok {
						typ = s
					} else {
						ok = false
						return false
					}
				}
			case fastjson.KeyIs(k, "text"):
				textRaw = v
			case fastjson.KeyIs(k, "thinking"):
				thinkRaw = v
			case fastjson.KeyIs(k, "data"):
				dataRaw = v
			case fastjson.KeyIs(k, "id"):
				idRaw = v
			case fastjson.KeyIs(k, "name"):
				nameRaw = v
			case fastjson.KeyIs(k, "input"):
				inputRaw = v
			case fastjson.KeyIs(k, "source"):
				sourceRaw = v
			case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "text"),
				fastjson.IsFoldOnlyKey(k, "thinking"), fastjson.IsFoldOnlyKey(k, "data"),
				fastjson.IsFoldOnlyKey(k, "id"), fastjson.IsFoldOnlyKey(k, "name"),
				fastjson.IsFoldOnlyKey(k, "input"), fastjson.IsFoldOnlyKey(k, "tool_use_id"),
				fastjson.IsFoldOnlyKey(k, "content"), fastjson.IsFoldOnlyKey(k, "source"):
				ok = false
				return false
			}
			return true
		})
		if !ok {
			return false
		}
		switch string(typ) {
		case "text", "":
			var tk, bl int
			if len(textRaw) > 0 && !bytes.Equal(textRaw, []byte("null")) {
				if tk, bl, ok = tokensAndLenJSONString(textRaw); !ok {
					return false
				}
			}
			items = append(items, fastItem{typ: "text", tk: tk, size: bl})
		case "thinking":
			var tk, bl int
			if len(thinkRaw) > 0 && !bytes.Equal(thinkRaw, []byte("null")) {
				if tk, bl, ok = tokensAndLenJSONString(thinkRaw); !ok {
					return false
				}
			}
			items = append(items, fastItem{typ: "thinking", tk: tk, size: bl})
		case "redacted_thinking":
			var tk, bl int
			if len(dataRaw) > 0 && !bytes.Equal(dataRaw, []byte("null")) {
				if tk, bl, ok = tokensAndLenJSONString(dataRaw); !ok {
					return false
				}
			}
			items = append(items, fastItem{typ: "redacted_thinking", tk: tk, size: bl})
		case "tool_use", "server_tool_use":
			var id, name string
			if len(idRaw) > 0 && !bytes.Equal(idRaw, []byte("null")) {
				if id, ok = fastjson.FactStringView(idRaw); !ok {
					return false
				}
			}
			if len(nameRaw) > 0 && !bytes.Equal(nameRaw, []byte("null")) {
				if name, ok = fastjson.FactStringView(nameRaw); !ok {
					return false
				}
			}
			items = append(items, fastItem{typ: "tool_use", id: id, name: name, input: inputRaw})
		case "image", "document":
			items = append(items, fastItem{typ: string(typ), source: sourceRaw})
		default:
			if string(typ) == "tool_result" || string(typ) == "web_search_tool_result" || string(typ) == "web_fetch_tool_result" {
				ok = false
				return false
			}
			var tk, bl int
			if len(textRaw) > 0 && !bytes.Equal(textRaw, []byte("null")) {
				if tk, bl, ok = tokensAndLenJSONString(textRaw); !ok {
					return false
				}
			}
			items = append(items, fastItem{typ: "text", tk: tk, size: bl})
		}
		return true
	})
	if !ok {
		return false
	}
	for _, it := range items {
		switch it.typ {
		case "text", "":
			b.chat(it.tk, PromptPiece{Role: role, Size: it.size})
		case "thinking":
			b.chat(it.tk, PromptPiece{Role: "thinking", Size: it.size})
		case "redacted_thinking":
			b.chat(it.tk/4, sealedPiece(it.size))
		case "tool_use":
			b.calls[it.id] = callOf(it.name, it.input)
			b.chat(tokensOf(it.name)+rawTokens(it.input), rawPiece("call", it.name, it.input))
		case "image", "document":
			if it.typ == "document" && len(it.source) > 0 && !bytes.Contains(it.source, []byte(`"base64"`)) {
				b.add(PartFiles, "document", "image", rawTokens(it.source), rawPiece("", "", it.source))
				continue
			}
			b.add(PartFiles, it.typ, "image", b.sourceTokens(it.typ, it.source), imgPiece(it.source))
		}
	}
	return true
}

func (b *promptBuilder) anthropicUserResultsFast(content json.RawMessage) bool {
	trimmed := fastjson.Trim(content)
	if len(trimmed) == 0 || trimmed[0] != '[' || (!fastjson.ValidWithin(trimmed) && !fastjson.Valid(trimmed)) {
		return false
	}
	type resItem struct {
		toolUseID string
		content   json.RawMessage
		tk        int
		size      int
	}
	var stack [8]resItem
	items := stack[:0]
	ok := true
	hasResult := false
	fastjson.EachElement(trimmed, func(el []byte) bool {
		if len(el) == 0 || el[0] != '{' {
			ok = false
			return false
		}
		var typ, idRaw, contentRaw []byte
		fastjson.EachMember(el, func(k, v []byte) bool {
			switch {
			case fastjson.KeyIs(k, "type"):
				if len(v) > 0 && v[0] == '"' {
					if s, sok := fastjson.StringBytes(v); sok {
						typ = s
					} else {
						ok = false
						return false
					}
				}
			case fastjson.KeyIs(k, "tool_use_id"):
				idRaw = v
			case fastjson.KeyIs(k, "content"):
				contentRaw = v
			case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "tool_use_id"), fastjson.IsFoldOnlyKey(k, "content"):
				ok = false
				return false
			}
			return true
		})
		if !ok || string(typ) != "tool_result" {
			ok = false
			return false
		}
		hasResult = true
		var id string
		if len(idRaw) > 0 && !bytes.Equal(idRaw, []byte("null")) {
			if id, ok = fastjson.FactStringView(idRaw); !ok {
				return false
			}
		}
		if len(contentRaw) > 0 && contentRaw[0] != '"' && contentRaw[0] != '[' {
			items = append(items, resItem{toolUseID: id, content: contentRaw, tk: -1})
			return true
		}
		tk, tb, tc, cok := b.anthropicToolResultCounts(contentRaw)
		if !cok {
			ok = false
			return false
		}
		if tc > 1 {
			tb += tc - 1
		}
		items = append(items, resItem{toolUseID: id, tk: tk, size: tb})
		return true
	})
	if !ok || !hasResult {
		return false
	}
	for _, it := range items {
		if it.tk < 0 {
			b.result(it.toolUseID, rawTokens(it.content), rawPiece("result", "", it.content))
		} else {
			b.result(it.toolUseID, it.tk, PromptPiece{Role: "result", Size: it.size})
		}
	}
	return true
}

// userSays tells what the user said from what the agent put in for them.
func userSays(text string) bool { return userWords(text) != "" }

var (
	// reminders are what agents add to a user's message for the model
	// alone: Claude Code's <system-reminder>, ZCode's with a source=.
	reminders = lazyre.New(`(?s)<system-reminder(?:\s[^>]*)?>.*?</system-reminder>`)
	// myRequest heads what the user typed in the Codex app, after the
	// context it puts first (# Context from my IDE setup:, <in-app-browser-context>…).
	myRequest = lazyre.New(`(?m)^## My request(?: for Codex)?:[ \t]*\n?`)
	// injected are how a text the agent put in as the user begins, beside
	// agentsFor and the reminders: Codex's and the Codex app's context,
	// Reasonix's snapshot of the workspace, Claude Code's and ZCode's
	// notices, plugin metadata, agent lists and todo nudges.
	injected = []string{
		"<system-reminder", "<environment_context>", "<user_instructions>", "<turn_aborted>",
		"<user_shell_command>", "<subagent_notification>", "<in-app-browser-context",
		"<external_codex_apps_open_page>", "<session-context",
		"<task-notification>", "<subagent-notification>", "<plugin_reference>",
		"Available agent types for the Agent tool:", "Available agent types and the tools they have access to:",
		"New agent types are now available for the Agent tool:",
		"The TodoWrite tool hasn't been used recently.", "The task tools haven't been used recently.",
		"Conversation rewind applied.", "Workspace rewind applied.",
		// the tool list changed: Claude Code's deferred tools and MCP
		// servers' instructions, told after a result
		"The following deferred tools are", "# MCP Server Instructions", "The following MCP servers",
	}
)

// userWords is what the user said in a text of theirs: "" for a text the
// agent put in (an instruction file, a reminder, a notice, Dim's runtime
// state), else the text without the reminders in it, and after the Codex
// app's context. Routing
// (turnIn, userText, firstWords) and the prompt's turns go by it alike.
func userWords(text string) string {
	// each pattern is looked for only where its words are: run over every
	// user text of a long conversation on each request, the line-anchored
	// myRequest alone took a seventh of a Codex request's CPU (#3394)
	t := text
	if strings.Contains(t, "<system-reminder") {
		t = reminders.ReplaceAllString(t, "")
	}
	t = strings.TrimSpace(t)
	if strings.Contains(t, "## My request") {
		if at := myRequest.FindAllStringIndex(t, -1); len(at) > 0 {
			t = strings.TrimSpace(t[at[len(at)-1][1]:])
		}
	}
	if t == "" || dimRuntime(t) || agentsFor.MatchString(t) {
		return ""
	}
	for _, lead := range injected {
		if strings.HasPrefix(t, lead) {
			return ""
		}
	}
	return t
}

// saysAnything is whether userSaid has anything, without joining the
// words of a long turn only to see they are there
func saysAnything(m ir.Message) bool {
	return slices.ContainsFunc(m.Parts, func(p ir.Part) bool { return p.Kind == ir.Text && userSays(p.Text) })
}

// userSaid is what the user said in a message: the words of its texts.
func userSaid(m ir.Message) string {
	var said []string
	for _, p := range m.Parts {
		if p.Kind == ir.Text {
			if w := userWords(p.Text); w != "" {
				said = append(said, w)
			}
		}
	}
	return strings.Join(said, "\n")
}

func (b *promptBuilder) anthropicBlock(role string, x rawBlock) {
	switch x.Type {
	case "text":
		if role == "user" {
			b.userText(x.Text)
		} else {
			b.chat(tokensOf(x.Text), txt(role, x.Text))
		}
	case "thinking":
		b.chat(tokensOf(x.Thinking), txt("thinking", x.Thinking))
	case "redacted_thinking":
		b.chat(tokensOf(x.Data)/4, sealedPiece(len(x.Data)))
	case "tool_use", "server_tool_use":
		b.calls[x.ID] = callOf(x.Name, x.Input)
		b.chat(tokensOf(x.Name)+rawTokens(x.Input), rawPiece("call", x.Name, x.Input))
	case "tool_result", "web_search_tool_result", "web_fetch_tool_result":
		if !b.keep {
			if len(x.Content) > 0 && x.Content[0] != '"' && x.Content[0] != '[' {
				b.result(x.ToolUseID, rawTokens(x.Content), rawPiece("result", "", x.Content))
				return
			}
			if tk, tb, tc, ok := b.anthropicToolResultCounts(x.Content); ok {
				if tc > 1 {
					tb += tc - 1
				}
				b.result(x.ToolUseID, tk, PromptPiece{Role: "result", Size: tb})
				return
			}
		}
		n := 0
		var texts []string
		textBytes, textCount := 0, 0
		for _, c := range blocksOfIn(x.Content, !b.keep) {
			switch c.Type {
			case "image", "document":
				b.add(PartFiles, c.Type, "image", b.sourceTokens(c.Type, c.Source), imgPiece(c.Source))
			default:
				n += tokensOf(c.Text)
				if b.keep {
					texts = append(texts, c.Text)
				} else {
					textBytes += len(c.Text)
					textCount++
				}
			}
		}
		var pc PromptPiece
		if b.keep {
			pc = txt("result", strings.Join(texts, "\n"))
		} else {
			if textCount > 1 {
				textBytes += textCount - 1
			}
			pc = PromptPiece{Role: "result", Size: textBytes}
		}
		if len(x.Content) > 0 && x.Content[0] != '"' && x.Content[0] != '[' {
			n = rawTokens(x.Content)
			pc = rawPiece("result", "", x.Content)
		}
		b.result(x.ToolUseID, n, pc)
	case "image", "document":
		if x.Type == "document" && len(x.Source) > 0 && !strings.Contains(string(x.Source), `"base64"`) {
			b.add(PartFiles, "document", "image", rawTokens(x.Source), rawPiece("", "", x.Source))
			return
		}
		b.add(PartFiles, x.Type, "image", b.sourceTokens(x.Type, x.Source), imgPiece(x.Source))
	default:
		b.chat(tokensOf(x.Text), txt(role, x.Text))
	}
}

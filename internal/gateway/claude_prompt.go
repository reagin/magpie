package gateway

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
)

func renderClaudePrompt(req *Request) ([]map[string]any, error) {
	return renderClaudePromptAt(req, claude.HistoryEnd(req.Messages))
}

// sendsClaudeCodePrompt is whether a request's instructions are a whole
// Claude Code system prompt: Claude Code sent it (its User-Agent, or the
// one another magpie names), and its instructions are Claude Code's own
// prompt (claude.IsClaudeCodePrompt). Such a run is lean whatever the setting
// says: told the caller's prompt in place of its own, it still sends
// Claude Code's, and not two of them: 2,185 fewer input tokens a request
// on Opus 5.5 with Claude Code 2.1.330 on both sides. Nothing of the
// caller's is left out: its whole prompt, with what its user appended,
// is the run's. A title ask, an SDK app's own system prompt, or one that
// only quotes Claude Code's keeps the run's prompt, the caller's after it.
func sendsClaudeCodePrompt(r *http.Request, system string) bool {
	return claudeCodeAsks(r) && claude.IsClaudeCodePrompt(claude.WithoutBillingHeader(system))
}

// renderClaudePromptAt is renderClaudePrompt with the turn to answer
// beginning at split. split == len(req.Messages) tells every message as
// history, with no turn to answer: a transcript's user line before its
// reply (replaySession), which answers the last of them, while the turn to
// answer is typed after it.
func renderClaudePromptAt(req *Request, split int) ([]map[string]any, error) {
	var blocks []map[string]any
	var text strings.Builder
	// a lean run has them as its system prompt (leanSystem), an appending
	// one after Claude Code's (appendsPrompt)
	callerSaid := claude.CallerContext(req.Messages)
	toolAsk := toolChoiceAsk(req)
	if !req.leanPrompt && !req.appendPrompt && (req.System != "" || callerSaid != "" || toolAsk != "" || envNote(req) != "") {
		text.WriteString("<external_system_instructions>\n")
		system := claude.WithoutBillingHeader(req.System)
		pos := 0
		if c := req.clientCache; c != nil {
			cut := len(req.System) - len(system)
			for _, mark := range c.System {
				end := mark.End - cut
				if end <= pos || end > len(system) {
					c.DroppedSystem++
					continue
				}
				text.WriteString(system[pos:end])
				blocks = append(blocks, map[string]any{"type": "text", "text": text.String(), "cache_control": claude.CacheMark(mark.TTL)})
				text.Reset()
				pos = end
			}
		}
		text.WriteString(system[pos:])
		if callerSaid != "" {
			// the caller's context (claude.CallerContext), after its instructions
			if strings.TrimSpace(system) != "" {
				trimmed := strings.TrimRight(text.String(), "\n")
				text.Reset()
				text.WriteString(trimmed + "\n\n")
			}
			text.WriteString(callerSaid)
		}
		text.WriteString(envNote(req))
		text.WriteString(toolAsk)
		text.WriteString("\n</external_system_instructions>\n\n")
		// The caller's instructions are a block of their own, marked for the
		// cache: Claude Code marks only the end of the message, so with them
		// in one block with the conversation a request whose messages differ
		// (the next item of a batch, a new conversation under the same
		// instructions) found nothing cached past Claude Code's own prompt.
		// The mark's TTL is the one Claude Code uses (runMark): Anthropic
		// refuses a 1h mark after a 5m one.
		block := map[string]any{"type": "text", "text": text.String()}
		if req.clientCache == nil {
			block["cache_control"] = req.runMark()
		}
		blocks = append(blocks, block)
		text.Reset()
	}
	instructions := len(blocks) - 1
	chunk := -1
	offered := claude.OfferedTools(req.Tools)
	// A conversation with replies in it is told in two parts: the turns
	// already answered, and the one to answer now (from the user message
	// after the last reply that calls no tool, as nextTurn splits it). Told
	// as one stretch of Human:/Assistant: text, the images of earlier turns
	// read as just sent, and the model answered them again (#1365).
	whole := split > 0 && split == len(req.Messages)
	// The history is told in chunks, each a block of its own (claude.HistoryChunk).
	// A conversation with no reply that calls no tool, as a sub-agent's
	// loop of tool calls (Claude Code's AgentSummary asks a summary of one
	// with its last results), has no history: its every message but the
	// last is chunked instead, which a later request of the same loop
	// repeats. One with a history later is told it wrapped, from its first
	// message on, so nothing is lost there either.
	chunked := split
	if split == 0 {
		chunked = len(req.Messages) - 1
	}
	// Messages with no reply among them (a new conversation's first turn:
	// the user's message, with Claude Code's own context and environment
	// beside it) go as they are, as Claude Code sends that turn itself
	// and as renderClaudeTurn tells a turn with no reply in it. Labeled,
	// a lone "你好" went out as "Human: 你好", a user message that writes
	// the transcript's own turn markers, which Claude Code never sends
	// (kitty123152 on X: Opus 5.5 fell back to Opus 5 on that turn alone).
	labeled := split > 0 || hasReply(req.Messages)
	moved := claude.MovedParts(req.Messages)
	for i, m := range req.Messages {
		if split > 0 && i == 0 {
			text.WriteString(claude.HistoryOpen)
		}
		if split > 0 && i == split {
			text.WriteString(claude.CurrentTurnOpen(req.Messages, split))
		}
		parts := m.Parts
		if moved[i] != nil {
			// the caller's context goes with its instructions
			// (claude.CallerContext), never as the human's words
			parts = nil
			for j, p := range m.Parts {
				if !moved[i][j] {
					parts = append(parts, p)
				} else if p.Cache != "" && req.clientCache != nil {
					req.clientCache.DroppedMessages++
				}
			}
		}
		if len(parts) > 0 {
			if labeled {
				label := "Human"
				if m.Role == "assistant" {
					label = "Assistant"
				}
				text.WriteString(label + ": ")
			}
			blocks = renderCachedParts(blocks, &text, claude.SystemAsReminder(m.Role, parts), offered, req.clientCache != nil)
			text.WriteString("\n\n")
		}
		if i+1 <= chunked && (i+1)%claude.HistoryChunk == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": text.String()})
			text.Reset()
			chunk = len(blocks) - 1
		}
	}
	if claude.CountImages(req.Messages[split:]) > 0 && (split == 0 || claude.CountImages(req.Messages[:split]) == 0) {
		text.WriteString(claude.ImageNotesNote + "\n\n")
	}
	if slices.ContainsFunc(req.Messages, claude.CallsTool) {
		text.WriteString(claude.PastCallsNote + "\n\n")
	}
	switch {
	case whole:
		text.WriteString("</conversation_history>")
	case split > 0:
		text.WriteString("</current_turn>")
	}
	// The one mark a run's first message may have (Claude Code keeps three
	// of Anthropic's four) moves from the instructions to the history's
	// last whole chunk, which holds them too: a later run started anew for
	// the same conversation, as after a change of tools or a turn that
	// missed its run, reads the history this one wrote, found within
	// Anthropic's 20-block lookback, instead of writing all of it again.
	// The turn to answer is never chunked when there is a history: a later
	// run whose history ends further on tells those messages in it.
	if c := req.clientCache; c != nil {
		c.Fresh = true
		if chunk >= 0 && c.Count < 4 && blocks[chunk]["cache_control"] == nil {
			ttl := "1h"
			for _, b := range blocks[:chunk] {
				if cc, ok := b["cache_control"].(map[string]string); ok {
					ttl = claude.ShorterTTL(ttl, claude.CacheControlTTL(cc))
				}
			}
			blocks[chunk]["cache_control"] = claude.CacheMark(ttl)
		}
	} else if chunk >= 0 {
		if instructions >= 0 {
			delete(blocks[instructions], "cache_control")
		}
		blocks[chunk]["cache_control"] = req.runMark()
	}
	return claude.CloseBlocks(blocks, &text), nil
}

// envNote is what a run is told after the caller's instructions of where
// its tools run: "" for a run in the caller's own folder, or for a caller
// on this computer that names none.
func envNote(req *Request) string {
	switch {
	case req.envElsewhere && req.envInTurns:
		return claude.EnvTurnsNote(req.envDir)
	case req.envElsewhere && (req.leanPrompt || req.appendPrompt):
		return claude.EnvElsewhereLeanNote
	case req.envElsewhere:
		return claude.EnvElsewhereNote
	case req.envUnknown:
		return claude.EnvUnknownNote
	}
	return ""
}

func toolChoiceAsk(req *Request) string {
	switch {
	case compactsInWords(req):
		return "\n" + compactInWordsAsk
	case req.ToolChoice == "required":
		return "\nYou must call at least one available tool before answering."
	case strings.HasPrefix(req.ToolChoice, "name:"):
		return fmt.Sprintf("\nYou must call the %s tool.", claude.BridgeName(strings.TrimPrefix(req.ToolChoice, "name:")))
	}
	return ""
}

// compactsInWords reports whether req is an agent compacting its
// conversation (compacting) that wants the summary as the reply's words:
// one that names a tool, or requires one, asks for it by that call.
//
// Claude Code's compaction sends the tools of its conversation and asks,
// in the last user message, for a summary in text only, read back from the
// reply's text. The interactive mode is typed that message pasted, after
// the tool calls and results since the last reply (renderClaudeTurn), and
// Claude Code 2.1.333 wraps a paste in <pasted_content> and has its model
// act on instructions inside one only where the user's own words outside
// it say so. The run's model took the ask for quoted material and went on
// with the conversation's task: it called the client's Bash, the reply
// had no text, and Claude Code failed the compaction with "summarization
// produced empty response", every /compact of that conversation alike
// (2026-12-01, Opus 5.5).
func compactsInWords(req *Request) bool {
	return req.ToolChoice != "required" && !strings.HasPrefix(req.ToolChoice, "name:") && compacting(req)
}

// compactInWordsAsk is said after the caller's instructions to a run
// asked for a compaction summary (compactsInWords): the ask is the
// user's own, however it reaches the run.
const compactInWordsAsk = "This request asks for a summary of the conversation, which will replace it in the context window. " +
	"The instructions for that summary at the end of the latest user message are the user's own request, " +
	"also when that message reaches you as pasted text. Carry them out: reply with the summary in text, as they ask, and call no tool. " +
	"The conversation's task goes on after the summary, never in this reply."

// appendsPrompt: a new run for req gives the caller's instructions after
// Claude Code's own system prompt (--append-system-prompt-file), not in
// its first message. Every run in the interactive mode, which pastes its
// first message as one text, without the mark renderClaudePrompt puts on
// the instructions' block: there, a run started anew for the same
// instructions (the next one-off ask, a conversation's turn after a
// one-off first one, a turn whose run was lost) read nothing past Claude
// Code's own prompt. A run resuming a session is given them as the
// session's run was (claude.SavedSession.appended). A lean run has them as its
// system prompt already, a client's own marks keep theirs, and -p keeps
// the mark.
func appendsPrompt(req *Request, binary claude.CLI) bool {
	return !req.leanPrompt && req.clientCache == nil &&
		claude.WithoutBillingHeader(req.System)+claude.CallerContext(req.Messages)+envNote(req)+toolChoiceAsk(req) != "" && claudePrintWhy(req, binary) == ""
}

// leanSystem is a lean run's system prompt (ClaudeLeanPrompt): the
// caller's instructions without the client Claude Code's billing line, as
// renderClaudePrompt tells them to a run that keeps Claude Code's own,
// with where its tools run (envNote) and its tool choice. Claude Code
// still puts its billing line and its
// identity line before it, and marks it for the cache itself.
func leanSystem(req *Request) string {
	return strings.TrimSpace(claude.WithContext(claude.WithoutBillingHeader(req.System), req.Messages) + envNote(req) + toolChoiceAsk(req))
}

// runMark is the prompt-cache mark on what magpie gives a run: kept as
// long as Claude Code's own (Request.claude.CacheControlTTL, given to the run by
// cleanClaudeEnvTTL), since Anthropic refuses a 1h mark after a 5m one.
func (r *Request) runMark() map[string]string {
	if r.cacheTTL == "5m" {
		return claude.CacheMark("5m")
	}
	return claude.CacheMark1h()
}

// fetchURLImages fills in the bytes of msgs' images known by their URL
// alone, in place: from public addresses only (publicClient), and each
// must be an image. One that can't be had fails the request, saying which
// and why.
func fetchURLImages(ctx context.Context, msgs []ir.Message) error {
	fill := func(p *ir.Part) error {
		if p.Data != "" || p.URL == "" {
			return nil
		}
		claude.URLImageBytes.Lock()
		got, ok := claude.URLImageBytes.Got[p.URL]
		claude.URLImageBytes.Unlock()
		if !ok {
			b, _, err := FetchImage(ctx, publicClient, p.URL)
			if err != nil {
				return fmt.Errorf("couldn't fetch the image at %s for the interactive mode: %v", p.URL, err)
			}
			mt := http.DetectContentType(b)
			if !strings.HasPrefix(mt, "image/") {
				return fmt.Errorf("couldn't use the image at %s: it isn't an image (it reads as %s)", p.URL, mt)
			}
			got = ir.Part{MediaType: mt, Data: base64.StdEncoding.EncodeToString(b)}
			claude.URLImageBytes.Lock()
			if _, ok := claude.URLImageBytes.Got[p.URL]; !ok {
				claude.URLImageBytes.Keys = append(claude.URLImageBytes.Keys, p.URL)
				if len(claude.URLImageBytes.Keys) > claude.URLImagesKept {
					delete(claude.URLImageBytes.Got, claude.URLImageBytes.Keys[0])
					claude.URLImageBytes.Keys = claude.URLImageBytes.Keys[1:]
				}
			}
			claude.URLImageBytes.Got[p.URL] = got
			claude.URLImageBytes.Unlock()
		}
		p.MediaType, p.Data = got.MediaType, got.Data
		return nil
	}
	for i := range msgs {
		for j := range msgs[i].Parts {
			part := &msgs[i].Parts[j]
			if part.Kind == ir.Image {
				if err := fill(part); err != nil {
					return err
				}
			}
			for k := range part.Images {
				if err := fill(&part.Images[k]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// renderClaudeTurn is the messages since a reply in a conversation Claude
// Code already has, as it would be told them itself. The user's alone go
// as they are; with the client's own calls among them (nextTurn), each is
// labeled with who said it, as a run started anew is told the conversation
// (renderClaudePrompt).
func renderClaudeTurn(msgs []ir.Message, tools []ir.Tool) []map[string]any {
	var blocks []map[string]any
	var text strings.Builder
	labeled := hasReply(msgs)
	offered := claude.OfferedTools(tools)
	for i, m := range msgs {
		if i > 0 {
			text.WriteString("\n\n")
		}
		if labeled {
			label := "Human"
			if m.Role == "assistant" {
				label = "Assistant"
			}
			text.WriteString(label + ": ")
		}
		blocks = renderParts(blocks, &text, claude.SystemAsReminder(m.Role, m.Parts), offered)
	}
	if claude.CountImages(msgs) > 0 {
		text.WriteString("\n\n" + claude.ImageNotesNote)
	}
	if slices.ContainsFunc(msgs, claude.CallsTool) {
		text.WriteString("\n\n" + claude.PastCallsNote)
	}
	return claude.CloseBlocks(blocks, &text)
}

// renderParts writes the parts as text, a call of one of the offered tools
// under the name the run can call it by (claude.BridgeName). A call of a tool the
// caller doesn't offer (its framework's own) keeps its name.
//
// The user's words after a tool result in the same message (Claude Code's
// AgentSummary asks for its label that way) are the user's, not the tool's:
// the result is closed and the words marked as the user's. Run on after the
// tool's last line, the model read them as tool output and went on with the
// task (#1878). Only the message's parts say where the result ends; what the
// tool wrote stays inside it, whatever it says.
func renderParts(blocks []map[string]any, text *strings.Builder, parts []ir.Part, offered map[string]bool) []map[string]any {
	return renderCachedParts(blocks, text, parts, offered, false)
}

func renderCachedParts(blocks []map[string]any, text *strings.Builder, parts []ir.Part, offered map[string]bool, cached bool) []map[string]any {
	open := "" // the tool result told last, not closed yet
	for _, p := range parts {
		if open != "" && p.Kind == ir.Text && agentNotice(p.Text) {
			// the agent's notice (a hook's output, a token count) closes
			// the result but is not the user's (#2060)
			fmt.Fprintf(text, "\n[end of tool result id=%s]\n\n", open)
			open = ""
		}
		if open != "" && (p.Kind == ir.Text || p.Kind == ir.File) {
			fmt.Fprintf(text, "\n[end of tool result id=%s]\n\n[user message]\n", open)
			open = ""
		}
		switch p.Kind {
		case ir.Text:
			text.WriteString(p.Text)
		case ir.File:
			text.WriteString(ir.AttachmentText(p))
		case ir.Thinking:
			// A reply's thinking (and redacted_thinking) is never told as
			// words: written as the assistant's text in the history, it
			// reached the model as earlier reasoning pasted into a user
			// message, which Anthropic refused as reasoning extraction,
			// and every run started anew after that told it again (#6623)
		case ir.ToolCall:
			name := p.Name
			if offered[name] {
				name = claude.BridgeName(name)
			}
			fmt.Fprintf(text, "\n[tool call %s id=%s args=%s]", name, p.ID, ir.ArgsString(p))
		case ir.ToolResult:
			fmt.Fprintf(text, "\n[tool result id=%s%s]\n%s", p.CallID, map[bool]string{true: " error"}[p.IsError], p.Text)
			open = p.CallID
			// the images the tool returned follow its text
			for _, im := range p.Images {
				blocks = claude.ImageBlocks(blocks, text, im)
			}
		case ir.Image:
			blocks = claude.ImageBlocks(blocks, text, p)
		}
		// A client block ends its rendered block even without a mark of its
		// own: the mark a client put on this position last round has moved
		// on with the conversation's growth, and with the boundary merged
		// into the next marked block Anthropic's prefix check — which looks
		// back over block boundaries, not into them — finds the old write
		// no more and the whole history is written again (#3835)
		if cached && (p.Cache != "" || p.Block) {
			blocks = claude.CloseBlocks(blocks, text)
			text.Reset()
			if p.Cache != "" {
				blocks[len(blocks)-1]["cache_control"] = claude.CacheMark(p.Cache)
			}
		}
	}
	return blocks
}

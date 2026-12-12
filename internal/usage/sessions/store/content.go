package store

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Part is one thing said in a call.
type Part struct {
	Role string `json:"role"`           // user, assistant or tool
	Kind string `json:"kind"`           // text, thinking, tool_use, tool_result, context or image
	Name string `json:"name,omitempty"` // the tool's, of its call
	Text string `json:"text"`
	Cut  int    `json:"cut,omitempty"` // the characters left off its end
	// Model is the model an assistant part's own line names (#2253):
	// Claude Code's message.model, the model the reply came back from,
	// and Codex's turn_context.model, the one its turn was sent to. ""
	// where the file names none; never one guessed from elsewhere.
	Model string `json:"model,omitempty"`
	// By is what wrote a user part when the agent's file says a program
	// did, not a person, in the file's own word (speaker.go): "sdk-cli",
	// "scheduled", "peer", "exec"... "" is a person, or a file that
	// doesn't say (#9006)
	By string `json:"by,omitempty"`
}

// TextPart is words said, or, of what the agent put in itself (a reminder, a
// command's note), its context.
func TextPart(role, text string) Part {
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "<") || strings.HasPrefix(t, "# AGENTS.md") {
		return Part{Role: role, Kind: "context", Text: text}
	}
	return Part{Role: role, Kind: "text", Text: text}
}

// ResultText is what a tool answered: words, or blocks of them.
func ResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return string(raw)
	}
	var out []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, b.Text)
		case "image":
			out = append(out, "[image]")
		}
	}
	return strings.Join(out, "\n")
}

// Pretty is JSON laid out for reading, when it is short.
func Pretty(raw json.RawMessage) string {
	if len(raw) == 0 || len(raw) > 4000 {
		return string(raw)
	}
	var b bytes.Buffer
	if json.Indent(&b, raw, "", "  ") != nil {
		return string(raw)
	}
	return b.String()
}

package opencode

import (
	"encoding/json"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// TranscriptPart tells add one part of a message; model is the
// message's own (an assistant's modelID, or model.id in OpenCode 2), said
// with each of its assistant parts (#2253).
func TranscriptPart(role, model string, raw []byte, add func(bool, store.Part) bool) bool {
	say := add
	add = func(input bool, q store.Part) bool {
		if q.Role == "assistant" {
			q.Model = model
		}
		return say(input, q)
	}
	var p struct {
		Type      string `json:"type"`
		Text      string `json:"text"`
		Name      string `json:"name"`
		Tool      string `json:"tool"`
		Synthetic bool   `json:"synthetic"`
		Ignored   bool   `json:"ignored"`
		State     struct {
			Input   json.RawMessage `json:"input"`
			Output  string          `json:"output"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Synthetic || p.Ignored {
		return true
	}
	switch p.Type {
	case "text":
		return add(role == "user", store.TextPart(role, p.Text))
	case "reasoning":
		return add(false, store.Part{Role: role, Kind: "thinking", Text: p.Text})
	case "tool":
		name := p.Name
		if name == "" {
			name = p.Tool
		}
		if !add(false, store.Part{Role: role, Kind: "tool_use", Name: name, Text: string(p.State.Input)}) {
			return false
		}
		if p.State.Output != "" && !add(false, store.Part{Role: "tool", Kind: "tool_result", Name: name, Text: p.State.Output}) {
			return false
		}
		for _, r := range p.State.Content {
			if r.Type == "text" && !add(false, store.Part{Role: "tool", Kind: "tool_result", Name: name, Text: r.Text}) {
				return false
			}
		}
	}
	return true
}

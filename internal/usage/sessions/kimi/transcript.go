package kimi

import (
	"encoding/json"
	"path/filepath"
)

type Line struct {
	Type  string `json:"type"`
	Time  int64  `json:"time"`
	Input []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"input"`
	Origin struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"origin"`
	Event struct {
		Type       string          `json:"type"`
		Name       string          `json:"name"`
		ToolCallID string          `json:"toolCallId"`
		Args       json.RawMessage `json:"args"`
		Part       struct {
			Type  string `json:"type"`
			Text  string `json:"text"`
			Think string `json:"think"`
		} `json:"part"`
		Result struct {
			Output json.RawMessage `json:"output"`
		} `json:"result"`
	} `json:"event"`
	Message struct {
		Role    string `json:"role"`
		Content []struct {
			Type  string `json:"type"`
			Text  string `json:"text"`
			Think string `json:"think"`
		} `json:"content"`
		ToolCalls []struct {
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Function  struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"function"`
		} `json:"toolCalls"`
		ToolCallID string `json:"toolCallId"`
	} `json:"message"`
}

var Said = [][]byte{[]byte(`"turn.prompt"`), []byte(`"turn.steer"`), []byte(`"content.part"`), []byte(`"tool.call"`), []byte(`"tool.result"`), []byte(`"context.append_message"`)}

// Task is whether a line is the task a subagent was given: in its own
// wire file (agents/agent-<n>), a turn.prompt from Kimi Code's system_trigger
// named subagent (#2290), its first message, as a Claude Code or OpenCode
// subagent's is.
func Task(path string, l Line) bool {
	return l.Type == "turn.prompt" && l.Origin.Kind == "system_trigger" && l.Origin.Name == "subagent" &&
		filepath.Base(filepath.Dir(path)) != "main"
}

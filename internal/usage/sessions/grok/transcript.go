package grok

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
)

type TranscriptUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Status        string          `json:"status"`
	ToolCallID    string          `json:"toolCallId"`
	Title         string          `json:"title"`
	Kind          string          `json:"kind"`
	Content       json.RawMessage `json:"content"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     json.RawMessage `json:"rawOutput"`
	Summary       string          `json:"summary_preview"`
	Meta          struct {
		HostTurn    bool `json:"hostTurn"`
		Hidden      bool `json:"hidden"`
		Synthetic   bool `json:"synthetic"`
		IsSynthetic bool `json:"isSynthetic"`
		IsMeta      bool `json:"isMeta"`
		Tool        struct {
			Name string `json:"name"`
		} `json:"x.ai/tool"`
	} `json:"_meta"`
}

type TranscriptLine struct {
	Params struct {
		Update TranscriptUpdate `json:"update"`
	} `json:"params"`
}

func ToolFinished(status string) bool {
	switch status {
	case "completed", "failed", "error", "cancelled", "canceled":
		return true
	}
	return false
}

func ToolContentText(r gjson.Result) string {
	if r.Type == gjson.String {
		return r.String()
	}
	if r.IsObject() {
		switch r.Get("type").String() {
		case "text", "input_text", "output_text":
			return r.Get("text").String()
		case "content":
			return ToolContentText(r.Get("content"))
		case "image", "input_image":
			return "[image]"
		}
		return ""
	}
	var out []string
	r.ForEach(func(_, block gjson.Result) bool {
		if text := ToolContentText(block); text != "" {
			out = append(out, text)
		}
		return true
	})
	return strings.Join(out, "\n")
}

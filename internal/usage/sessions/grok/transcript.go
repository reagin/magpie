package grok

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/store"

	"github.com/tidwall/gjson"
)

// Grok Build's updates.jsonl is a transcript of its session. User, agent
// and thinking text arrives in chunks, tool calls name the arguments they
// ran with, and a completed tool_call_update carries the result. A host
// command (/compact) and a compaction summary are context, since neither
// is a turn the user wrote. Files copied from a fork are already part of
// its conversation, so they are read in the order Grok keeps them
// (#6228)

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

// Transcript is readTranscriptOf's Grok Build reader
func Transcript(path string, keep func([]byte) bool, add func(bool, store.Part) bool) error {
	r := transcriptReader{add: add, more: true, names: map[string]string{}}
	_, err := store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		if len(bytes.TrimSpace(b)) == 0 || keep != nil && !keep(b) {
			return true
		}
		var l TranscriptLine
		if json.Unmarshal(b, &l) != nil {
			return true
		}
		r.line(l.Params.Update)
		return r.more
	})
	if r.more {
		r.flush()
	}
	if err != nil {
		return err
	}
	if !r.said {
		return fmt.Errorf("%w: unsupported or incomplete Grok Build updates format", store.ErrNoTranscript)
	}
	return nil
}

type transcriptReader struct {
	add     func(bool, store.Part) bool
	more    bool
	said    bool
	names   map[string]string
	role    string
	kind    string
	name    string
	context bool
	pending strings.Builder
}

func (r *transcriptReader) line(u TranscriptUpdate) {
	if u.Meta.Hidden {
		return
	}
	switch u.SessionUpdate {
	case "user_message_chunk":
		context := u.Meta.HostTurn || u.Meta.Synthetic || u.Meta.IsSynthetic || u.Meta.IsMeta
		r.content("user", "text", "", context, u.Content)
	case "agent_message_chunk":
		r.content("assistant", "text", "", false, u.Content)
	case "agent_thought_chunk":
		r.content("assistant", "thinking", "", false, u.Content)
	case "tool_call":
		r.flush()
		name := cmp.Or(u.Meta.Tool.Name, u.Title, u.Kind, "tool")
		if u.ToolCallID != "" {
			r.names[u.ToolCallID] = name
		}
		in := transcriptArguments(u.RawInput)
		if in == "" || in == "null" {
			in = name
		}
		r.emit(store.Part{Role: "assistant", Kind: "tool_use", Name: name, Text: in})
	case "tool_call_update":
		if !ToolFinished(u.Status) {
			return
		}
		r.flush()
		name := cmp.Or(r.names[u.ToolCallID], u.Meta.Tool.Name, u.Title, u.Kind, "tool")
		if out := toolTranscriptOutput(u.Content, u.RawOutput); out != "" {
			r.emit(store.Part{Role: "tool", Kind: "tool_result", Name: name, Text: out})
		}
	case "compaction_checkpoint", "auto_compact_completed":
		r.flush()
		if text := strings.TrimSpace(u.Summary); text != "" {
			r.emit(store.Part{Role: "user", Kind: "context", Text: "Compaction summary\n\n" + text})
		}
	case "turn_completed":
		r.flush()
	}
}

func (r *transcriptReader) content(role, kind, name string, context bool, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var blocks []json.RawMessage
	if raw[0] == '[' {
		if json.Unmarshal(raw, &blocks) != nil {
			return
		}
	} else {
		blocks = []json.RawMessage{raw}
	}
	for _, block := range blocks {
		typ := gjson.GetBytes(block, "type").String()
		switch typ {
		case "image", "image_url", "input_image":
			r.flush()
			r.emit(store.Part{Role: role, Kind: "image", Name: name, Text: "[image]"})
		case "", "text", "input_text", "output_text":
			r.chunk(role, kind, name, context, gjson.GetBytes(block, "text").String())
		case "content":
			r.content(role, kind, name, context, json.RawMessage(gjson.GetBytes(block, "content").Raw))
		}
	}
}

func (r *transcriptReader) chunk(role, kind, name string, context bool, text string) {
	if text == "" {
		return
	}
	if r.pending.Len() > 0 && (r.role != role || r.kind != kind || r.name != name || r.context != context) {
		r.flush()
	}
	r.role, r.kind, r.name, r.context = role, kind, name, context
	r.pending.WriteString(text)
}

func (r *transcriptReader) flush() {
	if r.pending.Len() == 0 {
		return
	}
	text := r.pending.String()
	r.pending.Reset()
	p := store.Part{Role: r.role, Kind: r.kind, Name: r.name, Text: text}
	if r.kind == "text" && !r.context {
		p = store.TextPart(r.role, text)
	} else if r.context {
		p.Kind = "context"
	}
	r.emit(p)
	r.role, r.kind, r.name, r.context = "", "", "", false
}

func (r *transcriptReader) emit(p store.Part) {
	if !r.more || strings.TrimSpace(p.Text) == "" {
		return
	}
	r.said = true
	r.more = r.add(p.Role != "assistant", p)
}

func transcriptArguments(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && json.Valid([]byte(s)) {
		return store.Pretty(json.RawMessage(s))
	}
	return store.Pretty(raw)
}

func toolTranscriptOutput(content, rawOutput json.RawMessage) string {
	if out := ToolContentText(gjson.ParseBytes(content)); out != "" {
		return out
	}
	raw := gjson.ParseBytes(rawOutput)
	for _, path := range []string{"output_for_prompt", "output", "content.text", "text"} {
		if out := raw.Get(path).String(); strings.TrimSpace(out) != "" {
			return out
		}
	}
	if raw.IsObject() || raw.IsArray() {
		return store.Pretty(rawOutput)
	}
	return ""
}

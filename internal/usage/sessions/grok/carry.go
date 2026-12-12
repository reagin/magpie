package grok

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"

	"github.com/yetone/magpie/internal/platform/edit"
)

type ChatLine struct {
	Type            string          `json:"type"`
	Content         json.RawMessage `json:"content"`
	PromptIndex     *int            `json:"prompt_index"`
	SyntheticReason string          `json:"synthetic_reason"`
	ToolCalls       []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"tool_calls"`
	ToolCallID string `json:"tool_call_id"`
}

type ChatPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
	URL  string `json:"url"`
}

// Text is a line's content: a string, or its text parts.
func Text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []ChatPart
	json.Unmarshal(raw, &parts)
	var words []string
	for _, p := range parts {
		if p.Type == "text" {
			words = append(words, p.Text)
		}
	}
	return strings.Join(words, "\n")
}

// Query is what a prompt's <user_query> holds; text with none is the
// user's as it is, unless it is one of Grok Build's own tags.
func Query(text string) (string, bool) {
	_, rest, ok := strings.Cut(text, "<user_query>")
	if !ok {
		t := strings.TrimSpace(text)
		return text, t != "" && !strings.HasPrefix(t, "<")
	}
	q, _, _ := strings.Cut(rest, "</user_query>")
	q = strings.TrimSuffix(strings.TrimPrefix(q, "\n"), "\n")
	return q, true
}

// Folder is a working directory as Grok Build names its sessions'
// folder: every byte but A-Z a-z 0-9 - . _ ~ %-escaped.
func Folder(cwd string) string {
	var b strings.Builder
	for i := 0; i < len(cwd); i++ {
		c := cwd[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// Model is the model a carried session names: the one Grok Build last
// went on with, else its configured default, else "default".
func Model(dir string) string {
	paths, _ := filepath.Glob(filepath.Join(dir, "sessions", "*", "*", "summary.json"))
	var newest time.Time
	model := ""
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil || !st.ModTime().After(newest) {
			continue
		}
		var s struct {
			Model string `json:"current_model_id"`
		}
		if b, err := os.ReadFile(p); err == nil && json.Unmarshal(b, &s) == nil && s.Model != "" {
			newest, model = st.ModTime(), s.Model
		}
	}
	if model != "" {
		return model
	}
	var cfg struct {
		Models struct {
			Default string `toml:"default"`
		} `toml:"models"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "config.toml")); err == nil && edit.UnmarshalTOML(b, &cfg) == nil && cfg.Models.Default != "" {
		return cfg.Models.Default
	}
	return "default"
}

// Description is the description a run_terminal_command call needs:
// the command's first line, cut short.
func Description(command string) string {
	d, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	if r := []rune(d); len(r) > 60 {
		d = string(r[:60]) + "…"
	}
	return "Run " + d
}

// CarryItems reads the chat history beside a Grok Build session's
// updates.jsonl.
func CarryItems(path string) ([]store.CarryItem, error) {
	var items []store.CarryItem
	err := store.EachLine(filepath.Join(filepath.Dir(path), "chat_history.jsonl"), func(b []byte) {
		var l ChatLine
		if json.Unmarshal(b, &l) != nil || l.SyntheticReason != "" {
			return
		}
		switch l.Type {
		case "user":
			if it, ok := userItem(l); ok {
				items = append(items, it)
			}
		case "assistant":
			if text := Text(l.Content); strings.TrimSpace(text) != "" {
				items = append(items, store.CarryItem{Kind: "assistant", Text: text})
			}
			for _, c := range l.ToolCalls {
				it := store.CarryItem{Kind: "call", Name: c.Name, ID: c.ID, Input: store.Pretty(json.RawMessage(c.Arguments))}
				if c.Name == "run_terminal_command" {
					var a struct {
						Command string `json:"command"`
					}
					if json.Unmarshal([]byte(c.Arguments), &a) == nil {
						it.Shell = a.Command
					}
				}
				items = append(items, it)
			}
		case "tool_result":
			items = append(items, store.CarryItem{Kind: "result", ID: l.ToolCallID, Text: Text(l.Content)})
		}
		// system and reasoning stay behind: see the top
	})
	return items, err
}

// userItem is a user line's prompt: what its <user_query> holds, and
// its images.
func userItem(l ChatLine) (store.CarryItem, bool) {
	if l.PromptIndex == nil {
		return store.CarryItem{}, false
	}
	it := store.CarryItem{Kind: "user"}
	var parts []ChatPart
	if json.Unmarshal(l.Content, &parts) != nil {
		var s string
		if json.Unmarshal(l.Content, &s) != nil {
			return store.CarryItem{}, false
		}
		parts = []ChatPart{{Type: "text", Text: s}}
	}
	var words []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			if q, ok := Query(p.Text); ok {
				words = append(words, q)
			}
		case "image":
			if strings.HasPrefix(p.URL, "data:") {
				it.Images = append(it.Images, p.URL)
			}
		}
	}
	it.Text = strings.Join(words, "\n\n")
	return it, strings.TrimSpace(it.Text) != "" || len(it.Images) > 0
}

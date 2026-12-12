package grok

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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

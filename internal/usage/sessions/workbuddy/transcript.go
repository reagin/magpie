package workbuddy

import (
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Texts are the words of a message: its string, or each of its text
// blocks.
func Texts(content json.RawMessage) []string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []string{text}
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(content, &blocks) != nil {
		return nil
	}
	var out []string
	for _, b := range blocks {
		if (b.Type == "input_text" || b.Type == "output_text" || b.Type == "text") && strings.TrimSpace(b.Text) != "" {
			out = append(out, b.Text)
		}
	}
	return out
}

// wbQuery is what was typed in a user block WorkBuddy writes whole: its
// <system-reminder> context first, then <user_query> with the words.
var wbQuery = lazyre.New(`(?s)<user_query>(.*?)</user_query>`)

// Typed is what was typed in a user block, its <user_query>s, and the
// rest of it (WorkBuddy's context); ok is false when it names no
// user_query. WorkBuddy writes a turn as one block, the context and the
// query together, so a block read as context whole for its leading "<"
// left every WorkBuddy session with nothing the user said, and memory's
// "Learn from conversations" passed each one over (bxgz233 on X).
func Typed(text string) (typed, rest string, ok bool) {
	ms := wbQuery.FindAllStringSubmatchIndex(text, -1)
	if len(ms) == 0 {
		return "", text, false
	}
	var q []string
	var b strings.Builder
	at := 0
	for _, m := range ms {
		if t := strings.TrimSpace(text[m[2]:m[3]]); t != "" {
			q = append(q, t)
		}
		b.WriteString(text[at:m[0]])
		at = m[1]
	}
	b.WriteString(text[at:])
	return strings.Join(q, "\n"), strings.TrimSpace(b.String()), true
}

// Split is a user block as parts when it names a user_query: the rest
// as context, then what was typed as text.
func Split(text string) ([]store.Part, bool) {
	typed, rest, ok := Typed(text)
	if !ok {
		return nil, false
	}
	var parts []store.Part
	if rest != "" {
		parts = append(parts, store.Part{Role: "user", Kind: "context", Text: rest})
	}
	if typed != "" {
		parts = append(parts, store.Part{Role: "user", Kind: "text", Text: typed})
	}
	return parts, true
}

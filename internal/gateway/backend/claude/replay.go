package claude

import (
	"strings"

	"github.com/yetone/magpie/internal/gateway/ir"
)

// ReplyWords is what a reply says, its thinking left out.
func ReplyWords(m ir.Message) string {
	var words []string
	for _, p := range m.Parts {
		if p.Kind == ir.Text && strings.TrimSpace(p.Text) != "" {
			words = append(words, p.Text)
		}
	}
	return strings.Join(words, "\n\n")
}

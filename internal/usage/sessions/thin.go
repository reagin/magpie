package sessions

import (
	"bytes"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// A Claude Code tool result holds what the tool gave back twice, in its
// message and in toolUseResult: a screenshot is a line of megabytes, and a
// cold read gathered each one whole (takeLong) to read a timestamp, the
// folder and the session id off it. ~200 such lines in a 10GB projects
// folder held 110MB live at the read's peak and set magpie's RSS (#3318).
// Such a line is now handed on thinned: every string in it cut to thinKeep
// bytes, the rest kept as it was. A Codex prompt with screenshots is the
// same (a line of 5 to 15MB, 154 of them in a 50GB sessions folder): its
// images are cut, its text is kept.

// thinClaude thins a long Claude line, from its first chunk, that is a
// tool's result, or a line of Claude Code's own that is read for its
// timestamp (an api-request-blob of 15MB): claudeLine and claudeCallLine
// read such a line only for its timestamp, folder, session id and keys,
// all of which a thinned line keeps.
func thinClaude(c []byte) (store.Thinner, bool) {
	return store.Thinner{}, ccResultHead(c)
}

// thinCodex cuts the images of a Codex line its head has let through:
// codexBody reads a prompt's text, never its images.
func thinCodex([]byte) (store.Thinner, bool) {
	return store.Thinner{Urls: true}, true
}

func ccResultHead(c []byte) bool {
	c = bytes.TrimLeft(c, " \t\r\n")
	h := c[:min(len(c), 1024)]
	if bytes.HasPrefix(h, claude.Top) {
		switch string(store.TypeAfterBytes(h, claude.Top)) {
		case "user", "assistant":
		case "ai-title", "custom-title", "summary":
			return false
		default:
			return true
		}
	}
	m, a := bytes.Index(h, claude.Message), bytes.Index(h, claude.Attach)
	if m < 0 || a >= 0 && a < m {
		return false
	}
	msg := h[m+len(claude.Message):]
	return bytes.HasPrefix(msg, claude.Role) && string(store.TypeAfterBytes(msg, claude.Role)) == "user" && claude.ToolResult(msg)
}

package gateway

import (
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// clientWorkDir is the working directory the caller names, the first one
// it names (clientNamedWorkPlace), as Claude Code ("Primary working directory:", or just "CWD:"
// on a --bare run), Codex (<cwd>), OpenCode ("Working directory:") and pi
// ("Current working directory:") write it; "" when they name none, or one
// that isn't an absolute path to a folder on this computer (a caller
// elsewhere). The model's own words are not read: what it says is no
// caller's.
func clientWorkDir(req *Request) string {
	dir := clientNamedWorkDir(req)
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	dir = filepath.Clean(dir)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		// a folder the redact rules masked a word of names no folder on
		// disk, and is never unmasked to run in: Claude Code tells its
		// vendor the folder it runs in, so the masked word would go out
		// as it is. The run works in magpie's folder, told the caller's
		// (envElsewhere), and the model's paths are put back on the way
		// to the caller's tools (#4449)
		return ""
	}
	return dir
}

// clientNamedWorkDir is the working directory the caller's instructions
// name, as they write it, wherever it is; "" when they name none.
func clientNamedWorkDir(req *Request) string {
	dir, _ := clientNamedWorkPlace(req)
	return dir
}

// clientNamedWorkPlace is clientNamedWorkDir, and whether the caller
// named it in a message rather than in its instructions: Claude Code
// 2.1.296 and later give their environment as a {role: "system"} message
// after the user's first, so the run is told it in the conversation,
// after the caller's instructions (claude.EnvTurnsNote).
//
// What the caller itself says wins over what a turn of the conversation
// says: a user turn that quotes a working-directory line ("Primary
// working directory: /x", alone on its line or inside a longer one) is no
// caller's word. Only the forms a caller states in a turn are read there
// (Codex's <environment_context> is one of the user's, OpenCode's <env> a
// later message, Claude Code's environment as a <system-reminder> text of
// its own, claude.EnvReminder), and a line quoted from Claude Code's own
// words — its instructions or a --bare run's "CWD:" — is never one of
// them.
//
// Of the texts that name a folder, the first goes: the one the
// conversation started in (in that text, its last line). A caller that
// moves says so in a message after (Claude
// Code's "# Environment update", "Primary working directory: /y (was
// /x)"), and taking that one gave a run started again for the
// conversation (its saved session resumed, a branch, a replay) another
// system prompt than the conversation's first run: claude.EnvTurnsNote names the
// folder, and a run in the caller's own folder has it in Claude Code's own
// environment and saves its session in that folder's project, so the
// session wasn't found. The prompt differed right after Claude Code's own
// part, and the whole conversation was written to the cache again
// (EricWvi on X: …/frontend, then …/frontend/src). The run has no tools
// of its own; the move reaches the model in the conversation as the
// caller said it.
func clientNamedWorkPlace(req *Request) (dir string, inTurns bool) {
	look := func(t string, turn bool, re *lazyre.RE) {
		if dir != "" {
			return
		}
		for _, m := range re.FindAllStringSubmatch(t, -1) {
			for _, g := range m[1:] {
				g = strings.Trim(strings.TrimSpace(html.UnescapeString(g)), "`'\"")
				if g = wasDir.ReplaceAllString(g, ""); g != "" {
					dir, inTurns = g, turn
				}
			}
		}
	}
	// the caller's own: its instructions, then a system message of its
	// own, which says so after
	look(req.System, false, claude.ClientSaidWorkDir)
	for _, m := range req.Messages {
		if m.Role != "system" {
			continue
		}
		for _, p := range m.Parts {
			if p.Kind == ir.Text {
				look(p.Text, true, claude.ClientSaidWorkDir)
			}
		}
	}
	if dir != "" {
		return dir, inTurns
	}
	// what a caller states in a turn, which its own instructions and
	// Claude Code's lines are never part of
	for _, m := range req.Messages {
		if m.Role == "assistant" || m.Role == "system" {
			continue
		}
		for _, p := range m.Parts {
			if p.Kind != ir.Text {
				continue
			}
			if env, ok := claude.EnvReminder(p.Text); ok {
				look(env, true, claude.ClientSaidWorkDir)
				continue
			}
			look(p.Text, true, claude.ClientTurnWorkDir)
		}
	}
	return dir, inTurns
}

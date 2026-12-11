package gateway

import (
	"testing"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// The provider editor's row says how the last run went: the interactive
// mode, or -p with claudeTUI's code. A helper that couldn't start the
// interactive mode doesn't become -p, and says nothing that reads as a -p
// run.
func TestClaudeModeLast(t *testing.T) {
	claude.Last.Lock()
	before := claude.Last.Run
	claude.Last.Unlock()
	t.Cleanup(func() { claude.Last.Lock(); claude.Last.Run = before; claude.Last.Unlock() })

	claude.NoteClaudeRun("off")
	if m := claude.ClaudeModeNow(); m.Last == nil || m.Last.TUI || m.Last.Why != "off" || m.Last.At.IsZero() {
		t.Fatalf("after a -p run: %+v", m.Last)
	}
	claude.NoteClaudeRun("")
	if m := claude.ClaudeModeNow(); m.Last == nil || !m.Last.TUI || m.Last.Why != "" {
		t.Fatalf("after an interactive run: %+v", m.Last)
	}
	// the helper failing to start is no -p run
	w := &lockedWriter{run: &subscriptionRun{}}
	_, _ = w.Write([]byte("claude-tui: Claude Code's interactive mode didn't run: Claude Code ended before it showed its prompt (exit status 1): B\n"))
	if m := claude.ClaudeModeNow(); m.Last == nil || !m.Last.TUI {
		t.Fatalf("after the helper failed: %+v", m.Last)
	}
}

// claudeTUI's code names what sent a run to -p, as a word the GUI
// translates.
func TestClaudeTUICodes(t *testing.T) {
	was := claude.TUIRuns
	claude.TUIRuns = true
	t.Cleanup(func() { claude.TUIRuns = was })
	req := &Request{Request: ir.Request{Messages: []ir.Message{{Role: "user", Parts: []ir.Part{{Kind: ir.Image, URL: "https://example.com/a.png"}}}}}}
	if tui, code := claudeTUI(req, claude.CLI{Path: "/usr/local/bin/claude"}); tui || code != "image" {
		t.Fatalf("an image by its URL: %v %q", tui, code)
	}
	if tui, code := claudeTUI(req, claude.CLI{}); tui || code != "missing" {
		t.Fatalf("no Claude Code: %v %q", tui, code)
	}
}

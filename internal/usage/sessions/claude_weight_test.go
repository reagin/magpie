package sessions

import (
	"fmt"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// TestClaudeWeightFollowsChanges: weight is kept once asked, so every
// change a line makes to the window has to be seen by the next ask, or
// the revision budget trims by a stale size.
func TestClaudeWeightFollowsChanges(t *testing.T) {
	r := &store.ClaudeUsageState{}
	s := &store.State{}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	check := func(step string) {
		t.Helper()
		if got, want := r.Weight(), r.CountWeight(); got != want {
			t.Fatalf("%s: weight %d, counted %d", step, got, want)
		}
		if got, want := r.Weight(), r.CountWeight(); got != want {
			t.Fatalf("%s, asked again: weight %d, counted %d", step, got, want)
		}
	}
	check("empty")
	for i := 0; i < 3*store.ClaudeRevisionEntries; i++ {
		m := r.Message(fmt.Sprintf("msg%d", i%(store.ClaudeRevisionEntries/2)), fmt.Sprintf("req%d", i%7))
		check(fmt.Sprintf("line %d before finish", i))
		at = at.Add(time.Second)
		ccCount(s, m, at, "claude-x", store.Tokens{Input: i}, true)
		ccTool(s, m, at, fmt.Sprintf("tool%d", i%5), fmt.Sprintf("Name%d", i%3), "")
		if m.Blocks == nil {
			m.Blocks = map[string]bool{}
		}
		m.Blocks[fmt.Sprintf("b%d", i)] = true
		r.Finish(m)
		check(fmt.Sprintf("line %d", i))
	}
	c := r.Clone()
	if got, want := c.Weight(), c.CountWeight(); got != want {
		t.Fatalf("clone: weight %d, counted %d", got, want)
	}
	w := claudeWindowOf(r.Window())
	if got, want := w.Weight(), w.CountWeight(); got != want {
		t.Fatalf("window read back: weight %d, counted %d", got, want)
	}
}

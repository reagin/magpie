package gateway

import (
	"testing"
)

// Claude Science's picker lists magpie's models by claude-magpie-<number>:
// one that names no model now is refused too, while a Claude id of its
// own (its default before a pick, its small tasks') still goes to the
// model its last turn was on.
func TestScienceMenuStaleNotMoved(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	outOfCatalog(t, "http://127.0.0.1:1")
	turn := []byte(`{"max_tokens":32000,"tools":[{"name":"Bash"}],"messages":[{"role":"user","content":"hi"}]}`)
	if got := scienceTurn("other/some-model", turn); got != "other/some-model" {
		t.Fatalf("a turn: %q", got)
	}
	stale := scienceAlias + aliasNumber("astra/gpt-6")
	if got := scienceTurn(unprefixed(stale), turn); got != stale {
		t.Errorf("%s went to %q, want it as asked", stale, got)
	}
	if got := scienceTurn("claude-haiku-4-5", turn); got != "other/some-model" {
		t.Errorf("claude-haiku-4-5 went to %q, want the last turn's model", got)
	}
}

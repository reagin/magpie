package gateway

import (
	"net/http/httptest"
	"testing"

	"github.com/yetone/magpie/internal/usage"
)

// The key T3's instance is given reads as Claude Code's for Claude Code
// alone: any other client sending it is counted by its own name, and
// nothing but that key makes a request T3's.
func TestT3ClaudeKeyOnlyWithClaudeCode(t *testing.T) {
	for _, c := range []struct {
		key, ua string
		t3      bool
		agent   string
	}{
		{Token + "-t3code", "claude-cli/2.1.316 (external, sdk-cli)", true, "claude"},
		{Token, "claude-cli/2.1.316 (external, sdk-cli)", false, usage.AgentOf("claude-cli/2.1.316 (external, sdk-cli)")},
		{Token + "-claude", "claude-cli/2.1.316 (external, cli)", false, "claude"},
		{Token + "-t3code", "T3 Code/0.0.24", false, "t3code"},
	} {
		r := httptest.NewRequest("POST", "/v1/messages", nil)
		r.Header.Set("Authorization", "Bearer "+c.key)
		r.Header.Set("User-Agent", c.ua)
		if got := t3ClaudeCode(r); got != c.t3 {
			t.Errorf("%s %s: t3ClaudeCode %v", c.key, c.ua, got)
		}
		if got := agentOf(r); got != c.agent {
			t.Errorf("%s %s: agent %q, want %q", c.key, c.ua, got, c.agent)
		}
	}
}

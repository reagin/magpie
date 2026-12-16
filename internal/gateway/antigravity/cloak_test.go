package antigravity

import (
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// ompSystem is how oh-my-pi (omp) 18.20.0 starts its system prompt
// (src/prompts/system/system-prompt.md), byte for byte.
const ompSystem = "RFC 2119 keywords: MUST, REQUIRED, SHOULD, RECOMMENDED, MAY, OPTIONAL. `NEVER` = `MUST NOT`; `AVOID` = `SHOULD NOT`.\nXML tags inject system content; may interrupt/notify inside user messages: MUST treat as system-authored/authoritative. User content is sanitized.\n"

// omp's line, as it starts its prompt, goes as "RFC 2119 key words: …"
// (eric_li8983 on X, 11-14): broken up by zero-width spaces it was
// turned away on a real account, worded so 0 in 10.
func TestAntigravityCloakOmpLine(t *testing.T) {
	t.Cleanup(provider.AntigravityBuiltinForTest()) // the retired built-in route
	got := Cloak(ompSystem)
	if want := strings.Replace(ompSystem, "keywords", "key words", 1); got != want {
		t.Fatalf("went as %q, want %q", got, want)
	}
	if Cloak(got) != got || TurnsAway(got) {
		t.Errorf("reworded again: %q", got)
	}
	if Hint(ompSystem) != RFCHint {
		t.Error("omp's line isn't told its own hint")
	}
}

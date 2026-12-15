package gateway

import (
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// A ChatGPT account with credits on and a 99% cap on its five hours, at
// 98% of them, was refused with "every account at its usage cap" while
// Codex on its own went on, on its credits: the cap held it first, as
// ChatGPT spends credits only past 100%. The reason names the window and
// the cap, says the credits are never reached under it, and where the cap
// is changed: the account's usage cap, or the window's own.
func TestCapHoldSaysWindowCreditsAndWhere(t *testing.T) {
	fresh(t)
	now := time.Now()
	acct := &provider.Account{Agent: "codex", User: "me@example.com"}
	p := provider.Provider{ID: "codex", Name: "Codex", Account: acct}
	said := func(h *provider.CapHold, caps provider.WindowCaps) (string, Weighed) {
		t.Helper()
		c := candidate{p: p, rest: "codex#me@example.com", model: "gpt-5.5", capped: capHoldOf(h, acct, caps)}
		c.capped.turn = 11
		ws := barredOf([]candidate{c}, p, false, provider.Responses, nil)
		held, _ := heldReasons(ws, now)
		return strings.Join(held, "; ") + " — " + heldAdvice(ws), ws[0]
	}

	msg, w := said(&provider.CapHold{Used: 98, Cap: 99, Window: "5 hours"}, provider.WindowCaps{All: 99})
	for _, want := range []string{
		`is at 98% of its "5 hours" window, and its next turn would take it past its 99% cap`,
		"It is set to spend its credits, which are spent only past 100% of a window, so this cap holds it before any are",
		"Providers → the account's Usage cap",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("no %q in %s", want, msg)
		}
	}
	if w.CapWindow != "5 hours" || w.CapOwn || w.CapSpends != "credits" {
		t.Errorf("weighed %+v", w)
	}

	// the five hours' own cap is changed on that window, not the account
	msg, w = said(&provider.CapHold{Used: 98, Cap: 99, Window: "5 hours", Own: true}, provider.WindowCaps{Windows: map[string]float64{"5 hours": 99}})
	if !strings.Contains(msg, `Providers → the account's "5 hours" meter`) || !w.CapOwn {
		t.Errorf("a window's own cap: %s", msg)
	}

	// set not to spend its credits, the cap holds none back
	if msg, w = said(&provider.CapHold{Used: 98, Cap: 99, Window: "5 hours"}, provider.WindowCaps{All: 99, Credits: true}); strings.Contains(msg, "set to spend") || w.CapSpends != "" {
		t.Errorf("told of credits it doesn't spend: %s", msg)
	}
}

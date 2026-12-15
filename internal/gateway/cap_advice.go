package gateway

// What a usage cap the user set says when it holds an account: the window
// it holds it at, whether that cap is the window's own or the account's,
// and where to change it. A ChatGPT Team account with credits on and a 99%
// cap on its five hours had every call answered "every account at its
// usage cap" at 98% while Codex on its own went on: ChatGPT spends credits
// only past 100% of a window, so the cap held the account before any
// credits could be spent. The hold is right — magpie never overrides a cap
// the user set — but nothing said which window, the credits, or where the
// cap is.

import (
	"fmt"

	"github.com/yetone/magpie/internal/provider"
)

// capHoldOf is the hold h of the account a, its caps caps, puts on it:
// the window and the cap there, and what a cap the user set keeps it from
// spending past its vendor's 100%.
func capHoldOf(h *provider.CapHold, a *provider.Account, caps provider.WindowCaps) *capHold {
	out := &capHold{cap: h.Cap, used: h.Used, back: h.Back, noCredits: h.Credits, extra: h.Credits && a.Agent == "claude",
		amount: h.Amount, count: h.Count, unit: h.Unit, window: h.Window, own: h.Own}
	if h.Cap < 100 && h.Amount == 0 && !h.Credits && !caps.Credits {
		switch a.Agent {
		case "codex":
			out.spends = "credits"
		case "claude":
			out.spends = "extra usage"
		}
	}
	return out
}

// capSpendsSaid is what a reason adds for w held below 100% by a share it
// is capped at while set to spend credits or extra usage past its
// vendor's own 100%: the cap holds it before any are spent.
func capSpendsSaid(w Weighed) string {
	if w.CapSpends == "" || w.NoCredits || w.SpendCap > 0 || w.Budget || w.Unread != "" || w.CapAmount > 0 {
		return ""
	}
	return fmt.Sprintf(". It is set to spend its %s, which are spent only past 100%% of a window, so this cap holds it before any are", w.CapSpends)
}

// capAdvice is where the caps holding ws are changed: the account's usage
// cap, or the window's own where that holds it, named for the one account
// held.
func capAdvice(ws []Weighed) string {
	w := capHeldOne(ws)
	switch {
	case w == nil || w.CapWindow == "":
		return "raise or lift the cap in magpie (Providers → Usage cap or a window's meter, or magpie provider account-cap)"
	case w.CapOwn:
		return fmt.Sprintf("raise or lift the %q window's own cap in magpie (Providers → the account's %q meter, or POST /admin/api/provider/windowcap)", w.CapWindow, w.CapWindow)
	}
	return "raise or lift the cap in magpie (Providers → the account's Usage cap, or magpie provider account-cap)"
}

// capHeldOne is the one of ws held at a usage cap the user set on it, a
// share of one of its windows: nil when none or several are held, or one
// is held for something else (credits it won't spend, a spend cap or
// budget, an amount, usage that can't be read).
func capHeldOne(ws []Weighed) *Weighed {
	var one *Weighed
	for i, w := range ws {
		if w.Capped == 0 {
			continue
		}
		if one != nil || w.NoCredits || w.SpendCap > 0 || w.Budget || w.Unread != "" || w.CapAmount > 0 {
			return nil
		}
		one = &ws[i]
	}
	return one
}

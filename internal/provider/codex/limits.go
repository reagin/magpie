package codex

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

// CodexLimit is one of an account's windows as a reply tells it: the
// share used (0–100), how long the window runs, and when it renews (zero
// when not said).
type CodexLimit struct {
	Used   float64
	Span   time.Duration
	Resets time.Time
}

// CodexGoesOnCredits is whether a ChatGPT account goes on past its
// allowance on credits, told as Codex reads them (/wham/usage's credits,
// the x-codex-credits-* headers, a codex.rate_limits event's credits):
// unlimited, or holding them (has_credits) — a balance said and spent (0
// or less) is none left, whatever has_credits says. A balance not said,
// or not a number, is held.
func CodexGoesOnCredits(has, unlimited bool, balance string) bool {
	if unlimited {
		return true
	}
	if !has {
		return false
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(balance), 64)
	return err != nil || n > 0
}

// OnCredits asks f to be told of a ChatGPT account found to go on past its
// allowance on credits it was not known to hold (NoteCodexCredits, or a
// reading of its usage), and let spend them: what held it as out of its
// allowance holds it no more.
func OnCredits(f func(agent, user string)) {
	creditsHooks.Lock()
	creditsHooks.fs = append(creditsHooks.fs, f)
	creditsHooks.Unlock()
}

var creditsHooks struct {
	sync.Mutex
	fs []func(agent, user string)
}

// TellCredits tells those OnCredits asked.
func TellCredits(agent, user string) {
	creditsHooks.Lock()
	fs := creditsHooks.fs
	creditsHooks.Unlock()
	for _, f := range fs {
		f(agent, user)
	}
}

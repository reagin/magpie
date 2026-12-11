package provider

import (
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
)

// TestCodexIdleLooksLess: while Codex has written no session in
// codex.IdleAfter, an account not near out is read every
// codex.IdleLookEvery, not codex.LoginSwitchEvery; near out it is still read
// every codex.NearOutEvery; and a session written again makes the next
// full look read it at once.
func TestCodexIdleLooksLess(t *testing.T) {
	old := codexIdle
	t.Cleanup(func() { codexIdle = old })
	idle := true
	codexIdle = func(time.Time) bool { return idle }
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)

	if got, was := codexEveryAt(codex.LoginSwitchEvery, now); got != codex.IdleLookEvery || !was {
		t.Fatalf("idle, not near out: %v %v, want %v true", got, was, codex.IdleLookEvery)
	}
	if got, was := codexEveryAt(codex.NearOutEvery, now); got != codex.NearOutEvery || was {
		t.Fatalf("idle, near out: %v %v, want %v false", got, was, codex.NearOutEvery)
	}
	next := now.Add(codex.IdleLookEvery)
	if codexDue(now.Add(codex.LoginSwitchEvery), next, true) {
		t.Fatal("idle still: read again before codexIdleLookEvery")
	}
	if !codexDue(next, next, true) {
		t.Fatal("not read at codexIdleLookEvery")
	}

	idle = false
	if got, was := codexEveryAt(codex.LoginSwitchEvery, now); got != codex.LoginSwitchEvery || was {
		t.Fatalf("in use: %v %v, want %v false", got, was, codex.LoginSwitchEvery)
	}
	if !codexDue(now.Add(codex.LoginSwitchEvery), next, true) {
		t.Fatal("a session written again doesn't have the next look read the account")
	}
	if codexDue(now.Add(time.Minute), now.Add(codex.LoginSwitchEvery), false) {
		t.Fatal("in use: read before its loginSwitchEvery")
	}
}

// TestCodexIdleUnreadableIsInUse: a sessions folder that can't be read
// counts as written, so the account is read every codex.LoginSwitchEvery.
func TestCodexIdleUnreadableIsInUse(t *testing.T) {
	old := codex.SessionsQuiet
	t.Cleanup(func() { codex.SessionsQuiet = old })
	codex.SessionsQuiet = func(string, time.Time, time.Duration) bool { return false }
	if got, was := codexEveryAt(codex.LoginSwitchEvery, time.Now()); got != codex.LoginSwitchEvery || was {
		t.Fatalf("%v %v, want %v false", got, was, codex.LoginSwitchEvery)
	}
}

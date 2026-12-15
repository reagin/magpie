package provider

import (
	"bytes"
	"os"
	"testing"
	"time"
)

// A cap takes one decimal place (99.9% of a 3,194-credit pool leaves 3
// credits, 99% leaves 32): it is saved, read back and holds the account at
// that share, while a whole cap saved before is kept and written as it was,
// "70" and never "70.0".
func TestDecimalCap(t *testing.T) {
	signIn(t) // me@example.com on codex
	if err := SetAccountCap("codex", "me@example.com", 70); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(Path()); err != nil || !bytes.Contains(b, []byte(`"me@example.com": 70`)) && !bytes.Contains(b, []byte(`"me@example.com":70`)) {
		t.Fatalf("a whole cap not saved as a whole number: %s %v", b, err)
	}
	if err := SetAccountCap("codex", "me@example.com", 99.5); err != nil {
		t.Fatal(err)
	}
	if err := SetWindowCap("codex", "me@example.com", "5 hours", 0.1); err != nil {
		t.Fatal(err)
	}
	caps := AccountCapsOf("codex", "me@example.com")
	if caps.All != 99.5 {
		t.Fatalf("the account's cap read back as %v", caps.All)
	}
	if s, _ := caps.Of("5 Hours"); s != 0.1 {
		t.Fatalf("the window's own cap read back as %v", s)
	}
	now := time.Now()
	reset := now.Add(3 * 24 * time.Hour)
	week := func(used float64) Allowance {
		return allowanceOf([]QuotaWindow{{Name: "Weekly", Span: 7 * 24 * time.Hour, Used: used, ResetsAt: &reset}}, now)
	}
	if h := week(99.4).CapHeld("gpt-6", caps, now); h != nil {
		t.Fatalf("held at 99.4%% of a 99.5%% cap: %+v", h)
	}
	if h := week(99.5).CapHeld("gpt-6", caps, now); h == nil || h.Cap != 99.5 {
		t.Fatalf("at 99.5%% of a 99.5%% cap: %+v", h)
	}
}

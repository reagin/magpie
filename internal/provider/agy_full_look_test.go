package provider

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider/antigravity"
	"github.com/yetone/magpie/internal/provider/codex"
)

// The loop's full look, every codex.LoginSwitchEvery, lists no processes when
// it has no switch to make: a list of every process (ps -A, 2,600 of them
// and 0.1s of CPU on a working Mac) was made each 5 minutes for nothing,
// on every computer, agy or no agy. Only a switch asks what runs on agy's
// sign-in.
func TestAgyFullLookListsNoProcesses(t *testing.T) {
	agyWorld(t, true)
	if err := SetAutoSwitch(antigravity.AgyCLIID, true); err != nil {
		t.Fatal(err)
	}
	soon := time.Now().Add(time.Hour)
	by := map[string]SubscriptionQuota{
		"a@x.com": {Windows: []QuotaWindow{agyPoolWindow("Gemini Models", 10, soon)}},
		"b@x.com": {Windows: []QuotaWindow{agyPoolWindow("Gemini Models", 10, soon)}},
	}
	var read, listed atomic.Int32
	LoginUsageVia(func(_ context.Context, agent string) map[string]SubscriptionQuota {
		if agent != antigravity.AgyCLIID {
			return nil
		}
		read.Add(1)
		return by
	})
	oldF, oldFirst := antigravity.Family, codex.FirstSignInLook
	antigravity.Family = func(context.Context) ([]proc.Kin, error) {
		listed.Add(1)
		return nil, nil
	}
	codex.FirstSignInLook = time.Millisecond
	t.Cleanup(func() {
		LoginUsageVia(nil)
		antigravity.Family, codex.FirstSignInLook = oldF, oldFirst
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); KeepAgyOnAnAccountWithRoom(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	// the first full look reads the accounts' room; with room, no switch
	for deadline := time.Now().Add(10 * time.Second); read.Load() == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the loop made no first look")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if agyFirst(t) != "a@x.com" {
		t.Fatalf("switched with room left: first %q", agyFirst(t))
	}
	if n := listed.Load(); n != 0 {
		t.Fatalf("a full look with no switch to make listed every process %d times", n)
	}
}

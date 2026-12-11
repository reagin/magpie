package claude

import (
	"context"
	"errors"
	"testing"
	"time"
)

// usageWaiting has /usage answer after d, or end with its ctx.
func usageWaiting(t *testing.T, d time.Duration) {
	t.Helper()
	CLIUsage.RLock()
	old := CLIUsage.F
	CLIUsage.RUnlock()
	t.Cleanup(func() { UsageVia(old) })
	UsageVia(func(ctx context.Context, _ string) (string, error) {
		select {
		case <-time.After(d):
			return "Current session: 5% used", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
}

// A /usage run outlasts the refresh it is part of: every read on the
// owner's Mac was killed at the refresh's 20s, where Claude Code's two
// rounds of requests take longer.
func TestClaudeUsageOutlastsRefresh(t *testing.T) {
	usageWaiting(t, 200*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got, err := RunUsage(ctx, "")
	if err != nil || got == "" {
		t.Fatalf("run cut at its refresh's deadline: %q, %v", got, err)
	}
}

// It is still bounded, by usageTimeout.
func TestClaudeUsageBounded(t *testing.T) {
	old := usageTimeout
	usageTimeout = 30 * time.Millisecond
	t.Cleanup(func() { usageTimeout = old })
	usageWaiting(t, time.Minute)
	start := time.Now()
	_, err := RunUsage(context.Background(), "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the run's own deadline", err)
	}
	if time.Since(start) > 30*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
}

// And a caller that goes away ends it.
func TestClaudeUsageEndsWithCaller(t *testing.T) {
	usageWaiting(t, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, err := RunUsage(ctx, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
}

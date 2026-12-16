package gateway

import (
	"fmt"
	"testing"
	"time"
)

// A write of affinity.json with as many conversations as it keeps, each
// like a real one (a 930 KB file on the owner's machine).
func BenchmarkSaveSticks(b *testing.B) {
	serverOf(b).sticks.Lock()
	old := serverOf(b).sticks.m
	serverOf(b).sticks.m = map[string]stick{}
	now := time.Now()
	for i := range sticksKept + 500 {
		serverOf(b).sticks.m[fmt.Sprintf("claude|%064x", i)] = stick{rest: "rest-" + fmt.Sprint(i%40), who: fmt.Sprintf("provider-%d/acct-%d", i%7, i%13),
			model: "claude-opus-5-5", effort: "high", turn: i % 50, at: now.Add(-time.Duration(i) * time.Minute),
			cacheRead: 100000 + i, cacheWrite: i, hour: hourCache{tokens: i * 3, at: now.Add(-time.Duration(i) * time.Second)}}
	}
	serverOf(b).sticks.Unlock()
	b.Cleanup(func() { serverOf(b).sticks.Lock(); serverOf(b).sticks.m = old; serverOf(b).sticks.Unlock() })
	b.ReportAllocs()
	for b.Loop() {
		serverOf(b).saveSticks()
	}
}

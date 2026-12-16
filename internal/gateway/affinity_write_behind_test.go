package gateway

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

// Who answered a conversation is written to affinity.json behind the
// answer, once in a while: each answer marshalled up to 512 conversations
// and wrote and renamed the file, one answer after another.
func TestSticksWrittenBehind(t *testing.T) {
	fresh(t)
	was := sticksFlushAfter
	sticksFlushAfter = 2 * time.Second // as outside a test binary
	s := serverOf(t)
	t.Cleanup(func() { s.flushSticks(); sticksFlushAfter = was })
	s.sticks.Lock()
	s.sticks.m = map[string]stick{}
	s.sticks.Unlock()
	os.Remove(sticksPath())
	c := candidate{p: provider.Provider{ID: "a", Key: "k"}, model: "m", rest: "a"}
	for i := range 200 {
		s.answered(fmt.Sprintf("conv-%d", i), c, 1, ir.Usage{})
	}
	if _, err := os.Stat(sticksPath()); err == nil {
		t.Fatal("affinity.json written on a request answered")
	}
	s.sticks.Lock()
	_, ok := s.stickOf("conv-199")
	s.sticks.Unlock()
	if !ok {
		t.Fatal("the last answer isn't known in memory")
	}
	s.flushSticks() // as the gateway ends
	b, err := os.ReadFile(sticksPath())
	if err != nil {
		t.Fatalf("not written as the gateway ends: %v", err)
	}
	var saved map[string]savedStick
	if err := json.Unmarshal(b, &saved); err != nil || len(saved) != 200 {
		t.Fatalf("written %d conversations (%v), want 200", len(saved), err)
	}

	// and by itself, a moment later
	sticksFlushAfter = 10 * time.Millisecond
	os.Remove(sticksPath())
	s.answered("conv-late", c, 1, ir.Usage{})
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b, err := os.ReadFile(sticksPath()); err == nil && json.Unmarshal(b, &saved) == nil && saved["conv-late"].Who != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an answer never written")
		}
	}
}

func BenchmarkAnswered(b *testing.B) {
	was := sticksFlushAfter
	sticksFlushAfter = 2 * time.Second // as outside a test binary
	b.Cleanup(func() { serverOf(b).flushSticks(); sticksFlushAfter = was })
	serverOf(b).sticks.Lock()
	serverOf(b).sticks.m = map[string]stick{}
	for i := range sticksKept {
		serverOf(b).sticks.m[fmt.Sprintf("conv-%d", i)] = stick{rest: "a", who: "a#k", model: "m", turn: 3, at: time.Now()}
	}
	serverOf(b).sticks.Unlock()
	c := candidate{p: provider.Provider{ID: "a", Key: "k"}, model: "m", rest: "a"}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		serverOf(b).answered(fmt.Sprintf("conv-%d", i%sticksKept), c, 3, ir.Usage{Input: 100})
	}
	b.StopTimer()
	serverOf(b).flushSticks()
}

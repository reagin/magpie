package gateway

import (
	"context"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// claudeRoom counts the Claude Code processes magpie has running for
// Claude subscriptions: each conversation's run, busy, waiting for its next
// turn or on its caller's tool results, and each one-off test, warm-up and
// /usage read. Each holds about 100 MiB of its own (Claude Code 2.1.303 on
// Linux arm64: 86–112 MiB anonymous, the 285 MB binary's pages shared), and
// nothing bounded how many ran: a 512 MiB service had 2 busy runs and 14
// starting at once, and the kernel killed them (#2956). A new one waits for
// room (take): an idle run is let go for it first, its session shelved for
// its next turn, then one waiting claude.RoomParkLongest on tool results; with
// neither, it waits for one to end, claude.RoomWait at most, and is answered
// 503, which routing passes to the next account or provider.
type claudeRoomT struct {
	mu sync.Mutex
	// live is how many Claude Code processes run; leaving how many of them
	// magpie has asked to end, not ended yet; waiting how many asks wait
	// for room
	live, leaving, waiting int
	// freed is closed, and made anew, each time one ends, or a run comes
	// to wait for its next turn (nudge), which may be let go for room
	freed chan struct{}
}

var claudeRoom = &claudeRoomT{freed: make(chan struct{})}

// take waits for room for one Claude Code process, what naming it in the
// log, and gives the func that frees it once the process has ended; left
// says magpie ended it (leave). An ask that finds the room full lets go of
// an idle or long-parked run for it, unless enough are ending already, and
// waits for one to end: claude.RoomWait at most, or as long as ctx lasts.
func (c *claudeRoomT) take(ctx context.Context, what string) (func(left bool), error) {
	var deadline <-chan time.Time
	var timer *time.Timer
	began := time.Now()
	waiting := false
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		if waiting {
			c.mu.Lock()
			c.waiting--
			c.mu.Unlock()
		}
	}()
	for {
		most, why := claude.RunsMost()
		c.mu.Lock()
		if most <= 0 || c.live < most {
			c.live++
			c.mu.Unlock()
			if waiting {
				log.Printf("claude: %s had room after %s", what, time.Since(began).Round(time.Millisecond))
			}
			return c.release, nil
		}
		if !waiting {
			waiting = true
			c.waiting++
			log.Printf("claude: %s waits for room: %d Claude Code processes run, %d may (%s)", what, c.live, most, why)
		}
		freed, live := c.freed, c.live
		evict := c.live-c.leaving >= most && c.leaving < c.waiting
		c.mu.Unlock()
		if evict && letGoForRoom(most) {
			continue // what it let go ends soon: waited for below
		}
		if timer == nil {
			timer = time.NewTimer(claude.RoomWait)
			deadline = timer.C
		}
		select {
		case <-freed:
		case <-time.After(claude.RoomLook):
			// a run parked since before comes to have waited claude.RoomParkLongest
		case <-deadline:
			log.Printf("claude: %s found no room in %s", what, claude.RoomWait)
			return nil, &claude.Full{Live: live, Most: most, Why: why, Waited: claude.RoomWait}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// leave counts a process magpie has asked to end as ending, so asks
// waiting for room don't let go of another for it.
func (c *claudeRoomT) leave() {
	c.mu.Lock()
	c.leaving++
	c.mu.Unlock()
}

// nudge has the asks waiting for room look again: a run has come to wait
// for its next turn.
func (c *claudeRoomT) nudge() {
	c.mu.Lock()
	if c.waiting > 0 {
		close(c.freed)
		c.freed = make(chan struct{})
	}
	c.mu.Unlock()
}

// release frees a process's room once it has ended.
func (c *claudeRoomT) release(left bool) {
	c.mu.Lock()
	c.live--
	if left {
		c.leaving--
	}
	close(c.freed)
	c.freed = make(chan struct{})
	c.mu.Unlock()
}

// letGoForRoom lets go of one run for room, of any bridge: the one idle
// longest, its session shelved for its conversation's next turn as when
// more than idleMost wait, else the one waiting longest on tool results
// past claude.RoomParkLongest (claude.ParkLongest when that is shorter). It says whether
// it found one. Busy runs, and those waiting on tool calls made recently,
// are kept.
func letGoForRoom(most int) bool {
	var idle, parked *subscriptionRun
	var parkedAt time.Time
	var idleBridge *subscriptionBridge
	var idleKey string
	now := time.Now()
	parkMost := min(claude.ParkLongest, claude.RoomParkLongest)
	claude.Bridges.Range(func(k, _ any) bool {
		b := k.(*subscriptionBridge)
		b.mu.Lock()
		for key, run := range b.idle {
			if idle == nil || run.idleAt.Before(idle.idleAt) {
				idle, idleBridge, idleKey = run, b, key
			}
		}
		for _, run := range b.runs {
			run.mu.Lock()
			at, closed, killed := run.parkedAt, run.closed, run.killed
			run.mu.Unlock()
			if !closed && !killed && !at.IsZero() && now.Sub(at) >= parkMost && (parked == nil || at.Before(parkedAt)) {
				parked, parkedAt = run, at
			}
		}
		b.mu.Unlock()
		return true
	})
	why := "magpie let it go to make room for another Claude Code (" + strconv.Itoa(most) + " may run at once)"
	if idle != nil {
		b := idleBridge
		b.mu.Lock()
		if b.idle[idleKey] != idle {
			b.mu.Unlock()
			return true // taken meanwhile: the room is looked at again
		}
		b.shelve(idle, false)
		delete(b.idle, idleKey)
		if idle.idleKey == idleKey {
			idle.idleKey = ""
		}
		b.mu.Unlock()
		log.Printf("claude: an idle run on %s is let go to make room (%d may run at once); its conversation's next turn resumes its session", idle.model, most)
		idle.abortFor(why)
		return true
	}
	if parked != nil {
		log.Printf("claude: a run on %s waiting on tool results since %s is let go to make room (%d may run at once)", parked.model, parkedAt.Format(time.TimeOnly), most)
		parked.abortFor(why)
		return true
	}
	return false
}

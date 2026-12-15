package gateway

import (
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// keepable says the session of a run that just ended can be kept for a
// branch to be cut from: a session on disk with a line, a turn or a turn's
// start (turns, turnBranch) to cut at, Claude Code's own record of its
// conversation — not one on the shelf already, one whose turn was taken
// back (rewound, which the file may not say), or one the client marks its
// own cache in.
func (r *subscriptionRun) keepable() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessionID != "" && len(r.sessions) > 0 && !r.shelved && !r.clientMarks && !r.rewound &&
		(len(r.lines) > 0 || r.backLine != "" || r.backMsg != "" || len(r.turns) > 0)
}

// keepEnded keeps the session of a run that just ended (keepable) for a
// branch to be cut from, and says whether it did, with the runs let go
// for it past claude.EndedMost, whose files the caller removes (b.mu held): not
// as the gateway stops, nor one whose account was handed over to Claude
// Code itself.
func (b *subscriptionBridge) keepEnded(run *subscriptionRun) (bool, []*subscriptionRun) {
	if b.stopping || run.handed {
		return false, nil
	}
	if b.ended == nil {
		b.ended = map[*subscriptionRun]claude.EndedRun{}
	}
	if e, ok := b.ended[run]; ok { // removed again: kept from now
		e.Timer.Stop()
		delete(b.ended, run)
	}
	var drop []*subscriptionRun
	for len(b.ended) >= claude.EndedMost {
		var oldest *subscriptionRun
		for r, e := range b.ended {
			if oldest == nil || e.At.Before(b.ended[oldest].At) {
				oldest = r
			}
		}
		b.ended[oldest].Timer.Stop()
		delete(b.ended, oldest)
		drop = append(drop, oldest)
	}
	b.ended[run] = claude.EndedRun{At: time.Now(), Timer: time.AfterFunc(claude.EndedLongest, func() { b.dropEnded(run) })}
	return true, drop
}

// dropEnded lets an ended run's session go, its time over.
func (b *subscriptionBridge) dropEnded(run *subscriptionRun) {
	b.mu.Lock()
	e, ok := b.ended[run]
	delete(b.ended, run)
	shelved := false
	if ok {
		run.mu.Lock()
		shelved = run.shelved
		run.mu.Unlock()
	}
	b.mu.Unlock()
	if ok {
		e.Timer.Stop()
		if !shelved {
			run.removeFiles()
		}
	}
}

// dropAllEnded lets every ended run's session go, as the gateway stops.
func (b *subscriptionBridge) dropAllEnded() {
	b.mu.Lock()
	b.stopping = true
	ended := b.ended
	b.ended = nil
	b.mu.Unlock()
	for run, e := range ended {
		e.Timer.Stop()
		run.mu.Lock()
		shelved := run.shelved
		run.mu.Unlock()
		if !shelved {
			run.removeFiles()
		}
	}
}

// endedRuns is the ended runs kept, with when each ended (b.mu held).
func (b *subscriptionBridge) endedRuns() map[*subscriptionRun]time.Time {
	m := make(map[*subscriptionRun]time.Time, len(b.ended))
	for r, e := range b.ended {
		m[r] = e.At
	}
	return m
}

// removeFiles removes the run's session.
func (r *subscriptionRun) removeFiles() {
	r.mu.Lock()
	sid, sessions := r.sessionID, r.sessions
	r.mu.Unlock()
	claude.RemoveSession(sessions, sid)
}

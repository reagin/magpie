package antigravity

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// AgyAppQuit, set by the agent package, quits the Antigravity app as ⌘Q
// does (on Windows its windows are asked to close; one gone to the tray
// is ended) and answers how to open it again; an error when it isn't
// running here or stays open.
var AgyAppQuit func(ctx context.Context) (reopen func(context.Context) error, err error)

// QuietBeforeQuit is how long no conversation may have been written to
// before magpie quits the Antigravity app for a switch: longer than
// BusyWindow, as a model thinking between two steps writes nothing.
var QuietBeforeQuit = 2 * time.Minute

// Wake has KeepAgyOnAnAccountWithRoom look at once, for a pick just
// held back.
var Wake = make(chan struct{}, 1)

// LoopOn counts the KeepAgyOnAnAccountWithRoom loops running here:
// the magpie serving the gateway runs one.
var LoopOn atomic.Int32

// PickLoop is the look for a held pick in a magpie with no
// KeepAgyOnAnAccountWithRoom (keepAgyPickMade): stop ends it, done is
// closed once it has.
var PickLoop struct {
	sync.Mutex
	Stop, Done chan struct{}
}

// Retry has one look at a held pick at a time.
var Retry sync.Mutex

// AgyPick is what became of the user's pick of agy's account when
// something running held it back: made around the Antigravity app
// (Restarted; Reopened false when it didn't open again), or Waiting to be
// made once what runs (App, PIDs, Plugin, Turn, StillOpen) has finished;
// Quits says magpie quits and reopens the app for it then.
type AgyPick struct {
	To        string `json:"to"`
	Restarted bool   `json:"restarted,omitempty"`
	Reopened  bool   `json:"reopened,omitempty"`
	Waiting   bool   `json:"waiting,omitempty"`
	App       bool   `json:"app,omitempty"`
	PIDs      []int  `json:"pids,omitempty"`
	Plugin    []int  `json:"plugin,omitempty"`
	Turn      bool   `json:"turn,omitempty"`
	StillOpen bool   `json:"stillOpen,omitempty"`
	Quits     bool   `json:"quits,omitempty"`
}

// Busy says err is a switch of agy's sign-in held back by what runs
// (*AgyRunning) or a turn under way (*AgyTurnError).
func Busy(err error) (run *AgyRunning, turn bool, ok bool) {
	var t *AgyTurnError
	switch {
	case errors.As(err, &run):
		return run, false, true
	case errors.As(err, &t):
		return nil, true, true
	}
	return nil, false, false
}

// PickWaiting says a pick of the user's is held.
func PickWaiting() bool {
	Pending.Lock()
	defer Pending.Unlock()
	return Pending.Picked
}

// PickDone forgets a held pick: made, replaced by a switch made, or
// one that can't be made any more.
func PickDone() {
	Pending.Lock()
	if Pending.Picked {
		Pending.Agent, Pending.From, Pending.To, Pending.Picked = "", "", "", false
		Pending.Said, Pending.Running, Pending.Turn = false, AgyRunning{}, false
	}
	Pending.Unlock()
}

// StopAgyPickLoop ends keepAgyPickMade's look and waits for it.
func StopAgyPickLoop() {
	PickLoop.Lock()
	stop, done := PickLoop.Stop, PickLoop.Done
	PickLoop.Stop, PickLoop.Done = nil, nil
	PickLoop.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

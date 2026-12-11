package provider

// A switch of agy's account the user picked (Only switch agy's sign-in
// on) that something running holds back: agy or the Antigravity app in
// the middle of a turn, or running on agy's sign-in, which it would
// write back over the switch (antigravity.QuitFirst). Refused, the user had to
// quit what runs and pick again, every time (jimlee0824v2 on X: "every
// time I switch it pops up; can it close by itself and switch?"). Two
// things are done for them instead, and neither cuts a turn short:
//
//   - the Antigravity app running alone, idle for antigravity.QuietBeforeQuit (no
//     conversation written to), is quit as ⌘Q does, agy is switched,
//     and the app is opened again on the new account (AgyAppQuit, set by
//     the agent package, as the Agents row's Restart does). An app still
//     open after the quit (it may be asking something in its window) is
//     left open;
//   - anything else (a turn under way, agy itself, the agy-cli plugin's
//     agy, an app that didn't quit) keeps the pick, and
//     KeepAgyOnAnAccountWithRoom makes it once that has finished,
//     looking every antigravity.WaitEvery; the Antigravity app is then quit and
//     opened again as above. A magpie that doesn't serve the gateway
//     (another one does, or it is paused) has no such loop, and looks
//     for the pick itself (keepAgyPickMade). A newer pick replaces it, and one that
//     can't be made any more (signed out, Only switch off) is dropped.
//
// agy's ACP servers that an editor keeps running (Orca's), idle, are
// ended for the pick and started again by the editor (agy_acp.go).
// magpie's own switches (agy_auto.go) end those too, and otherwise only
// wait: magpie quits the app only for a switch the user asked for. The
// command line refuses as before (SwitchLogin): nothing of its process
// stays to make it later.

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/antigravity"
)

// SwitchLoginHow is SwitchLogin for the GUI: a pick of agy's account
// held back by what runs is made around the Antigravity app or kept for
// later (agy_pick.go), and pick says which; nil for a switch made as
// asked.
func SwitchLoginHow(agent, user string) (pick *antigravity.AgyPick, err error) {
	held := SwitchLogin(agent, user)
	pick, err = agyPickHeld(agent, user, held)
	// made around the app, or once agy's idle ACP servers had ended
	if err == nil && (pick != nil && pick.Restarted || pick == nil && held != nil) {
		servedMoved()
	}
	return pick, err
}

// agyPickHeld is what is done with the user's pick of agy's account
// that err held back, err itself for any other; nil and nil once made
// after agy's idle ACP servers were ended (antigravity.EndIdleACP).
func agyPickHeld(agent, user string, err error) (*antigravity.AgyPick, error) {
	run, turn, busy := antigravity.Busy(err)
	if !busy {
		return nil, err
	}
	if run != nil {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		ended := antigravity.EndIdleACP(c, *run, user)
		cancel()
		if ended {
			err = switchLoginBy(agent, user, false)
			if run, turn, busy = antigravity.Busy(err); !busy {
				return nil, err
			}
		}
	}
	if run != nil && run.App && len(run.PIDs) == 0 && len(run.Plugin) == 0 && antigravity.AgyAppQuit != nil {
		pick, err, done := switchAroundAgyApp(agent, user)
		if done {
			return pick, err
		}
		if pick != nil { // asked to quit, and still open
			return agyHold(agent, user, *run, false, true), nil
		}
		// written to within antigravity.QuietBeforeQuit: a turn, for the app
		turn = antigravity.TurnWithin(antigravity.QuietBeforeQuit) != ""
	}
	var r antigravity.AgyRunning
	if run != nil {
		r = *run
	} else {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		r, _ = antigravity.RunningNow(c) // what else to wait for, for the line only
		cancel()
	}
	return agyHold(agent, user, r, turn, false), nil
}

// switchAroundAgyApp quits the idle Antigravity app, switches agy to
// user and opens the app again. done is false when it wasn't done: the
// app wasn't idle long enough, or there is no way to quit it here (pick
// nil), or it stayed open (pick not nil), or something else came to run
// on agy's sign-in meanwhile; the pick is then held.
func switchAroundAgyApp(agent, user string) (pick *antigravity.AgyPick, err error, done bool) {
	if antigravity.TurnWithin(antigravity.QuietBeforeQuit) != "" {
		return nil, nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	reopen, err := antigravity.AgyAppQuit(ctx)
	if err != nil {
		log.Printf("agy: the Antigravity app didn't quit for the switch to %s: %v", user, err)
		return &antigravity.AgyPick{StillOpen: true}, nil, false
	}
	err = switchLoginBy(agent, user, false)
	rerr := reopen(ctx)
	if rerr != nil {
		log.Printf("agy: opening the Antigravity app again: %v", rerr)
	}
	if _, _, busy := antigravity.Busy(err); busy {
		return nil, nil, false
	}
	if err != nil {
		return nil, err, true
	}
	log.Printf("agy: quit the idle Antigravity app, signed agy in to %s and opened the app again", user)
	return &antigravity.AgyPick{To: user, Restarted: true, Reopened: rerr == nil}, nil, true
}

// agyHold keeps the user's pick of user for later, held back by r or a
// turn under way.
func agyHold(agent, user string, r antigravity.AgyRunning, turn, stillOpen bool) *antigravity.AgyPick {
	from := ""
	for _, l := range Logins(antigravity.AgyCLIID) {
		if l.Active {
			from = l.User
		}
	}
	what := slices.Clone(r.Names())
	if turn {
		what = append([]string{"the turn under way"}, what...)
	}
	antigravity.Pending.Lock()
	if !antigravity.Pending.Picked || !strings.EqualFold(antigravity.Pending.To, user) {
		log.Printf("agy: the switch to %s waits for %s; magpie makes it then", user, strings.Join(what, ", "))
	}
	antigravity.Pending.Agent, antigravity.Pending.From, antigravity.Pending.To = agent, from, user
	antigravity.Pending.Picked, antigravity.Pending.Said, antigravity.Pending.Running, antigravity.Pending.Turn = true, true, r, turn
	antigravity.Pending.Unlock()
	select {
	case antigravity.Wake <- struct{}{}:
	default:
	}
	keepAgyPickMade()
	return &antigravity.AgyPick{To: user, Waiting: true, App: r.App, PIDs: slices.Clone(r.PIDs), Plugin: slices.Clone(r.Plugin), Turn: turn, StillOpen: stillOpen, Quits: antigravity.AgyAppQuit != nil}
}

// keepAgyPickMade looks for the held pick every antigravity.WaitEvery, and at
// once, in a magpie that runs no KeepAgyOnAnAccountWithRoom, until it is
// made or dropped, or such a loop starts and takes it over.
func keepAgyPickMade() {
	if antigravity.LoopOn.Load() > 0 {
		return
	}
	antigravity.PickLoop.Lock()
	defer antigravity.PickLoop.Unlock()
	if antigravity.PickLoop.Stop != nil {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	antigravity.PickLoop.Stop, antigravity.PickLoop.Done = stop, done
	go func() {
		defer close(done)
		defer func() {
			antigravity.PickLoop.Lock()
			if antigravity.PickLoop.Stop == stop {
				antigravity.PickLoop.Stop, antigravity.PickLoop.Done = nil, nil
			}
			antigravity.PickLoop.Unlock()
		}()
		t := time.NewTimer(antigravity.WaitEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			case <-antigravity.Wake:
			}
			if antigravity.LoopOn.Load() > 0 { // the loop takes it over
				select {
				case antigravity.Wake <- struct{}{}:
				default:
				}
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			go func() {
				select {
				case <-stop:
					cancel()
				case <-ctx.Done():
				}
			}()
			retryAgyPick(ctx)
			cancel()
			if !antigravity.PickWaiting() {
				return
			}
			t.Reset(antigravity.WaitEvery)
		}
	}()
}

// retryAgyPick makes the held pick once nothing holds it back. The
// processes and conversations are looked at first, so the keyring isn't
// read every antigravity.WaitEvery while agy runs.
func retryAgyPick(ctx context.Context) {
	antigravity.Retry.Lock()
	defer antigravity.Retry.Unlock()
	antigravity.Pending.Lock()
	agent, to, picked := antigravity.Pending.Agent, antigravity.Pending.To, antigravity.Pending.Picked
	antigravity.Pending.Unlock()
	if !picked {
		return
	}
	if p, err := Find(antigravity.AgyCLIID); err == nil && !p.SwitchOnly {
		log.Printf("agy: the switch to %s is dropped: Only switch agy's sign-in is off", to)
		antigravity.PickDone()
		return
	}
	r, err := antigravity.RunningNow(ctx)
	if err != nil {
		return // unknown: the next look
	}
	quiet := antigravity.BusyWindow
	if r.App {
		quiet = antigravity.QuietBeforeQuit
	}
	turn := antigravity.TurnWithin(quiet) != "" && (r.App || !antigravity.TurnRefused())
	// agy's idle ACP servers are ended for it (agyPickHeld)
	acp := !turn && antigravity.ACPIdle(r)
	if len(r.PIDs) > 0 && !acp || len(r.Plugin) > 0 || turn || r.App && antigravity.AgyAppQuit == nil {
		antigravity.Pending.Lock()
		if antigravity.Pending.Picked && strings.EqualFold(antigravity.Pending.To, to) {
			antigravity.Pending.Running, antigravity.Pending.Turn = r, turn
		}
		antigravity.Pending.Unlock()
		return
	}
	err = switchLoginBy(agent, to, false)
	if err == nil {
		antigravity.PickDone()
		log.Printf("agy: signed in to %s, as picked, now that nothing runs on its sign-in", to)
		servedMoved()
		return
	}
	pick, err := agyPickHeld(agent, to, err)
	switch {
	case err != nil:
		log.Printf("agy: the switch to %s is dropped: %v", to, err)
		antigravity.PickDone()
	case pick == nil: // made once agy's idle ACP servers had ended
		antigravity.PickDone()
		log.Printf("agy: signed in to %s, as picked", to)
		servedMoved()
	case pick.Restarted:
		antigravity.PickDone()
	}
}

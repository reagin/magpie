package provider

// agy's account switched by itself when it runs low (#1908), and the
// check every switch of agy's sign-in makes first: nothing running on it.
//
// A switch writes the keyring entry agy and the Antigravity app read.
// One already running keeps the account it read at start, and renews that
// account's token about five minutes before it runs out, writing it back
// into the same entry: the switch is undone within the hour, and the
// account the user was moved off is spent on. So a switch, the user's or
// magpie's, is made only while no agy and no Antigravity app runs on agy's
// own sign-in; one run by the agy-cli plugin for another account (HOME in
// its own folder, SSH_CONNECTION set, so agy keeps that sign-in in a file
// there) never touches the entry and doesn't count. agy's ACP server that
// an editor such as Orca keeps running is ended for a switch once idle,
// and the editor starts it again (agy_acp.go).
//
// With "Switch by itself when an account runs low" on as well
// (Provider.AutoSwitch, off unless the user turns it on), magpie reads the
// account agy is on every codex.LoginSwitchEvery; when one of its quota pools
// (Gemini, Claude & GPT, …) is at the subscription's spent share, it
// signs agy in to the first other account whose same pools have room.
// Google's quota is per pool, each with its own windows, so an account
// past its line in one pool is not past it in another: only the pools
// that are spent need room on the next. While agy runs, the switch waits,
// looking at the processes every antigravity.WaitEvery, and is made once they have
// ended, before the next agy starts as far as a look can tell; agy's ACP
// servers alone, idle, are ended for it (antigravity.EndIdleACP). The
// account magpie moved off is not signed in again by itself: one used up,
// then the next.

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/antigravity"
	"github.com/yetone/magpie/internal/provider/codex"
)

// agyPoolsPast is the pools of q, by name, with a window of their own at
// share or past at now ("" for a window of the whole account's), and
// whether q is spent outright: held, or at its usage cap.
func agyPoolsPast(q SubscriptionQuota, share float64, caps WindowCaps, now time.Time) (pools []string, all bool) {
	// a pool's window is the pool's alone, set aside by the plugin or not
	whole := q
	whole.Windows = slices.DeleteFunc(slices.Clone(q.Windows), func(w QuotaWindow) bool { return w.Pool != "" })
	if q.Held || capReached(q, caps, now) || usedPast(whole, share, now) {
		return nil, true
	}
	for _, w := range q.Windows {
		if w.Pool == "" || w.Model != "" || w.Family != "" || w.Text || w.Used < share || resetPassed(w, now) {
			continue
		}
		if !slices.Contains(pools, w.Pool) {
			pools = append(pools, w.Pool)
		}
	}
	return pools, false
}

// agyHasRoom says q has room in each of pools below share: read, not
// held, with a window of each pool's own, none at share.
func agyHasRoom(q SubscriptionQuota, pools []string, share float64, caps WindowCaps, now time.Time) bool {
	if q.Error != "" {
		return false
	}
	past, all := agyPoolsPast(q, share, caps, now)
	if all {
		return false
	}
	for _, pool := range pools {
		if slices.Contains(past, pool) || !slices.ContainsFunc(q.Windows, func(w QuotaWindow) bool { return w.Pool == pool && w.Model == "" && w.Family == "" }) {
			return false
		}
	}
	return true
}

// agyAutoSwitching says magpie switches agy's account by itself: Only
// switch agy's sign-in and Switch by itself are both on. Unread, it
// doesn't: the keyring is written only on the user's word.
func agyAutoSwitching() bool {
	p, err := Find(antigravity.AgyCLIID)
	return err == nil && p.IsPlugin() && p.SwitchOnly && p.AutoSwitch && !leftAlone(antigravity.AgyCLIID)
}

// nextAgyLogin is the agy-cli account agy should be signed in to instead
// of the one it is on (from), when that one is spent: the first other
// account that is on, signed in, and has room in every pool from is past
// its line in. ok is false when agy should stay; then why, when not "",
// is what keeps magpie from telling whether agy should switch, or from
// switching it: the reading of the account agy is on failed, or no other
// account has room (#1762: a switch that never came said nothing).
func nextAgyLogin(ctx context.Context) (from, to string, ok bool, why string) {
	if !agyAutoSwitching() {
		return "", "", false, ""
	}
	// the account agy is really on, read from its keyring, not magpie's
	// own pick: signed in outside magpie, agy is on another (qq101251 on
	// GitHub, #8429), and that one's usage is what says it is spent
	ls := Logins(antigravity.AgyCLIID)
	s := MarkAgyOn(ls)
	if s.Unread != "" {
		return "", "", false, "agy's sign-in couldn't be read (" + s.Unread + "), so the account it is on is unknown"
	}
	var spares []string
	for _, l := range ls {
		switch {
		case l.Active:
			from = l.User
		case l.On && l.Lapsed == "" && !l.Token && !l.AccessOnly:
			spares = append(spares, l.User)
		}
	}
	if from == "" {
		if s.On != "" {
			return "", "", false, fmt.Sprintf("agy is signed in to %s, which isn't one of agy-cli's accounts in magpie", s.On)
		}
		return "", "", false, "agy is signed in to no agy-cli account magpie has"
	}
	if len(spares) == 0 {
		return "", "", false, fmt.Sprintf("%s is the only agy-cli account that is on and signed in", from)
	}
	share, _ := loginSwitching(antigravity.AgyCLIID)
	now := time.Now()
	// the one reading of agy's usage magpie makes by itself (usageWithheld),
	// as printOnly: agy -p /usage alone (pluginLoginQuota)
	ctx = agySwitchReading(ctx)
	q, known := someLoginUsage(ctx, antigravity.AgyCLIID, from)[from]
	// agy's ACP server refused a turn on from's quota since the last
	// switch: spent now, whatever the reading says yet (#8384, #8429)
	kind, refused := antigravity.QuotaSpent(from, antigravity.AgySwitchedAt(), now)
	if (!known || q.Error != "") && !refused {
		e := q.Error
		if !known {
			e = "no reading"
		}
		return "", "", false, fmt.Sprintf("%s's usage couldn't be read (%s), so whether it is spent is unknown", from, e)
	}
	var pools []string
	all := true
	if known && q.Error == "" {
		pools, all = agyPoolsPast(q, share, AccountCapsOf(antigravity.AgyCLIID, from), now)
	}
	if !all && len(pools) == 0 && refused {
		pools = agyQuotaPools(q, kind)
		all = len(pools) == 0
	}
	if !all && len(pools) == 0 {
		return "", "", false, ""
	}
	if refused {
		log.Printf("agy: agy's ACP server was refused on %s's %s quota (RESOURCE_EXHAUSTED, 429); looking for an account with room now", from, kind)
	}
	// the spares only once the one agy is on is spent (someLoginUsage)
	u := someLoginUsage(ctx, antigravity.AgyCLIID, spares...)
	for _, user := range spares {
		if q, known := u[user]; known && agyHasRoom(q, pools, share, AccountCapsOf(antigravity.AgyCLIID, user), now) {
			return from, user, true, ""
		}
	}
	var each []string
	for _, user := range spares {
		switch q, known := u[user]; {
		case !known:
			each = append(each, user+": no reading")
		case q.Error != "":
			each = append(each, user+": "+q.Error)
		default:
			each = append(each, user+": spent")
		}
	}
	return "", "", false, fmt.Sprintf("%s has used its allowance, and no other account has room (%s)", from, strings.Join(each, "; "))
}

// AgyWaiting is the switch waiting now, nil for none, or once Switch
// automatically is off for one magpie makes by itself.
func AgyWaiting() *antigravity.AgyWait {
	antigravity.Pending.Lock()
	w := antigravity.AgyWait{From: antigravity.Pending.From, To: antigravity.Pending.To, App: antigravity.Pending.Running.App, PIDs: slices.Clone(antigravity.Pending.Running.PIDs), Plugin: slices.Clone(antigravity.Pending.Running.Plugin), Picked: antigravity.Pending.Picked, Turn: antigravity.Pending.Turn, Quits: antigravity.AgyAppQuit != nil}
	antigravity.Pending.Unlock()
	if w.To == "" || !w.Picked && !agyAutoSwitching() {
		return nil
	}
	return &w
}

// SwitchAgyWhenSpent signs agy in to the next agy-cli account with room
// when the one it is on is spent (nextAgyLogin), once nothing runs on
// agy's sign-in, and answers the account it signed agy in to, "" when it
// stayed. waiting says a switch is due and held back by a running agy or
// Antigravity app.
func SwitchAgyWhenSpent(ctx context.Context) (to string, waiting bool, err error) {
	if antigravity.PickWaiting() { // the user's own pick goes first (retryAgyPick)
		return "", true, nil
	}
	from, to, ok, why := nextAgyLogin(ctx)
	antigravity.Pending.Lock()
	if why != "" && why != antigravity.Pending.WhyNot {
		log.Printf("agy: not switched by itself: %s", why)
	}
	antigravity.Pending.WhyNot = why
	if !ok && !antigravity.Pending.Picked {
		antigravity.Pending.From, antigravity.Pending.To, antigravity.Pending.Said, antigravity.Pending.Running, antigravity.Pending.Turn = "", "", false, antigravity.AgyRunning{}, false
	}
	antigravity.Pending.Unlock()
	if !ok {
		return "", false, nil
	}
	return switchAgyWhenFree(ctx, from, to)
}

// switchAgyWhenFree switches agy from from to to, unless something runs
// on agy's sign-in: then it is kept as pending, for the next look. agy's
// idle ACP servers alone are ended for it (antigravity.EndIdleACP), never the
// Antigravity app.
func switchAgyWhenFree(ctx context.Context, from, to string) (string, bool, error) {
	err := switchLoginBy(antigravity.AgyCLIID, to, true)
	if busy, _, _ := antigravity.Busy(err); busy != nil && !busy.App && antigravity.EndIdleACP(ctx, *busy, to) {
		err = switchLoginBy(antigravity.AgyCLIID, to, true)
	}
	// a turn under way holds it back as what runs does: made at a later
	// look, not logged as a failure at each one
	if busy, turn, ok := antigravity.Busy(err); ok {
		antigravity.Pending.Lock()
		defer antigravity.Pending.Unlock()
		if antigravity.Pending.Picked { // the user picked meanwhile: theirs stays
			return "", true, nil
		}
		var r antigravity.AgyRunning
		what := "the turn under way has finished"
		if busy != nil {
			r, what = *busy, strings.Join(busy.Names(), ", ")+" has quit"
		}
		if !antigravity.Pending.Said || !strings.EqualFold(antigravity.Pending.To, to) {
			log.Printf("agy: %s has used its allowance; the switch to %s is put off until %s: while it runs it keeps %s's sign-in and writes it back over a switch", from, to, what, from)
		}
		antigravity.Pending.From, antigravity.Pending.To, antigravity.Pending.Said, antigravity.Pending.Running, antigravity.Pending.Turn = from, to, true, r, turn
		return "", true, nil
	}
	antigravity.Pending.Lock()
	if !antigravity.Pending.Picked {
		antigravity.Pending.From, antigravity.Pending.To, antigravity.Pending.Said, antigravity.Pending.Running, antigravity.Pending.Turn = "", "", false, antigravity.AgyRunning{}, false
	}
	antigravity.Pending.Unlock()
	if err != nil {
		return "", false, err
	}
	share, _ := loginSwitching(antigravity.AgyCLIID)
	log.Printf("agy: %s has used %g%% or more of its allowance; signed it in to %s", from, share, to)
	return to, false, nil
}

// KeepAgyOnAnAccountWithRoom is the look SwitchAgyWhenSpent makes, every
// codex.LoginSwitchEvery, and every antigravity.WaitEvery while a switch waits for agy
// to end: then only the processes are listed, and the account agy is on
// is read again at the usual pace. A pick of the user's held for later
// (agy_pick.go) is looked at first, at once when it is held (antigravity.Wake),
// then every antigravity.WaitEvery, and magpie's own look waits for it.
func KeepAgyOnAnAccountWithRoom(ctx context.Context) {
	antigravity.LoopOn.Add(1)
	defer antigravity.LoopOn.Add(-1)
	t := time.NewTimer(codex.FirstSignInLook)
	defer t.Stop()
	var full, refusal time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-antigravity.Wake:
		}
		if antigravity.PickWaiting() { // the user's pick, looked at every antigravity.WaitEvery
			c, cancel := context.WithTimeout(ctx, 3*time.Minute)
			retryAgyPick(c)
			cancel()
			if antigravity.PickWaiting() {
				t.Reset(antigravity.WaitEvery)
				continue
			}
		}
		antigravity.Pending.Lock()
		pending := antigravity.Pending.To != ""
		antigravity.Pending.Unlock()
		c, cancel := context.WithTimeout(ctx, time.Minute)
		waiting := false
		var err error
		due := !time.Now().Before(full)
		if !due && !pending {
			if at := antigravity.QuotaNewest(); at.After(refusal) && at.After(antigravity.AgySwitchedAt()) && agyAutoSwitching() {
				refusal, due = at, true
			}
		}
		if due || pending {
			// between full looks, only once agy has ended: then the look
			// is made again, the user's own switch since included
			// (agy's idle ACP servers alone are ended for it). A full
			// look lists no processes here: it lists them only if it has
			// a switch to make, and every 5 minutes a list of every
			// process (ps -A) was made for nothing, agy or no agy.
			held := false
			if !due {
				running, lerr := antigravity.RunningNow(c)
				if held = lerr != nil || !running.None() && !antigravity.ACPOnlyHolds(running); held && lerr == nil {
					antigravity.Pending.Lock()
					antigravity.Pending.Running = running
					antigravity.Pending.Unlock()
				}
			}
			if held {
				waiting = true
			} else {
				if due {
					full = time.Now().Add(codex.LoginSwitchEvery)
				}
				_, waiting, err = SwitchAgyWhenSpent(c)
			}
		}
		cancel()
		if err != nil {
			log.Printf("agy: switching to an account with room: %v", err)
		}
		next := time.Until(full)
		if waiting {
			next = min(next, antigravity.WaitEvery)
		}
		// agy's ACP servers' logs, looked at every antigravity.WaitEvery between
		// full looks: a quota refusal logged since brings the next at once
		if agyAutoSwitching() {
			next = min(next, antigravity.WaitEvery)
		}
		t.Reset(max(next, time.Second))
	}
}

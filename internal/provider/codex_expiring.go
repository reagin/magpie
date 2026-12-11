package provider

// A Codex rate-limit reset about to run out unused is spent by itself
// (#624), for the accounts the user lets spend their resets, if the
// account's windows have been used at all — a reset that would start
// nothing again is left to run out, nothing lost. Spending one starts the
// windows again, and what they have left then is lost, while the fresh
// windows are the same whenever it is spent: so it is spent as late as is
// safe, resetLead before it runs out: half an hour unless the user set
// another (settings' CodexResetLead). Earlier loses what the windows have
// left then (#718: spent three hours early, an account held up for the
// five hours but freed again in two lost the 68% of its week it could
// have used before the reset ran out).
// Only when the account is held up now and won't be free again before
// then is it spent at once: nothing more can be used by waiting, and
// spending it frees the account. It is the reset that runs out first that
// is spent (UseCodexReset), so one that lasts longer is kept. This is
// apart from the week's one when the week is used up (AutoUseCodexReset):
// a reset that would be lost anyway takes none of the week's.

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

var expiring = expiringResets{next: map[string]time.Time{}, until: map[string]time.Time{}}

type expiringResets struct {
	sync.Mutex
	next  map[string]time.Time // by account, when to read it again
	until map[string]time.Time // by account, when its soonest reset runs out, as last read
	// pass is the accounts check was asked about since the loop last
	// woke (wake): the ones whose next look it waits for
	pass map[string]bool
}

// check spends one of user's resets, if its windows have been used, when
// the soonest of them runs out within resetLead or the account is
// held up past then (codex.ExpiringResetSpent); look reads its windows and
// resets, spend spends the one that runs out first. Code is "" when none
// was tried. now is wall-clock time: a Mac asleep doesn't count it on the
// monotonic clock, and the reset runs out by the wall clock.
func (e *expiringResets) check(user string, now time.Time, look func() ([]QuotaWindow, *codex.ResetCredits, error), spend func() (codex.ResetOutcome, error)) (codex.ResetOutcome, error) {
	key := strings.ToLower(user)
	now = now.Round(0)
	e.Lock()
	defer e.Unlock()
	if e.until == nil {
		e.until = map[string]time.Time{}
	}
	if e.pass == nil {
		e.pass = map[string]bool{}
	}
	e.pass[key] = true
	if now.Before(e.next[key]) {
		return codex.ResetOutcome{}, nil
	}
	windows, resets, err := look()
	if err == nil && resets != nil && resets.Count > 0 && resets.UntilUnread {
		// held, but when they run out wasn't read: unknown, not never —
		// taken for "none runs out", the account went unread for
		// codex.ResetExpiryFar and a reset running out within it ran out unspent
		err = codex.ErrResetsUntilUnread
	}
	if err != nil {
		// tried again by the reset last read, soon when it is near
		e.next[key] = now.Add(codex.ResetExpiryWatch)
		if u, ok := e.until[key]; ok {
			e.next[key] = codex.RetryResetLook(u, now)
		}
		return codex.ResetOutcome{}, err
	}
	if resets == nil || resets.Count <= 0 || resets.Until == nil {
		// none held, or none runs out
		delete(e.until, key)
		e.next[key] = now.Add(codex.ResetExpiryFar)
		return codex.ResetOutcome{}, nil
	}
	until := resets.Until.Round(0)
	e.until[key] = until
	if !until.After(now) {
		// gone already: another may run out soon after it
		e.next[key] = now.Add(codex.ResetExpiryClose)
		return codex.ResetOutcome{}, nil
	}
	q := SubscriptionQuota{Windows: windows}
	at := codex.ExpiringResetSpent(until, now, usedUp(q, now), backAt(q, now, false))
	if at.IsZero() || at.After(now) || !windowsUsed(windows) {
		// not yet, or nothing to start again yet: the account may be used,
		// or held up, before it runs out; or out of the days set for a
		// reset used by itself (ResetDays) when it would be
		e.next[key] = codex.NextResetLook(until, now)
		return codex.ResetOutcome{}, nil
	}
	out, err := spend()
	if err != nil {
		e.next[key] = codex.RetryResetLook(until, now)
		return out, err
	}
	if out.Code != "reset" {
		e.next[key] = codex.NextResetLook(until, now)
		return out, err
	}
	// another may run out soon after it
	e.next[key] = now.Add(codex.ResetExpiryClose)
	return out, nil
}

// wake is how long the loop (KeepResetsFromRunningOut) sleeps after a pass
// ending at now: until the soonest look due of the accounts the pass went
// over, codex.ResetExpiryClose at most, a second at least. A look due at a
// lead's start is made then, not at the next five-minute pass, and a retry
// due while the pass still ran (a try hung to its bound) is made at once.
// An account the pass skipped (auto-use turned off) waits for nothing.
func (e *expiringResets) wake(now time.Time) time.Duration {
	now = now.Round(0)
	e.Lock()
	defer e.Unlock()
	d := codex.ResetExpiryClose
	for key := range e.pass {
		d = min(d, e.next[key].Sub(now))
	}
	clear(e.pass)
	return max(d, time.Second)
}

// resetRunsOut is when the reset an account will spend by itself before
// it runs out does (check), for routing, which takes it for when its
// windows start again by codex.ExpiringResetSpent (Allowance.Restarts): what
// they have left is lost then, as at their own reset (#717, #718). Zero unless agent's
// account user is let spend the one about to run out (codex.AutoResetsExpiring), holds one that runs
// out, and has used its windows — as check, which spends none on windows
// with nothing to start again. Only holding a reset, auto-use off, is
// nothing: nobody spends it.
func resetRunsOut(agent, user string, windows []QuotaWindow, resets *codex.ResetCredits) time.Time {
	if resets == nil || resets.Count <= 0 || resets.Until == nil || !windowsUsed(windows) || !codex.AutoResetsExpiring(agent, user) {
		return time.Time{}
	}
	return *resets.Until
}

// windowsUsed says whether any of windows, the on-demand ones aside, has
// been used: a reset starts those again.
func windowsUsed(windows []QuotaWindow) bool {
	for _, w := range windows {
		if !w.Aside && w.Used > 0 {
			return true
		}
	}
	return false
}

// SpendExpiringCodexResets goes over the Codex accounts the user lets
// spend their resets and spends one about to run out unused (see check).
func SpendExpiringCodexResets(ctx context.Context) {
	if leftAlone("codex") {
		return // switched off or removed: its allowance isn't read nor a reset spent (#2226)
	}
	users := settings.Load().CodexAutoReset
	if len(users) == 0 {
		return
	}
	usable := map[string]bool{}
	for _, l := range Logins("codex") {
		key := strings.ToLower(l.User)
		usable[key] = usable[key] || l.Lapsed == ""
	}
	for _, user := range users {
		if ctx.Err() != nil {
			return
		}
		if ok, known := usable[strings.ToLower(user)]; known && !ok {
			continue // a lapsed sign-in waits for a new import or sign-in
		}
		if _, expiring := codex.CodexAutoResetWhen(user); !expiring {
			continue // kept to its week used up (#2078)
		}
		ctx := codex.WithResetDetailsWait(ctx, codex.ExpiringResetDetailsWait)
		var who string
		out, err := expiring.check(user, time.Now(), func() ([]QuotaWindow, *codex.ResetCredits, error) {
			var windows []QuotaWindow
			var resets *codex.ResetCredits
			var err error
			who, windows, resets, err = codexUserWindows(ctx, user)
			return windows, resets, err
		}, func() (codex.ResetOutcome, error) {
			// one spend at a time, with the week's used-up one too
			autoReset.Lock()
			defer autoReset.Unlock()
			// read again under the lock: the week's used-up one may have
			// been spent since the look, and a held-up account freed by it
			// isn't one to spend another on
			credit, ok := stillExpiring(ctx, who)
			if !ok {
				return codex.ResetOutcome{}, nil
			}
			// the checks and the spend are of the same reset (#5555): the
			// spend's own read of the cards is no place to pick another —
			// the one the checks passed that has vanished there spends
			// nothing, not the one that runs out later
			return spendCodexReset(ctx, who, credit, codex.ResetUsedExpiring)
		})
		switch {
		case err != nil:
			log.Printf("codex reset about to run out: %s: %v", user, err)
		case out.Code != "":
			log.Printf("codex reset about to run out: %s used it: %s", user, out.Text())
		}
	}
}

// stillExpiring reads who's windows and resets again and says whether
// check would still spend one now, and which: the reset that runs out
// first, so the spend is of the very one the checks passed, never
// another read afresh at the spend (#5555); "" when the cards' list
// isn't the count, the spend then picking as before. A var so tests can
// stand in for it.
var stillExpiring = func(ctx context.Context, who string) (credit string, ok bool) {
	_, windows, resets, err := codexUserWindows(ctx, who)
	if err != nil {
		return "", false
	}
	return spendExpiringNow(windows, resets, time.Now())
}

// spendExpiringNow: the soonest of resets is due to be spent by now
// (codex.ExpiringResetSpent) and windows have been used. credit is the id of
// that soonest one, "" when the list read isn't the count (Each).
func spendExpiringNow(windows []QuotaWindow, resets *codex.ResetCredits, now time.Time) (credit string, ok bool) {
	if resets == nil || resets.Count <= 0 || resets.Until == nil || !windowsUsed(windows) {
		return "", false
	}
	q := SubscriptionQuota{Windows: windows}
	at := codex.ExpiringResetSpent(resets.Until.Round(0), now, usedUp(q, now), backAt(q, now, false))
	if at.IsZero() || at.After(now) {
		return "", false
	}
	// the soonest first (each sorts them so), from the same read as Until
	if len(resets.Each) == resets.Count {
		credit = resets.Each[0].ID
	}
	return credit, true
}

// KeepResetsFromRunningOut spends the Codex resets about to run out unused
// (SpendExpiringCodexResets), three minutes after it starts and then as
// soon as a look is due (wake: a lead's start, a retry), every
// codex.ResetExpiryClose at most, until ctx ends.
func KeepResetsFromRunningOut(ctx context.Context) {
	t := time.NewTimer(3 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		SpendExpiringCodexResets(c)
		cancel()
		t.Reset(expiring.wake(time.Now()))
	}
}

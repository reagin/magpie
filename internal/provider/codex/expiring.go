package codex

import (
	"errors"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// ResetLead is how long before a reset runs out it is spent: the user's
// CodexResetLead, half an hour by default — as late as is safe, with room
// for a few looks (ResetExpiryClose) missed or failed. A value that can't
// be read is the default, never none. Both the spend (ExpiringResetSpent)
// and routing (Allowance.Restarts) read it here, so they can't drift
// apart (#717, #718). Shared: routing reads it on every request.
func ResetLead() time.Duration {
	return settings.Shared().ResetLead()
}

// ResetExpiryNear is how long before a reset runs out its account is
// looked at every ResetExpiryClose, from then until it is spent: the lead
// and half an hour more, an hour at least, so several looks fall inside
// the lead however long it is.
func ResetExpiryNear(lead time.Duration) time.Duration {
	return max(time.Hour, lead+30*time.Minute)
}

var (
	// ResetExpiryClose is how often an account is looked at near a reset
	// running out, after one is spent, and after a failed read or spend
	// then; and how often the accounts are gone over (each is read only
	// when its next look is due)
	ResetExpiryClose = 5 * time.Minute
	// ResetExpiryWatch is how often an account holding a reset that runs
	// out, not yet near, is looked at: it may come to be held up past it
	// (spent at once then), or be used
	ResetExpiryWatch = 30 * time.Minute
	// ResetExpiryFar is the longest an account goes unread: a reset
	// granted meanwhile is seen by then
	ResetExpiryFar = 6 * time.Hour
	// resetExpiryRetry is how soon a read or spend that failed within the
	// lead is tried again once the reset runs out within resetExpiryLast:
	// a five-minute lead has room for several tries, not one
	resetExpiryRetry = time.Minute
	// resetExpiryLast is how close to running out a failure is tried again
	// every resetExpiryRetry, not ResetExpiryClose: a long lead failing all
	// along isn't read every minute for hours
	resetExpiryLast = 15 * time.Minute
)

// ErrResetsUntilUnread: the account holds resets, but when they run out
// couldn't be read
var ErrResetsUntilUnread = errors.New("couldn't read when its resets run out")

// ExpiringResetDetailsWait is how long the background look waits for when
// the resets run out (WithResetDetailsWait)
var ExpiringResetDetailsWait = 30 * time.Second

// NextResetLook is when an account holding a reset that runs out at until
// is looked at next: every ResetExpiryClose within ResetExpiryNear of
// that, every ResetExpiryWatch before then but never past its start — so
// the reset is looked at several times within ResetLead, a look missed
// or failed there still spends it in time. Never past when the lead
// starts either: the look lands on it, not up to ResetExpiryClose after,
// which a lead as short as five minutes couldn't spare.
func NextResetLook(until, now time.Time) time.Time {
	lead := ResetLead()
	if near := until.Add(-ResetExpiryNear(lead)); near.After(now) {
		return minTime(now.Add(ResetExpiryWatch), near)
	}
	next := now.Add(ResetExpiryClose)
	if at := until.Add(-lead); at.After(now) {
		return minTime(next, at)
	}
	return next
}

// RetryResetLook is when a read or spend that failed is tried again: every
// resetExpiryRetry once the reset runs out within resetExpiryLast and its
// lead has started, so a short lead gets several tries; NextResetLook
// otherwise.
func RetryResetLook(until, now time.Time) time.Time {
	if !until.Add(-ResetLead()).After(now) && until.Sub(now) <= resetExpiryLast {
		return now.Add(resetExpiryRetry)
	}
	return NextResetLook(until, now)
}

// ExpiringResetSpent is when a reset that runs out at until is spent by
// itself (check, when the account's windows have been used by then):
// ResetLead before it runs out, or now once that has passed; now
// too when the account is stopped (a window that stops it used up) and
// back, when it is free again (zero: not known), isn't before then — what
// the windows have left can't be used before the reset is spent anyway,
// and spending it frees the account. Zero when it has run out already,
// or when it has more or fewer days left then than the user lets a reset
// used by itself have (settings' ResetDays; shangyuan0818 on X): it is
// never spent by itself. Routing goes by the same time
// (Allowance.Restarts; #717, #718), so the two can't drift apart.
func ExpiringResetSpent(until, now time.Time, stopped bool, back time.Time) time.Time {
	if !until.After(now) {
		return time.Time{}
	}
	at := until.Add(-ResetLead())
	if !at.After(now) || stopped && (back.IsZero() || !back.Before(at)) {
		at = now
	}
	if !ResetInDays(&until, at) {
		return time.Time{}
	}
	return at
}

// ResetInDays says whether a reset that runs out at until (nil: never)
// may be used by itself at at, by the days the user lets such a reset
// have left (settings' ResetDays): with none set, every one may. Shared:
// routing reads it on every request.
func ResetInDays(until *time.Time, at time.Time) bool {
	return settings.Shared().ResetInDays(until, at)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

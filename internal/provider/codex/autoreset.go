package codex

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// The two times an account the user lets spend its resets by itself
// spends one, each of which can be on alone (#2078): its week used up and
// no other account left (AutoUseCodexReset), and the one about to run out
// unused (SpendExpiringCodexResets).
const (
	ResetCaseWeek     = "week"
	ResetCaseExpiring = "expiring"
)

// CodexAutoResetWhen says at which of those times the Codex account user
// spends a reset by itself: both unless the user kept it to one.
func CodexAutoResetWhen(user string) (week, expiring bool) {
	user = strings.ToLower(user)
	s := settings.Load()
	if user == "" || !slices.Contains(s.CodexAutoReset, user) {
		return false, false
	}
	switch s.CodexAutoResetOnly[user] {
	case ResetCaseWeek:
		return true, false
	case ResetCaseExpiring:
		return false, true
	}
	return true, true
}

// CodexAutoReset says whether the Codex account user spends a reset by
// itself at either time.
func CodexAutoReset(user string) bool {
	week, expiring := CodexAutoResetWhen(user)
	return week || expiring
}

// AutoResets says whether agent's account user spends its resets by
// itself at either time; only a Codex account does.
func AutoResets(agent, user string) bool {
	return agent == "codex" && CodexAutoReset(user)
}

// AutoResetsWeek says whether agent's account user spends a reset by itself
// once its week is used up and no other account can answer.
func AutoResetsWeek(agent, user string) bool {
	week, _ := CodexAutoResetWhen(user)
	return agent == "codex" && week
}

// AutoResetsExpiring says whether agent's account user spends the reset
// about to run out by itself.
func AutoResetsExpiring(agent, user string) bool {
	_, expiring := CodexAutoResetWhen(user)
	return agent == "codex" && expiring
}

// AutoResetWords says in a few words when user spends one by itself, for
// the CLI and TUI: "" when it never does.
func AutoResetWords(user string) string {
	switch week, expiring := CodexAutoResetWhen(user); {
	case week && expiring:
		return "auto"
	case week:
		return "auto when the week runs out"
	case expiring:
		return "auto before one expires"
	}
	return ""
}

// SetCodexAutoReset turns that on or off for user, at both times.
func SetCodexAutoReset(user string, on bool) error {
	return setCodexAutoReset(user, on, on)
}

// SetCodexAutoResetCase turns one of the two times (ResetCaseWeek or
// ResetCaseExpiring) on or off for user, the other kept as it is.
func SetCodexAutoResetCase(user, when string, on bool) error {
	week, expiring := CodexAutoResetWhen(strings.TrimSpace(user))
	switch when {
	case ResetCaseWeek:
		week = on
	case ResetCaseExpiring:
		expiring = on
	default:
		return fmt.Errorf("a reset is used by itself when the week runs out (%s) or before one expires (%s), not %q", ResetCaseWeek, ResetCaseExpiring, when)
	}
	return setCodexAutoReset(user, week, expiring)
}

func setCodexAutoReset(user string, week, expiring bool) error {
	user = strings.ToLower(strings.TrimSpace(user))
	s := settings.Load()
	s.CodexAutoReset = slices.DeleteFunc(slices.Clone(s.CodexAutoReset), func(u string) bool { return u == user })
	only := map[string]string{}
	for u, c := range s.CodexAutoResetOnly {
		if u != user {
			only[u] = c
		}
	}
	if user != "" && (week || expiring) {
		s.CodexAutoReset = append(s.CodexAutoReset, user)
		switch {
		case !expiring:
			only[user] = ResetCaseWeek
		case !week:
			only[user] = ResetCaseExpiring
		}
	}
	s.CodexAutoResetOnly = only
	return settings.Save(s)
}

// SetCodexResetLead sets how many minutes before a reset about to run out
// unused it is spent (resetLead), for every account: from
// settings.CodexResetLeadLeast to CodexResetLeadMost, or 0 for the default
// half hour.
func SetCodexResetLead(minutes int) error {
	if minutes != 0 && (minutes < settings.CodexResetLeadLeast || minutes > settings.CodexResetLeadMost) {
		return fmt.Errorf("a reset about to expire is used from %d minutes to %d hours before it does, not %d minutes", settings.CodexResetLeadLeast, settings.CodexResetLeadMost/60, minutes)
	}
	s := settings.Load()
	s.CodexResetLead = minutes
	return settings.Save(s)
}

// SetCodexResetDays sets the days a reset may have left before it runs
// out for one to be used by itself, at either time and for every account:
// at least least and at most most, each from 0 (no bound) to
// settings.CodexResetDaysLimit, least no more than a most set. Using one
// by hand is never held to them.
func SetCodexResetDays(least, most int) error {
	if least < 0 || most < 0 || least > settings.CodexResetDaysLimit || most > settings.CodexResetDaysLimit {
		return fmt.Errorf("a reset's days left are from 0 to %d, not %d to %d", settings.CodexResetDaysLimit, least, most)
	}
	if most > 0 && least > most {
		return fmt.Errorf("at least %d days left is more than at most %d", least, most)
	}
	s := settings.Load()
	s.CodexResetDaysLeast, s.CodexResetDaysMost = least, most
	return settings.Save(s)
}

// SetCodexResetWait sets how many hours before a used-up week renews by
// itself no reset is spent for it (settings' CodexResetWait), for every
// account: from 1 to settings.CodexResetWaitMost, or 0 for never.
func SetCodexResetWait(hours int) error {
	if hours < 0 || hours > settings.CodexResetWaitMost {
		return fmt.Errorf("a used-up week is waited for from 1 to %d hours before it renews, or 0 for never, not %d", settings.CodexResetWaitMost, hours)
	}
	s := settings.Load()
	s.CodexResetWait = hours
	return settings.Save(s)
}

// WaitsForWeek says whether the reset that runs out at until (nil: never)
// is kept, not spent by itself, for a used-up week that renews at week:
// the week renews within the hours set (settings' ResetWait; Steve055s on
// X) and the reset is still there after it. One that runs out by the
// renewal is lost unused anyway, so it is spent.
func WaitsForWeek(week, until *time.Time, now time.Time) bool {
	wait := settings.Shared().ResetWait()
	if wait <= 0 || week == nil || week.Round(0).Sub(now.Round(0)) > wait {
		return false
	}
	return until == nil || until.After(*week)
}

type AutoResetSpent struct {
	Until time.Time    `json:"until"`
	At    time.Time    `json:"at"`
	Out   ResetOutcome `json:"outcome"`
}

// AutoResetWait is how long an account is left before it is looked at
// again: its week not used up, or a reset that couldn't be spent.
var AutoResetWait = map[bool]time.Duration{false: time.Minute, true: 10 * time.Minute}

// AnyInDays says whether r holds a reset that may be used by itself at
// now (ResetInDays). When the list read isn't every reset counted, any
// held does, and the spend's own read of them decides (spendCodexReset).
func (r *ResetCredits) AnyInDays(now time.Time) bool {
	if r == nil || r.Count <= 0 {
		return false
	}
	if len(r.Each) != r.Count {
		return true
	}
	return slices.ContainsFunc(r.Each, func(c ResetCard) bool { return ResetInDays(c.Until, now) })
}

// AutoResetAny stands for every account in spent, when what was spent
// isn't known; AutoResetWeek is the longest a spend counts for.
const (
	AutoResetAny  = "*"
	AutoResetWeek = 7 * 24 * time.Hour
)

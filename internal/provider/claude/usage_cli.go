package claude

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// CLIUsage runs Claude Code's /usage in configDir, or its own
// directory when empty, and is what it printed. The gateway sets it
// (UsageClaudeVia). It is held for reading while it runs, as
// loginUsageFor is: Allowances reads Claude's usage in the background, and
// tests swap it.
var CLIUsage struct {
	sync.RWMutex
	F func(ctx context.Context, configDir string) (string, error)
}

// UsageClaudeVia sets how Claude Code's /usage runs. It returns once no
// run is still going through the one it replaces.
func UsageClaudeVia(f func(ctx context.Context, configDir string) (string, error)) {
	CLIUsage.Lock()
	CLIUsage.F = f
	CLIUsage.Unlock()
}

// RunClaudeUsage is what Claude Code's /usage printed, through
// CLIUsage; errClaudeCannotRun when nothing set it. It runs for
// claudeUsageTimeout (claudeUsageCtx), not to the deadline of the refresh
// it is part of.
func RunClaudeUsage(ctx context.Context, configDir string) (string, error) {
	CLIUsage.RLock()
	defer CLIUsage.RUnlock()
	if CLIUsage.F == nil {
		return "", errClaudeCannotRun
	}
	ctx, done := claudeUsageCtx(ctx)
	defer done()
	return CLIUsage.F(ctx, configDir)
}

// claudeUsageTimeout bounds one Claude Code /usage run. Claude Code 2.1.327
// asks api.anthropic.com in two rounds before /usage prints (three
// requests at once, then one more), so a run takes about twice one
// request's time: 0.3s on a near network, 6.3s with each request 3s, 18.3s
// with each 9s (a proxy that held each request that long, on mote). It
// bounds none of them itself: a request that is never answered held the
// run past 120s. The 20s of a refresh (subscriptionTimeout) killed every
// read on the owner's Mac, where a request takes longer, and a read killed
// is no reading at all: the account's last one, days old, stood in for it.
var claudeUsageTimeout = 45 * time.Second

// claudeUsageCtx is ctx for a /usage run: its deadline claudeUsageTimeout
// from now, whatever deadline ctx has, and ended when ctx is cancelled
// otherwise (a caller gone, magpie quitting).
func claudeUsageCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), claudeUsageTimeout)
	stop := context.AfterFunc(ctx, func() {
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			cancel()
		}
	})
	return run, func() { stop(); cancel() }
}

// ClaudeNoLimitsLine is the line the gateway adds under /usage's text when
// Claude Code's usage_report has the server reporting no meters (limits:
// []): the plan has no 5-hour or weekly limits. Read as /usage's text
// alone (the subscription line, no window), it said "temporarily
// unavailable" (@andy_chen1997 on X, a Claude Enterprise seat). Its words
// say no "usage limit", which UsageDenied reads as an account error.
const ClaudeNoLimitsLine = "Usage report: no meters on this plan"

// "Current session: 13% used · resets Oct 1 at 3:30pm (Asia/Shanghai)",
// "Current week (all models): 4% used · resets Oct 3 at 2pm (Asia/Shanghai)",
// "Current week (Fable): 0% used"
var UsageLineRE = lazyre.New(`^Current (session|week(?: \(([^)]+)\))?):\s*([0-9.]+)% used(?:\s*·\s*resets (.+))?$`)

// A successful /usage run can tell only how the subscription is billed,
// without an allowance. This says nothing about the account's limits.
var ErrClaudeUsageUnavailable = errors.New("Claude Code's /usage is temporarily unavailable")

// UsageUnknown is a /usage read that told nothing of the account,
// for a reason that passes: Claude Code's own "temporarily unavailable",
// or a panel that couldn't load its figures (the helper's "/usage
// couldn't load the plan's usage": still "Loading usage data…", or
// "Failed to load usage data" after a retry). The card keeps the
// account's last reading. Windows' pseudo console showed 2.1.316's panel
// while it still loaded, and the card said the account had no allowance
// (Seagull fries).
var UsageUnknown = lazyre.New(`^(?:Claude Code: )?(?:` + regexp.QuoteMeta(ErrClaudeUsageUnavailable.Error()) + `|/usage couldn't load the plan's usage)`)

var errClaudeCannotRun = errors.New("Claude Code can't be run from here")

// An account error stays visible even when it also mentions a timeout or
// rate limit. It is not a temporary failure to read the usage endpoint.
var UsageDenied = lazyre.New(`(?i)\b(401|403)\b|not (logged|signed) in|signed out|sign-in (has )?expired|unauthorized|forbidden|authentication (failed|required)|invalid (access )?token|(session|usage) limit|hit your limit`)

// Denied says s tells an account error (UsageDenied). Claude
// Code's "(not your usage limit)", which it says of Anthropic turning the
// usage page's requests away for a while ("Claude is temporarily limiting
// requests to the usage page (not your usage limit)"), tells none: read as
// one, a /usage that couldn't load had the account refused.
func Denied(s string) bool {
	return UsageDenied.MatchString(NotYourLimit.ReplaceAllString(s, ""))
}

var NotYourLimit = lazyre.New(`(?i)\(not your usage limit\)`)

// UsageCounts is /usage's closing line of the account's local
// activity ("Last 7d · 403 requests · 388 sessions"), with the " · "
// before it wherever it sits in a line: counts, not the HTTP statuses a
// count of 401 or 403 reads as (SCIYYDy, #4995). Taken out, what is left
// of the line is read: "Last 7d · 403 requests · 388 sessions · HTTP 403
// Forbidden" is an account error. Any span and a count with thousands
// separators ("1,403 requests") are counts too.
var UsageCounts = lazyre.New(`(?: · )?Last [0-9]+[a-z]+ · [0-9][0-9,]* requests? · [0-9][0-9,]* sessions?`)

// Overages is /usage's line for an account past its plan's limits
// and billed for what it uses ("You are currently using your overages to
// power your Claude Code usage. We will automatically switch you back to
// your subscription rate limits when they reset"), which Claude Code
// prints above the account's windows. It is no account error: read as
// one, the reading had no windows and an error, and the switch, which
// stays on an account it can't read, left Claude Code spending overages
// with other accounts that had room (StringKe, #4532).
var Overages = lazyre.New(`(?i)using your overages`)

// ExtraLineRE is the line the gateway adds under /usage's text for an
// account with extra usage on ("usage credits"): Claude Code's -p /usage
// prints no figure for it, but the usage_report it carries (verbose json)
// has the month's cap and spend, which Claude Code read from Anthropic, so
// magpie asks Anthropic nothing. "Extra usage: 271.40 / 500.00 USD spent".
// ClaudeExtraLine writes it.
var ExtraLineRE = lazyre.New(`^Extra usage: ([0-9.]+) / ([0-9.]+) ([A-Za-z]{3}) spent$`)

// ClaudeExtraLine is the line for spent and limit, in cents of currency.
func ClaudeExtraLine(spent, limit float64, currency string) string {
	if currency == "" {
		currency = "USD"
	}
	return fmt.Sprintf("Extra usage: %.2f / %.2f %s spent", spent/100, limit/100, strings.ToUpper(currency))
}

// NoWindow is the helper's word for an interactive /usage panel that
// loaded with no window drawn (claudetui.NoUsageWindow). The gateway reads
// /usage through -p since #5582, which says no such thing.
const NoWindow = "No usage window has started"

func ClipLine(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

// ClipReason is a failure's words, kept long enough to say why.
func ClipReason(s string) string {
	if r := []rune(s); len(r) > 600 {
		return string(r[:600]) + "…"
	}
	return s
}

// ResetTime reads "Oct 1 at 3:30pm (Asia/Shanghai)", "Oct 9, 2:59pm
// (UTC)" (Claude Code 2.1.285 on) or "3pm (Asia/Shanghai)", in the zone
// named, else local time. It ends a window span long, so it is never further
// ahead than that (and claudeResetSlack): a date with no year is in the first
// year it is less than a day past and no further ahead, and a time alone is
// the next one from now no further ahead. Where none is, as for a reading
// days old or a clock that is off, it is in the latest year (or day) where
// it is already past, and the window reads as renewed (elapsed). Where the
// clocks go back and read that time twice, the reading not yet past is
// taken.
func ResetTime(s string, now time.Time, span time.Duration) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	// a usage_report row's resets_at, which the gateway adds as written
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	loc := time.Local
	if i := strings.LastIndex(s, "("); i >= 0 && strings.HasSuffix(s, ")") {
		if l, err := time.LoadLocation(s[i+1 : len(s)-1]); err == nil {
			loc = l
		}
		s = strings.TrimSpace(s[:i])
	}
	s = strings.ReplaceAll(strings.ReplaceAll(s, "AM", "am"), "PM", "pm")
	ref := now.In(loc)
	latest := ref.Add(span + claudeResetSlack)
	for _, layout := range []string{
		"Jan 2 at 3:04pm", "Jan 2 at 3pm", "Jan 2, 2006 at 3:04pm", "Jan 2, 2006 at 3pm",
		"Jan 2, 3:04pm", "Jan 2, 3pm", "Jan 2, 2006, 3:04pm", "Jan 2, 2006, 3pm",
	} {
		t, err := time.ParseInLocation(layout, s, loc)
		if err != nil {
			continue
		}
		if t.Year() != 0 {
			return t, true
		}
		// Dec 31 read just after New Year is last year's
		var past time.Time
		for y := ref.Year() - 1; y <= ref.Year()+1; y++ {
			d := time.Date(y, t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			if r, ok := nextReading(d, ref, ref.Add(-24*time.Hour)); ok && !r.After(latest) {
				return r, true
			}
			if d.Before(ref) {
				past = d
			}
		}
		return past, true
	}
	for _, layout := range []string{"3:04pm", "3pm"} {
		c, err := time.ParseInLocation(layout, s, loc)
		if err != nil {
			continue
		}
		// a day whose clocks skip that time is passed over: Santiago's skip
		// midnight, so "12:30am" before it is the day after tomorrow's
		for d := 0; d <= 2; d++ {
			t := time.Date(ref.Year(), ref.Month(), ref.Day()+d, c.Hour(), c.Minute(), 0, 0, loc)
			if t.Hour() != c.Hour() || t.Minute() != c.Minute() {
				continue
			}
			if r, ok := nextReading(t, ref, ref); ok {
				if !r.After(latest) {
					return r, true
				}
				break
			}
		}
		for d := 0; d >= -2; d-- {
			t := time.Date(ref.Year(), ref.Month(), ref.Day()+d, c.Hour(), c.Minute(), 0, 0, loc)
			if t.Hour() == c.Hour() && t.Minute() == c.Minute() && t.Before(ref) {
				return t, true
			}
		}
		return time.Time{}, false
	}
	return time.Time{}, false
}

// claudeResetSlack is how much further ahead than its window a reset may
// read, as this machine's clock may be behind Anthropic's. Claude Code
// prints the reset from the instant Anthropic gives, seconds dropped, so it
// is never later than that.
const claudeResetSlack = 2 * time.Hour

// nextReading is the first instant whose clock reads as t's does that isn't
// before ref, else the first that isn't before lim. As the clocks go back, an
// hour is read twice, and time.Date may give either instant.
func nextReading(t, ref, lim time.Time) (time.Time, bool) {
	first, last := t, t
	start, end := t.ZoneBounds()
	_, off := t.Zone()
	if !start.IsZero() {
		_, prev := start.Add(-time.Second).Zone()
		if e := t.Add(time.Duration(off-prev) * time.Second); prev > off && e.Before(start) {
			first = e
		}
	}
	if !end.IsZero() {
		_, next := end.Zone()
		if l := t.Add(time.Duration(off-next) * time.Second); next < off && !l.Before(end) {
			last = l
		}
	}
	for _, from := range []time.Time{ref, lim} {
		for _, r := range []time.Time{first, last} {
			if !r.Before(from) {
				return r, true
			}
		}
	}
	return time.Time{}, false
}

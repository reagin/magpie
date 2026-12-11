package provider

import (
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/claude"
)

// Claude Code tells what an account has left as it answers (its
// rate_limit_event, from Anthropic's anthropic-ratelimit-unified-* headers),
// so an account whose usage endpoint keeps turning magpie away (429) is
// known all the same once it has answered.

// claudeKindOrder is w's place among claude.Kinds, the windows Claude Code
// names, as a reading orders them; one it doesn't name goes last.
func claudeKindOrder(w QuotaWindow) int {
	for i, k := range claude.Kinds {
		if k.Name == w.Name {
			return i
		}
	}
	return len(claude.Kinds)
}

// claudeWithUnstarted is a whole reading ws with the 5-hour window every
// Claude account has (as claudeWindowsExpected), when it leaves it out, as not
// started: Anthropic leaves a window out (null) while it hasn't started, so
// /usage has no "Current session" line for an account not used in the last
// five hours, and its card showed no 5-hour window at all (motui9535).
// The week needs none: a reading that tells any window tells the week, a
// session used being the week used too. Ordered as Claude Code names
// them, the 5-hour window first.
func claudeWithUnstarted(ws []QuotaWindow) []QuotaWindow {
	out := withExpected(ws, []QuotaWindow{{Name: "5 hours", Span: 5 * time.Hour}})
	slices.SortStableFunc(out, func(a, b QuotaWindow) int { return claudeKindOrder(a) - claudeKindOrder(b) })
	return out
}

// claudeNoFiveHour says whether the whole reading ws of an account, read at
// now, is of one the vendor sends no 5-hour window for, so claudeWithUnstarted
// must not make one up. Anthropic leaves a window out (null) while it hasn't
// started, which is all an idle account's reading says, so it is the use
// that tells: an account whose week rose since prev, read at prevAt less than
// five hours ago, was used inside five hours, and one used so has a 5-hour
// window running where its plan has one. prev with no 5-hour window at all
// (the made-up one has no reset) stays so, as does the card kept on disk, until
// a reading tells one (shangyuan0818 on X: a verified Ultra account has none).
func claudeNoFiveHour(prev []QuotaWindow, prevAt time.Time, ws []QuotaWindow, now time.Time) bool {
	has := func(l []QuotaWindow) bool {
		return slices.ContainsFunc(l, func(w QuotaWindow) bool { return w.Name == "5 hours" })
	}
	if has(ws) || len(prev) == 0 {
		return false
	}
	if !has(prev) {
		return true // seen without one, and nothing since says it started
	}
	if prevAt.IsZero() || now.Sub(prevAt) >= 5*time.Hour {
		return false
	}
	week := func(l []QuotaWindow) (QuotaWindow, bool) {
		for _, w := range l {
			if w.Name == "7 days" && w.ResetsAt != nil {
				return w, true
			}
		}
		return QuotaWindow{}, false
	}
	a, ok1 := week(prev)
	b, ok2 := week(ws)
	return ok1 && ok2 && b.Used > a.Used && b.ResetsAt.Sub(*a.ResetsAt).Abs() < time.Hour
}

// NoteClaudeLimits keeps what Claude Code said of user's allowance as it
// answered, in place of the windows of the same names last read, and has
// routing weigh the account by it. An answer tells only some windows (a
// rate_limit_event often names five_hour alone): the others stand as last
// read, after a restart as kept on disk (quotas.json), so the week isn't
// lost to an answer that didn't name it (ifccod7391564 on X).
func NoteClaudeLimits(user string, ls []claude.ClaudeLimit) {
	noteClaudeLimits(user, ls, nil)
}

// NoteClaudeLimitsWithOverage is NoteClaudeLimits with whether the same
// rate_limit_event said the account is spending overage. nil means the event
// did not say. A true reading adds Claude's "Extra usage" window until one of
// the used-up windows it follows renews, or a later event says false.
// It says whether the event told a window it knows: one telling none, or
// only overage, is no reading of the account's usage (#9148).
func NoteClaudeLimitsWithOverage(user string, ls []claude.ClaudeLimit, usingOverage *bool) bool {
	return noteClaudeLimits(user, ls, usingOverage)
}

func noteClaudeLimits(user string, ls []claude.ClaudeLimit, usingOverage *bool) bool {
	var heard []QuotaWindow
	said := map[string]claude.StatusTold{}
	for _, l := range ls {
		i := slices.IndexFunc(claude.Kinds, func(k claude.Window) bool { return k.Kind == l.Kind })
		if i < 0 {
			continue
		}
		k := claude.Kinds[i]
		w := QuotaWindow{Name: k.Name, Used: l.Used * 100, Span: k.Span, Model: k.Model}
		if l.ResetsAt > 0 {
			t := time.Unix(l.ResetsAt, 0)
			w.ResetsAt = &t
		}
		heard = append(heard, w)
		if st := claude.ClaudeLimitStatus(l.Status); st != "" && l.ResetsAt > 0 {
			said[l.Kind] = claude.StatusTold{Status: st, Used: w.Used, ResetsAt: l.ResetsAt}
		}
	}
	if len(heard) == 0 && usingOverage == nil {
		return false
	}
	key := strings.ToLower(user)
	onDisk := keptClaudeWindows(key) // read before claudeUsage is held: lastQuotas has its own lock
	c := &claudeUsage
	c.Lock()
	if c.m == nil {
		c.m = map[string]claudeUsageEntry{}
	}
	e := c.m[key]
	kept := e.ws
	if len(kept) == 0 {
		kept = onDisk
	}
	ws := []QuotaWindow{}
	for _, w := range kept {
		if !slices.ContainsFunc(heard, func(h QuotaWindow) bool { return h.Name == w.Name }) {
			ws = append(ws, w)
		}
	}
	ws = append(ws, heard...)
	if usingOverage != nil {
		ws = slices.DeleteFunc(ws, func(w QuotaWindow) bool { return w.Name == "Extra usage" })
		if *usingOverage {
			ws = append(ws, claudeOveragesWindow(ws))
		}
	}
	slices.SortStableFunc(ws, func(a, b QuotaWindow) int { return claudeKindOrder(a) - claudeKindOrder(b) })
	// a window told again without its status has none known now; the
	// map is new, as a copy of e read outside the lock may hold the old
	for kind, st := range e.statuses {
		if !slices.ContainsFunc(ls, func(l claude.ClaudeLimit) bool { return l.Kind == kind }) {
			said[kind] = st
		}
	}
	e.statuses = said
	e.ws, e.at, e.heard = ws, time.Now(), time.Now()
	e.heardSeq = quotaReadSequence.Add(1) // after every reading started before it, as the cards order them
	e.err = nil                           // a new observation supersedes the failed reading
	c.m[key] = e
	c.Unlock()
	StaleAllowance("claude", user)
	return len(heard) > 0
}

// ClaudeUsingOverage says whether the latest allowance kept for user has it
// spending overage: Claude Code's isUsingOverage in a rate_limit_event, or
// its /usage saying "You are currently using your overages". A kept overage
// window ends when the last used-up window it follows renews.
func ClaudeUsingOverage(user string) bool {
	key := strings.ToLower(user)
	now := time.Now()
	claudeUsage.Lock()
	e, ok := claudeUsage.m[key]
	claudeUsage.Unlock()
	var ws []QuotaWindow
	if ok {
		ws = e.windows(now)
	} else {
		ws = elapsed(keptClaudeWindows(key), time.Time{}, now)
	}
	for _, w := range ws {
		if w.Name == "Extra usage" && w.Used >= 100 {
			return true
		}
	}
	return false
}

// KeptClaudeLimits is what is kept of user's allowance as of now, in the
// windows Claude Code names (ClaudeLimit's kinds), each that says when it
// renews: what Claude Code last said as it answered, or its /usage read.
// A window's Status is what Claude Code last said of it, while the window
// kept is the one it said it of (claude.StatusTold); "" otherwise. Nil when
// nothing is kept.
func KeptClaudeLimits(user string) []claude.ClaudeLimit {
	claudeUsage.Lock()
	e, ok := claudeUsage.m[strings.ToLower(user)]
	claudeUsage.Unlock()
	if !ok {
		return nil
	}
	var out []claude.ClaudeLimit
	for _, w := range e.windows(time.Now()) {
		if w.ResetsAt == nil {
			continue // a window that renews when nobody knows says nothing of its own
		}
		for _, k := range claude.Kinds {
			if k.Name == w.Name {
				l := claude.ClaudeLimit{Kind: k.Kind, Used: w.Used / 100, ResetsAt: w.ResetsAt.Unix()}
				if st, ok := e.statuses[k.Kind]; ok && st.Used == w.Used && st.ResetsAt == l.ResetsAt {
					l.Status = st.Status
				}
				out = append(out, l)
				break
			}
		}
	}
	return out
}

// keptClaudeWindows are the windows of Claude account key (lower case)
// kept on disk (quotas.json) that haven't renewed since: what a cold start
// knows of it before /usage or an answer tells it again.
func keptClaudeWindows(key string) []QuotaWindow {
	q, ok := lastReading("claude/" + key)
	if !ok {
		return nil
	}
	var out []QuotaWindow
	for _, w := range q.Windows {
		if w.ResetsAt != nil { // renewed since (elapsed) or never said: unknown now
			out = append(out, w)
		}
	}
	return out
}

// ForgetClaudeLimitsForTest drops what Claude Code told of user's
// allowance, for the gateway's tests: it is kept for the process, so one
// test's answer on an account is still said on the next test's replies.
func ForgetClaudeLimitsForTest(user string) {
	claudeUsage.Lock()
	delete(claudeUsage.m, strings.ToLower(user))
	claudeUsage.Unlock()
}

// ClaudeAllowanceForTest is the allowance routing weighs for limits as
// Claude Code told them, for the gateway's tests.
func ClaudeAllowanceForTest(ls []claude.ClaudeLimit, now time.Time) Allowance {
	var ws []QuotaWindow
	for _, l := range ls {
		for _, k := range claude.Kinds {
			if k.Kind != l.Kind {
				continue
			}
			w := QuotaWindow{Name: k.Name, Used: l.Used * 100, Span: k.Span, Model: k.Model}
			if l.ResetsAt > 0 {
				t := time.Unix(l.ResetsAt, 0)
				w.ResetsAt = &t
			}
			ws = append(ws, w)
		}
	}
	return allowanceOf(ws, now)
}

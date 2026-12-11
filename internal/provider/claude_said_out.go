package provider

// What Claude Code itself said of a Claude account being out ("You've hit
// your weekly limit · resets Nov 24 at 5am (Asia/Shanghai)"), kept till
// the reset it named. The switch off a spent account (NextLogin) took a
// spare by its last reading, and the owner's spares' last readings were
// days old (11-10 to 11-16) with every window's reset passed since, so
// each read as unused: the warm-up had been told worktrial@ was out till
// Nov 24 five times that day, and the switch could still move Claude Code
// onto it, to stop again at its first request. A /usage read that says it
// and one that reads the account well since (claudeWindows) keep this up
// to date.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/claude"
)

func claudeSaidOutPath() string { return filepath.Join(filepath.Dir(Path()), "claude-limits.json") }

// readClaudeSaid is what claude-limits.json keeps. A file that can't be
// read or parsed is unknown, not "none out": ok is false then, and the
// map empty, so nothing is taken as out on its word. One that isn't there
// is none kept (ok).
func readClaudeSaid() (map[string]claude.Said, bool) {
	m := map[string]claude.Said{}
	b, err := os.ReadFile(claudeSaidOutPath())
	if errors.Is(err, fs.ErrNotExist) {
		return m, true
	}
	if err != nil || json.Unmarshal(b, &m) != nil {
		return map[string]claude.Said{}, false
	}
	return m, true
}

// claudeSaidNow is readClaudeSaid's map alone.
func claudeSaidNow() map[string]claude.Said {
	m, _ := readClaudeSaid()
	return m
}

func writeClaudeSaid(m map[string]claude.Said) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	os.MkdirAll(filepath.Dir(claudeSaidOutPath()), 0o700)
	writeFileAtomic(claudeSaidOutPath(), b) // temp, then renamed over
	claude.SaidCache.Lock()
	claude.SaidCache.At = time.Time{} // read again on the next ask
	claude.SaidCache.Unlock()
}

// noteClaudeSaid keeps what s, a run of Claude Code as the account user,
// said: its limit hit (claude.LimitSaid, "(not your usage limit)" aside)
// keeps it out till the reset named. Anything else is left as it was.
func noteClaudeSaid(user, s string, now time.Time) {
	if user == "" {
		return
	}
	said := claude.NotYourLimit.ReplaceAllString(s, "")
	if !claude.LimitSaid.MatchString(said) {
		return
	}
	keepClaudeOutFor(user, claude.LimitFamily("", said), claude.SaidUntil(said, now), said, now)
}

// keepClaudeOut keeps the account user out till until, for said, Claude
// Code's or Anthropic's words, in claude-limits.json. The latest word
// stands: a refusal for the session limit after one for the week says the
// week's is over.
func keepClaudeOut(user string, until time.Time, said string, now time.Time) {
	keepClaudeOutFor(user, "", until, said, now)
}

// keepClaudeOutFor is keepClaudeOut for one model family's limit only
// (family; empty is the whole account's): the account's entry for that
// family is kept, and its whole entry, and the other families', stay as
// they were.
func keepClaudeOutFor(user, family string, until time.Time, said string, now time.Time) {
	if user == "" || !until.After(now) {
		return
	}
	claude.SaidMu.Lock()
	defer claude.SaidMu.Unlock()
	// one that can't be read is written over: what it held is unknown
	// either way, and the word just said is known
	m := claudeSaidNow()
	claude.PruneClaudeSaid(m, now)
	key := strings.ToLower(user)
	e := claude.Said{Until: until, Said: claude.ClipLine(strings.TrimSpace(said))}
	v := m[key]
	if family == "" {
		e.Models = v.Models
		m[key] = e
	} else {
		if v.Models == nil {
			v.Models = map[string]claude.Said{}
		}
		v.Models[family] = e
		m[key] = v
	}
	writeClaudeSaid(m)
}

// clearClaudeSaid drops what was kept for user: /usage read the account
// well since, as ws, and its reading decides. A family's limit is kept
// while ws reads that family's own window full (Fable's "7 days · Fable"
// at 100, not reset) or has none of it: the switch goes by the windows
// of every model alone (usedPast), so a family's is known from here
// only.
func clearClaudeSaid(user string, ws []QuotaWindow) {
	claude.SaidMu.Lock()
	defer claude.SaidMu.Unlock()
	m, ok := readClaudeSaid()
	key := strings.ToLower(user)
	v, kept := m[key]
	if !ok || !kept {
		return
	}
	now := time.Now()
	left := map[string]claude.Said{}
	for f, e := range v.Models {
		if !e.Until.After(now) {
			continue
		}
		read, full := false, false
		for _, w := range ws {
			if w.Model != "" && claude.ClaudeModelFamily(w.Model) == f {
				read = true
				full = full || w.Used >= 100 && !resetPassed(w, now)
			}
		}
		if !read || full {
			left[f] = e
		}
	}
	if len(left) == 0 {
		delete(m, key)
	} else {
		m[key] = claude.Said{Models: left}
	}
	writeClaudeSaid(m)
}

// claudeSaidOut says Claude Code said the account user is out, and the
// reset it named hasn't come yet, with the model Claude Code is on not
// known: a family's limit counts too (claudeSaidOutFor with no
// families).
func claudeSaidOut(user string, now time.Time) bool {
	return claudeSaidOutFor(user, nil, now)
}

// claudeSaidOutFor says the account user is out for Claude Code on the
// model families fams (claudeOnFamilies): out whole, or out for one of
// them. fams nil is not known, and then any family's limit counts, as the
// whole account's did before a limit was kept per family: Claude Code
// held on an account it may be refused on stops mid-task.
func claudeSaidOutFor(user string, fams []string, now time.Time) bool {
	claude.SaidMu.Lock()
	defer claude.SaidMu.Unlock()
	s, ok := claudeSaidNow()[strings.ToLower(user)]
	if !ok {
		return false
	}
	if s.Out("", now) {
		return true
	}
	if fams == nil {
		for f := range s.Models {
			if s.Out(f, now) {
				return true
			}
		}
		return false
	}
	for _, f := range fams {
		if s.Out(f, now) {
			return true
		}
	}
	return false
}

// ClaudeModelOutUntil is until when the Claude account user is out for
// model's family alone (Claude Code's "You've hit your Fable limit", kept
// by the warm-up, a /usage run, a refusal Claude Code wrote, or the
// gateway itself), zero when it isn't: the gateway puts the account
// behind those with room for that model, as for a window it read full,
// and still asks it for the others. A whole-account entry isn't this: the
// gateway rests an account whole by its own refusals and readings.
func ClaudeModelOutUntil(user, model string, now time.Time) time.Time {
	family := claude.ClaudeModelFamily(model)
	if user == "" || family == "" {
		return time.Time{}
	}
	c := &claude.SaidCache
	c.Lock()
	defer c.Unlock()
	if now.Sub(c.At) > claude.SaidCacheFor || now.Before(c.At) {
		c.At = now
		fi, err := os.Stat(claudeSaidOutPath())
		switch {
		case err != nil:
			c.M, c.Mod, c.N = nil, time.Time{}, 0
		case c.M == nil || !fi.ModTime().Equal(c.Mod) || fi.Size() != c.N:
			c.M, c.Mod, c.N = claudeSaidNow(), fi.ModTime(), fi.Size()
		}
	}
	if t := c.M[strings.ToLower(user)].Models[family].Until; t.After(now) {
		return t
	}
	return time.Time{}
}

// claudeStale says windows ws, read at at, are too old to go by at now:
// read longer ago than the shortest of them (claude.StaleDefault when none
// says). A reading from days back whose resets have all passed reads as
// unused (elapsed), and the switch moved Claude Code onto an account that
// was out.
func claudeStale(ws []QuotaWindow, at, now time.Time) bool {
	if at.IsZero() {
		return false
	}
	span := time.Duration(0)
	for _, w := range ws {
		if w.Span > 0 && (span == 0 || w.Span < span) {
			span = w.Span
		}
	}
	if span == 0 {
		span = claude.StaleDefault
	}
	return now.Sub(at) > span
}

// staleSpare says q, a saved Claude account's reading as routing has it,
// is too old to go by (claudeStale): one kept on disk from before (AsOf),
// or one read longer ago than its shortest window. It is read again before
// it is chosen (readSpare), and when it is still that old, every spare
// read freshly goes first.
func staleSpare(q SubscriptionQuota, now time.Time) bool {
	if q.Error != "" {
		return false
	}
	switch {
	case q.AsOf != nil:
		return claudeStale(q.Windows, *q.AsOf, now)
	case q.ReadAt != nil:
		return claudeStale(q.Windows, *q.ReadAt, now)
	}
	return false
}

// NoteClaudeOut keeps the Claude account user out till until because the
// gateway rested the whole account for its allowance (not one model's):
// the bridge's Claude Code was refused, and the switch must not move Claude
// Code onto an account the gateway won't ask either. named is whether
// Anthropic said until (its resetsAt, a reset header, its words, the
// window it reported full); a guess never shortens what is kept already.
func NoteClaudeOut(user string, until time.Time, said string, named bool) {
	noteClaudeOutFor(user, "", until, said, named)
}

// NoteClaudeModelOut is NoteClaudeOut for the gateway resting one model of
// the Claude account user, and not the account, for its family's own
// limit (Anthropic's "You've hit your Fable limit"): the account is kept
// out for that family alone, so the switch passes over it as a spare for
// Claude Code on that family only.
func NoteClaudeModelOut(user, model string, until time.Time, said string, named bool) {
	if family := claude.ClaudeModelFamily(model); family != "" {
		noteClaudeOutFor(user, family, until, said, named)
	}
}

func noteClaudeOutFor(user, family string, until time.Time, said string, named bool) {
	now := time.Now()
	if user == "" || !until.After(now) {
		return
	}
	if strings.TrimSpace(said) == "" {
		said = "Anthropic refused the account for its usage limit"
	}
	if !named {
		claude.SaidMu.Lock()
		s, ok := claudeSaidNow()[strings.ToLower(user)]
		claude.SaidMu.Unlock()
		if family != "" {
			s, ok = s.Models[family], ok && s.Models[family].Until.After(now)
		}
		if ok && !s.Until.Before(until) {
			return
		}
	}
	keepClaudeOutFor(user, family, until, said, now)
}

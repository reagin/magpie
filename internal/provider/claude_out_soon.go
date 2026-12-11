package provider

// Claude Code on its own login asks Anthropic itself, so magpie learns the
// account it is on is out only from a /usage run, which unasked comes
// claudeUsageWait (5 to 15 minutes) after the last, and the switch looked
// only every codex.LoginSwitchEvery. An account burnt from 4% left to its limit
// in two minutes, and Claude Code said "You've hit your 5-hour limit" for
// over a minute while the other account had all of it left (#4443,
// mydosu). So while Claude has an account to move to, its sign-in is
// looked at every claude.LookEvery, and two things make that look read
// /usage at once rather than at its wait:
//
//   - the account near out (claudeNearOut): read every claude.NearOutWait;
//   - Claude Code having written a rate_limit refusal into one of its
//     sessions since the last read (scanClaudeLimits), which is what it
//     shows as "You've hit your … limit". Which account it was refused on
//     the transcript doesn't say, so one written since the switch found
//     Claude Code on the account is taken as that account's: it is kept
//     out till the reset the refusal names (keepClaudeRefusal), and the
//     read cues; a read that comes out well since ends it.

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/codex"
)

// claudeNearOut says the windows ws, of user, the account Claude Code is
// on, are near out: one that stops the account for every model is at
// codex.NearShare or past, or as near its usage cap (capNear), as Codex's
// is (codexLookEvery).
func claudeNearOut(user string, ws []QuotaWindow, now time.Time) bool {
	q := SubscriptionQuota{Windows: ws}
	return usedPast(q, codex.NearShare, now) || capNear(q, AccountCapsOf("claude", user), 100-codex.NearShare, now)
}

// claudeWaitOf is how long after e's last /usage run the next unasked one
// of the account Claude Code is on is due.
func claudeWaitOf(user string, e claudeUsageEntry, now time.Time) time.Duration {
	if e.ws != nil && claudeNearOut(user, e.windows(now), now) {
		return min(e.wait, claude.NearOutWait)
	}
	return e.wait
}

// scanClaudeLimits reads what Claude Code wrote to its sessions (each
// project's *.jsonl) since the last scan and keeps the time of the latest
// rate_limit refusal in claude.LimitHit. The first scan only marks where the
// sessions end: what was refused before magpie looked is the startup
// read's to tell. Its cost is a listing of each project and a read of what
// was added to the sessions written to. It runs once a minute: a
// ReadDir, an lstat of each session and a path and a map made new for
// them were ~1.2 MB a scan of ~600 sessions, so where the system lists a
// folder with its files' sizes (dirent.Each, macOS) no session costs
// anything, and the map is kept, a session gone since dropped from it.
func scanClaudeLimits() {
	c := &claude.Transcripts
	c.Lock()
	defer c.Unlock()
	if c.Off == nil {
		c.Off = map[string]*claude.SessionAt{}
	}
	c.Gen++
	found := 0
	session := func(root, name string, size int64) {
		c.Path = append(append(append(c.Path[:0], root...), filepath.Separator), name...)
		r := c.Off[string(c.Path)]
		if r == nil {
			r = &claude.SessionAt{At: -1}
			c.Off[string(c.Path)] = r
		}
		if r.Gen == c.Gen {
			return // found again, read again after a listing that failed
		}
		r.Gen = c.Gen
		found++
		switch {
		case !c.Started:
			r.At = size
		case r.At == size:
		default:
			r.At = claude.ScanClaudeSession(string(c.Path), max(r.At, 0), size, &c.Line)
		}
	}
	project := func(root string) {
		if dirent.Each(root, func(name string, s dirent.Stat) bool {
			if s.Mode&fs.ModeDir != 0 || !strings.HasSuffix(name, ".jsonl") {
				return true
			}
			size := s.Size
			if s.Mode != 0 { // not a regular file: its own size, as an lstat has it
				fi, err := os.Lstat(filepath.Join(root, name))
				if err != nil {
					return true
				}
				size = fi.Size()
			}
			session(root, name, size)
			return true
		}) {
			return
		}
		files, _ := os.ReadDir(root)
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			if fi, err := f.Info(); err == nil {
				session(root, f.Name(), fi.Size())
			}
		}
	}
	projects := filepath.Join(filepath.Dir(claudeCredentialsPath()), "projects")
	listed := dirent.Each(projects, func(name string, s dirent.Stat) bool {
		root := filepath.Join(projects, name)
		if s.Mode&fs.ModeDir == 0 {
			if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
				return true
			}
		}
		project(root)
		return true
	})
	if !listed {
		dirs, _ := os.ReadDir(projects)
		for _, d := range dirs {
			root := filepath.Join(projects, d.Name())
			if !d.IsDir() {
				if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
					continue
				}
			}
			project(root)
		}
	}
	if found < len(c.Off) {
		for p, r := range c.Off {
			if r.Gen != c.Gen {
				delete(c.Off, p) // gone since the last scan
			}
		}
	}
	if cap(c.Line) > claude.LineKept {
		c.Line = nil
	}
	c.Started = true
}

// claudeOnFamilies is the model families Claude Code is on at now: those
// it answered on in the last claude.OnRecent, else the one its settings
// name ("model": "opus" in settings.json, read, never written), else nil,
// not known. Used to tell whether an account out for one family's limit
// alone (claudeSaidOutFor) stops Claude Code.
func claudeOnFamilies(now time.Time) []string {
	var fams []string
	c := &claude.OnModels
	c.Lock()
	for f, at := range c.At {
		if now.Sub(at) < claude.OnRecent {
			fams = append(fams, f)
		}
	}
	c.Unlock()
	if len(fams) > 0 {
		slices.Sort(fams)
		return fams
	}
	if f := claudeSettingsFamily(); f != "" {
		return []string{f}
	}
	return nil
}

// claudeSettingsFamily is the family of the model Claude Code's own
// settings.json names, read only; empty when it names none, one of no
// family ("default"), or can't be read.
func claudeSettingsFamily() string {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(claudeCredentialsPath()), "settings.json"))
	if err != nil {
		return ""
	}
	var s struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(b, &s) != nil {
		return ""
	}
	return claude.ClaudeModelFamily(s.Model)
}

// keepClaudeRefusal keeps the account Claude Code is on, user, out till
// the reset the latest refusal named (claude-limits.json), when Claude
// Code was refused since it has been on it (since) and settled there
// (claude.SwitchSettles): the transcript doesn't name the account, and one
// written before is another's, as is one that names the very reset kept
// for another account already. The switch then
// passes over the account till its reset, however its /usage reads fail,
// rather than taking it again as the account to go back to, or as a spare
// once Claude Code is moved off. Not while the gateway serves Claude
// Code's requests from its accounts: a refusal is then the gateway's, of
// whichever accounts it tried.
func keepClaudeRefusal(user string, since, now time.Time) {
	if claudeOnGateway("claude") {
		return
	}
	r := &claude.Refused
	r.Lock()
	due := !r.Kept && r.At.After(since.Add(claude.SwitchSettles)) && r.Until.After(now)
	until, said, family := r.Until, r.Said, r.Family
	r.Kept = r.Kept || due
	r.Unlock()
	if !due {
		return
	}
	claude.SaidMu.Lock()
	kept := claudeSaidNow()
	claude.SaidMu.Unlock()
	for k, v := range kept {
		if k != strings.ToLower(user) && (family == "" && v.Until.Equal(until) || family != "" && v.Models[family].Until.Equal(until)) {
			return // the account moved off's, refused once more
		}
	}
	if said == "" {
		said = "Claude Code was refused for its limit"
	}
	keepClaudeOutFor(user, family, until, said, now)
}

// claudeLookDue says Claude's sign-in is to be looked at before the next
// full look: it has an account to move to, and the account Claude Code is
// on is near out, or Claude Code was refused for its limit since that
// account's last /usage run. A refusal makes the account's reading stale
// (StaleAllowance), so the look reads it even with allowances read only
// when asked.
func claudeLookDue() bool {
	// nothing to move it to while the user keeps it where it is
	if leftAlone("claude") || !autoSwitchOn("claude") {
		return false
	}
	var active string
	spare := false
	for _, l := range Logins("claude") {
		switch {
		case l.Active:
			active = l.User
		case l.On && l.Lapsed == "" && l.home == "" && !l.Token:
			spare = true
		}
	}
	if active == "" || !spare {
		return false
	}
	since := claude.OnSince(active, time.Now())
	scanClaudeLimits()
	keepClaudeRefusal(active, since, time.Now())
	claudeUsage.Lock()
	e := claudeUsage.m[strings.ToLower(active)]
	claudeUsage.Unlock()
	if claude.LimitHitAfter(e.tried) {
		StaleAllowance("claude", active)
		return true
	}
	return e.ws != nil && claudeNearOut(active, e.windows(time.Now()), time.Now())
}

// claudeOutUnread says the account Claude Code is on, user, whose reading
// q (known: there is one) tells no allowance, is out all the same: the
// reading is Claude Code's word that it hit its limit, or it failed (a
// /usage run killed at its deadline, not read yet) while Claude Code was
// refused for its limit since it has been on user (claude.LimitHit). Both
// were read as "not known" and kept Claude Code on the account for good:
// /usage killed at its 20 seconds on every look, Claude Code stopped
// mid-task on the owner's accounts with every other one having room, and
// only marking it limited by hand moved it on. A refusal of the account
// itself (signed out, 401) is not this: nothing says it is out.
//
// A limit of one model family alone (Claude Code's "You've hit your
// Fable limit") is out only for Claude Code on that family (fams,
// claudeOnFamilies; nil, not known, counts every family).
func claudeOutUnread(user string, fams []string, known bool, q SubscriptionQuota, now time.Time) bool {
	if known && q.Error == "" {
		return false // read: the reading decides
	}
	said := claude.NotYourLimit.ReplaceAllString(q.Error, "")
	if claude.LimitSaid.MatchString(said) {
		return claude.FamilyStops(claude.LimitFamily("", said), fams)
	}
	if claude.Denied(said) || !claude.LimitHitAfter(claude.OnSince(user, now)) {
		return false
	}
	claude.Refused.Lock()
	family := claude.Refused.Family
	claude.Refused.Unlock()
	return claude.FamilyStops(family, fams)
}

package provider

// Spending a Codex rate-limit reset by itself, for the accounts the user
// said may: when a request finds the account's weekly window used up and
// no other account can take it, one reset starts the windows again and the
// request goes through. Only the week's window counts — five hours pass on
// their own — and one a week at most, so a week's heavy use doesn't eat
// every reset the account holds. What was spent, and until when that week
// ran, is kept in codex-autoreset.json, so a restart doesn't spend another.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

// CodexSignedIn is the ChatGPT account Codex is signed in to now.
func CodexSignedIn() (string, bool) {
	l, ok := liveLogin("codex")
	return l.User, ok
}

var autoReset = autoResets{file: "codex-autoreset.json"}

type autoResets struct {
	sync.Mutex
	file string // its name in magpie's folder
	path string // the file read, read again when that changes (a new HOME)
	// spent: by account, the end of the week a reset was spent in, when,
	// and what spending it did — for the requests that found the same week
	// used up while it was spent, which go through on it too
	spent map[string]codex.AutoResetSpent
	// next: by account, when to look again after a look that spent none
	next map[string]time.Time
}

func (a *autoResets) where() string { return filepath.Join(settings.Dir(), a.file) }

// AutoUseCodexReset spends one of the Codex account user's resets (the one
// Codex is signed in to when "") if the user turned that on for it, its
// weekly window is used up, it holds one, and none was spent by itself in
// this week yet. Code is "" when none was tried; the caller asks again
// only on "reset".
func AutoUseCodexReset(ctx context.Context, user string) (codex.ResetOutcome, error) {
	if user == "" {
		live, ok := liveLogin("codex")
		if !ok {
			return codex.ResetOutcome{}, nil
		}
		user = live.User
	}
	if week, _ := codex.CodexAutoResetWhen(user); !week {
		return codex.ResetOutcome{}, nil
	}
	var who string
	var week *time.Time
	return autoReset.use(user, func(now time.Time) (*time.Time, bool, error) {
		var windows []QuotaWindow
		var resets *codex.ResetCredits
		var err error
		who, windows, resets, err = codexUserWindows(ctx, user)
		if err != nil {
			return nil, false, err
		}
		week = weekUsedUp(windows, now)
		return week, resets.AnyInDays(now), nil
	}, func() (codex.ResetOutcome, error) { return spendWeekReset(ctx, who, week) })
}

// use spends one of user's resets by itself if look finds its week used
// up (and when that week ends) and a reset held, and none was spent by
// itself in that week yet; spend spends it.
func (a *autoResets) use(user string, look func(now time.Time) (week *time.Time, held bool, err error), spend func() (codex.ResetOutcome, error)) (codex.ResetOutcome, error) {
	key := strings.ToLower(user)
	asked := time.Now()
	a.Lock() // one look at a time: those waiting take what it did
	defer a.Unlock()
	a.load()
	now := time.Now()
	if s, ok := a.spent[codex.AutoResetAny]; ok && now.Before(s.Until) {
		return codex.ResetOutcome{}, nil
	}
	if s, ok := a.spent[key]; ok {
		if asked.Before(s.At) {
			// asked while it was being spent, for the same week used up
			return s.Out, nil
		}
		if now.Before(s.Until) {
			return codex.ResetOutcome{}, nil
		}
	}
	if now.Before(a.next[key]) {
		return codex.ResetOutcome{}, nil
	}
	week, held, err := look(now)
	if err != nil {
		a.next[key] = now.Add(codex.AutoResetWait[true])
		return codex.ResetOutcome{}, err
	}
	if week == nil || !held {
		a.next[key] = now.Add(codex.AutoResetWait[week != nil])
		return codex.ResetOutcome{}, nil
	}
	out, err := spend()
	if err != nil || out.Code != "reset" {
		a.next[key] = now.Add(codex.AutoResetWait[true])
		return out, err
	}
	a.spent[key] = codex.AutoResetSpent{Until: *week, At: time.Now(), Out: out}
	a.save()
	return out, nil
}

// weekUsedUp is when the used-up weekly window of windows ends, nil when
// none is used up: the five hours' being full doesn't count.
func weekUsedUp(windows []QuotaWindow, now time.Time) *time.Time {
	for _, w := range windows {
		if w.Span >= 24*time.Hour && !w.Aside && w.Used >= 100 && w.ResetsAt != nil && w.ResetsAt.After(now) {
			return w.ResetsAt
		}
	}
	return nil
}

// load reads what was spent, once; a.Lock is held. A file that can't be
// read or doesn't parse is unknown, never none: read as none, the week's
// auto-use would spend a second reset (#2017). What was spent is then
// taken from codex-resets-used.json, which keeps every reset used for a
// week used up, and when that can't be read either no account spends one
// by itself for a week, the longest a spend the file held could still
// count. A file that doesn't parse is copied aside, as noteResetUsed keeps
// codex-resets-used.json's, and only then written over.
func (a *autoResets) load() {
	if a.path == a.where() {
		return
	}
	a.path = a.where()
	a.spent, a.next = map[string]codex.AutoResetSpent{}, map[string]time.Time{}
	b, err := os.ReadFile(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	kept := false
	if err == nil {
		if err = json.Unmarshal(b, &a.spent); err == nil {
			if a.spent == nil {
				a.spent = map[string]codex.AutoResetSpent{}
			}
			return
		}
		aside := a.path + ".bad-" + time.Now().UTC().Format("20060102T150405.000000000")
		if werr := os.WriteFile(aside, b, 0o600); werr != nil {
			err = fmt.Errorf("%w; keeping it aside: %v", err, werr)
		} else {
			kept = true
			err = fmt.Errorf("%w; kept aside as %s", err, aside)
		}
	}
	if a.spent == nil {
		a.spent = map[string]codex.AutoResetSpent{}
	}
	now := time.Now()
	uses, uerr := codex.ReadResetsUsed()
	if uerr != nil {
		a.spent[codex.AutoResetAny] = codex.AutoResetSpent{Until: now.Add(codex.AutoResetWeek), At: now}
		log.Printf("%s: %v; %v too, so no Codex account spends a reset by itself until %s", a.path, err, uerr, now.Add(codex.AutoResetWeek).Format(time.RFC3339))
	} else {
		for _, u := range uses {
			key := strings.ToLower(u.User)
			if u.Why != codex.ResetUsedWeek || now.Sub(u.At) >= codex.AutoResetWeek || a.spent[key].At.After(u.At) {
				continue
			}
			a.spent[key] = codex.AutoResetSpent{Until: u.At.Add(codex.AutoResetWeek), At: u.At, Out: codex.ResetOutcome{Code: "reset", Windows: u.Windows}}
		}
		log.Printf("%s: %v; what was spent is taken from %s", a.path, err, codex.ResetsUsedPath())
	}
	if kept {
		a.save()
	}
}

// save writes it; a.Lock is held. Through steady.WriteFile, as every write
// of magpie's own state is (#1505): a crash mid-write left logins.json and
// plugin-auth.json zeroed at full length, and one here would read as no
// reset spent this week, so the next look spent a second one.
func (a *autoResets) save() {
	now := time.Now()
	for k, s := range a.spent { // weeks gone by say nothing any more
		if now.After(s.Until) {
			delete(a.spent, k)
		}
	}
	b, _ := json.MarshalIndent(a.spent, "", "  ")
	_ = os.MkdirAll(settings.Dir(), 0o755)
	if err := writeChanged(a.path, append(b, '\n'), 0o644); err != nil {
		log.Printf("writing what a week's auto-use spent to %s: %v", a.path, err)
	}
}

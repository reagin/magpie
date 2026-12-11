package codex

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

const (
	// WarmEvery is how often the windows are looked at.
	WarmEvery = 5 * time.Minute
	// WarmSlack is how far into a window it is still taken as unused: an
	// idle window's reset is always a whole window from now.
	WarmSlack = 10 * time.Minute
	// WarmTries is how many failed warm-ups one reset gets.
	WarmTries = 3
	// WarmRetry is how long a window a warm-up left not started waits for
	// the next, doubling each time up to WarmRetryMax.
	WarmRetry    = 15 * time.Minute
	WarmRetryMax = 4 * time.Hour
	// WarmKickEvery is how often a usage read finding an account's window
	// not started has its windows looked at before the next round.
	WarmKickEvery = 10 * time.Minute
)

// WarmWindow is one window of an account as last seen, and when magpie
// last started it.
type WarmWindow struct {
	ResetsAt time.Time `json:"resetsAt,omitzero"`
	Used     float64   `json:"used"`
	Warmed   time.Time `json:"warmed,omitzero"`
	// Pending is a reset whose warm-up failed, tried again next time
	// until WarmTries have failed.
	Pending bool `json:"pending,omitempty"`
	Failed  int  `json:"failed,omitempty"`
	// Daily is the day ("2006-01-02") the time of day last started this
	// window for (warmup_daily.go).
	Daily string `json:"daily,omitempty"`
	// Idle is how many warm-ups in a row left it not started, and Retry
	// when it is sent the next while it still isn't.
	Idle  int       `json:"idle,omitempty"`
	Retry time.Time `json:"retry,omitzero"`
	// Absent is an expected window the account hasn't (windowAbsent),
	// never warmed while its reading leaves it out.
	Absent bool `json:"absent,omitempty"`
}

// WarmState is every account's windows, by lower-cased user and window name.
type WarmState map[string]map[string]WarmWindow

func ReadWarmState(path string) WarmState {
	st := WarmState{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &st)
	}
	return st
}

// CodexWarm is what came of looking at one account: the windows it was
// sent a request for, and why that failed.
type CodexWarm struct {
	User    string   `json:"user"`
	Windows []string `json:"windows"`
	Err     string   `json:"error,omitempty"`
}

func MapsEqual(a, b map[string]WarmWindow) bool {
	if len(a) != len(b) {
		return false
	}
	for k, x := range a {
		y, ok := b[k]
		if !ok || !x.ResetsAt.Equal(y.ResetsAt) || x.Used != y.Used || !x.Warmed.Equal(y.Warmed) || x.Failed != y.Failed || x.Pending != y.Pending || x.Daily != y.Daily ||
			x.Idle != y.Idle || !x.Retry.Equal(y.Retry) || x.Absent != y.Absent {
			return false
		}
	}
	return true
}

// WarmPick is the cheapest of an account's models, by its list price where
// models.dev has one (#604: GPT-6's cheap one is gpt-6-luna; the list
// has no mini and starts with the flagship gpt-6.1-sol); with no price
// known, a mini, else a luna, else the first it lists.
func WarmPick(ms []catalog.Model, price func(id string) (catalog.Price, bool)) catalog.Model {
	best, cost := -1, 0.0
	for i, m := range ms {
		p, ok := catalog.Price{}, false
		if m.Price != nil {
			p, ok = *m.Price, true
		} else {
			p, ok = price(m.ID)
		}
		if c := p.Input + p.Output; ok && c > 0 && (best < 0 || c < cost) {
			best, cost = i, c
		}
	}
	if best >= 0 {
		return ms[best]
	}
	for _, word := range []string{"mini", "luna"} {
		if i := slices.IndexFunc(ms, func(m catalog.Model) bool { return strings.Contains(m.ID, word) }); i >= 0 {
			return ms[i]
		}
	}
	return ms[0]
}

func WarmedIn(path string) map[string]time.Time {
	out := map[string]time.Time{}
	for user, ws := range ReadWarmState(path) {
		for _, w := range ws {
			if w.Warmed.After(out[user]) {
				out[user] = w.Warmed
			}
		}
	}
	return out
}

// WarmZone is the zone a warm-up's times of day are read in, list's
// (settings.ClockCodexWarm or ClockClaudeWarm) for user "", an
// account's own (CodexWarmAtOf) by its name: the one each was set in,
// else this computer's.
func WarmZone(list string) func(user string) *time.Location {
	return func(user string) *time.Location {
		s := settings.Shared()
		if user != "" {
			return s.ClockIn(settings.ClockCodexWarmOf(user), time.Local)
		}
		return s.ClockIn(list, time.Local)
	}
}

// WarmAts is the ChatGPT accounts' own times of day (settings'
// CodexWarmAtOf), "" for one that has none.
func WarmAts() map[string]string {
	of := settings.Load().CodexWarmAtOf
	out := make(map[string]string, len(of))
	for user, at := range of {
		if at == "off" {
			at = ""
		}
		out[user] = at
	}
	return out
}

// CodexWarmAtOf is user's own time of day to start its 5-hour window at,
// "off" for none; false when it follows settings' CodexWarmAts.
func CodexWarmAtOf(user string) (string, bool) {
	at, ok := settings.Shared().CodexWarmAtOf[strings.ToLower(strings.TrimSpace(user))]
	return at, ok
}

// SetCodexWarmAt gives user a time of day of its own ("06:00"), set in
// zone (the browser's, "" for this computer's), none ("off"), or, "", has
// it follow settings' CodexWarmAts again.
func SetCodexWarmAt(user, at, zone string) error {
	user = strings.ToLower(strings.TrimSpace(user))
	if user == "" {
		return fmt.Errorf("which ChatGPT account?")
	}
	s := settings.Load()
	of := maps.Clone(s.CodexWarmAtOf)
	if of == nil {
		of = map[string]string{}
	}
	delete(of, user)
	if at = strings.TrimSpace(at); at != "" {
		of[user] = at
	}
	s.CodexWarmAtOf = of
	s.SetClockZone(settings.ClockCodexWarmOf(user), zone)
	return settings.Save(s)
}

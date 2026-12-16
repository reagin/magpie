package settings

import (
	"fmt"
	"os"
	"time"
)

// GatewayKeepDaysDefault and GatewayKeepMBDefault are how long and how
// much recorded gateway conversations are kept while GatewayKeepDays and
// GatewayKeepMB are 0; the Most are the largest either can be set to.
const (
	GatewayKeepDaysDefault = 7
	GatewayKeepDaysMost    = 36500
	GatewayKeepMBDefault   = 256
	GatewayKeepMBMost      = 1 << 20 // 1 TiB
)

// GatewayKeep is how long recorded gateway conversations are kept, and
// false when they are kept for ever.
func (s Settings) GatewayKeep() (time.Duration, bool) {
	days := s.GatewayKeepDays
	switch {
	case days < 0:
		return 0, false
	case days == 0:
		days = GatewayKeepDaysDefault
	}
	return time.Duration(min(days, GatewayKeepDaysMost)) * 24 * time.Hour, true
}

// GatewayKeepBytes is how much of the disk recorded gateway conversations
// may take, and false when there is no limit.
func (s Settings) GatewayKeepBytes() (int64, bool) {
	mb := s.GatewayKeepMB
	switch {
	case mb < 0:
		return 0, false
	case mb == 0:
		mb = GatewayKeepMBDefault
	}
	return int64(min(mb, GatewayKeepMBMost)) << 20, true
}

// ImageTimeoutDefault is the minutes an image is given to be drawn when
// ImageTimeout is 0, and ImageTimeoutMost the most it can be set to.
const (
	ImageTimeoutDefault = 5
	ImageTimeoutMost    = 60
)

// VideoTimeoutDefault is the minutes a video's vendor is given for each
// call when VideoTimeout is 0, and VideoTimeoutMost the most it can be set
// to.
const (
	VideoTimeoutDefault = 5
	VideoTimeoutMost    = 60
)

// ImageWait is how long a vendor is given to draw an image and send it:
// ImageTimeout's minutes, ImageTimeoutDefault's when it is 0 (or below),
// and no more than ImageTimeoutMost's when settings.json was written by
// hand past it.
func (s Settings) ImageWait() time.Duration {
	return minutesWithin(s.ImageTimeout, ImageTimeoutDefault, ImageTimeoutMost)
}

// VideoWait is how long a video's vendor is given for each call, read as
// ImageWait reads ImageTimeout.
func (s Settings) VideoWait() time.Duration {
	return minutesWithin(s.VideoTimeout, VideoTimeoutDefault, VideoTimeoutMost)
}

// minutesWithin is m minutes, def when m is 0 (or below), and no more than
// most.
func minutesWithin(m, def, most int) time.Duration {
	if m < 1 {
		m = def
	}
	return time.Duration(min(m, most)) * time.Minute
}

// CodexResetLeadDefault is CodexResetLead's minutes when it is unset, and
// CodexResetLeadLeast and CodexResetLeadMost the range it can be set in;
// CodexResetLeads the choices the app's menu offers, besides its Custom…
// (any minutes in range, as the CLI takes). Three minutes is the least
// (shangyuan0818 on Discord asked for less than 15): the loop wakes at the
// lead's start, a try is bounded at two minutes (the pass's), and a
// failed one is tried again a minute after it began, or at once when that
// is past, so a try hung to its bound still leaves a retry with ~56s before
// the reset runs out; at two a hung try leaves none. app.js's RESET_LEADS
// and resetLeadMinutes, and Custom…'s words, say it too.
const (
	CodexResetLeadDefault = 30
	CodexResetLeadLeast   = 3
	CodexResetLeadMost    = 24 * 60
)

var CodexResetLeads = []int{3, 5, 10, 15, 30, 60, 120, 180, 360, 720, 1440}

// ResetLead is how long before a Codex reset about to run out unused it
// is spent by itself: CodexResetLead's minutes, CodexResetLeadDefault's
// when it is 0 or out of range (written by hand), never none.
func (s Settings) ResetLead() time.Duration {
	m := s.CodexResetLead
	if m < CodexResetLeadLeast || m > CodexResetLeadMost {
		m = CodexResetLeadDefault
	}
	return time.Duration(m) * time.Minute
}

// CodexResetDaysLimit is the most either of CodexResetDaysLeast and
// CodexResetDaysMost can be set to: a year, past any reset ChatGPT grants.
const CodexResetDaysLimit = 365

// ResetDays is how long a Codex reset may have left before it runs out
// for it to be used by itself: at least least, at most most, most 0 for
// no bound. A value written by hand below 0 counts as 0, and one past
// CodexResetDaysLimit as it; least past most is taken as written, so no
// reset is used by itself, never as no range at all.
func (s Settings) ResetDays() (least, most time.Duration) {
	day := func(n int) time.Duration { return time.Duration(min(max(n, 0), CodexResetDaysLimit)) * 24 * time.Hour }
	return day(s.CodexResetDaysLeast), day(s.CodexResetDaysMost)
}

// CodexResetWaitMost is the most hours CodexResetWait can be set to: a
// week, the longest a used-up week can still have to run.
const CodexResetWaitMost = 7 * 24

// ResetWait is how long before a used-up week renews no Codex reset is
// spent by itself for it (CodexResetWait): 0, none, when it is unset; one
// written by hand below 0 counts as 0, and past CodexResetWaitMost as it.
func (s Settings) ResetWait() time.Duration {
	return time.Duration(min(max(s.CodexResetWait, 0), CodexResetWaitMost)) * time.Hour
}

// ResetInDays says whether a Codex reset that runs out at until (nil:
// never) is in ResetDays' range at now, by the wall clock.
func (s Settings) ResetInDays(until *time.Time, now time.Time) bool {
	least, most := s.ResetDays()
	if until == nil {
		return most == 0
	}
	left := until.Round(0).Sub(now.Round(0))
	return left >= least && (most == 0 || left <= most)
}

// SearchCountDefault is the pages a search is answered with when
// SearchCount is 0, and SearchCountMost the most it can be set to: Brave
// and Tavily return no more than 20.
const (
	SearchCountDefault = 6
	SearchCountMost    = 20
)

// SearchPages is how many pages a search that names no count is answered
// with: SearchCount, SearchCountDefault when it is 0 (or below), and no
// more than SearchCountMost when settings.json was written by hand past it.
func (s Settings) SearchPages() int {
	if s.SearchCount < 1 {
		return SearchCountDefault
	}
	return min(s.SearchCount, SearchCountMost)
}

// BusyLoadMost is past the highest BusyLoad: plugin.LoadMost, the most a
// plugin's reported load is kept at, so a threshold at it moves nothing.
const BusyLoadMost = 10000

// ClassifyTimeoutDefault is the seconds a classifier is given when
// ClassifyTimeout is 0, and ClassifyTimeoutMost the most it can be set to:
// the turn waits on it before it goes anywhere, with nothing sent to its
// agent meanwhile. 15, not 8: a classifier that reasons before it answers
// (MiniMax thinks even asked for none; Grok 4.6 and GPT-6 Luna go no lower
// than low) took 4 to 10 seconds over a real routing prompt, so 8 cut it
// off on most turns and the group lost its intent routing (ESern29751 on
// X). One that doesn't reason answers in a second or two either way.
const (
	ClassifyTimeoutDefault = 15
	ClassifyTimeoutMost    = 60
)

// ClassifyWait is how long a classifier is given to answer:
// ClassifyTimeout's seconds, ClassifyTimeoutDefault's when it is 0 (or
// below), and no more than ClassifyTimeoutMost's when settings.json was
// written by hand past it.
func (s Settings) ClassifyWait() time.Duration {
	n := s.ClassifyTimeout
	if n < 1 {
		n = ClassifyTimeoutDefault
	}
	return time.Duration(min(n, ClassifyTimeoutMost)) * time.Second
}

// DefaultPort is the gateway's port unless Settings or MAGPIE_ADDR say
// another.
const DefaultPort = 3425

// CheckPort says what is wrong with a port for the gateway: one from 1024
// to 65535 (below that a system wants an administrator to listen on it),
// or 0 for the default.
func CheckPort(p int) error {
	if p != 0 && (p < 1024 || p > 65535) {
		return fmt.Errorf("the gateway's port is a number from 1024 to 65535, not %d", p)
	}
	return nil
}

// GatewayAddr is where the gateway listens: MAGPIE_ADDR when it is set,
// else the port Settings has, on loopback (Magic_zero on Discord: 3425 was
// taken, and a port of one's own is easier to tell apart).
func GatewayAddr() string {
	if a := os.Getenv("MAGPIE_ADDR"); a != "" {
		return a
	}
	return SavedAddr()
}

// SavedAddr is GatewayAddr with MAGPIE_ADDR left aside: the address of the
// magpie whose settings these are, which one the variable moves (magpie-dev,
// a sandbox) runs beside.
func SavedAddr() string { return SavedAddrOf(Shared()) }

// SavedAddrOf is SavedAddr by the settings s.
func SavedAddrOf(s Settings) string {
	p := s.Port
	if p == 0 || CheckPort(p) != nil {
		p = DefaultPort
	}
	return fmt.Sprintf("127.0.0.1:%d", p)
}

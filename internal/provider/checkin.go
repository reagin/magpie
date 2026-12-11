package provider

// A daily check-in, whichever vendor's: WorkBuddy's (workbuddy_checkin.go)
// and Trae CN's (trae_checkin.go). Each account in use is checked in once
// a Beijing day, except Qoder's campaigns and ZCode's gift plans,
// rechecked every 30 minutes but for a captcha or own-app answer, which
// waits on the user, and an ineligible one, which waits for the day
// (plugins#1926), and an answer that may be the vendor's day before
// (provisional, #3326), asked again every 30 minutes until a claim or an answer from noon on.
// The loop asks for a day from the time of day the user set on, the
// check-in's own (settings.CheckinAtOf) or every vendor's
// (settings.CheckinAt; checkinGate), else as the day turns.
// A press asks the vendor again for a done, inactive or ineligible one.
// What came of it is kept in the vendor's file by its key for reuse
// (see workbuddy_checkin.go for when a failure is tried again).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/settings"
)

// checkinAcct is an account checked in each day.
type checkinAcct struct {
	User     string
	On       bool
	key      string // its entry in the file; "" for one that can't be told apart
	provider string // the provider its card is under, which the user can switch off
	do       func(context.Context) Checkin
}

// checkiner checks the accounts it lists in, keeping what came of it at
// path; mu keeps two check-ins (the loop and a press) from asking for one
// account at once.
type checkiner struct {
	path     string
	now      func() time.Time
	mu       *sync.Mutex
	by       string // the vendor, Checkin.By; "" for WorkBuddy
	label    string // the vendor in the log
	recheck  bool   // its campaigns can change before the Beijing day ends
	accounts func() []checkinAcct
	// only, of a press for one account (CheckInAccount), is its key: the
	// others are neither asked nor said, and it is asked even while left
	// out of the daily check-in, whose switch it leaves as it is
	only string
}

// checkinRunner is a check-in the daily loop runs.
type checkinRunner interface {
	checkinNow(ctx context.Context, soon bool) []Checkin
	clock() time.Time
}

// checkinRoundUnbounded marks plugin check-ins whose accounts have their own
// budgets and must not share the built-in round's two-minute deadline
type checkinRoundUnbounded interface {
	checkinRoundUnbounded()
}

func (c checkiner) clock() time.Time { return c.now() }

// checkinNow checks each account in use in for today that isn't yet, and
// keeps what came of it; soon, a failure is tried again without waiting
// out checkinRetry. It says how every account stands, those it didn't
// ask as last kept.
func (c checkiner) checkinNow(ctx context.Context, soon bool) []Checkin {
	if discoveryOff() {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	day := checkinDay(now)
	st, err := readCheckins(c.path)
	if err != nil {
		// unknown, never empty: nothing is asked or written, the file
		// is left as it is, and each account says why
		return c.unread(now, err)
	}
	var out []Checkin
	changed := false
	// one account signed in twice (the built-in and the plugin) is
	// checked in once
	asked := map[string]bool{}
	// and an account the user left out is not asked at all, by the loop
	// or a press (#1902)
	off := checkinOff()
	gate := checkinGate(now, c.by)
	for _, a := range c.accounts() {
		if !a.On || a.key == "" || asked[a.key] || !c.reaches(a.key, off) {
			continue
		}
		// nor, by the loop, one whose provider is switched off or removed
		// (leftAlone); a press still checks it in
		if !soon && leftAlone(a.provider) {
			continue
		}
		asked[a.key] = true
		prev, seen := st[a.key]
		// the loop asks for a day not yet asked from the user's time of
		// day on (checkinGate); a press asks at once
		if !soon && (!seen || prev.Day != day) && now.Before(gate) {
			if seen {
				prev.User, prev.By, prev.Name = a.User, c.by, checkinName(a.provider, a.User)
				out = append(out, prev.shown())
			}
			continue
		}
		settled := prev.settled(day, now, soon)
		// a press asks the vendor again for a done, inactive or
		// ineligible magpie saw no claim for: answered from the record,
		// a press never reached the vendor (#3326). A claim, and an
		// answer the user acts on (own-app, captcha), stand.
		if soon && prev.unclaimedAnswer() {
			settled = false
		}
		// and the loop asks again an answer that may be the vendor's
		// day before (#3326), unless the vendor said when its day turns
		// (ValidUntil, held to in settled)
		if settled && prev.provisional() && prev.ValidUntil.IsZero() {
			settled = now.Sub(prev.At) < checkinEvery
		}
		if c.recheck {
			// a captcha or own-app answer waits on the user, in the
			// vendor's app, so the loop leaves it for the day: asked
			// again every 30 minutes, ZCode's claim only answered 3007
			// again, and the reporter's accounts went on to 3012
			// (plugins#503). A press still asks.
			// An ineligible answer is about the account, not the day's
			// campaigns, so it waits for the day too, unless its until
			// (settled) says when to ask again: a free Qoder account
			// answered ineligible ten times in 4.5 hours (plugins#1926),
			// and ZCode's plan not offered yet says half an hour.
			// A failure held to its until waits it out (heldUntil).
			waits := prev.Outcome == CheckinCaptcha || prev.Outcome == CheckinOwnApp || prev.Outcome == CheckinIneligible || now.Before(prev.heldUntil())
			settled = settled && !soon && (waits || now.Sub(prev.At) < checkinEvery)
			if prev.Checked() && !prev.ValidUntil.IsZero() {
				settled = settled && now.Before(prev.ValidUntil)
			}
		}
		if seen && settled {
			prev.User, prev.By, prev.Name = a.User, c.by, checkinName(a.provider, a.User)
			out = append(out, prev.shown())
			continue
		}
		// through the account's own proxy, else its provider's, as its
		// usage is read (loginQuota), never the global one past them: a
		// provider set to direct whose check-in went out through the
		// global proxy was refused there (#2777)
		r := a.do(ViaLogin(ctx, a.provider, a.User))
		r.Day, r.At = day, now
		if r.Offline && seen && prev.Day == day && prev.Offline {
			r.Tries = prev.Tries + 1
		}
		switch {
		case r.Outcome == CheckinClaimed:
			r.Claimed = now
		case seen && prev.claimedOn(day):
			// a done after magpie's own claim is that claim
			r.Claimed = cmp.Or(prev.Claimed, prev.At)
		}
		st[a.key], changed = r, true
		r.User, r.By, r.Name, r.Asked = a.User, c.by, checkinName(a.provider, a.User), true
		out = append(out, r.shown())
	}
	if changed {
		if b, err := json.MarshalIndent(st, "", "  "); err == nil {
			if err := writePrivate(c.path, append(b, '\n')); err != nil {
				log.Printf("%s check-in: %v", c.label, err)
			} else {
				wroteCheckins(c.path, st)
			}
		}
	}
	return out
}

// checkinGate is when the loop first asks for the Beijing day now is on,
// for the check-in by: the first time of day its own time
// (settings.CheckinAtOf) names, else every vendor's (settings.CheckinAt),
// in the zone it was set in (the browser's, plugins#1346), else on now's
// clock (the computer's zone), at or after the day's start; the start
// when none is set (as before: as the day turns). Every Beijing day holds
// one, so a time set never skips one; on a day a clock change leaves
// without it, the start.
func checkinGate(now time.Time, by string) time.Time {
	at, zone := checkinAtOf(settings.Shared(), by, now.Location())
	return checkinGateAt(now, at, zone)
}

// checkinGateAt is checkinGate for the time of day at, read in zone.
func checkinGateAt(now time.Time, at string, zone *time.Location) time.Time {
	t := now.In(beijing)
	start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, beijing)
	h, m, ok := settings.Clock(at)
	if !ok {
		return start
	}
	l := start.In(zone)
	g := time.Date(l.Year(), l.Month(), l.Day(), h, m, 0, 0, l.Location())
	if g.Before(start) {
		g = time.Date(l.Year(), l.Month(), l.Day()+1, h, m, 0, 0, l.Location())
	}
	if !g.Before(start.AddDate(0, 0, 1)) {
		return start
	}
	return g
}

// checkinAtOf is the time of day the check-in by asks from, and the zone
// it is read in: its own (CheckinAtOf), else every vendor's (CheckinAt),
// each in the zone it was set in, else own.
func checkinAtOf(s settings.Settings, by string, own *time.Location) (string, *time.Location) {
	k := settings.CheckinKey(by)
	if at, ok := s.CheckinAtOf[k]; ok {
		return at, s.ClockIn(settings.ClockCheckinOf(k), own)
	}
	return s.CheckinAt, s.ClockIn(settings.ClockCheckin, own)
}

// SetCheckinAt sets the check-in by's own time of day (CheckinAtOf), as
// typed in zone (the browser's); at "" takes it away, so the check-in
// follows every vendor's time (CheckinAt) again.
func SetCheckinAt(by, at, zone string) error {
	at = strings.TrimSpace(at)
	if _, _, ok := settings.Clock(at); at != "" && !ok {
		return fmt.Errorf("a check-in's time of day must look like 09:00, not %q", at)
	}
	k := settings.CheckinKey(by)
	return settings.Edit(func(s *settings.Settings) error {
		of := maps.Clone(s.CheckinAtOf)
		delete(of, k)
		if at != "" {
			if of == nil {
				of = map[string]string{}
			}
			of[k] = at
		}
		if len(of) == 0 {
			of = nil
		}
		s.CheckinAtOf = of
		if at == "" {
			zone = ""
		}
		s.SetClockZone(settings.ClockCheckinOf(k), zone)
		return nil
	})
}

// checkinGated is a check-in runner that says which check-ins it runs
// (their By), for the loop to wake at each one's time of day.
type checkinGated interface {
	checkinBys() []string
}

func (c checkiner) checkinBys() []string { return []string{c.by} }

// nextCheckinGate is the earliest gate after now of the check-ins c runs;
// zero for none. A runner that doesn't say waits for every vendor's time.
func nextCheckinGate(c checkinRunner, now time.Time) time.Time {
	var gates []time.Time
	if g, ok := c.(checkinGated); ok {
		for _, by := range g.checkinBys() {
			gates = append(gates, checkinGate(now, by))
		}
	} else {
		s := settings.Shared()
		gates = append(gates, checkinGateAt(now, s.CheckinAt, s.ClockIn(settings.ClockCheckin, now.Location())))
	}
	var next time.Time
	for _, g := range gates {
		if g.After(now) && (next.IsZero() || g.Before(next)) {
			next = g
		}
	}
	return next
}

// unread is how the accounts checkinNow would look at stand while its file
// can't be read (err, logged by readCheckins): each failed with err, at
// now, so the loop tries again after checkinRetry and a press says why;
// none was asked.
func (c checkiner) unread(now time.Time, err error) []Checkin {
	var out []Checkin
	listed := map[string]bool{}
	off := checkinOff()
	for _, a := range c.accounts() {
		if !a.On || a.key == "" || listed[a.key] || !c.reaches(a.key, off) {
			continue
		}
		listed[a.key] = true
		out = append(out, Checkin{User: a.User, Name: checkinName(a.provider, a.User), By: c.by, Day: checkinDay(now), At: now, Outcome: CheckinFailed, Msg: err.Error()})
	}
	return out
}

// reaches says whether a run of c asks the account at key: one the user
// left out (off) only by a press for it alone (only).
func (c checkiner) reaches(key string, off map[string]bool) bool {
	if c.only != "" {
		return key == c.only
	}
	return !off[key]
}

// checkinOff are the accounts left out of their vendor's daily check-in
// (settings.CheckinOff), by their entry in its file.
func checkinOff() map[string]bool {
	off := map[string]bool{}
	for _, k := range settings.Load().CheckinOff {
		off[k] = true
	}
	return off
}

// CheckinAccount is an account a daily check-in reaches, for Settings: its
// entry in its vendor's file (Key, which settings.CheckinOff names), the
// vendor (By, as Checkin's), and whether it is checked in while
// its vendor's check-in is on (#1902, magicLaLa: 根据每个账号设置是否开启
// 自动签到).
type CheckinAccount struct {
	Key  string `json:"key"`
	By   string `json:"by"`
	User string `json:"user"`
	// Name is User by the name the user gave it (checkinName), "" for none
	Name string `json:"name,omitempty"`
	On   bool   `json:"on"`
}

// checkinName is the name the account user of the provider pid is shown
// by (AccountShownOf), "" when that is user itself: a check-in's row
// names it as the Usage page does (quentin_hsu on X).
func checkinName(pid, user string) string {
	if n := AccountShownOf(pid, user); n != user {
		return n
	}
	return ""
}

// CheckinAccounts are the accounts in use that each vendor's check-in
// reaches, WorkBuddy's, Trae CN's, MiniMax Code's, Qoder's and the
// plugins' that check in themselves, each once; asks nothing.
func CheckinAccounts() []CheckinAccount {
	cs := checkiners()
	off := checkinOff()
	var out []CheckinAccount
	seen := map[string]bool{}
	for _, c := range cs {
		var mine []CheckinAccount
		for _, a := range c.accounts() {
			if !a.On || a.key == "" || seen[c.by+"\x00"+a.key] {
				continue
			}
			seen[c.by+"\x00"+a.key] = true
			mine = append(mine, CheckinAccount{Key: a.key, By: c.by, User: a.User, Name: checkinName(a.provider, a.User), On: !off[a.key]})
		}
		sort.SliceStable(mine, func(i, j int) bool { return mine[i].User < mine[j].User })
		out = append(out, mine...)
	}
	return out
}

// checkiners are every vendor's check-in: WorkBuddy's, Trae CN's, MiniMax
// Code's, Qoder's, each plugin's that checks in itself and each relay's,
// with its name (a plugin's or relay's provider's, for
// Checkin.Vendor; "" for a built-in).
func checkiners() []checkiner {
	cs, _ := namedCheckiners()
	return cs
}

func namedCheckiners() ([]checkiner, []string) {
	cs := []checkiner{
		newWBCheckiner().checkiner(),
		newTraeCheckiner(traeCheckinAccounts),
		newMiniMaxCheckiner(miniMaxCheckinAccounts),
		newQoderCheckiner(qoderCheckinAccounts, time.Now),
	}
	names := make([]string, len(cs))
	for _, p := range pluginCheckinProviders() {
		cs = append(cs, p.checkiner(time.Now))
		names = append(names, p.Name)
	}
	for _, p := range relayCheckinProviders() {
		cs = append(cs, p.checkiner(time.Now))
		names = append(names, p.Name)
	}
	return cs, names
}

// CheckInAccount checks one account in for today now, as a press of Check
// in now does for its vendor's (CheckinAccount's By and Key): asked again
// unless claimed today, even while left out of the daily check-in, and
// no switch changed (xiaowu_95660: 手动签到一次). It says how the account
// stands, or nothing for an account no check-in reaches.
func CheckInAccount(ctx context.Context, by, key string) []Checkin {
	if key == "" {
		return nil
	}
	cs, names := namedCheckiners()
	for i, c := range cs {
		if c.by != by {
			continue
		}
		c.only = key
		rs := c.checkinNow(ctx, true)
		for j := range rs {
			if names[i] != "" {
				rs[j].Vendor = names[i]
			}
		}
		return rs
	}
	return nil
}

const (
	// checkinEvery is how often the accounts are looked at.
	checkinEvery = 30 * time.Minute
	// checkinRetry is how long a check-in that got no answer waits
	// before it is tried again the same day.
	checkinRetry = 30 * time.Minute
)

// What came of a day's check-in, Checkin.Outcome.
const (
	CheckinClaimed    = "claimed"    // claimed by magpie
	CheckinDone       = "done"       // in already, pressed in WorkBuddy or before
	CheckinIneligible = "ineligible" // the account can't take part
	CheckinInactive   = "inactive"   // no event running, or it has ended
	CheckinFailed     = "failed"     // no answer; tried again later, at its until if given
	// CheckinCaptcha is a plugin's check-in the vendor asked a captcha
	// of: the user checks in in its own app, magpie never solves one
	CheckinCaptcha = "captcha"
	// CheckinOwnApp is a check-in the user is to do in the vendor's own
	// app: an answer for the day. WorkBuddy's check-in answered 401 while
	// the sign-in works; Trae CN refused the claim with 9074, which says
	// so in its own words (#1920), not that only its app is paid
	CheckinOwnApp = "own-app"
)

// checkinSoon is how long a check-in that never reached its vendor waits
// before it is tried again, doubling each time to checkinRetry.
const checkinSoon = time.Minute

// beijing is China's time, UTC+8 all year, which check-in days and
// Chinese vendors' quota days count in; fixed, so it needs no time zone
// database (Windows has none Go can read without one).
var beijing = time.FixedZone("CST", 8*60*60)

// CheckinDay is the day (Beijing, "2006-01-02") a check-in
// counts t in: a Checkin of that Day is today's.
func CheckinDay(t time.Time) string { return checkinDay(t) }

// checkinDay is the Beijing day ("2006-01-02") t falls on.
func checkinDay(t time.Time) string { return t.In(beijing).Format("2006-01-02") }

// Checkin is what came of an account's check-in on Day
// (Beijing): the credits it gave and the streak it made, or why none.
type Checkin struct {
	User string `json:"user,omitempty"` // as listed now; never kept
	// Name is User by the name the user gave it (checkinName), "" for
	// none; never kept.
	Name    string    `json:"name,omitempty"`
	Day     string    `json:"day"`
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	Credit  float64   `json:"credit,omitempty"`
	Streak  int       `json:"streak,omitempty"`
	Msg     string    `json:"msg,omitempty"`
	// ValidUntil is a campaign's end, or when a plugin said its vendor's
	// day turns (auth.checkin's until), when the answer must be checked
	// again, even if the Beijing day hasn't changed; on a failure, the
	// time before which it isn't asked again (heldUntil).
	ValidUntil time.Time `json:"until,omitzero"`
	// Offline is a failure that never reached the vendor, and Tries how
	// many before it the same day did the same.
	Offline bool `json:"offline,omitempty"`
	Tries   int  `json:"tries,omitempty"`
	// By is the vendor whose check-in it is: "" WorkBuddy's, "trae"
	// Trae CN's; never kept.
	By string `json:"by,omitempty"`
	// Vendor is a plugin's provider by name, for a check-in By
	// "plugin:<id>"; never kept.
	Vendor string `json:"vendor,omitempty"`
	// Asked is true of one checked in on this run, not one read back;
	// sent so a press can tell a claim now from one earlier today.
	// Never kept: the file is written before it is set.
	Asked bool `json:"asked,omitempty"`
	// Claimed is when magpie last saw the account's credits claimed,
	// carried over while later answers that day say done: a done after
	// magpie's own claim is the day's, one before it may be yesterday's
	// (#3326).
	Claimed time.Time `json:"claimed,omitzero"`
	// Again says the answer is provisional (provisional): magpie asks
	// the vendor again later that day. Worked out when shown, never
	// kept.
	Again bool `json:"again,omitempty"`
}

// checkinSureHour is the Beijing hour from which a done, inactive or
// ineligible answer is taken as the day's. Before it, the vendor's own
// day may not have turned: at 00:00:28 Beijing AutoClaw CN, WorkBuddy,
// CodeArts, Trae CN, MiniMax and Raccoon answered "already in" for
// accounts whose day's credits were still to claim, and a claim at 10:54
// paid them (#3326, connoryang331, 14 of 29 accounts). Days that turn at
// UTC midnight (08:00 Beijing) and Qoder CN's 10:00 campaigns are past by
// noon; a vendor counting a US day isn't covered.
const checkinSureHour = 12

// checkinHoldMax bounds how long a failure's until holds it (heldUntil),
// so a far-off or wrong until can't stop an account's check-ins for good.
const checkinHoldMax = 24 * time.Hour

// readCheckins is what a check-in file at path keeps, by entry. A file not
// there is empty. One there that can't be read or doesn't parse into
// entries (cut short, zeroed, `[]`) is unknown, never empty: the error
// says so, and what is given is what last read from it in this process,
// so a card still shows it. A check-in neither asks nor writes on an
// error, or it would check an account in twice in a day and write over
// the entries it couldn't read.
func readCheckins(path string) (map[string]Checkin, error) {
	st := map[string]Checkin{}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = nil
	case err == nil:
		if err = json.Unmarshal(b, &st); err != nil || st == nil {
			if err == nil {
				err = errors.New("it holds null")
			}
			err = fmt.Errorf("%s doesn't parse (%v): magpie leaves it as it is and checks in no account of it until it does", path, err)
		}
	default:
		err = fmt.Errorf("%s can't be read (%v): magpie leaves it as it is and checks in no account of it until it can", path, err)
	}
	checkinsReadMu.Lock()
	defer checkinsReadMu.Unlock()
	if err != nil {
		// logged once while it stays the same, not on every card read
		if checkinsBad[path] != err.Error() {
			checkinsBad[path] = err.Error()
			log.Printf("check-in: %v", err)
		}
		return maps.Clone(checkinsRead[path]), err
	}
	delete(checkinsBad, path)
	checkinsRead[path] = maps.Clone(st)
	return st, nil
}

// checkinsRead is each check-in file's entries as last read, for
// readCheckins to give when the file can't be read now, and checkinsBad
// the error last logged for one that can't.
var (
	checkinsReadMu sync.Mutex
	checkinsRead   = map[string]map[string]Checkin{}
	checkinsBad    = map[string]string{}
)

// wroteCheckins notes st as written to path: what last read from it.
func wroteCheckins(path string, st map[string]Checkin) {
	checkinsReadMu.Lock()
	defer checkinsReadMu.Unlock()
	delete(checkinsBad, path)
	checkinsRead[path] = maps.Clone(st)
}

// shownCheckins is readCheckins for a reader that only shows the entries:
// on an error, what last read (logged by readCheckins); each with Again
// worked out.
func shownCheckins(path string) map[string]Checkin {
	st, _ := readCheckins(path)
	if st == nil {
		st = map[string]Checkin{}
	}
	for k, r := range st {
		st[k] = r.shown()
	}
	return st
}

// checkinFailed is a check-in err kept from an answer: offline when the
// request got no reply at all (no name lookup, no connection, no answer
// in time), as a *url.Error from the client says, or, for a check-in sent
// through a plugin's fetch, as Bun's words for it say: that comes back as
// text, and a moved WorkBuddy account's "ECONNRESET: The socket connection
// was closed unexpectedly" waited half an hour (plugins #149).
func checkinFailed(err error) Checkin {
	var ne net.Error
	return Checkin{Outcome: CheckinFailed, Msg: err.Error(), Offline: errors.As(err, &ne) || unanswered.MatchString(err.Error())}
}

// unanswered is Bun's and Node's words for a fetch that got no reply: no
// name lookup, no connection, or one closed or mangled before the answer
// (EPROTO: Bun 1.4.4's word for a TLS stream broken under it, which 1.4.3
// said as ECONNRESET), or one that waited past its own timeout
// (AbortSignal.timeout: "The operation timed out." in Bun, "The operation
// was aborted due to timeout" in Node; undici's connect timeout).
var unanswered = lazyre.New(`\b(ECONNRESET|EPROTO|ECONNREFUSED|ETIMEDOUT|ENOTFOUND|EAI_AGAIN|EHOSTUNREACH|ENETUNREACH|ConnectionRefused|ConnectionClosed|FailedToOpenSocket|UND_ERR_CONNECT_TIMEOUT)\b|Unable to connect|socket connection was closed unexpectedly|The operation timed out|The operation was aborted due to timeout`)

// checkinCard is an account checked in each day, by the usage card it is
// shown on and its entry in the vendor's file.
type checkinCard struct{ User, card, key string }

// claimedOn says whether magpie saw the account's credits claimed on day.
func (r Checkin) claimedOn(day string) bool {
	return r.Outcome == CheckinClaimed && r.Day == day || !r.Claimed.IsZero() && checkinDay(r.Claimed) == day
}

// provisional says whether r is an answer that may describe the vendor's
// day before (#3326): a done, inactive or ineligible one given before
// checkinSureHour, on a day magpie saw no claim. The loop asks such an
// account again every checkinEvery until a claim, or one of these
// answers from checkinSureHour on, settles the day: at most 24 more
// asks a day for an account that was in early, none once magpie claims.
func (r Checkin) provisional() bool {
	return r.unclaimedAnswer() && r.At.In(beijing).Hour() < checkinSureHour
}

// unclaimedAnswer says whether r is the vendor's word on how its day
// stands (done, inactive or ineligible) on a day magpie saw no claim:
// one a press asks the vendor again for, as it may have changed.
func (r Checkin) unclaimedAnswer() bool {
	switch r.Outcome {
	case CheckinDone, CheckinInactive, CheckinIneligible:
		return !r.claimedOn(r.Day)
	}
	return false
}

// shown is r as a reader is given it: Again worked out.
func (r Checkin) shown() Checkin {
	r.Again = r.provisional()
	return r
}

// Checked says whether the day's credits are in, claimed now or before.
func (r Checkin) Checked() bool {
	return r.Outcome == CheckinClaimed || r.Outcome == CheckinDone
}

// settled says whether r answers for day: it is that day's, not past
// ValidUntil (a plugin's vendor whose day turns at another hour said when:
// Qoder's daily credits open at 10:00 UTC+8, sdytman on Discord), and not
// a failure due another try (at now; soon, at once).
func (r Checkin) settled(day string, now time.Time, soon bool) bool {
	// a failure held to the plugin's until waits it out, the day's turn
	// too; a press still asks
	if h := r.heldUntil(); !soon && now.Before(h) {
		return true
	}
	if r.Day != day || !r.ValidUntil.IsZero() && !now.Before(r.ValidUntil) {
		return false
	}
	return r.Outcome != CheckinFailed || !soon && now.Sub(r.At) < r.retryAfter()
}

// retryAfter is how long a failure waits to be tried again: checkinRetry,
// or one that never reached its vendor checkinSoon, doubled for each try
// before it that didn't either (#265: a check-in the moment the machine
// woke, "no such host", then half an hour of 签到失败).
func (r Checkin) retryAfter() time.Duration {
	if !r.Offline {
		return checkinRetry
	}
	return min(checkinRetry, checkinSoon<<min(r.Tries, 5))
}

// heldUntil is when a failure a plugin gave an until later than its own
// retry (ZCode's claim read rate limited, its Retry-After or the plugin's
// own backoff: plugins#503, plugins#793) is asked again: at the until, at
// most checkinHoldMax after the failure, not every checkinRetry, which
// kept the limit on. Zero for any other answer: a failure with no until,
// or one sooner than its retry, which settled asks again at the until.
func (r Checkin) heldUntil() time.Time {
	if r.Outcome != CheckinFailed || !r.ValidUntil.After(r.At.Add(r.retryAfter())) {
		return time.Time{}
	}
	if most := r.At.Add(checkinHoldMax); most.Before(r.ValidUntil) {
		return most
	}
	return r.ValidUntil
}

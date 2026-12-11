package provider

// Starting a ChatGPT account's next window as soon as the last one resets.
// A Codex window starts at the account's first request after it resets, not
// at the reset: an account that sits idle for a day after its week ends has
// its next week end a day later too. So, while the setting is on, whichever
// magpie runs the gateway looks at each account's windows every few minutes
// and, when one has started over — its reset time passed, or its use fell
// back (OpenAI resetting everyone's limits early), or, unused, it is no
// longer started and resets later than it ran to (a reset that follows a
// reset card's with nothing used in between) — and nothing has used it
// since, sends that account one tiny request, as the gateway sends any.
// Once per reset: what it saw and did is kept in codex-warmup.json, so a
// restart doesn't send it again. A window still not started after one —
// the read from before it, a request that didn't start it, or warm-ups
// given up on — is sent another later, each wait twice the last, even if
// the backend keeps reporting a full window's reset time for an idle one.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

func codexWarmPath() string { return filepath.Join(filepath.Dir(Path()), "codex-warmup.json") }

// codexWarmer is the warm-up with what it reads and sends given, for tests;
// Claude's (claude_warmup.go) is one too.
type codexWarmer struct {
	path  string
	now   func() time.Time
	usage func(context.Context) map[string]SubscriptionQuota // by user
	send  func(ctx context.Context, user string) error
	// expect is the windows every account has, one its usage leaves out
	// taken as not started (Anthropic has none for an account never used).
	expect []QuotaWindow
	// warmed, when set, is told of an account a request went to, so what
	// it has left is read again rather than taken from before.
	warmed func(user string)
	// ownAt, when set, is the accounts that have a time of day of their
	// own, by name in lower case, "" for none: theirs in place of the ones
	// warmNow is given (#957).
	ownAt func() map[string]string
	// zone, when set, is the zone an account's times of day are read in
	// (by name in lower case; "" the times for all): the one they were
	// set in (settings.ClockIn, plugins#1346). None reads them on now's
	// clock.
	zone func(user string) *time.Location
	// held, when set, says an account is held at 100% of a used-up window
	// rather than spending past it — a Codex account set not to spend its
	// credits, a Claude account not to spend extra usage — by its reading
	// q at now: it is sent nothing while used up (usedUp), as the vendor
	// would bill the request past the plan (spentPast).
	held func(user string, q SubscriptionQuota, now time.Time) bool
}

// spentPast says whether a request to q's account now would be billed
// past its plan, which the user set it not to be (held): a window that
// stops it is used up.
func (c codexWarmer) spentPast(user string, q SubscriptionQuota, now time.Time) bool {
	return c.held != nil && usedUp(q, now) && c.held(user, q, now)
}

// atOf is the times of day user's 5-hour window starts at: its own, else
// ats.
func (c codexWarmer) atOf(own map[string]string, user string, ats []string) []string {
	if a, ok := own[strings.ToLower(user)]; ok {
		if a == "" {
			return nil
		}
		return []string{a}
	}
	return ats
}

// dayNow is now on the clock user's times of day are read on.
func (c codexWarmer) dayNow(user string, now time.Time) time.Time {
	if c.zone == nil {
		return now
	}
	return now.In(c.zone(strings.ToLower(user)))
}

// owned is c's accounts' own times of day, none when it has no ownAt.
func (c codexWarmer) owned() map[string]string {
	if c.ownAt == nil {
		return nil
	}
	return c.ownAt()
}

// warmNow reads each account's windows, the weekly ones or with which
// "all" the 5-hour ones too, sends a request to each account one of them
// has started over on — or whose 5-hour window isn't running at one of
// the times of day dayAts ("06:00", none for none), or the account's own
// (ownAt) — and keeps what it saw.
func (c codexWarmer) warmNow(ctx context.Context, which string, dayAts []string) []codex.CodexWarm {
	if settings.AccountDiscoveryOff() {
		return nil
	}
	st := codex.ReadWarmState(c.path)
	now := c.now()
	own := c.owned()
	usage := c.usage(ctx)
	users := make([]string, 0, len(usage))
	for u := range usage {
		users = append(users, u)
	}
	slices.Sort(users)
	var out []codex.CodexWarm
	changed := false
	for _, user := range users {
		q := usage[user]
		if q.Error != "" {
			continue // nothing known: what was seen stands
		}
		key := strings.ToLower(user)
		at := c.atOf(own, user, dayAts)
		// now on the clock at is read on: the account's own's, else the
		// one for all
		zoneOf := ""
		if _, ok := own[key]; ok {
			zoneOf = key
		}
		dnow := c.dayNow(zoneOf, now)
		prev, next := st[key], map[string]codex.WarmWindow{}
		var due []string
		onReset, days := map[string]bool{}, map[string]string{}
		unstarted, long := map[string]bool{}, map[string]bool{}
		waitDay := false
		for _, w := range withExpected(q.Windows, c.expect) {
			// the weekly windows on their reset while it is on, the 5-hour
			// ones with "all" and for the day's start
			short := w.Span < 24*time.Hour
			onItsReset := which == "all" || which != "" && !short
			if w.Span <= 0 || w.Aside || w.Model != "" || !onItsReset && !(short && len(at) > 0) {
				continue
			}
			p, seen := prev[w.Name]
			if windowAbsent(q, w, p, now) {
				// an account without it (a Claude Enterprise plan with five
				// hours only): warmed, it stayed not started, sent again
				// every few hours for good (koohoko5924, Idle 189)
				next[w.Name] = codex.WarmWindow{Absent: true}
				continue
			}
			cur := asOf(w, now)
			unstarted[w.Name] = idle(cur, now)
			n := codex.WarmWindow{Used: cur.Used, Warmed: p.Warmed, Daily: p.Daily}
			if cur.ResetsAt != nil {
				n.ResetsAt = *cur.ResetsAt
			}
			if unstarted[w.Name] {
				n.Idle, n.Retry = p.Idle, p.Retry // not started yet: it waits on
			}
			reset := onItsReset && warmDue(p, seen, cur, now)
			held := reset && short && heldForDay(at, w.Span, dnow)
			day, daily := "", false
			if short {
				day, daily = dailyDue(at, p.Daily, cur, dnow)
			}
			if held && !daily {
				// it waits for the day's start, kept as it was till then
				reset = false
			}
			if short && unstarted[w.Name] && !daily && heldForDay(at, w.Span, dnow) {
				// any request now would start it, to run past the day's start
				waitDay = true
			}
			long[w.Name] = !short
			if reset || daily {
				due = append(due, w.Name)
				onReset[w.Name] = reset
				if daily {
					days[w.Name] = day
				}
			}
			if reset || held {
				// kept as it was until a request goes, so it is due again
				n = p
			}
			next[w.Name] = n
		}
		if waitDay {
			// the weekly windows wait for the day's start too, kept as they were
			due = slices.DeleteFunc(due, func(name string) bool { return long[name] })
		}
		if len(due) > 0 && c.spentPast(user, q, now) {
			// held, as a request would go on the credits or extra usage
			// the user set it not to spend: the windows wait, due still
			// (kept as they were, or the day's start not marked done)
			due = nil
		}
		if len(due) > 0 {
			r := codex.CodexWarm{User: user, Windows: due}
			err := c.send(ctx, user)
			for _, name := range due {
				n, p := next[name], prev[name]
				switch {
				case err == nil:
					n = windowSeen(q, name, now)
					n.Warmed, n.Daily = now, p.Daily
					if day, ok := days[name]; ok {
						n.Daily = day
					}
				case !onReset[name]:
					// the day's start only: tried again while it is due
				case p.Failed+1 >= codex.WarmTries: // given up on this reset
					n = windowSeen(q, name, now)
					n.Daily = p.Daily
				default:
					n.Pending, n.Failed = true, p.Failed+1
				}
				if onReset[name] && !n.Pending && unstarted[name] {
					// not started as far as is known: another later
					n.Idle = p.Idle + 1
					n.Retry = now.Add(min(codex.WarmRetry<<min(p.Idle, 8), codex.WarmRetryMax))
				}
				next[name] = n
			}
			if err != nil {
				r.Err = err.Error()
			} else if c.warmed != nil {
				c.warmed(user)
			}
			out = append(out, r)
		}
		if !codex.MapsEqual(prev, next) {
			st[key], changed = next, true
		}
	}
	if changed {
		if b, err := json.MarshalIndent(st, "", "  "); err == nil {
			if err := writePrivate(c.path, append(b, '\n')); err != nil {
				log.Printf("codex warm-up: %v", err)
			}
		}
	}
	return out
}

// withExpected is ws with each of expect it leaves out, as not started.
func withExpected(ws, expect []QuotaWindow) []QuotaWindow {
	out := ws
	for _, e := range expect {
		if !slices.ContainsFunc(ws, func(w QuotaWindow) bool { return w.Name == e.Name }) {
			out = append(slices.Clip(out), QuotaWindow{Name: e.Name, Span: e.Span})
		}
	}
	return out
}

// windowAbsent says whether w, as withExpected gives it, is a window q's
// account hasn't, as it was seen before as p: one every account is
// expected to have that q's reading leaves out while a shorter window of
// the account runs, never seen running itself. Any use starts each of
// Claude's windows, the week with the five hours, so a week left out
// while the five hours run is one the plan doesn't have, not one not
// started yet. Taken so, it is so while readings leave it out, the five
// hours idle too; a reading that has it, the account used since, ends it.
// A week seen running and left out now, reset while the five hours run,
// is not started, as is any window a reading only partly told
// (claudeUsageEntry.whole) leaves out.
func windowAbsent(q SubscriptionQuota, w QuotaWindow, p codex.WarmWindow, now time.Time) bool {
	if slices.ContainsFunc(q.Windows, func(x QuotaWindow) bool { return x.Name == w.Name }) {
		return false
	}
	return p.Absent || p.ResetsAt.IsZero() && p.Used == 0 && !slices.ContainsFunc(q.Windows, func(x QuotaWindow) bool { return x.partial }) &&
		shorterRunning(q.Windows, w.Span, now)
}

// shorterRunning says whether one of ws, the account's own and shorter
// than span, is running as of now.
func shorterRunning(ws []QuotaWindow, span time.Duration, now time.Time) bool {
	return slices.ContainsFunc(ws, func(x QuotaWindow) bool {
		return x.Span > 0 && x.Span < span && !x.Aside && x.Model == "" && !idle(asOf(x, now), now)
	})
}

// windowSeen is window name of q as now, as warmNow keeps it; one q
// leaves out is not started.
func windowSeen(q SubscriptionQuota, name string, now time.Time) codex.WarmWindow {
	for _, w := range q.Windows {
		if w.Name == name {
			cur := asOf(w, now)
			n := codex.WarmWindow{Used: cur.Used}
			if cur.ResetsAt != nil {
				n.ResetsAt = *cur.ResetsAt
			}
			return n
		}
	}
	return codex.WarmWindow{}
}

// asOf is w as of now, its reset made absolute: a window read before a
// reset that has since passed (a cached read, or one kept through a
// failed fetch) has started over, from nothing.
func asOf(w QuotaWindow, now time.Time) QuotaWindow {
	if w.ResetsAt == nil && w.ResetSecs > 0 {
		t := now.Add(time.Duration(w.ResetSecs) * time.Second)
		w.ResetsAt = &t
	}
	if w.ResetsAt != nil && !now.Before(*w.ResetsAt) {
		w.Used, w.ResetsAt = 0, nil
	}
	return w
}

// warmDue says whether a window seen as p (seen false the first time) and
// now as cur wants starting: it is unused, and has started over since p —
// or is seen for the first time. Use falling back is a reset whatever the
// window says, OpenAI resetting everyone's limits early among them; so is
// a window seen running, unused, that now isn't started and resets later
// than it was to, which has no use to fall from. One
// whose warm-up failed is still due, and one still not started is due
// again once its Retry comes, even with a reset time reported.
func warmDue(p codex.WarmWindow, seen bool, cur QuotaWindow, now time.Time) bool {
	switch {
	case seen && p.Pending:
		return true
	case !seen:
		return idle(cur, now)
	case p.Idle > 0 && idle(cur, now):
		return !now.Before(p.Retry)
	case p.Used-cur.Used >= 1:
		return true
	case !p.ResetsAt.IsZero() && idle(cur, now) && movedOn(p, cur):
		// not started now, its reset gone from the one it ran to: started
		// over with nothing to fall from, as a window a reset was spent on
		// and a warm-up started, unused since, when OpenAI then resets
		// everyone's limits early
		return true
	case !p.ResetsAt.IsZero() && !now.Before(p.ResetsAt):
		return idle(cur, now)
	case p.ResetsAt.IsZero() && p.Used == 0:
		return idle(cur, now) && !now.Before(p.Retry)
	}
	return false
}

// movedOn says whether a window seen as p now resets (cur) later than
// both the reset it was seen running to and the end of a window magpie's
// last warm-up started: one that has started over since. A window left
// out of the read, or with no reset, hasn't started at all.
func movedOn(p codex.WarmWindow, cur QuotaWindow) bool {
	if cur.ResetsAt == nil {
		return true
	}
	if cur.ResetsAt.Sub(p.ResetsAt) < codex.WarmSlack {
		return false
	}
	// a read that kept the old reset, then the window the warm-up started
	return p.Warmed.IsZero() || cur.ResetsAt.Sub(p.Warmed.Add(cur.Span)) >= codex.WarmSlack
}

// idle says whether a window (as of now) hasn't started: nothing used,
// and its reset a whole window away, as the backend reports one not yet
// begun — or not known.
func idle(w QuotaWindow, now time.Time) bool {
	return w.Used == 0 && (w.ResetsAt == nil || w.ResetsAt.Sub(now) >= w.Span-codex.WarmSlack)
}

// codexWarmUsage is each ChatGPT account's windows, the cached reads the
// Usage page and the switch to an account with room share; an account
// whose sign-in lapsed is left out.
func codexWarmUsage(ctx context.Context) map[string]SubscriptionQuota {
	u := LoginUsage(ctx, "codex")
	for _, l := range Logins("codex") {
		if l.Lapsed != "" {
			delete(u, l.User)
		}
	}
	return u
}

// warmCodexLogin sends the ChatGPT account user one tiny request, with its
// own sign-in: Codex's for the account Codex is on, logins.json's else.
func warmCodexLogin(ctx context.Context, user string) error {
	ls := Logins("codex")
	i := slices.IndexFunc(ls, func(l Login) bool { return strings.EqualFold(l.User, user) })
	if i < 0 {
		return fmt.Errorf("no ChatGPT account %q", user)
	}
	l := ls[i]
	token := func(ctx context.Context) (string, string, error) { return savedLoginToken(ctx, "codex", l.User) }
	if l.Active {
		token = func(ctx context.Context) (string, string, error) { return codexToken(ctx, codexHome()) }
	}
	model, effort, err := warmModel(l.User)
	if err != nil {
		return err
	}
	return warmCodex(ViaLogin(ctx, "codex", user), codexSign(token), model, effort)
}

// warmModel is the model a warm-up asks, and at what effort: the account's
// cheapest (codex.WarmPick), at low.
func warmModel(user string) (model, effort string, err error) {
	ms, _, ok := catalog.Live(accountModels("codex", user))
	if !ok {
		ms, _, _ = catalog.Live("codex")
	}
	if len(ms) == 0 {
		ms = catalog.Codex()
	}
	if len(ms) == 0 {
		return "", "", errors.New("no Codex model is known yet")
	}
	m := codex.WarmPick(ms, func(id string) (catalog.Price, bool) { return catalog.PricedBy([]string{"openai"}, id) })
	switch {
	case slices.Contains(m.Efforts, "low"):
		effort = "low"
	case len(m.Efforts) > 0:
		effort = m.Efforts[0]
	}
	return m.ID, effort, nil
}

// warmCodex sends one "hi" to the ChatGPT backend as a Codex account's
// requests go (codex.Body: Codex's instructions, not stored), and reads the
// reply to its end.
func warmCodex(ctx context.Context, sign func(context.Context, *http.Request, []byte) error, model, effort string) error {
	in := map[string]any{"model": model, "input": "hi"}
	if effort != "" {
		in["reasoning"] = map[string]any{"effort": effort}
	}
	b, _ := json.Marshal(in)
	body := codex.Body(b)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, CodexBase+"/responses", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := sign(ctx, req, body); err != nil {
		return err
	}
	CodexCompressed(req, body) // as Codex sends a turn
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	return err
}

// CodexWarmed is when magpie last started a window of each ChatGPT
// account, by user as kept (lower-cased).
func CodexWarmed() map[string]time.Time { return codex.WarmedIn(codexWarmPath()) }

// KeepCodexWindowsWarm starts the ChatGPT accounts' windows as they reset,
// while settings say to, two minutes after it starts and every
// codex.WarmEvery after that, until ctx ends.
func KeepCodexWindowsWarm(ctx context.Context) {
	w := codexWarmer{path: codexWarmPath(), now: time.Now, usage: codexWarmUsage, send: warmCodexLogin,
		warmed: func(user string) { StaleAllowance("codex", user) }, ownAt: codex.WarmAts, zone: codex.WarmZone(settings.ClockCodexWarm),
		held: func(user string, _ SubscriptionQuota, _ time.Time) bool { return !CodexCredits(user) }}
	keepWarm(ctx, "codex", w, func() (string, []string) { s := settings.Load(); return s.CodexWarmup, s.CodexWarmAts })
}

// keepWarm runs w while prefs (the settings: which windows on their
// reset, and the times of day to start the 5-hour one at) say to: two
// minutes after it starts and every codex.WarmEvery after that, and as soon
// as one of the times of day comes, until ctx ends. The time is the wall clock's,
// looked at every minute: a machine that slept through it notices on
// waking. A usage read that finds an account's window not started — one
// never used, which routing leaves for last — has it run at once too, for
// each account at most every codex.WarmKickEvery.
func keepWarm(ctx context.Context, name string, w codexWarmer, prefs func() (which string, ats []string)) {
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	kick := make(chan string, 16)
	defer onNotStarted(name, w.expect, func(user string) {
		select {
		case kick <- user:
		default: // enough are waiting
		}
	})()
	kicked := map[string]time.Time{}
	var last time.Time
	for {
		tick, now1 := false, false
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick = true
		case user := <-kick:
			key, now := strings.ToLower(user), w.now().Round(0)
			if which, _ := prefs(); which == "" || !kicked[key].IsZero() && now.Sub(kicked[key]) < codex.WarmKickEvery {
				continue
			}
			kicked[key], now1 = now, true
		}
		// the wall clock, which goes on while the machine sleeps
		now := w.now().Round(0)
		if which, at := prefs(); !leftAlone(name) && warmLook(which, at, w.owned(), now1, last, now, w.dayNow) {
			last = now
			c, cancel := context.WithTimeout(ctx, 2*time.Minute)
			for _, r := range w.warmNow(c, which, at) {
				if r.Err != "" {
					log.Printf("%s warm-up: %s's %s window: %s", name, r.User, strings.Join(r.Windows, ", "), r.Err)
				} else {
					log.Printf("%s warm-up: started %s's %s window", name, r.User, strings.Join(r.Windows, ", "))
				}
			}
			cancel()
			// what its own read kicked, it has just looked at
			for len(kick) > 0 {
				<-kick
			}
		}
		if tick {
			t.Reset(time.Minute)
		}
	}
}

// warmLook says whether keepWarm looks at the windows now: a warm-up is
// on — on reset (which), or at a time of day, the ones for all (at) or an
// account's own — and a read kicked it (kicked), it hasn't looked yet, it
// last looked codex.WarmEvery ago, or one of those times came since, each
// on the clock dayNow reads it on (an account's own by its name, "" the
// ones for all; nil, now's).
func warmLook(which string, at []string, own map[string]string, kicked bool, last, now time.Time, dayNow func(user string, now time.Time) time.Time) bool {
	if dayNow == nil {
		dayNow = func(_ string, now time.Time) time.Time { return now }
	}
	ats := slices.Clone(at)
	passed := dayStartPassed(at, last, dayNow("", now))
	for user, a := range own {
		ats = append(ats, a)
		passed = passed || dayStartPassed([]string{a}, last, dayNow(user, now))
	}
	if which == "" && !slices.ContainsFunc(ats, func(a string) bool { return a != "" }) {
		return false
	}
	return kicked || last.IsZero() || now.Sub(last) >= codex.WarmEvery || passed
}

// notStartedHooks is, by agent, what a usage read finding an account's
// window not started tells, and the windows each account has.
var notStartedHooks struct {
	sync.Mutex
	m map[string]notStartedHook
}

type notStartedHook struct {
	expect []QuotaWindow
	f      func(user string)
}

// onNotStarted has f told of each of agent's accounts a usage read finds
// a window of not started, until the func it returns is called.
func onNotStarted(agent string, expect []QuotaWindow, f func(user string)) func() {
	h := &notStartedHooks
	h.Lock()
	if h.m == nil {
		h.m = map[string]notStartedHook{}
	}
	h.m[agent] = notStartedHook{expect, f}
	h.Unlock()
	return func() {
		h.Lock()
		delete(h.m, agent)
		h.Unlock()
	}
}

// usageRead tells onNotStarted's f of each account in usage, read for
// agent, with a window not started: nothing used and no reset known, or
// left out of the read, but for one left out while a shorter window runs,
// which the account hasn't (windowAbsent).
func usageRead(agent string, usage map[string]SubscriptionQuota) {
	h := &notStartedHooks
	h.Lock()
	hook, ok := h.m[agent]
	h.Unlock()
	if !ok {
		return
	}
	now := time.Now()
	for user, q := range usage {
		if q.Error != "" {
			continue
		}
		ws := q.Windows
		for _, e := range hook.expect {
			if !slices.ContainsFunc(q.Windows, func(w QuotaWindow) bool { return w.Name == e.Name }) && !shorterRunning(q.Windows, e.Span, now) {
				ws = append(slices.Clip(ws), QuotaWindow{Name: e.Name, Span: e.Span})
			}
		}
		if slices.ContainsFunc(ws, notStarted) {
			hook.f(user)
		}
	}
}

// notStarted says whether w is a window that hasn't begun as far as is
// known: nothing used and no reset.
func notStarted(w QuotaWindow) bool {
	return w.Span > 0 && !w.Aside && w.Model == "" && w.Used == 0 && w.ResetsAt == nil && w.ResetSecs <= 0
}

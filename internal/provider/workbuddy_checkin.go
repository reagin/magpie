package provider

// PLUGIN-SERVED (see AGENTS.md): WorkBuddy ("workbuddy") and WorkBuddy AI
// ("workbuddy-ai") are retired built-in subscriptions served by their
// plugin, @magpie-community/opencode-workbuddy-auth. The check-in here
// presses 签到 for the plugin's accounts, sent through the plugin's fetch,
// when the plugin doesn't check in itself. A fix to the plugin's own paths
// belongs in github.com/magpie-community/plugins (packages/workbuddy), with
// the movers' min raised in internal/provider/migrate_workbuddy.go.

// WorkBuddy's daily check-in (签到): while its event runs, a WorkBuddy
// (China) account is given a few credits a day for pressing 签到 in the
// app, more on a streak. While the setting is on, whichever magpie runs the
// gateway presses it for each signed-in account once a Beijing day, as
// WorkBuddy does: it asks the event's status, and claims when the event is
// on and today's isn't in yet.
//
// Once a day: what came of it is kept in workbuddy-checkin.json, by site
// and account id (no name, no token), so a restart doesn't ask again. An
// answer — claimed, already in, not eligible, the event over — holds for
// the rest of the day; a request that didn't get one (the network, a
// refused token) is tried again after checkinRetry, or at the until a
// plugin gave it (heldUntil), or, when it never
// reached WorkBuddy (a machine just woken, its network not back yet), a
// minute later, and twice as long each time it still doesn't.
//
// Only the Chinese build has the event: WorkBuddy AI ships with it off.

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/workbuddy"
	"github.com/yetone/magpie/internal/settings"
)

func wbCheckinPath() string { return filepath.Join(filepath.Dir(Path()), "workbuddy-checkin.json") }

// wbCheckinKey is an account's entry in the file: its site and id.
func wbCheckinKey(a wbAccount) string { return a.site.ID + "|" + a.creds.UID }

// wbCheckiner is the check-in with what it reads given, for tests.
type wbCheckiner struct {
	path     string
	now      func() time.Time
	accounts func() []wbAccount
}

func newWBCheckiner() wbCheckiner {
	return wbCheckiner{path: wbCheckinPath(), now: time.Now, accounts: wbCheckinAccounts}
}

// checkinNow is checkiner's, over the accounts c lists.
func (c wbCheckiner) checkinNow(ctx context.Context, soon bool) []Checkin {
	return c.checkiner().checkinNow(ctx, soon)
}

func (c wbCheckiner) clock() time.Time { return c.now() }

func (wbCheckiner) checkinBys() []string { return []string{""} }

func (c wbCheckiner) checkiner() checkiner {
	return checkiner{path: c.path, now: c.now, mu: &workbuddy.CheckinMu, label: "workbuddy", accounts: func() []checkinAcct {
		var out []checkinAcct
		for _, a := range c.accounts() {
			key := ""
			if a.creds.UID != "" {
				key = wbCheckinKey(a)
			}
			out = append(out, checkinAcct{User: a.User, On: a.On, key: key, provider: cmp.Or(a.card, a.site.ID), do: func(ctx context.Context) Checkin { return wbCheckin(ctx, a) }})
		}
		return out
	}}
}

// wbCheckin checks a in for the day as WorkBuddy's 签到 does: the event's
// status first, and a claim only while it runs and today's isn't in.
func wbCheckin(ctx context.Context, a wbAccount) Checkin {
	var h map[string]string // the plugin's fetch signs the request
	do := a.via
	var st workbuddy.CheckinStatus
	if err := wbCallVia(ctx, do, http.MethodPost, a.site.API()+"/v2/billing/meter/checkin-activity-status", h, map[string]any{}, &st); err != nil {
		return wbCheckinUnauthorized(ctx, do, a, h, err)
	}
	switch {
	case !st.Active:
		return Checkin{Outcome: CheckinInactive}
	case st.TodayCheckedIn:
		return Checkin{Outcome: CheckinDone, Credit: float64(st.TodayCredit), Streak: int(st.StreakDays)}
	}
	var got workbuddy.CheckinClaim
	if err := wbCallVia(ctx, do, http.MethodPost, a.site.API()+"/v2/billing/meter/daily-checkin", h, map[string]any{}, &got); err != nil {
		r := wbCheckinUnauthorized(ctx, do, a, h, err)
		if r.Outcome == CheckinDone {
			r.Streak = int(st.StreakDays)
		}
		return r
	}
	return Checkin{Outcome: CheckinClaimed, Credit: float64(got.Credit), Streak: int(got.StreakDays), Msg: got.Message}
}

// wbCheckinUnauthorized is wbCheckinRefused, told apart on a 401: WorkBuddy's
// gateway answers a token it refuses with a bare 401 (an HTML page, so the
// card said only "Unauthorized" and "magpie tries again later", every 30
// minutes, all day; モモコ on Discord, a Free account, signing in again
// didn't help). The account's credits are read with the same headers at
// once: when they read, the sign-in is good and it is the check-in alone
// that refuses magpie — WorkBuddy's own app sends its check-in, and only
// its check-in, with a device token from its security SDK (X-Device-Token,
// buildHeadersWithTuringToken in WorkBuddy 5.5.6), which magpie can't make
// — so it is an answer for the day, to check in in the WorkBuddy app. When
// they don't read either, the sign-in itself is refused: sign in again.
func wbCheckinUnauthorized(ctx context.Context, do func(*http.Request) (*http.Response, error), a wbAccount, h map[string]string, err error) Checkin {
	if !wbIsUnauthorized(err) {
		return wbCheckinRefused(err)
	}
	if wbCallVia(ctx, do, http.MethodPost, a.site.API()+"/billing/meter/get-user-resource-summary", h, map[string]any{}, nil) == nil {
		return Checkin{Outcome: CheckinOwnApp, Msg: "WorkBuddy answered the check-in 401 Unauthorized while this account's credits read fine: its check-in takes WorkBuddy's own app"}
	}
	return Checkin{Outcome: CheckinFailed, Msg: "WorkBuddy refused this account's sign-in (401 Unauthorized); sign in to it again"}
}

// wbIsUnauthorized says whether err is WorkBuddy's 401, bare or with a
// message.
func wbIsUnauthorized(err error) bool {
	var se *accountStatusError
	if errors.As(err, &se) {
		return se.status == http.StatusUnauthorized
	}
	var we *workbuddy.BusinessError
	return errors.As(err, &we) && we.Code == http.StatusUnauthorized
}

// CheckInWorkBuddy checks each WorkBuddy (China) account in use in for
// today now, those not in yet, and says how each stands.
func CheckInWorkBuddy(ctx context.Context) []Checkin {
	return newWBCheckiner().checkinNow(ctx, true)
}

// WorkBuddyCheckins is each WorkBuddy (China) account's last check-in, as
// kept, by its name now; asks nothing.
func WorkBuddyCheckins() []Checkin {
	st := shownCheckins(wbCheckinPath())
	var out []Checkin
	listed := map[string]bool{}
	for _, a := range wbCheckinAccounts() {
		key := wbCheckinKey(a)
		if r, ok := st[key]; ok && a.On && !listed[key] {
			listed[key] = true
			r.User, r.Name = a.User, checkinName(cmp.Or(a.card, a.site.ID), a.User)
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].User < out[j].User })
	return out
}

// WithCheckins is qs with each WorkBuddy (China) account's card told it
// is checked in each day and how its last check-in went, for the Usage
// page to say on the card (#694: having to look in Settings to know whether
// it checked in is wrong). It holds for a moved account too: magpie checks
// those in through the plugin's fetch. qs, which may be the usage cache,
// is left as it is; nothing is asked.
func WithCheckins(qs []SubscriptionQuota) []SubscriptionQuota {
	qs = withCheckins(qs, wbCheckinAccounts(), shownCheckins(wbCheckinPath()))
	qs = markCheckins(qs, traeCards(traeCheckinAccounts()), shownCheckins(traeCheckinPath()), "trae")
	qs = markCheckins(qs, miniMaxCards(miniMaxCheckinAccounts()), shownCheckins(miniMaxCheckinPath()), "minimax")
	qs = markCheckins(qs, qoderCards(qoderCheckinAccounts()), shownCheckins(qoderCheckinPath()), "qoder")
	return relayCheckinMarks(pluginCheckinMarks(qs))
}

// LoginCheckins is m, agent's accounts' readings by user (LoginUsage),
// with each account's daily check-in as its Usage card has it
// (WithCheckins), for the provider editor's account rows (xwoffice_91592).
func LoginCheckins(agent string, m map[string]SubscriptionQuota) map[string]SubscriptionQuota {
	if len(m) == 0 {
		return m
	}
	card := loginProvider(Login{Agent: agent})
	if pp, ok := pluginOfAgent(agent); ok {
		card = PluginID(pp.ID)
	}
	users := make([]string, 0, len(m))
	qs := make([]SubscriptionQuota, 0, len(m))
	for u := range m {
		users = append(users, u)
		qs = append(qs, SubscriptionQuota{Provider: card, User: u})
	}
	qs = WithCheckins(qs)
	out := make(map[string]SubscriptionQuota, len(m))
	for i, u := range users {
		q, c := m[u], qs[i]
		q.Checkins, q.CheckinBy, q.Checkin, q.CheckinOff, q.CheckinKey = c.Checkins, c.CheckinBy, c.Checkin, c.CheckinOff, c.CheckinKey
		out[u] = q
	}
	return out
}

func withCheckins(qs []SubscriptionQuota, accts []wbAccount, st map[string]Checkin) []SubscriptionQuota {
	var on []checkinCard
	for _, a := range accts {
		if a.On && a.creds.UID != "" {
			// the card: the site's, or the plugin's under its own id
			card := a.card
			if card == "" {
				card = a.site.ID
			}
			on = append(on, checkinCard{User: a.User, card: card, key: wbCheckinKey(a)})
		}
	}
	return markCheckins(qs, on, st, "")
}

// markCheckins is qs with each card of an account in on told it is
// checked in each day, by the vendor by ("" WorkBuddy), and how its last
// check-in went, from st.
func markCheckins(qs []SubscriptionQuota, on []checkinCard, st map[string]Checkin, by string) []SubscriptionQuota {
	if len(on) == 0 {
		return qs
	}
	out := slices.Clone(qs)
	off := checkinOff()
	for i, q := range out {
		var mine []checkinCard
		for _, a := range on {
			if a.card == q.Provider {
				mine = append(mine, a)
			}
		}
		var a *checkinCard
		for j := range mine {
			// a card without an account's name is the only account's
			if strings.EqualFold(mine[j].User, q.User) || q.User == "" && len(mine) == 1 {
				a = &mine[j]
				break
			}
		}
		if a == nil {
			continue
		}
		out[i].Checkins, out[i].CheckinBy, out[i].CheckinOff, out[i].CheckinKey = true, by, off[a.key], a.key
		if r, ok := st[a.key]; ok {
			r.User, r.By, r.Name = a.User, by, checkinName(a.card, a.User)
			out[i].Checkin = &r
		}
	}
	return out
}

// HasWorkBuddy says whether a WorkBuddy (China) account is signed in.
func HasWorkBuddy() bool { return len(wbCheckinAccounts()) > 0 }

// wbCheckinAccounts are the WorkBuddy (China) accounts checked in: the
// plugin's, checked in through it, unless the plugin checks them in
// itself.
func wbCheckinAccounts() []wbAccount {
	pp, ok := PluginOf(workbuddy.CN.ID)
	if !ok || pluginChecksIn(pp) {
		return nil
	}
	return wbPluginAccounts(pp)
}

// wbPluginAccounts are the WorkBuddy plugin's accounts of pp, each sent
// through the plugin's fetch, which signs it, and told by the card its
// usage is on.
func wbPluginAccounts(pp plugin.Provider) []wbAccount {
	auths := plugin.Auths(pp.ID)
	card := PluginID(pp.ID)
	var out []wbAccount
	for _, l := range pluginLogins(pp) {
		key := l.acct.Key
		out = append(out, wbAccount{Login: l.Login, site: workbuddy.CN, card: card, creds: workbuddy.Creds{UID: str(auths[key]["uid"])},
			via: func(req *http.Request) (*http.Response, error) {
				h := map[string]string{}
				for k, vs := range req.Header {
					h[strings.ToLower(k)] = vs[0]
				}
				var body []byte
				if req.Body != nil {
					body, _ = io.ReadAll(req.Body)
				}
				return plugin.Fetch(req.Context(), plugin.FetchRequest{Provider: pp.ID, Account: key, URL: req.URL.String(), Method: req.Method, Headers: h, Body: body})
			}})
	}
	return out
}

// KeepWorkBuddyCheckedIn checks the WorkBuddy accounts in each day while
// settings say to: two minutes after it starts, every checkinEvery after
// that, and as the Beijing day turns, until ctx ends.
func KeepWorkBuddyCheckedIn(ctx context.Context) {
	keepCheckedIn(ctx, "workbuddy", newWBCheckiner(), func() bool { return settings.Shared().WorkBuddyCheckin })
}

// keepCheckedIn runs c while on says to. The clock is looked at every
// minute: a machine that slept through the day's turn notices on waking.
func keepCheckedIn(ctx context.Context, label string, c checkinRunner, on func() bool) {
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	var l wbCheckinLoop
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if on() {
			for _, r := range l.tick(ctx, c) {
				switch {
				case !r.Asked:
				case r.Outcome == CheckinClaimed && r.Streak == 0:
					log.Printf("%s check-in: %s +%g", label, r.User, r.Credit)
				case r.Outcome == CheckinClaimed:
					log.Printf("%s check-in: %s +%g, a %d-day streak", label, r.User, r.Credit, r.Streak)
				case r.Outcome == CheckinFailed:
					log.Printf("%s check-in: %s: %s", label, r.User, r.Msg)
				default:
					log.Printf("%s check-in: %s: %s", label, r.User, r.Outcome)
				}
			}
		}
		t.Reset(time.Minute)
	}
}

// wbCheckinLoop is when keepCheckedIn last looked at the accounts, and
// when a failure is due to be tried again, if before its next look.
type wbCheckinLoop struct{ last, again time.Time }

// tick looks at the accounts if it is time to: the first tick,
// checkinEvery after the last look, as the Beijing day turns, or as a
// failure comes due again. It says how they stand, or nil.
func (l *wbCheckinLoop) tick(ctx context.Context, c checkinRunner) []Checkin {
	// the wall clock, which goes on while the machine sleeps
	now := c.clock().Round(0)
	if !l.last.IsZero() && now.Sub(l.last) < checkinEvery && checkinDay(now) == checkinDay(l.last) &&
		(l.again.IsZero() || now.Before(l.again)) {
		return nil
	}
	l.last, l.again = now, time.Time{}
	cx := ctx
	if _, ok := c.(checkinRoundUnbounded); !ok {
		var cancel context.CancelFunc
		cx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	rs := c.checkinNow(cx, false)
	// and at the user's time of day, when the day's first ask waits for it
	if g := nextCheckinGate(c, now); !g.IsZero() && (l.again.IsZero() || g.Before(l.again)) {
		l.again = g
	}
	for _, r := range rs {
		due := time.Time{}
		if r.Outcome == CheckinFailed {
			due = cmp.Or(r.heldUntil(), r.At.Add(r.retryAfter()))
		}
		// and as the vendor's own day turns, when it said (ValidUntil)
		if u := r.ValidUntil; u.After(now) && (due.IsZero() || u.Before(due)) {
			due = u
		}
		if !due.IsZero() && (l.again.IsZero() || due.Before(l.again)) {
			l.again = due
		}
	}
	return rs
}

// wbCheckinRefused is what an error from the event's API comes to: one of
// its answers for the day, or a failure to try again.
func wbCheckinRefused(err error) Checkin {
	var we *workbuddy.BusinessError
	if errors.As(err, &we) {
		switch we.Code {
		case workbuddy.CheckinAlready:
			return Checkin{Outcome: CheckinDone, Msg: we.Msg}
		case workbuddy.CheckinIneligible:
			return Checkin{Outcome: CheckinIneligible, Msg: we.Msg}
		case workbuddy.CheckinEnded:
			return Checkin{Outcome: CheckinInactive, Msg: we.Msg}
		}
	}
	return checkinFailed(err)
}

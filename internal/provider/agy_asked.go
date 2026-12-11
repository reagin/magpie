package provider

// agy's usage, read when the user asks for it. magpie reads none of
// Antigravity's usage on its own (usageWithheld): no account row, routing,
// warm-up or quota history asks agy for it, and agy-cli's card only the
// account agy is on, every ten minutes, where agy has `agy usage`
// (agy_auto_read.go). Google's Antigravity team asked third-party tools to
// run agy through ACP or its headless `-p` (plugins#1824), so a refresh of
// agy-cli's card or account row, or `magpie quota refresh agy-cli
// [<account>]`, reads once, through agy's own /usage alone (the plugin's
// printOnly: `agy usage` on agy 1.5.22 and later, `agy -p /usage` before,
// never agy acp or agy's TUI): the account it names, which the plugin reads
// in that account's own home, or with none named the account agy is signed
// in to, so one command never reads every account (#8908, Q呀 on Discord).
// The reading is kept (keepLast) and shown, as of when it was read, until
// the next.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/antigravity"
)

// UsageReadWhenAsked says a usage card's provider (its PluginID) is read
// only when the user refreshes it: agy-cli's and agy-tui's. The menu bar
// says so in place of the card's not-read-yet line.
func UsageReadWhenAsked(cardProvider string) bool {
	return cardProvider == PluginID(antigravity.AgyCLIID) || cardProvider == PluginID(antigravity.TUIID)
}

// UsageNotAsked says q is agy-cli's or agy-tui's card with no reading
// yet: nothing kept and none asked for.
func UsageNotAsked(q SubscriptionQuota) bool {
	return (q.Error == antigravity.ErrAgyNotAsked.Error() || q.Error == antigravity.ErrAgyTUINotAsked.Error()) && UsageReadWhenAsked(q.Provider)
}

// agyOwnHomeUsers are agy-cli's accounts (lower-cased) whose sign-in names
// a home of their own (metadata.agyHome): the plugin runs their agy there,
// with the sign-in in that home's file, never the keyring, so their usage
// is read as theirs whoever agy is signed in to.
func agyOwnHomeUsers(pp plugin.Provider) map[string]bool {
	auths, err := plugin.AuthEntries()
	if err != nil {
		return nil // unknown: none counts as having a home
	}
	out := map[string]bool{}
	for _, x := range pluginLogins(pp) {
		raw, ok := auths[x.acct.Key]
		if !ok {
			continue
		}
		if _, homeID := antigravity.AuthOf(raw); antigravity.AccountHome(homeID) != "" {
			out[strings.ToLower(strings.TrimSpace(x.User))] = true
		}
	}
	return out
}

// agyCanRefresh says a refresh the user asks for reads agy-cli's account
// l: any account with Only switch agy's sign-in off, as magpie serves each
// in its own home then; with it on, one with a home of its own (ownHome,
// agyOwnHomeUsers) or the one in agy's keyring, on. Another, a sign-in of
// agy's own that agy has since left for an account signed in outside
// magpie, isn't asked.
func agyCanRefresh(l, on Login, switches bool, ownHome func() map[string]bool) bool {
	if !switches || on.User != "" && strings.EqualFold(l.User, on.User) {
		return true
	}
	return ownHome()[strings.ToLower(strings.TrimSpace(l.User))]
}

// agyRefreshed is the refresh of agy-cli's card ctx is, if it is one the
// user asked for of that card alone.
func agyRefreshed(ctx context.Context, pp plugin.Provider) (cardRefresh, bool) {
	r, ok := refreshing(ctx)
	if !ok || r.provider != PluginID(pp.ID) {
		return r, false
	}
	one, _ := ctx.Value(antigravity.OneCardKey{}).(bool)
	return r, one
}

// agyOnAmong is ls with the account agy is signed in to marked Active
// (MarkAgyOn), and why none is when none can be.
func agyOnAmong(ls []Login) (Login, string) {
	s := MarkAgyOn(ls)
	if s.Unread != "" {
		return Login{}, "agy's sign-in couldn't be read (" + s.Unread + "), so the account it is on is unknown"
	}
	for _, l := range ls {
		if l.Active {
			return l, ""
		}
	}
	if s.On != "" {
		return Login{}, fmt.Sprintf("agy is signed in to %s, which isn't one of agy-cli's accounts in magpie", s.On)
	}
	return Login{}, "agy is signed in to no agy-cli account magpie has"
}

// agyCardFetches are agy-cli's cards: on a refresh of its card the user
// asked for, the one reading of the account it names (of the account agy
// is on, naming none); otherwise what was kept of each account, the one
// agy is on read every antigravity.AutoReadEvery where agy has `agy usage`
// (agyAutoReading), each other saying it is read when the user refreshes
// it.
func agyCardFetches(ctx context.Context, via func(string) context.Context, hidden map[string]bool) []func() SubscriptionQuota {
	pp, ok := antigravity.CLIPlugin()
	if !ok || hidden[PluginID(pp.ID)] || hidden[pp.ID] {
		return nil
	}
	ls := pluginAskableLogins(pp)
	if len(ls) == 0 {
		return nil
	}
	face := pluginCardFace(pp)
	named := func(q SubscriptionQuota, user string) SubscriptionQuota {
		q.Name, q.Icon, q.User = face.name, face.icon, user
		return q
	}
	if r, ok := agyRefreshed(ctx, pp); ok {
		if r.user != "" && !slices.ContainsFunc(ls, func(l Login) bool { return strings.EqualFold(l.User, r.user) }) {
			return nil // no such account: no card, as agy-tui's
		}
		return []func() SubscriptionQuota{func() SubscriptionQuota {
			q, user := agyAskedCard(via(PluginID(pp.ID)), pp, ls, r.user)
			return named(q, user)
		}}
	}
	on, _ := agyOnAmong(ls)
	var out []func() SubscriptionQuota
	for user, q := range keptAgyUsage(pp, ls) {
		if on.User != "" && strings.EqualFold(user, on.User) {
			// where agy has `agy usage`, magpie reads it by itself
			// (agy_auto_read.go)
			ctx := via(PluginID(pp.ID))
			out = append(out, func() SubscriptionQuota { return named(agyAutoReading(ctx, pp, on), user) })
			continue
		}
		out = append(out, func() SubscriptionQuota { return named(q, user) })
	}
	return out
}

// agyAskedCard is the reading a refresh of agy-cli's card makes, and the
// account it is of, read once, as printOnly: the account user names, or
// the account agy is on when it names none, so one refresh never reads
// every account. An account agyCanRefresh doesn't read, or with none named
// agy's account unknown, reads nothing and says why.
func agyAskedCard(ctx context.Context, pp plugin.Provider, ls []Login, user string) (SubscriptionQuota, string) {
	refused := func(l Login, err string) (SubscriptionQuota, string) {
		q := keptAgyReading(l)
		if q.AsOf == nil {
			q.Error = err
		} else {
			q.ReadError = err // the reading kept stands, and why none was made
		}
		return q, l.User
	}
	on, why := agyOnAmong(ls)
	target := on
	if user != "" {
		i := slices.IndexFunc(ls, func(l Login) bool { return strings.EqualFold(l.User, user) })
		if i < 0 {
			return refused(Login{Agent: pluginAgent(pp), User: user}, antigravity.ErrAgyNotOn)
		}
		target = ls[i]
		switches := agySwitchesKeyring()
		if !agyCanRefresh(target, on, switches, func() map[string]bool { return agyOwnHomeUsers(pp) }) {
			if why == "" {
				why = antigravity.ErrAgyNotOn
			}
			return refused(target, why)
		}
	} else if why != "" {
		return SubscriptionQuota{Provider: PluginID(pp.ID), Windows: []QuotaWindow{}, Error: why}, user
	}
	if antigravity.PluginOld(pp) {
		return refused(target, antigravity.ErrAgyPluginOld)
	}
	forgetLoginReading(target)
	agyAutoAsked(target.User, time.Now())
	rctx := context.WithValue(ctx, antigravity.AskedKey{}, true)
	q := readNow(namedFor(target, agyReadLoginQuota(rctx, target)))
	agyAskedRoom(pp, target.User, q)
	return keepReading(rctx, q, target.User), target.User
}

// agyReadLoginQuota reads one agy-cli account's usage (tests set it).
var agyReadLoginQuota = pluginLoginQuota

// agyAskedRoom tells the gateway (OnEased) what a reading the user asked
// for found room for: routing reads none of agy's usage (usageWithheld),
// so a refusal agy timed (Resets in 115h) was held till that time though
// the plan was upgraded and the user's refresh showed the room (mayne_wong
// on X). A model the reading finds room for is asked once again; one it
// finds full, and every model after a reading that failed or read no
// window, is not. agy-cli's reading and each agy-tui account's tell it.
func agyAskedRoom(pp plugin.Provider, user string, q SubscriptionQuota) {
	if q.Error != "" || len(q.Windows) == 0 {
		return
	}
	now := time.Now()
	a := allowanceOf(q.Windows, now)
	if len(a) == 0 {
		return
	}
	agent := pluginAgent(pp)
	tellEased(agent, user, a.roomFor(renewalShare(agent), now))
}

// keptAgyUsage is what was kept of agy-cli's accounts ls, asking no one:
// each account's last reading, as of when it was made, and each account a
// refresh reads (agyCanRefresh), which says it is read when the user
// refreshes it.
func keptAgyUsage(pp plugin.Provider, ls []Login) map[string]SubscriptionQuota {
	on, _ := agyOnAmong(ls)
	switches := agySwitchesKeyring()
	var homes map[string]bool
	ownHome := func() map[string]bool {
		if homes == nil {
			homes = agyOwnHomeUsers(pp)
		}
		return homes
	}
	out := map[string]SubscriptionQuota{}
	for _, l := range ls {
		q := keptAgyReading(l)
		isOn := on.User != "" && strings.EqualFold(l.User, on.User)
		if isOn {
			q = agyAutoShown(l)
		}
		if q.AsOf != nil || agyCanRefresh(l, on, switches, ownHome) {
			out[l.User] = q
		}
	}
	return out
}

// keptAgyReading is the reading kept of l, as of the refresh that made
// it: the last one the user asked for, not one put off this time.
func keptAgyReading(l Login) SubscriptionQuota {
	q := keepLast(cutShort(l, antigravity.ErrAgyNotAsked), l.User)
	q.ReadWhenAsked = q.AsOf != nil
	return q
}

// isAgyCard is whether q is agy-cli's or agy-tui's card: agy's usage
// routes nothing (ToldRouting). The prefix is checked first: PluginID
// reads the saved custom providers.
func isAgyCard(q SubscriptionQuota) bool {
	return strings.HasPrefix(q.Provider, "agy-") && UsageReadWhenAsked(q.Provider)
}

// agyTUICardFetches are agy-tui's cards, one for each account. agy-tui
// runs each account's agy in that account's own home, so a refresh of
// its card the user asked for reads the account it is of (every one, for
// a refresh naming none), each through its own `agy usage`; otherwise
// each account shows what was kept of it, or that it is read when the
// user refreshes it. Only a refresh asks agy (swag15183972801 on X asked
// where agy-tui's quota is).
func agyTUICardFetches(ctx context.Context, via func(string) context.Context, hidden map[string]bool) []func() SubscriptionQuota {
	pp, ok := antigravity.CachedPluginProvider(antigravity.TUIID)
	if !ok || hidden[PluginID(pp.ID)] || hidden[pp.ID] {
		return nil
	}
	ls := pluginAskableLogins(pp)
	face := pluginCardFace(pp)
	named := func(q SubscriptionQuota, user string) SubscriptionQuota {
		q.Name, q.Icon, q.User = face.name, face.icon, user
		return q
	}
	r, refresh := agyRefreshed(ctx, pp)
	var out []func() SubscriptionQuota
	for _, l := range ls {
		switch {
		case !refresh:
			q := keptAgyTUIReading(l)
			out = append(out, func() SubscriptionQuota { return named(q, l.User) })
		case r.user == "" || strings.EqualFold(l.User, r.user):
			out = append(out, func() SubscriptionQuota {
				forgetLoginReading(l)
				rctx := context.WithValue(via(PluginID(pp.ID)), antigravity.AskedKey{}, true)
				q := readNow(namedFor(l, pluginLoginQuota(rctx, l)))
				agyAskedRoom(pp, l.User, q)
				return named(keepReading(rctx, q, l.User), l.User)
			})
		}
	}
	return out
}

// keptAgyTUIUsage is what was kept of agy-tui's accounts ls, asking no
// one: each account's last reading the user asked for, or that it is
// read when they refresh it.
func keptAgyTUIUsage(ls []Login) map[string]SubscriptionQuota {
	out := map[string]SubscriptionQuota{}
	for _, l := range ls {
		out[l.User] = keptAgyTUIReading(l)
	}
	return out
}

// keptAgyTUIReading is keptAgyReading of an agy-tui account.
func keptAgyTUIReading(l Login) SubscriptionQuota {
	q := keepLast(cutShort(l, antigravity.ErrAgyTUINotAsked), l.User)
	q.ReadWhenAsked = q.AsOf != nil
	return q
}

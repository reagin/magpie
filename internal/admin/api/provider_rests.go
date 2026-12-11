package api

import (
	"cmp"
	"strings"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
)

// Why a key or an account rests, and its limit notices, as the page shows
// them.

// keyRestOf is gateway.RestOf, swapped in tests.
var keyRestOf = gateway.RestOf

// restsUnder is gateway.RestsUnder, swapped in tests.
var restsUnder = gateway.RestsUnder

// keyAllowance is provider.KeyAllowance, swapped in tests.
var keyAllowance = provider.KeyAllowance

// keyModelRests puts on each key of ks that is on its models' own rests
// in force, then the notices of those whose rests ended before the limit
// did, as the gateway keys them (restKey(k)/model, gateway.restID). A
// refusal at OpenCode Go or Zen rests the paid model alone since
// v0.1.4818, and the key row showed only a whole key's rest, so it said
// nothing of which models were out, or, with an old whole-key notice,
// that all of them were (xzhih on X, #7773).
func keyModelRests(id string, ks []provider.KeyInfo, restKey func(provider.KeyInfo) string) {
	of := map[string]int{}
	for i, k := range ks {
		if k.On {
			of[restKey(k)] = i
		}
	}
	if len(of) == 0 {
		return
	}
	add := func(key string, r provider.KeyRest) bool {
		base, model, ok := strings.Cut(key, "/")
		i, mine := of[base]
		if !ok || !mine || model == "" {
			return false
		}
		r.Model = cmp.Or(r.Model, model)
		ks[i].Rests = append(ks[i].Rests, r)
		return true
	}
	resting := map[string]bool{}
	for _, r := range restsUnder(id) {
		if add(r.Key, provider.KeyRest{Why: r.Why, Status: r.Status, Until: r.Until, Key: r.Key, Probed: r.Probed, By: r.By, Vendor: r.Vendor, Model: r.Model, Error: r.Error, Rate: r.Rate}) {
			resting[r.Key] = true
		}
	}
	for _, n := range limitNoticesUnder(id) {
		if !resting[n.Key] {
			add(n.Key, *noticeRest(n))
		}
	}
}

// noticeRest is a rate limit or quota the gateway rests on no more, as
// the row shows it: Notice set, Until when the vendor said it lifts.
func noticeRest(n gateway.LimitNotice) *provider.KeyRest {
	return &provider.KeyRest{Why: n.Why, Status: n.Status, Until: n.Until, Key: n.Key, Model: n.Model, Error: n.Error, Rate: n.Rate, Notice: true, At: n.At}
}

// accountRests are the rests in force of a subscription's accounts, by
// user in lower case: an account's own (provider@user) and each of its
// models' (provider@user/model), as the gateway keys them (restKey,
// restID); then the rate limits and quotas whose rests ended before the
// limit did (gateway.LimitNotice, @eachg0 on X); nil when there are none.
func accountRests(id string) map[string][]provider.KeyRest {
	var out map[string][]provider.KeyRest
	add := func(key string, r provider.KeyRest) {
		user, model, _ := strings.Cut(strings.TrimPrefix(key, id+"@"), "/")
		if user == "" {
			return
		}
		if out == nil {
			out = map[string][]provider.KeyRest{}
		}
		r.Model = cmp.Or(r.Model, model)
		out[user] = append(out[user], r)
	}
	resting := map[string]bool{}
	for _, r := range restsUnder(id + "@") {
		resting[r.Key] = true
		add(r.Key, provider.KeyRest{Why: r.Why, Status: r.Status, Until: r.Until, Key: r.Key, Probed: r.Probed, By: r.By, Vendor: r.Vendor, Model: r.Model, Error: r.Error, Rate: r.Rate})
	}
	for _, n := range limitNoticesUnder(id + "@") {
		if !resting[n.Key] {
			add(n.Key, *noticeRest(n))
		}
	}
	return out
}

// limitNoticeOf and limitNoticesUnder are gateway.LimitNoticeOf and
// gateway.LimitNoticesUnder, swapped in tests.
var (
	limitNoticeOf     = gateway.LimitNoticeOf
	limitNoticesUnder = gateway.LimitNoticesUnder
)

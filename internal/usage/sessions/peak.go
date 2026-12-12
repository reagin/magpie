package sessions

import (
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// A vendor that bills by the hour (DeepSeek's API: 01:00 to 04:00 and
// 06:00 to 10:00 UTC on a weekday, catalog.Peak) bills a call made in its
// peak hours at PeakFactor times its list price. The Sessions page sums a
// session's tokens by model and day, so a call's own time is gone by the
// time it is priced, and a peak-hour DeepSeek session showed the
// off-peak price (#8256). A day keeps, beside its tokens by model, the
// share of them spent in each Peak's hours (day.Peaks), counted when the
// call is: the hours are told by catalog.Peak.At, the rule Usage prices
// each call by (Price.In), and the share is priced at Price.AtPeak, what
// In gives in those hours.
//
// Only a model some vendor may bill by the hour (provider.HourBilled, a
// DeepSeek model) has a share kept, as which Peak its price carries is
// known only when it is priced; every other session keeps what it did.
// A call whose time the file doesn't give (a Droid session's settings
// total, Antigravity's steps, the rest a Live Agent total holds beyond
// its replies) is counted with use, by date alone, and is off-peak: the
// same as Usage, where a call of no known time is not in peak hours
// (Peak.At of a zero time).

// peaksOf adds the shares in peak hours d keeps to into, by store.PeakKey.
func peaksOf(into map[string]store.Tokens, d *store.Day) map[string]store.Tokens {
	for k, t := range d.Peaks.All() {
		if into == nil {
			into = map[string]store.Tokens{}
		}
		u := into[k]
		u.Add(t)
		into[k] = u
	}
	return into
}

// costIn is what t, a sum of model's calls, costs at p's base price, with
// the share of them made in p's peak hours (peaks, by store.PeakKey) at the
// price those hours bill: what Usage's per-call prices of the same calls
// come to.
func costIn(p catalog.Price, model string, t store.Tokens, peaks map[string]store.Tokens) float64 {
	base := p.At(0)
	hot := store.Tokens{}
	if base.Peak != "" {
		hot = peaks[store.PeakKey(base.Peak, model)]
	}
	if hot.Zero() {
		return base.CostSplit(t.Input, t.Output, t.CacheRead, t.CacheWrite, t.CacheWrite1h)
	}
	// never more than the sum: a share is counted with its tokens
	hot = store.Tokens{Input: min(hot.Input, t.Input), Output: min(hot.Output, t.Output), CacheRead: min(hot.CacheRead, t.CacheRead),
		CacheWrite: min(hot.CacheWrite, t.CacheWrite), CacheWrite1h: min(hot.CacheWrite1h, t.CacheWrite1h)}
	cold := t
	cold.Sub(hot)
	peak := base.AtPeak()
	return base.CostSplit(cold.Input, cold.Output, cold.CacheRead, cold.CacheWrite, cold.CacheWrite1h) +
		peak.CostSplit(hot.Input, hot.Output, hot.CacheRead, hot.CacheWrite, hot.CacheWrite1h)
}

// hourBilledIn is whether st holds tokens of a model billed by the hour:
// a parse kept before shares in peak hours were (cacheBeforePeaks) kept
// none of them, so it is read again.
func hourBilledIn(st *store.State) bool {
	for m := range st.Models.All() {
		if provider.HourBilled(m) {
			return true
		}
	}
	for _, d := range st.Days.All() {
		if d == nil {
			continue
		}
		for m := range d.Models.All() {
			if provider.HourBilled(m) {
				return true
			}
		}
	}
	return false
}

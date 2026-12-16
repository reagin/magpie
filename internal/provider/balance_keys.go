package provider

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

var keyBalanceCache struct {
	sync.Mutex
	at   time.Time
	data []SubscriptionQuota
}

// ForgetBalances has the next KeyBalances ask again, after a provider's
// key or balance token changed.
func ForgetBalances() {
	keyBalanceCache.Lock()
	keyBalanceCache.data = nil
	keyBalanceCache.Unlock()
	// nor is a key's allowance as last read, which may be another key's
	forgetKeyAllowances()
}

// KeyBalances is the balance of every provider magpie can ask one of, the
// key in use and each other key it has on — or its account's, once, when
// it has a token for that — as cards beside the subscriptions' allowances.
// What was asked less than a minute ago is not asked again, unless the
// providers were saved since (ForgetBalances).
func KeyBalances(ctx context.Context) []SubscriptionQuota {
	c := &keyBalanceCache
	_, again := refreshing(ctx) // one card read again (RefreshUsage)
	c.Lock()
	// with allowances read only when asked, the cards stand as they were
	// last read till the user asks (#1518)
	if !again && c.data != nil && (time.Since(c.at) < time.Minute || servedKept(ctx)) {
		defer c.Unlock()
		return c.data
	}
	kept := c.data
	c.Unlock()
	ctx, seq := quotaReading(ctx)
	type job struct {
		p    Provider
		user string
		// own: the key's balance typed by hand, with nothing to ask
		own bool
		// account: asked with the key's own account token, at the
		// panel's account query (keyAccountQuery)
		account bool
	}
	var jobs []job
	for _, p := range All() {
		if p.Hidden || p.Off || p.Account != nil || p.Key == "" {
			continue
		}
		src, ok := balanceSourceOf(p)
		zen := !ok && openCodeZen(p)
		if !ok && !clineKeyCard(p) && !zen && !probesBalance(p) && !hasQuotaGroups(p) {
			// a key with a balance the user typed: what is left of it
			if p.TakesOwnBalance() {
				for _, k := range ownBalanceKeys(p) {
					jobs = append(jobs, job{k.p, k.user, true, false})
				}
			}
			continue
		}
		if !zen && hasKeyBalanceAuth(p) {
			// keys of more than one account, each asked with its own
			// account's token, or the provider's (key_balance_auth.go)
			for _, k := range keyBalanceAuthJobs(p, ok) {
				jobs = append(jobs, job{p: k.p, user: k.user, account: k.account})
			}
			continue
		}
		others := 0
		if src.token != "" || zen {
			// the account's balance is the same whichever key asks
			jobs = append(jobs, job{p, "", false, false})
			continue
		}
		for _, k := range p.Keys {
			if !k.Off && k.Key != "" && k.Key != p.Key {
				others++
			}
		}
		// a key on a plan with no balance query of its own (a GLM Coding
		// Plan's, whose windows are its card) has no balance card; a
		// provider read some other way (ClinePass) keeps its card
		keyCard := func(q Provider) bool { return !ok || hasBalanceSource(q) }
		if others == 0 {
			if keyCard(p.atKeyPlan(p.KeyPlan)) {
				jobs = append(jobs, job{p, "", false, false})
			}
			continue
		}
		first := KeyShown(p.KeyName, p.Key)
		// each key asked at its own plan's host (KeyAccount.Plan):
		// SiliconFlow's China key and its international one
		if q := p.atKeyPlan(p.KeyPlan); keyCard(q) {
			jobs = append(jobs, job{q, first, false, false})
		}
		for _, k := range p.Keys {
			if k.Off || k.Key == "" || k.Key == p.Key {
				continue
			}
			q := p.atKeyPlan(k.Plan)
			q.Key = k.Key
			if !keyCard(q) {
				continue
			}
			jobs = append(jobs, job{q, KeyShown(k.Name, k.Key), false, false})
		}
	}
	jobs = slices.DeleteFunc(jobs, func(j job) bool {
		return !wantsCard(ctx, j.p.ID, j.user) && !sharesAskedCard(ctx, kept, j.p.ID, j.user)
	})
	out := make([]SubscriptionQuota, len(jobs))
	var wg sync.WaitGroup
	var slots keySlots
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer slots.take(ctx, j.p.ID)()
			if j.own {
				out[i], _ = ownBalanceCard(j.p, j.p.Key, j.user)
				return
			}
			q := SubscriptionQuota{Provider: j.p.ID, Name: j.p.Name, Icon: j.p.Icon, User: j.user, Windows: []QuotaWindow{}}
			if clineKeyCard(j.p) {
				// ClinePass's limits beside the credits (cline_usage.go)
				if ws, amount, err := clineKeyUsage(ctx, j.p); err != nil {
					// a balance read beside limits that weren't is kept
					q.Error, q.Balance = err.Error(), amount
				} else {
					q.Windows = append(q.Windows, ws...)
					q.Balance = amount
					now := time.Now()
					q.ReadAt = &now
					// what routing goes by, read just now (KeyAllowance)
					noteKeyAllowance(j.p, ws, now)
				}
				out[i] = keepReading(ctx, q, keyTag("balance", j.p.Key))
				return
			}
			if j.account {
				j.p = keyAccountQuery(ctx, j.p)
			}
			amount, parts, split, ws, wide, _, err := balanceRead(ctx, j.p)
			if errors.Is(err, errNoBalance) {
				// a reply with no balance for this key, or a relay where
				// none was found: the balance typed for it, else no card
				if j.p.TakesOwnBalance() {
					out[i], _ = ownBalanceCard(j.p, j.p.Key, j.user)
				}
				return
			}
			if errors.Is(err, errOpenCodeNoBalance) {
				// nothing to read or keep: where the balance is shown
				q.Error, q.SeeAt = err.Error(), OpenCodeConsole
				out[i] = q
				return
			}
			var gone siliconFlowRetired
			if errors.As(err, &gone) {
				// the same: a balance read before the query went is stale
				q.Error, q.SeeAt = err.Error(), gone.console
				out[i] = q
				return
			}
			if err != nil {
				q.Error = err.Error()
			} else {
				q.Balance = amount
				q.BalanceParts = cardParts(parts)
				q.BalanceSplit = split
				q.Windows = append(q.Windows, ws...)
				q.wideBalance = wide
				now := time.Now()
				q.ReadAt = &now
				// what routing goes by, read just now rather than in a minute,
				// for a key routing weighs by its balance: one weighed by its
				// plan (a Step Plan key) keeps the plan's windows
				// its own card just read, never this card's none
				if !keyWindowsOfPlan(j.p) {
					noteKeyAllowance(j.p, ws, now)
				}
			}
			// the vendor failing a while shows the balance last read
			out[i] = keepReading(ctx, q, keyTag("balance", j.p.Key))
		}()
	}
	wg.Wait()
	for i, j := range jobs {
		if j.user != "" && out[i].Provider != "" {
			out[i].Key = keyID(j.p.Key) // the key the card names (SubscriptionQuota.Key)
		}
	}
	out = slices.DeleteFunc(out, func(q SubscriptionQuota) bool { return q.Provider == "" })
	if ctx.Err() == nil {
		// each balance kept, and drawn over time with its runs-out, on
		// the cards themselves (an estimate is neither: noteBalanceHistory)
		noteBalanceHistory(out, time.Now())
		// each card's windows over time, as an account's are: a quota
		// group's, ClinePass's limits, a sub2api key's (leon38998 on
		// Discord: a ClinePass card had no Left over time)
		noteQuotaHistory(out, time.Now())
		// the history of the cards read now and of those kept, a partial
		// read (one card's refresh) keeping the others
		h := sharedBalanceHist(slices.Concat(kept, out))
		c.Lock()
		// the keys that read one account's balance, told apart afresh
		// over every card (balance_shared.go)
		c.data = shareBalances(cacheCards(c.data, out, seq, again), h)
		if !again {
			c.at, out = time.Now(), c.data
		} else {
			for i := range out {
				for _, k := range c.data {
					if k.Provider == out[i].Provider && strings.EqualFold(k.User, out[i].User) {
						out[i].SharedBalance = k.SharedBalance
					}
				}
			}
		}
		c.Unlock()
	}
	return out
}

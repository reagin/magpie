package provider

import (
	"slices"
	"strings"
	"sync/atomic"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// ListsFree says m is free on the Pricer's provider as the editor's FREE
// badge says it (namedFree in app.js): its vendor's word (catalog.Model's
// Free), a name that says free (catalog.NamedFree: OpenRouter's :free), or
// a $0 price there (Prices' PricedFree, the user's own price first). The
// cheap reads come first: a price is looked up only for a model neither
// says free.
func (r Pricer) ListsFree(s settings.Settings, m catalog.Model) bool {
	if m.Free || catalog.NamedFree(m.ID, m.Name) {
		return true
	}
	_, _, free := r.Prices(s, m.ID)
	return free
}

// PaidBesideFree says model costs its subscription's credits while the
// subscription serves other models at no cost to them (costsNothing:
// WorkBuddy's "x0.00", Qoder's is_free, Cline's free models, OpenCode Go's
// and Zen's). Its credits or windows running out then say nothing of
// those: they draw on none (Creat.wu on Discord; Go's "If you reach the
// usage limit, you can continue using the free models", #7496). False for
// a model not on the list, or where no model is free.
func (p Provider) PaidBesideFree(model string) bool {
	listed, free, freeToo, _ := p.freeBeside(model)
	return listed && !free && freeToo
}

// FreeBesidePaid says model is one OpenCode serves at no cost
// (costsNothing) beside models that cost: a refusal of it for credit or
// quota is its own, as it draws on neither, and says nothing of the
// others (ggbdpq, #7496). OpenCode's alone: WorkBuddy refuses even its
// 0-rate models to an account with no package, a refusal of the account.
func (p Provider) FreeBesidePaid(model string) bool {
	listed, free, _, paidToo := p.freeBeside(model)
	return listed && free && paidToo && p.IsOpenCode()
}

// ModelsRestAlone says a credit or quota refusal of any model on p's list
// rests that model alone, never p's key as a whole: each is paid beside
// free ones (PaidBesideFree) or free beside paid ones (FreeBesidePaid),
// as at OpenCode Go and Zen. A magpie before v0.1.4818 rested such a key
// whole, as nothing marked OpenCode's free models; a ladder rest or a
// notice it left under the whole key held, or showed out, the free models
// the key still serves (xzhih on X, #7773).
func (p Provider) ModelsRestAlone() bool {
	free, paid := false, false
	for _, m := range p.Available() {
		if p.costsNothing(m) {
			free = true
		} else {
			paid = true
		}
	}
	return free && paid && p.IsOpenCode()
}

// freeBeside is whether p lists model, whether it costs nothing there
// (costsNothing), and whether p lists another model that does, and one
// that doesn't.
func (p Provider) freeBeside(model string) (listed, free, freeToo, paidToo bool) {
	for _, m := range p.Available() {
		f := p.costsNothing(m)
		switch {
		case strings.EqualFold(m.ID, model):
			listed, free = true, f
		case f:
			freeToo = true
		default:
			paidToo = true
		}
	}
	return listed, free, freeToo, paidToo
}

// costsNothing says p serves m at no cost to its allowance or credits by
// its vendor's word: catalog.Model's Free (WorkBuddy's "x0.00", Qoder's
// is_free, Cline's free models, OpenCode Go's "monthly_usage": null), or,
// at OpenCode, one of Zen's free models (OpenCodeFree) or of Go's
// (openCodeGoFree), for a list saved before Go's word was read from it.
// Not the user's CountFree, which says how Usage counts the provider and
// nothing of what the vendor holds back, nor another vendor's $0 price:
// a free tier priced 0 may still draw on the key's limits.
func (p Provider) costsNothing(m catalog.Model) bool {
	return m.Free || p.IsOpenCode() && (p.OpenCodeFree(m.ID) || p.openCodeGoFree(m.ID))
}

// FreeModel says model costs nothing on p: its vendor serves it at no cost
// to the subscription's allowance or credits (catalog.Model's Free:
// WorkBuddy's "x0.00", Qoder's is_free, Cline's free models, an OpenCode Zen
// free one), or, with no such word from the vendor, it is listed at $0 on
// every count — a vendor's free model a catalog prices at 0, as
// mimo-v2.6-flash-free is, and a key's free model, which has no allowance
// to draw on and so is judged by its price alone.
//
// A model neither listed free nor priced is not free: nothing says it costs
// nothing, and the routes that go by this put it with the paid ones, so a
// pool without free models behaves as In order. The user's word is
// something: every model of a provider they count free is (CountFree).
func (p Provider) FreeModel(model string) bool {
	if p.CountFree {
		return true
	}
	return p.keptFree()[strings.ToLower(model)] || p.listedAtZero(model)
}

// listedAtZero is FreeModel's word for a model the vendor's list doesn't
// call free: its list price is 0.
func (p Provider) listedAtZero(model string) bool {
	pr, ok := p.ListPrice(model)
	return ok && pr.Input == 0 && pr.Output == 0 && pr.CacheRead == 0 && pr.CacheWrite == 0
}

// FreeModels is FreeModel for many of p's models, its Available built
// once for them all rather than for each: Routing's pass over the groups'
// members built it again for every member of a provider.
func (p Provider) FreeModels() func(model string) bool {
	if p.CountFree {
		return func(string) bool { return true }
	}
	var free map[string]bool
	return func(model string) bool {
		if free == nil {
			free = p.keptFree()
		}
		return free[strings.ToLower(model)] || p.listedAtZero(model)
	}
}

// keptFree is each of p's models' free word by its lowercased id, the
// first of an id as FreeModel's loop finds it, kept across requests with
// the catalog (keptOf) for p as the catalog gives it: a load of the
// Routing page built p's whole list for it twice, for its groups and
// for their savings (/api/groups/savings), and again on the next load.
// What it gives is shared, so read only.
func (p Provider) keptFree() map[string]bool {
	return keptOf(p.keptKey("free"), func() map[string]bool {
		freeBuilt.Add(1)
		ms := p.keptAvailable()
		free := make(map[string]bool, len(ms))
		for _, m := range ms {
			id := strings.ToLower(m.ID)
			if _, ok := free[id]; !ok {
				free[id] = m.Free
			}
		}
		return free
	})
}

// freeBuilt counts the free words keptFree built from a provider's whole
// list, for a test that counts them.
var freeBuilt atomic.Int64

// PricedFree says model is listed at $0 on p (ListPrice) on every count
// and at every size: a free model a catalog prices at 0 there, as
// OpenRouter's foo:free, OpenCode Zen's -free ones or NVIDIA NIM's. The
// pickers say free beside it (jiangguochao666 on X), where catalog.Model's
// Free has only the vendor's own word. It is p's price alone: the same id
// on another provider is that one's, and its maker's (makerListPrice) or
// a plan's catalog's says nothing of p's. A model nothing prices is not free,
// nor one the user set a price for that isn't 0: their word is the price
// Usage counts.
func (p Provider) PricedFree(s settings.Settings, model string) bool {
	if pr, ok := userPrice(s, p, model); ok {
		return zeroPrice(pr)
	}
	c := p.priceCatsOf()
	pr, ok, from := p.listPriceIn(c, model)
	return p.listedFree(c, model, pr, ok, from)
}

// listedFree is PricedFree for a model the user set no price for, given
// what listPriceIn found.
func (p Provider) listedFree(c priceCats, model string, pr catalog.Price, ok bool, from int) bool {
	switch {
	case !ok || !zeroPrice(pr):
		return false
	case from == pricedMaker:
		// its maker gives it away (Zhipu's glm-4.7-flash): a relay that
		// serves it may not
		return false
	case from == pricedCatalog:
		// a plan's catalog (zai-coding-plan) lists what its members pay
		// per token, nothing, not what the model costs: only a catalog
		// that is no plan's says it is free
		// copied only when a plan's is among them: every $0 model of a
		// catalog was a copy on each Providers ask
		isPlan := func(c string) bool { return strings.Contains(c, "-plan") }
		plain := c.priced
		if slices.ContainsFunc(plain, isPlan) {
			plain = slices.DeleteFunc(slices.Clone(plain), isPlan)
		}
		var buf [4]string
		for _, m := range c.priceNames(buf[:0], model) {
			if pr, ok := catalog.PricedBy(plain, m); ok {
				return zeroPrice(pr)
			}
		}
		return false
	}
	return true
}

// zeroPrice is a price of nothing on every count and every tier.
func zeroPrice(pr catalog.Price) bool {
	if pr.Input != 0 || pr.Output != 0 || pr.CacheRead != 0 || pr.CacheWrite != 0 || pr.CacheWrite1h != 0 {
		return false
	}
	for _, t := range pr.Tiers {
		if t.Input != 0 || t.Output != 0 || t.CacheRead != 0 || t.CacheWrite != 0 {
			return false
		}
	}
	return true
}

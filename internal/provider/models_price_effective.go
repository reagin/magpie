package provider

import (
	"math"
	"slices"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// EffectivePrice is what a call to a provider's model costs the user: the
// price they set for that model, or for every model of that provider, or for
// that model from any provider (settings' ModelPrices), else the provider's own list price, else its
// maker's, else the maker's of the model the user said it is the same as
// (SamePriceIn), each at the provider's price rate (PriceRate), and again
// at the rate of the time-of-day window the call falls in (RateWindows,
// #2463) — the window's rate on a price the user set as well, the price
// rate alone leaving it as set. The second return is false only when no
// price is known at all,
// which is not the same as a price of zero: that one is set, deliberately.
//
// A price here is the provider's tariff, not the model's: the same model
// through two relays is two prices, and neither is what models.dev lists.
func EffectivePrice(providerID, model string) (catalog.Price, bool) {
	return EffectivePriceIn(settings.Load(), providerID, model)
}

// EffectivePriceIn is EffectivePrice at the settings given, for a caller
// pricing a whole list of models at one read of the file rather than one
// read per model: every model of that list is priced at the same copy, so
// the list is one snapshot of the prices rather than a reading per row, and
// a price changed while it is read takes effect in the next call.
func EffectivePriceIn(s settings.Settings, providerID, model string) (catalog.Price, bool) {
	return EffectivePriceAt(s, providerID, model, time.Now())
}

// EffectivePriceAt is EffectivePriceIn at the time given: a record's own
// time when one is priced, now for a price shown before a call. A caller
// pricing many records takes BasePriceIn once per model and multiplies
// each record's window rate on itself, so one read of the prices serves
// every time of day.
func EffectivePriceAt(s settings.Settings, providerID, model string, at time.Time) (catalog.Price, bool) {
	// A price is keyed by the id the provider has now, so one written before
	// a rename is read under the id it has. Only an id, or one the provider
	// was renamed from, resolves; anything else is looked up as given, so a
	// key under a display name counts only for a caller naming that name
	// too. Nothing writes such a key — SetModelPrice re-keys the way
	// SetModelName does — which is what keeps the two from drifting.
	return priceIn(s, All(), providerID, model, at)
}

// priceIn is EffectivePriceIn with the providers read already, for a
// caller pricing many models at once: All() copies every provider each
// time it is read, so a list read it once a model, 30 providers' copies
// for each of hundreds of models (EntryPricer).
func priceIn(s settings.Settings, all []Provider, providerID, model string, at time.Time) (catalog.Price, bool) {
	p, known := byIDOrWasIn(all, providerID)
	if !known {
		p = Provider{ID: providerID}
	}
	return priceOf(s, p, known, model, at)
}

// BasePriceIn is EffectivePriceAt without a rate window's rate: what the
// provider bills outside every applicable window, and the third return is
// only the windows that apply to model, with their model filters removed for
// RateAt to read each record's time against. A caller
// pricing many records holds both and multiplies the rates itself, as
// the usage ledger's Pricer does, so one read serves every time of day.
func BasePriceIn(s settings.Settings, providerID, model string) (catalog.Price, bool, []RateWindow) {
	return BaseKeyPriceIn(s, providerID, "", model)
}

// BaseKeyPriceIn is BasePriceIn for a call the provider's key keyID sent:
// at the key's own price rate when it has one (KeyPriceRates, @tnt12231
// on X), else the provider's. An empty keyID, or one the provider doesn't
// rate apart, is BasePriceIn.
func BaseKeyPriceIn(s settings.Settings, providerID, keyID, model string) (catalog.Price, bool, []RateWindow) {
	return BaseCallPriceIn(s, providerID, keyID, "", model)
}

// BaseCallPriceIn is BaseKeyPriceIn for a call that went out on the API
// endpoint (EndpointCalled), at that API's own price rate when it has one
// and the key none the user typed (atCallRate, @iXerol on X). An empty
// endpoint is BaseKeyPriceIn. A key billed at its read rate has its
// group's peak hours among the windows (#7286), for RateAt to read each
// record's time against on the relay's clock.
func BaseCallPriceIn(s settings.Settings, providerID, keyID string, endpoint Protocol, model string) (catalog.Price, bool, []RateWindow) {
	p, known := byIDOrWas(providerID)
	if !known {
		p = Provider{ID: providerID}
	}
	q := p.atCallRate(keyID, endpoint)
	pr, ok := priceOf(s, q, known, model, time.Time{})
	return pr, ok, q.pricedWindows(s, model)
}

// UserBasePriceIn is BasePriceIn without the catalogs' word: the price the
// user set for a provider's model themselves, a zero included — the model's
// own, else every model of that provider's, else every model's (settings'
// ModelPrices) — with the peak a vendor bills by the hour marked on it and
// the provider's windows as the third return, as BasePriceIn hands them.
// It is the first place BasePriceIn looks, alone for a caller that asks for
// the user's word before the catalogs' (#5340).
func UserBasePriceIn(s settings.Settings, providerID, model string) (catalog.Price, bool, []RateWindow) {
	p, known := byIDOrWas(providerID)
	if !known {
		p = Provider{ID: providerID}
	}
	pr, ok := userPrice(s, p, model)
	if !ok {
		return catalog.Price{}, false, nil
	}
	pr.Peak = p.PeakOf(model)
	return pr, true, p.RateWindowsForModel(model)
}

// priceOf is EffectivePriceAt for a provider already looked up, for a
// caller pricing many models at once: byIDOrWas reads every provider's
// accounts each time. The window's rate scales every price the call is
// counted at, a price the user set for the model included (#2463); the
// price rate alone leaves that price as set. A zero at prices without a
// rate window's rate, as BasePriceIn asks for.
func priceOf(s settings.Settings, p Provider, known bool, model string, at time.Time) (catalog.Price, bool) {
	pr, ok := tariffOf(s, p, known, model)
	if ok && !at.IsZero() {
		if w := RateAt(p.pricedWindows(s, model), at); w > 0 && w != 1 {
			pr = pr.Times(w)
		}
	}
	return pr, ok
}

// PriceAt is what a call to model at p costs when made at at, as Usage
// counts one made then: EffectivePriceAt for p as the caller holds it (a
// routing group's member, at the rate of the key it holds), its Peak still set, for the caller to apply
// with Price.In and tell whether it did. A model served at no cost there
// (FreeModel) costs nothing.
func (p Provider) PriceAt(s settings.Settings, model string, at time.Time) (catalog.Price, bool) {
	return p.PriceAtFree(s, model, at, p.FreeModel)
}

// PriceAtFree is PriceAt with free as p's FreeModel: FreeModels' for a
// caller pricing many of p's models.
func (p Provider) PriceAtFree(s settings.Settings, model string, at time.Time, free func(model string) bool) (catalog.Price, bool) {
	if free(model) {
		return catalog.Price{}, true
	}
	// a key that bills at its own rate (KeyPriceRates) is priced at it,
	// and a model at the rate of the API it is best asked on
	// (EndpointPriceRates), a call being priced before it is made
	if p.Account == nil && (p.Key != "" || len(p.EndpointPriceRates) > 0) {
		var k string
		if p.Key != "" {
			k = keyID(p.Key)
		}
		var ep Protocol
		if len(p.EndpointPriceRates) > 0 {
			ep = p.pricedEndpoint(model)
		}
		p = p.atCallRate(k, ep)
	}
	return priceOf(s, p, true, model, at)
}

// tariffOf is a price without a rate window's rate: what the user set
// for the model as they set it, else the provider's list price, else its
// maker's, each at the price rate. Either is doubled in the peak hours of
// a vendor that bills by the hour (PeakOf).
func tariffOf(s settings.Settings, p Provider, known bool, model string) (catalog.Price, bool) {
	id := p.ID
	if pr, ok := userPrice(s, p, model); ok {
		// a vendor that bills by the hour doubles any price in its peak
		// hours: the user's is the off-peak one, as its list price is, so
		// setting one keeps the split (treeman on Discord)
		pr.Peak = p.PeakOf(model)
		return pr, true
	}
	if !known {
		if p.codexReviewFree(model) { // signed out since: still a ChatGPT sign-in's
			return catalog.Price{}, true
		}
		pr, ok := MakerPrice(model)
		if ok && p.servedByAntigravity() {
			pr = atLeastOriginal(model, pr)
		}
		if ok {
			// billed by the hours of the vendor it went to; a call read
			// from an agent's own session file, which names no vendor, at
			// DeepSeek's off-peak list price doubles in DeepSeek's peak
			// hours, as DeepSeek bills it (迎风渡 on Discord). A provider
			// removed since (WorkBuddy's DeepSeek models) bills by its own
			// hours, not DeepSeek's.
			k := p.PeakOf(model)
			if k == "" && id == SessionFileProvider {
				k = MakerPeak(model, pr)
			}
			if k != "" {
				pr.Peak = k
			}
		} else {
			pr, ok = SamePriceIn(s, id, model)
		}
		// a call Copilot served before it was signed out is billed as
		// Copilot bills it still
		if ok && p.cacheWritesAlike() {
			pr = withoutOneHour(pr)
		}
		return pr, ok
	}
	pr, ok := p.ListPrice(model)
	if !ok {
		pr, ok = MakerPrice(model)
		if ok && p.servedByAntigravity() {
			pr = atLeastOriginal(model, pr)
		}
	}
	if !ok {
		pr, ok = SamePriceIn(s, id, model)
	} else if k := p.PeakOf(model); k != "" {
		// billed by the hour it is made at (PeakOf), as a price the user
		// set above is, never the one of the model they said it is
		pr.Peak = k
	}
	// what the provider bills against it (#819)
	if ok && (p.PriceRate > 0 || p.zeroRate) {
		pr = pr.Times(p.PriceRate)
	}
	if ok && p.cacheWritesAlike() {
		pr = withoutOneHour(pr)
	}
	return pr, ok
}

// cacheWritesAlike reports whether p bills a cache write at one price however
// long it is kept. Copilot does: its copilot_usage counts a 1-hour write as
// the cache_write a 5-minute one is, at the same price (#3435:
// claude-opus-5.5's 15,671-token 1-hour write cost 7,844,300,000 nano-AIU,
// $5 per million, where Anthropic's 2× input would be $8).
func (p Provider) cacheWritesAlike() bool { return p.ID == "copilot" }

// withoutOneHour is a price with no 1-hour cache write of its own, so an
// hour's write is billed as a 5-minute one (catalog.Price.OneHour): the 2×
// input catalog.OneHourFor gave a Claude model's list price is Anthropic's,
// not every vendor's. The tiers are copied, as they may be the catalog's.
func withoutOneHour(pr catalog.Price) catalog.Price {
	pr.CacheWrite1h = 0
	if len(pr.Tiers) > 0 {
		pr.Tiers = slices.Clone(pr.Tiers)
		for i := range pr.Tiers {
			pr.Tiers[i].CacheWrite1h = 0
		}
	}
	return pr
}

// EntryPriceIn is what a call to an entry of the catalog costs the user,
// as the usage pages count it: its model's EffectivePriceIn, or a group's
// when every member costs the same, none in a fast mode, since which of
// them answers isn't known beforehand. find is GroupFinder's.
func EntryPriceIn(st settings.Settings, find func(string) (Group, []Member, bool), e Entry) (catalog.Price, bool) {
	return EntryPricer(st, find)(e)
}

// EntryPricer is EntryPriceIn for a whole list of entries, at the one
// read of the providers it makes: what a /v1/models or an agent's model
// file prices row by row.
func EntryPricer(st settings.Settings, find func(string) (Group, []Member, bool)) func(Entry) (catalog.Price, bool) {
	// one time for the whole list, as the providers are one read too:
	// a rate window (#2463) holds or not for every row alike
	return entryPricerAt(st, find, time.Now())
}

// entryPricerAt is EntryPricer with a provider's rate window taken at
// now, or left out for a zero now.
func entryPricerAt(st settings.Settings, find func(string) (Group, []Member, bool), now time.Time) func(Entry) (catalog.Price, bool) {
	all := sharedAll() // priceIn only reads them
	return func(e Entry) (catalog.Price, bool) {
		if e.Group == "" {
			return priceIn(st, all, e.Provider.ID, e.Model, now)
		}
		_, ms, ok := find(e.ID)
		if !ok || len(ms) == 0 {
			return catalog.Price{}, false
		}
		var first catalog.Price
		for i, m := range ms {
			pr, ok := priceIn(st, all, m.Provider.ID, m.Model, now)
			if !ok || m.Fast || i > 0 && !pr.Same(first) {
				return catalog.Price{}, false
			}
			first = pr
		}
		return first, true
	}
}

// ServedPricesAt are the prices of the models the providers serve, at at,
// one for each model that has a price at all (a routing group is its
// members): what a request whose model can't be priced may cost at most.
// A gateway key's cost cap holds such a request at the highest of them
// (budget.holdPrice, #8933). Kept across requests that hold the catalog
// (keptOf), for up to keptFor: a rate window that opens meanwhile is seen
// by the next build.
func ServedPricesAt(at time.Time) []catalog.Price {
	return heldOf("served prices", func() []catalog.Price {
		return keptOf("served prices", func() []catalog.Price {
			s, all := settings.Load(), sharedAll() // priceIn only reads them
			var out []catalog.Price
			for _, e := range providerEntries() {
				if e.Group != "" || e.Provider == nil {
					continue
				}
				if pr, ok := priceIn(s, all, e.Provider.ID, e.Model, at); ok {
					out = append(out, pr)
				}
			}
			return slices.Clip(out)
		})
	})
}

// AgentPricer is EntryPricer for the model list magpie writes into an
// agent's own config (Pi's, omp's, OpenCode's cost): a group whose
// members cost the same is priced as EntryPricer prices it, and one whose
// members differ at the member it sends to first — a manual group's pick,
// else its first member not switched off — since that is the member a
// request goes to while it answers, and an agent that prices calls by its
// config (omp's custom provider, taotao7 on Discord) otherwise counts
// every call to the group at 0. A first member in a fast mode, or with no
// known price, leaves the group unpriced, as before. The list is read
// afresh at each Sync, so the price follows the group's members.
//
// A provider's rate window (#2463) is left out: the file holds whatever
// was written at the last Sync, which nothing rewrites when a window
// opens or closes, so a window's price taken then would stay on through
// the hours outside it. magpie's own count (Usage, a key's budget) takes
// each call's window.
func AgentPricer(st settings.Settings, find func(string) (Group, []Member, bool)) func(Entry) (catalog.Price, bool) {
	var base time.Time
	same, all := entryPricerAt(st, find, base), sharedAll()
	return func(e Entry) (catalog.Price, bool) {
		if pr, ok := same(e); ok || e.Group == "" {
			return pr, ok
		}
		_, ms, ok := find(e.ID)
		if !ok || len(ms) == 0 || ms[0].Fast {
			return catalog.Price{}, false
		}
		return priceIn(st, all, ms[0].Provider.ID, ms[0].Model, base)
	}
}

// FoundOnce is find answering each group once: an agent's list asked a
// group's members for its compaction, its price twice and its protocols
// and tiers twice, each walking the group's members and resolving each
// (~8 MB in 2 minutes of an idle magpie's list rebuilds). What it gives
// is shared between the calls: only for reading.
func FoundOnce(find func(string) (Group, []Member, bool)) func(string) (Group, []Member, bool) {
	type found struct {
		g  Group
		ms []Member
		ok bool
	}
	var (
		mu sync.Mutex
		of = map[string]found{}
	)
	return func(id string) (Group, []Member, bool) {
		mu.Lock()
		f, ok := of[id]
		mu.Unlock()
		if !ok {
			f.g, f.ms, f.ok = find(id)
			mu.Lock()
			of[id] = f
			mu.Unlock()
		}
		return f.g, f.ms, f.ok
	}
}

// PriceRateOK says what is wrong with a provider's price rate, "" when
// nothing: from 0 (none) to 1000, in steps of 0.001.
func PriceRateOK(r float64) string {
	if math.IsNaN(r) || r < 0 || r > 1000 {
		return "a price rate is from 0 to 1000"
	}
	if math.Abs(r*1000-math.Round(r*1000)) > 1e-6 {
		return "a price rate has at most three decimals, like 0.125"
	}
	return ""
}

// byIDOrWas is the provider with that id, else the one it was renamed from.
// Find would answer a display name as well, which is not how a price or a
// reply limit is keyed: both are stored under the id the provider has now, and
// both outlive the provider they were set for, so the spelling the user typed
// is the one that has to be checked before a name is resolved at all.
//
// It looks among the shared providers and copies only the one it found:
// through All every price of every model of a Sessions poll copied every
// provider's keys, headers and models (~10 MB per 40 polls on a real
// history, #2278).
func byIDOrWas(id string) (Provider, bool) {
	p, ok := byIDOrWasIn(sharedAll(), id)
	if ok {
		p = p.clone() // the caller's to change, as All's are
	}
	return p, ok
}

// byIDOrWasIn is byIDOrWas among the providers given.
func byIDOrWasIn(all []Provider, id string) (Provider, bool) {
	if p, ok := find(all, id); ok {
		return p, true
	}
	for _, p := range all {
		if slices.Contains(p.Was, id) {
			return p, true
		}
	}
	return Provider{}, false
}

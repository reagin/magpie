package provider

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// ServesNone is the user's Select none (NoModels) with nothing picked:
// none of its models are served, its balance and usage still read.
func (p Provider) ServesNone() bool { return p.NoModels && len(p.Models) == 0 }

// waitsForPicks is a provider whose every pick its list stopped listing
// (Delisted, none left in Models) less than pickWait ago: none are served
// until one comes back, not the vendor's whole list as for a provider
// nothing was picked of. Past pickWait, or set aside with no time kept,
// the picks are taken as gone for good and the list is served as if none
// were picked; they still come back with a list that has them.
func (p Provider) waitsForPicks() bool {
	return len(p.Models) == 0 && len(p.Delisted) > 0 && !p.DelistedAt.IsZero() && time.Since(p.DelistedAt) < pickWait
}

// pickWait is how long a provider whose every pick left its list waits for
// one to come back. A list short for its plugin's restart has them again
// within minutes (relistSoon asks again in 5); a model its vendor took off
// (WorkBuddy AI's deepseek-v4.1-flash) never comes back, and an hour with
// none of the provider's models served is as long as the user is left
// without them.
const pickWait = time.Hour

// Exposed lists the models magpie offers to agents for this provider: the
// user's picks; else the preset's; else everything, when that is few, the
// newest of each family only under Best in family, every free one only
// under Free only; none after Select none (ServesNone).
func (p Provider) Exposed() []catalog.Model {
	if p.ServesNone() || p.waitsForPicks() {
		return nil
	}
	return p.ExposedOf(p.Available())
}

// ExposedOf is Exposed of avail, p.Available() as the caller has already
// read it: an editor's look at a provider read the vendor's list four
// times over, each built afresh with its names and levels.
func (p Provider) ExposedOf(avail []catalog.Model) []catalog.Model {
	if p.ServesNone() || p.waitsForPicks() {
		return nil
	}
	// where each id's model is: its place in avail, or past avail's end
	// its place in what pick adds. A map of the models themselves copied
	// each one (a catalog.Model is several hundred bytes) and grew with
	// them: ~70 KB of every request's look at a provider of 20 picks.
	listed := avail
	at := make(map[string]int, len(listed))
	for i, m := range listed {
		at[m.ID] = i
	}
	pick := func(ids []string) []catalog.Model {
		missing := 0
		for _, id := range ids {
			if _, ok := at[id]; !ok {
				missing++
			}
		}
		// sized at once: grown by doubling, a provider's 20 picks the
		// vendor doesn't list were copied five times over
		unlisted := make([]catalog.Model, 0, missing)
		for _, id := range ids {
			if _, ok := at[id]; !ok {
				// with the levels the gateway fits an effort to (Known),
				// not the none effortsOf takes a vendor's word for: the
				// vendor's list doesn't have it, so it gave no word (#597)
				m := catalog.Model{ID: id, Name: id, Provider: p.firstCatalog(), Efforts: p.knownElsewhere(id)}
				unlisted = append(unlisted, m)
			}
		}
		if !p.IsAzure() {
			// Available has already named the listed models. Reserve their
			// names and ids without refilling ones it left as ids.
			unlisted = catalog.NamedOwned(unlisted, listed...)
		}
		for i, m := range unlisted {
			at[m.ID] = len(listed) + i
		}
		if len(unlisted) == len(ids) && len(at) == len(listed)+len(unlisted) {
			// every pick unlisted, each once: unlisted is already them,
			// in their order, and the copy below would be the same
			return unlisted
		}
		out := make([]catalog.Model, 0, len(ids))
		for _, id := range ids {
			switch i, ok := at[id]; {
			case !ok:
				out = append(out, catalog.Model{})
			case i < len(listed):
				out = append(out, listed[i])
			default:
				out = append(out, unlisted[i-len(listed)])
			}
		}
		return out
	}
	picks := p.Models
	if _, _, ok := p.live(); ok && p.Account != nil && (p.Account.unusable != nil || p.Account.listedOnly) {
		// A Copilot account is served what its list offers it, less what
		// it was refused: a pick its list doesn't have (#371: gpt-6-luna,
		// not in a Student plan's) or that it was refused is left out;
		// with none left, as if none were picked. A ChatGPT account's
		// too: a pick made while its list had gpt-5.5 stayed offered after
		// the list dropped it, and the backend refused every request for
		// it (#4772). It comes back when the list has it again.
		picks = slices.DeleteFunc(slices.Clone(picks), func(id string) bool { _, ok := at[id]; return !ok })
	} else if p.Account != nil && p.Account.unusable != nil {
		// with no list fetched, a pick the account can't be served (a
		// ZCode Start Plan account's GLM-5.3) is left out all the same
		picks = slices.DeleteFunc(slices.Clone(picks), p.Account.unusable)
	}
	if len(picks) > 0 {
		noAPI := p.NoAPI()
		return slices.DeleteFunc(pick(p.withNewlyListed(picks, avail)), func(m catalog.Model) bool { return noAPI(m.ID) })
	}
	// a model listed on none of the APIs the provider has a URL for is
	// left out before the first 24 are taken (#2094)
	avail = p.servable(avail)
	// Best in family: the newest of each family the list has
	if p.BestInFamily {
		avail = catalog.BestInFamily(avail)
	}
	// Free only: every model the list marks free, none of them cut at
	// manyModels, as the picks the editor's Free only button made weren't
	if p.FreeOnly {
		return p.FreeOf(settings.Shared(), avail)
	}
	// another magpie's list is already the models its user exposed
	if len(avail) <= manyModels || p.IsRemoteMagpie() {
		return avail
	}
	// More than an agent's picker wants. Show the first slice of the
	// vendor's own list — theirs run newest first — and let the user pick
	// from the rest; nothing here is compiled in.
	return avail[:manyModels]
}

// servable is avail less the models NoAPIFor leaves out.
func (p Provider) servable(avail []catalog.Model) []catalog.Model {
	noAPI := p.NoAPI()
	return slices.DeleteFunc(slices.Clone(avail), func(m catalog.Model) bool { return noAPI(m.ID) })
}

// NewestInFamily is the models Best in family would serve of avail, the
// vendor's list (Available), before the first 24 are taken: the newest of
// each family among those it can be asked for (catalog.BestInFamily),
// whichever mode is on, so the editor can draw them before it is saved.
func (p Provider) NewestInFamily(avail []catalog.Model) []catalog.Model {
	return catalog.BestInFamily(p.servable(avail))
}

// FreeOf is the models of avail p marks free (ListsFree): what Free only
// serves of the vendor's list, in its order.
func (p Provider) FreeOf(s settings.Settings, avail []catalog.Model) []catalog.Model {
	r := p.Pricer()
	out := make([]catalog.Model, 0, len(avail))
	for _, m := range avail {
		if r.ListsFree(s, m) {
			out = append(out, m)
		}
	}
	return out
}

// Listing is a provider's models as the Providers page draws them: the
// vendor's list (Available), what of it is exposed (ExposedOf) and the
// newest of each family (NewestInFamily).
type Listing struct{ Available, Exposed, Newest []catalog.Model }

// Listing is p's Listing, built afresh.
func (p Provider) Listing() Listing {
	avail := p.Available()
	return Listing{avail, p.ExposedOf(avail), p.NewestInFamily(avail)}
}

// KeptListing is the Listing of a provider All gave, kept across requests
// with the catalog (keptOf) while nothing it is built from changed: each
// poll of the Providers page built every provider's list and its newest
// of each family again, 9 MB a poll in a real setup. What it gives is
// shared, so read only.
func KeptListing(p Provider) Listing {
	return keptOf("listing:"+p.ID, func() Listing {
		listingsBuilt.Add(1)
		l := p.Listing()
		return Listing{slices.Clip(l.Available), slices.Clip(l.Exposed), slices.Clip(l.Newest)}
	})
}

// listingsBuilt counts the Listings KeptListing built, for a test.
var listingsBuilt atomic.Int64

// NoAPIFor says the provider has a URL for none of the APIs the vendor's
// list serves model on (or the one the user set for it): a relay's Claude
// listed on /messages alone, at a provider given only a chat URL. Agents
// aren't offered it, as no request for it could be answered (#2094). Only
// a provider of keys, whose URLs the user typed: a sign-in's APIs are
// magpie's own. A model whose list says no API, and a provider with no URL
// at all, are never left out here.
func (p Provider) NoAPIFor(model string) bool { return p.NoAPI()(model) }

// NoAPI is NoAPIFor for each model of a list: the APIs the provider has a
// URL for are found once for the list, not once for each model (they were
// most of what NoAPIFor allocated, 16 MB of twenty window polls).
func (p Provider) NoAPI() func(model string) bool {
	if p.Account != nil {
		return func(string) bool { return false }
	}
	speaks := p.Speaks()
	if len(speaks) == 0 {
		return func(string) bool { return false }
	}
	return func(model string) bool {
		apis := p.apisAmong(speaks, model)
		return len(apis) > 0 && !slices.ContainsFunc(speaks, func(s Protocol) bool { return slices.Contains(apis, s) })
	}
}

// Picks are the models the user picked, with those the vendor has listed
// since beside them (withNewlyListed): what agents are served of the
// picks, and what an editor starts its picks from. None when nothing is
// picked.
func (p Provider) Picks() []string {
	if len(p.Models) == 0 {
		return p.Models
	}
	return p.withNewlyListed(p.Models, p.Available())
}

// PicksOf is Picks of avail, p.Available() as the caller has already read
// it (ExposedOf).
func (p Provider) PicksOf(avail []catalog.Model) []string {
	if len(p.Models) == 0 {
		return p.Models
	}
	return p.withNewlyListed(p.Models, avail)
}

// withNewlyListed is picks with the models the vendor has listed since
// they were saved put first, when they held every model listed then. A
// Claude account whose user picked every model (Select all, or the TUI's
// toggles) was served the list as it was then, and never Haiku 5.5 when
// models.dev listed it (wakaka on Discord, after 9b51428e). A model that
// was listed and left unpicked stays left out, and so do new ones beside
// picks that left any out. A subscription's picks saved before PickedFrom
// was kept are taken to have held every model when they hold every one
// released up to the newest of them, and a model released after it is the
// new one. A provider of keys has no such rule: its picks without
// PickedFrom are served as they are (yuancjun: one old model picked of a
// relay's ten served all ten). A remote magpie's routing group made
// there since is served beside any picks: picking some of its models
// isn't leaving out the groups its user goes on making, and each one hid
// until ticked by hand (KoiLx0 on X: office/group/opus missing from the
// agents' picker). A group listed at Save and left unpicked stays out.
func (p Provider) withNewlyListed(picks []string, avail []catalog.Model) []string {
	if len(avail) == 0 {
		return picks
	}
	remote := p.IsRemoteMagpie()
	picked := make(map[string]bool, len(picks))
	for _, id := range picks {
		picked[id] = true
	}
	var isNew func(catalog.Model) bool
	if p.PickedFrom != nil {
		listed := make(map[string]bool, len(p.PickedFrom))
		for _, id := range p.PickedFrom {
			listed[id] = true
		}
		isNew = func(m catalog.Model) bool { return !listed[m.ID] }
	} else if p.Account == nil {
		// a provider of keys: which models were listed when the picks were
		// saved wasn't kept, and "released after the newest pick" read a
		// pick of one old model as "every model listed since". It served
		// the whole list, and the next Save wrote it down as the picks.
		// A subscription keeps the rule: its list is the catalog's, and
		// Select all is a state its editor offers.
		return picks
	} else {
		newest := ""
		for _, m := range avail {
			if picked[m.ID] && m.Released > newest {
				newest = m.Released
			}
		}
		if newest == "" {
			return picks
		}
		isNew = func(m catalog.Model) bool { return m.Released > newest }
	}
	var added, groups []string
	partial := false
	for _, m := range avail {
		if picked[m.ID] {
			continue
		}
		if !isNew(m) {
			partial = true // one the user saw and left unpicked
			continue
		}
		added = append(added, m.ID)
		if remote && strings.HasPrefix(m.ID, GroupPrefix) {
			groups = append(groups, m.ID)
		}
	}
	if partial {
		added = groups
	}
	if len(added) == 0 {
		return picks
	}
	return append(added, picks...)
}

// KeptExposed is Exposed of keptAvailable, for a provider All gave: what
// it gives is shared, so read only.
func (p Provider) KeptExposed() []catalog.Model {
	if p.ServesNone() || p.waitsForPicks() {
		return nil
	}
	return slices.Clip(p.ExposedOf(p.keptAvailable()))
}

// Chosen reports whether a model is exposed.
func (p Provider) Chosen(id string) bool {
	for _, m := range p.Exposed() {
		if m.ID == id {
			return true
		}
	}
	return false
}

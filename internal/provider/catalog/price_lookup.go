package catalog

import (
	"slices"
	"strings"
	"sync"
)

// PricedBy is the list price the first of providers (models.dev ids)
// pricing a model of this id gives it: by its own key first, then by its
// id without a path or case ("openai/GPT-6-Sol" is gpt-6-sol), a Bedrock
// profile's geography, a "(variant)" or a ":tag"; then with a dot taken
// for a dash, then as the model an entry names as its canonical_model_id
// (DeepSeek's deepseek-flash is deepseek-v4.1-flash).
func PricedBy(providers []string, id string) (Price, bool) {
	all, at := loadGen()
	return pricedOnce(at, 'p', providers, id, func() (Price, bool) { return pricedBy(all, at, providers, id) })
}

func pricedBy(all map[string]mdProvider, at int, providers []string, id string) (Price, bool) {
	for _, pid := range providers {
		if m, ok := all[pid].Models[id]; ok && m.Cost != nil {
			return *m.Cost, true
		}
	}
	b := bareID(id)
	if r, ok := unprofiled(b); ok {
		b = r
	}
	for _, want := range []string{b, cutAt(b, '('), cutAt(b, ':')} {
		for _, pid := range providers {
			if key, ok := priceIndexOf(all, at, pid).bare[want]; ok {
				return *all[pid].Models[key].Cost, true
			}
		}
	}
	// and last with a dot and a dash taken for the same: Copilot and the
	// relays spell Anthropic's models claude-opus-4.6, Anthropic's own entry
	// claude-opus-4-6. Only where nothing above priced it, so a vendor that
	// lists the id as given, at a price of its own, is still the one asked.
	want := dashed(b)
	for _, pid := range providers {
		if key, ok := priceIndexOf(all, at, pid).dashed[want]; ok {
			return *all[pid].Models[key].Cost, true
		}
	}
	// and by what models.dev says an entry is (canonical_model_id): DeepSeek
	// sells V4.1 Flash as deepseek-flash, whose canonical is
	// deepseek/deepseek-v4.1-flash, the id WorkBuddy and the relays serve it
	// under, and lists no deepseek-v4.1-flash of its own (#1520). Only where
	// nothing above priced it, so an id a vendor lists keeps its own price.
	if pr, ok := canonicallyPriced(all, at, providers, b); ok {
		return pr, true
	}
	// and a relay's rename of a model none of them lists as given
	// (claude-deepseek-v4.1-flash[1M] is deepseek-v4.1-flash, #1383)
	if r, _, ok := renamed(b); ok {
		return PricedBy(providers, r)
	}
	// A dotted version can be known only after the window mark comes off,
	// too. A listed window variant still stands as its own model.
	if r, _ := unmarked(b); r != b && !knownModel(b) {
		return PricedBy(providers, r)
	}
	return Price{}, false
}

// priceIndex is what PricedBy looks a model up by in one models.dev
// provider, built once a load rather than from every model of the
// provider at each look-up: a model no catalog prices went through every
// model of every vendor asked, lower-cased, five times over, and a model
// list priced row by row (/v1/models' pricing) spent 30ms on it for 250
// models.
type priceIndex struct {
	// bare and dashed are the first key, in key order, of the priced
	// entries with that bare id, and with that bare id's dots as dashes
	bare, dashed map[string]string
	// canon and canonDashed are the price the vendor's own entries under a
	// canonical id (bare, and dashed) give, nil where they disagree
	canon, canonDashed map[string]*Price
	// canonSnap is canonDashed with the canonical's snapshot date taken
	// off (deepseek-v4.1-flash-1017 is deepseek-v4.1-flash)
	canonSnap map[string]*Price
}

var priceIndexes struct {
	sync.Mutex
	gen int
	by  map[string]*priceIndex
}

// priceIndexOf is pid's priceIndex in all, the catalog loaded at Reset
// count at.
func priceIndexOf(all map[string]mdProvider, at int, pid string) *priceIndex {
	priceIndexes.Lock()
	defer priceIndexes.Unlock()
	if priceIndexes.by == nil || priceIndexes.gen != at {
		priceIndexes.gen, priceIndexes.by = at, map[string]*priceIndex{}
	}
	if x, ok := priceIndexes.by[pid]; ok {
		return x
	}
	x := &priceIndex{bare: map[string]string{}, dashed: map[string]string{}, canon: map[string]*Price{}, canonDashed: map[string]*Price{}, canonSnap: map[string]*Price{}}
	first := func(by map[string]string, k, key string) {
		if was, ok := by[k]; !ok || key < was {
			by[k] = key
		}
	}
	seen := map[*map[string]*Price]map[string]bool{&x.canon: {}, &x.canonDashed: {}, &x.canonSnap: {}}
	agree := func(by *map[string]*Price, k string, p *Price) {
		if !seen[by][k] {
			seen[by][k] = true
			(*by)[k] = p
		} else if was := (*by)[k]; was != nil && !was.Same(*p) {
			(*by)[k] = nil
		}
	}
	for key, m := range all[pid].Models {
		if m.Cost == nil {
			continue
		}
		b := bareID(key)
		first(x.bare, b, key)
		first(x.dashed, dashed(b), key)
		maker, _, ok := strings.Cut(m.Canonical, "/")
		if !ok || !strings.EqualFold(maker, pid) || m.Cost.Same(Price{}) {
			continue
		}
		c := bareID(m.Canonical)
		agree(&x.canon, c, m.Cost)
		agree(&x.canonDashed, dashed(c), m.Cost)
		if sn := snapshotOf(dashed(c)); sn != dashed(c) {
			agree(&x.canonSnap, sn, m.Cost)
		}
	}
	priceIndexes.by[pid] = x
	return x
}

// canonicallyPriced is the list price the first of providers gives the
// model whose canonical_model_id is b (a bare id), by that id, then with a
// dot and a dash taken for the same. Only a vendor's own model counts — an
// entry whose canonical names the provider listing it as its maker
// (deepseek's deepseek-flash, deepseek/deepseek-v4.1-flash) — and only at
// a price: a reseller's entry under a canonical is often a variant of the
// model, sold at a price of its own (OpenCode's mimo-v2.6-flash-free at $0,
// Baseten's -Fast at twice the price), and a model a relay doesn't list by
// its id is priced at its maker's, as it was. A vendor listing several
// entries under one canonical at different prices names none of them:
// which one was called isn't known.
func canonicallyPriced(all map[string]mdProvider, at int, providers []string, b string) (Price, bool) {
	for _, by := range []func(*priceIndex) (*Price, bool){
		func(x *priceIndex) (*Price, bool) { p, ok := x.canon[b]; return p, ok },
		func(x *priceIndex) (*Price, bool) { p, ok := x.canonDashed[dashed(b)]; return p, ok },
		// and as the snapshot it is: models.dev says DeepSeek's deepseek-flash
		// is deepseek/deepseek-v4.1-flash-1017, and the relays serve it as
		// deepseek-v4.1-flash (Open Design's, Winnie7572 on X)
		func(x *priceIndex) (*Price, bool) { p, ok := x.canonSnap[dashed(b)]; return p, ok },
	} {
		for _, pid := range providers {
			if p, ok := by(priceIndexOf(all, at, pid)); ok && p != nil {
				return *p, true
			}
		}
	}
	return Price{}, false
}

// madeBy is who a model is, by models.dev's canonical_model_id: the labs
// that make it, and the providers that list it as their own (ownAPI).
type madeBy struct{ makers, owners []string }

// makerOwners are, by bare id and by that id with its dots as dashes, the
// makers of the models models.dev's providers list and those of the
// providers that are a maker's own API, for the Reset count gen: an entry
// whose canonical_model_id names the provider listing it, or one it is an
// API of, as its maker (deepseek's deepseek-flash, deepseek/deepseek-v4.1-flash-1017;
// meta's muse-spark-1.2; stepfun-ai's step-5-preview), under the entry's
// id and its canonical's. An entry at $0 counts for neither: a maker's
// free tier (nvidia's) is not what the model costs.
var makerOwners struct {
	sync.Mutex
	gen int
	by  map[string]*madeBy
}

// ownAPI is whether the models.dev provider pid is maker's own API: its
// id, or its id and a region or edition (stepfun-ai is StepFun's global
// API, alibaba-cn Alibaba's in China). A plan's catalog ("-plan") is not:
// it lists what a membership charges, not the model's price.
func ownAPI(pid, maker string) bool {
	pid, maker = strings.ToLower(pid), strings.ToLower(maker)
	return (pid == maker || strings.HasPrefix(pid, maker+"-")) && !strings.Contains(pid, "-plan")
}

// madeByOf is who the bare id b is made and listed as their own by, nil
// when no provider lists it as its own.
func madeByOf(all map[string]mdProvider, at int, b string) *madeBy {
	makerOwners.Lock()
	defer makerOwners.Unlock()
	if makerOwners.by == nil || makerOwners.gen != at {
		by := map[string]*madeBy{}
		add := func(k, maker, pid string) {
			for _, k := range []string{k, dashed(k)} {
				x := by[k]
				if x == nil {
					x = &madeBy{}
					by[k] = x
				}
				if !slices.Contains(x.makers, maker) {
					x.makers = append(x.makers, maker)
				}
				if !slices.Contains(x.owners, pid) {
					x.owners = append(x.owners, pid)
				}
			}
		}
		for pid, p := range all {
			for key, m := range p.Models {
				maker, _, ok := strings.Cut(m.Canonical, "/")
				if !ok || !ownAPI(pid, maker) || m.Cost == nil || m.Cost.Same(Price{}) {
					continue
				}
				maker = strings.ToLower(maker)
				add(bareID(key), maker, pid)
				add(bareID(m.Canonical), maker, pid)
			}
		}
		for _, x := range by {
			slices.Sort(x.makers)
			slices.Sort(x.owners)
		}
		makerOwners.gen, makerOwners.by = at, by
	}
	if x := makerOwners.by[b]; x != nil {
		return x
	}
	return makerOwners.by[dashed(b)]
}

// MakerPriced is the list price the model's own maker gives it: priced by
// PricedBy at one provider alone, the first of prefer that is an API of
// the model's maker (ownAPI), else the first by id of the providers that
// list it as their own (madeByOf). A model a lab sells itself is costed at
// the lab's price rather than a reseller's that a maker catalog asked
// before it lists: Mistral sells DeepSeek's deepseek-v4.1-flash-1017 at
// $0.30/$1.20, DeepSeek's own price is $0.15/$0.60 (bestony on Discord: a
// Command Code call costed at the model's official price), and Meta's
// muse-spark-1.2 and Sakana's fugu-ultra, which no maker preset lists, are
// priced too. False when no provider lists it as its own, or none of
// those prices it.
func MakerPriced(prefer []string, id string) (Price, bool) {
	all, at := loadGen()
	return pricedOnce(at, 'm', prefer, id, func() (Price, bool) { return makerPriced(all, at, prefer, id) })
}

func makerPriced(all map[string]mdProvider, at int, prefer []string, id string) (Price, bool) {
	b := bareID(id)
	if r, ok := unprofiled(b); ok {
		b = r
	}
	x := madeByOf(all, at, b)
	if x == nil {
		return Price{}, false
	}
	var asked []string
	for _, pid := range prefer {
		if slices.ContainsFunc(x.makers, func(mk string) bool { return ownAPI(pid, mk) }) {
			asked = append(asked, pid)
		}
	}
	for _, pid := range append(asked, x.owners...) {
		if pr, ok := PricedBy([]string{pid}, id); ok {
			return pr, true
		}
	}
	return Price{}, false
}

package provider

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// fetchPerKey asks with each key in turn, at the endpoint it is made for: a
// relay that hands out a key per group lists each group's models to its key
// only. The lists are merged, each model marking the keys that see it. A
// key that can't be asked now keeps the models it saw last time, and so does
// a base of its own that can't be asked (#904).
func (p Provider) fetchPerKey(ctx context.Context, keys []KeyAccount) ([]catalog.Model, error) {
	old, _, _ := catalog.Live(p.ID)
	old = append(old, catalog.LiveDrawers(p.ID)...)
	old = append(old, catalog.LiveVideomakers(p.ID)...)
	old = append(old, catalog.LiveServing(p.ID, "")...)
	oldSides, _, _ := catalog.LiveSplit(p.ID)
	var out []catalog.Model
	var from [][]string // the bases that listed each model of out
	asked := map[string]bool{}
	// the bases each key was answered at, beside the models a key that
	// could not be asked at all keeps and the keys that saw them last time
	answeredBy := map[string]map[string]bool{}
	type deadModel struct {
		at   int
		keys []string
	}
	var deadKept []deadModel
	at := map[string]int{}
	// each model's keys as a set beside its list, and the models of the
	// list before that each key saw: with a thousand keys, looking along
	// the lists for every key and model took seconds (@NetRozee on X)
	var has []map[string]bool
	add := func(m catalog.Model, id string) int {
		i, ok := at[m.ID]
		if !ok {
			m.Keys = nil
			at[m.ID], i = len(out), len(out)
			out = append(out, m)
			from = append(from, nil)
			has = append(has, map[string]bool{})
		} else {
			out[i].ImageInput = sharedImageInput(out[i].ImageInput, m.ImageInput)
			out[i].Images = out[i].Images && m.Images
		}
		if !has[i][id] {
			has[i][id] = true
			out[i].Keys = append(out[i].Keys, id)
		}
		return i
	}
	var oldOf map[string][]int // a key's models in old, made when one fails
	keptOld := map[int]bool{}  // the models of old kept for a key that failed
	var base string
	var lastErr error
	for _, k := range keys {
		id := keyID(k.Key)
		q := p.WithKey(k)
		var l fetched
		var err error
		if ms, ok := q.planOnly(); ok {
			// a key at a plan with no list to ask (Volcengine's Agent
			// Plan beside its pay as you go): the plan's models, unasked
			l = fetched{models: ms, base: cmp.Or(q.Base(Chat), q.Base(Anthropic))}
		} else {
			l, err = q.fetchOne(ctx)
		}
		if err != nil {
			lastErr = err
			if oldOf == nil {
				oldOf = map[string][]int{}
				for j, m := range old {
					for _, kid := range m.Keys {
						if js := oldOf[kid]; len(js) == 0 || js[len(js)-1] != j {
							oldOf[kid] = append(js, j)
						}
					}
				}
			}
			for _, j := range oldOf[id] {
				i := add(old[j], id)
				// each model kept once: its bases are worked out from
				// its keys, the same whichever of them failed
				if !keptOld[j] {
					keptOld[j] = true
					deadKept = append(deadKept, deadModel{i, old[j].Keys})
				}
			}
			continue
		}
		if base == "" {
			base = l.base
		}
		for _, m := range l.models {
			add(m, id)
		}
		// the bases this key's fetch asked, listed or not
		for b := range l.sides {
			asked[b] = true
		}
		if l.answered != nil {
			answeredBy[id] = l.answered
		}
		// what each base listed of its own, marked on the merged models
		// as its part, and kept out of them: a model this plan's own
		// models (PresetDef.Only) leave out is left out here too
		for b, ms := range l.sides {
			for _, m := range ms {
				if i, ok := at[m.ID]; ok && !slices.Contains(from[i], b) {
					from[i] = append(from[i], b)
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, lastErr
	}
	// the parts saved beside the list say which bases listed a model kept
	// for a key that could not be asked at all, so it is as its own base's
	// as one kept for that base alone (#904). A base that was asked this
	// round for one of the model's own keys, and answered it without
	// listing the model, has said what it serves today and no longer owns
	// it: sides may only say what the bases listed (yetone's review of
	// #1006).
	spokeFor := func(keys []string, b string) bool {
		for _, j := range keys {
			if answeredBy[j][b] {
				return true
			}
		}
		return false
	}
	for _, d := range deadKept {
		for _, b := range basesOf(oldSides, out[d.at].ID) {
			if spokeFor(d.keys, b) || slices.Contains(from[d.at], b) {
				continue
			}
			from[d.at] = append(from[d.at], b)
		}
	}
	// the parts, where the provider was asked at more than one of its
	// bases: a base that can't be asked keeps its own models from the list
	// saved before (#904). A base that listed nothing is a part of its own,
	// empty, which is what says it has no models rather than that its part
	// was lost.
	var sides map[string][]catalog.Model
	if len(asked) > 1 {
		sides = make(map[string][]catalog.Model, len(asked))
		for b := range asked {
			sides[b] = []catalog.Model{}
		}
		for i, m := range out {
			for _, b := range from[i] {
				sides[b] = append(sides[b], m)
			}
		}
	}
	return catalog.Chat(out), catalog.SaveLiveSides(p.ID, base, out, sides)
}

// basesOf are the saved parts that listed a model: where a model a failed
// key kept out of the list saved before came from, and so which base keeps
// it the next time that base is the one that can't be asked (#904).
func basesOf(sides map[string][]catalog.Model, id string) []string {
	var out []string
	for b, ms := range sides {
		for _, m := range ms {
			if m.ID == id {
				out = append(out, b)
				break
			}
		}
	}
	slices.Sort(out)
	return out
}

// Serves reports whether key k can be asked for model: false only when the
// vendor's lists say another of the provider's keys sees it and k doesn't.
// A key no list marks — its own wasn't answered, or it was added since —
// is unknown, and serves: a failed list is not an empty one (#1598, the
// first of five keys left out of every request). The lists are read whole,
// the models that draw or make videos among them: a text key never says
// it serves an image model only another key lists (#1657).
func (p Provider) Serves(k KeyAccount, model string) bool { return p.Serving(model)(k) }

// Serving is Serves for model, for each of the provider's keys in turn:
// the lists are read once, not once a key. Read for every key of every
// request, a provider of a thousand keys had its list's file looked at a
// thousand times, and each model's thousand keys looked along, before a
// request went out: a tenth of a second a request, seconds for five
// thousand keys (@NetRozee on X).
func (p Provider) Serving(model string) func(KeyAccount) bool {
	x, ok := p.keyLists()
	if !ok || len(x.listed) == 0 {
		// no key is listed to any model: every key serves it, and the
		// model's own id needn't be looked up
		return func(KeyAccount) bool { return true }
	}
	// the vendor's lists name the model by its own id (SetModelID)
	keys, found := x.of[p.OwnModelID(model)]
	if !found {
		// a relay's effort family: the keys listed any of its ids
		// (effort_variants.go)
		if f, ok := p.family(model); ok {
			keys = map[string]bool{}
			for _, id := range f.members() {
				ks, ok := x.of[id]
				if ok && len(ks) == 0 {
					keys = nil // one of them listed to every key
					break
				}
				for k := range ks {
					keys[k] = true
				}
				found = found || ok
			}
		}
	}
	return func(k KeyAccount) bool {
		id := keyID(k.Key)
		return !found || len(keys) == 0 || !x.listed[id] || keys[id]
	}
}

// keyLists is which keys the provider's lists name: every key any model
// is listed to, and each model's own, as sets. The last of a model listed
// twice is its.
type keyLists struct {
	from   []catalog.Model // the lists they were made from
	listed map[string]bool
	of     map[string]map[string]bool
}

// keyListsMade is each provider's keyLists, made again when its lists are
// read anew: a list read once is the same list until its file changes
// (filememo), and is held here, so a new one is never at its address.
var keyListsMade = struct {
	sync.Mutex
	m map[string]*keyLists
}{m: map[string]*keyLists{}}

func (p Provider) keyLists() (*keyLists, bool) {
	live, ok := p.liveAll()
	if !ok || len(live) == 0 {
		return nil, false
	}
	keyListsMade.Lock()
	defer keyListsMade.Unlock()
	if x := keyListsMade.m[p.ID]; x != nil && len(x.from) == len(live) && &x.from[0] == &live[0] {
		return x, true
	}
	x := &keyLists{from: live, listed: map[string]bool{}, of: make(map[string]map[string]bool, len(live))}
	for _, m := range live {
		set := make(map[string]bool, len(m.Keys))
		for _, id := range m.Keys {
			set[id] = true
			x.listed[id] = true
		}
		x.of[m.ID] = set
	}
	keyListsMade.m[p.ID] = x
	return x, true
}

package provider

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/probelog"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// Listed is a provider RefreshLists asked, how many models it listed,
// and how its list differs from the one before (nil on a first fetch).
type Listed struct {
	ID     string
	Models int
	Change *ListChange
}

// refreshEach is how long RefreshLists waits for each provider's list.
var refreshEach = 8 * time.Second

// RefreshLists asks every provider that is ready, and not switched off,
// for its model list, each for at most refreshEach, and answers those that
// answered, in order: the Refresh of every list (the GUI's, `magpie
// sync`). One switched off is asked nothing and keeps the list it had
// (ChangQiu on Discord: Off means no request goes to it). It is the
// user's own refresh, so a plugin that keeps its list is told to ask its
// vendor again (plugin.UserRefresh).
func RefreshLists(ctx context.Context) []Listed {
	ctx = plugin.UserRefresh(ctx)
	var out []Listed
	for _, p := range All() {
		if !p.Ready() || p.Off || p.ListsOff() {
			continue
		}
		before, had := p.ListedIDs()
		c, cancel := context.WithTimeout(ctx, refreshEach)
		ms, err := p.Fetch(c)
		cancel()
		if err == nil {
			out = append(out, Listed{p.ID, len(ms), p.ListChangeSince(before, had)})
		}
	}
	return out
}

// Fetch asks the vendor which models it serves and remembers the answer.
func (p Provider) Fetch(ctx context.Context) ([]catalog.Model, error) {
	ms, _, err := p.Refetch(ctx)
	return ms, err
}

// Refetch is Fetch, and says which of the user's picks it dropped: those
// the list fetched before had and the one fetched now doesn't. The new
// list replaces the old one, and a pick made from the old list goes with
// it — kept, it stayed among the models agents see, as if typed in by
// hand, though the vendor serves it no more (akic404 on Discord: a remote
// magpie offering far fewer models, and one of its providers renamed,
// still listed every old "ws-ba5my…/qwen3.6-max" here after a Refresh).
// A pick the old list didn't have was typed in by hand, and stays; a
// fetch that fails, or that answers no model at all, changes nothing.
func (p Provider) Refetch(ctx context.Context) ([]catalog.Model, []string, error) {
	ms, dropped, _, err := p.RefetchTaking(ctx)
	return ms, dropped, err
}

// RefetchTaking is Refetch, and says which models the provider's
// AutoInclude rules took into its picks: those the list fetched now has,
// the one before didn't, and a rule matches (takeMatching, #2135).
func (p Provider) RefetchTaking(ctx context.Context) (ms []catalog.Model, dropped, taken []string, err error) {
	ms, dropped, before, err := p.refetch(ctx)
	if err != nil || !p.ownList() || len(p.AutoInclude) == 0 {
		return ms, dropped, nil, err
	}
	taken, terr := takeMatching(p.ID, func(id string) bool { return !before[id] })
	if terr != nil {
		log.Println(p.ID + ": " + terr.Error())
	}
	return ms, dropped, taken, nil
}

// refetch is Refetch, with the ids the provider's list had before it
// (none for an account's, a plugin's or a decision-only provider's).
func (p Provider) refetch(ctx context.Context) ([]catalog.Model, []string, map[string]bool, error) {
	ctx = p.ownRequests(ctx, probelog.KindList)
	if p.IsPlugin() {
		// its plugin's list, read again: a pick it had and has no more
		// goes as a built-in's does (plugin_relist.go)
		before := plugin.Cached()
		ms, err := p.fetch(ctx)
		if err != nil {
			return ms, nil, nil, err
		}
		return ms, dropGonePluginPicks(before, plugin.Cached())[p.ID], nil, nil
	}
	if p.Account != nil || p.DecideOnly() {
		ms, err := p.fetch(ctx)
		return ms, nil, nil, err
	}
	before := liveIDs(p.ID)
	marks := keyMarks(p.ID)
	ms, err := p.fetch(ctx)
	if err == nil {
		// each key's own models follow what its list gained and lost
		// (key_models_refresh.go)
		refreshKeyModels(p.ID, marks, keyMarks(p.ID))
	}
	if err == nil && p.listsDecisions() {
		// OpenRouter's decision models, listed apart from its chat ones
		if _, derr := p.fetchDecide(p.Via(ctx)); derr != nil {
			log.Println(p.ID + ": " + derr.Error())
		}
	}
	if err != nil {
		return ms, nil, before, err
	}
	if len(before) == 0 {
		// nothing to drop against, but a pick set aside comes back
		if now := liveIDs(p.ID); len(now) > 0 && len(p.Delisted) > 0 {
			if _, derr := dropGonePicks(p.ID, nil, now); derr != nil {
				log.Println(p.ID + ": " + derr.Error())
			}
		}
		return ms, nil, before, nil
	}
	now := liveIDs(p.ID)
	if len(now) == 0 {
		return ms, nil, before, nil
	}
	dropped, derr := dropGonePicks(p.ID, before, now)
	if derr != nil {
		log.Println(p.ID + ": " + derr.Error())
	}
	return ms, dropped, before, nil
}

// liveIDs are the ids of every model in the provider's fetched list.
func liveIDs(id string) map[string]bool {
	ms, _, _ := catalog.Live(id)
	ms = append(ms, catalog.LiveDrawers(id)...)
	ms = append(ms, catalog.LiveVideomakers(id)...)
	out := make(map[string]bool, len(ms))
	for _, m := range ms {
		out[m.ID] = true
	}
	// picks are of the ids the user lists them by (SetModelID), and of a
	// relay's effort families (effort_variants.go)
	out = modelIDsOf(id).ids(out)
	all := sharedAll()
	if i := slices.IndexFunc(all, func(p Provider) bool { return p.ID == id }); i >= 0 {
		out = all[i].withFamilyIDs(out)
	}
	return out
}

// dropGonePicks takes out of the saved provider's picks those before had
// and now doesn't, and answers them. They are set aside in its Delisted,
// not forgotten, and those of its Delisted now has go back among the picks
// (relistPicks): a list that shrank for a while gives back what it took.
func dropGonePicks(id string, before, now map[string]bool) ([]string, error) {
	f, err := read()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(f.Providers, func(q Provider) bool { return q.ID == id })
	if i < 0 {
		return nil, nil
	}
	q := &f.Providers[i]
	var kept, dropped []string
	for _, m := range q.Models {
		if before[m] && !now[m] {
			dropped = append(dropped, m)
		} else {
			kept = append(kept, m)
		}
	}
	back := relistPicks(q, now)
	if len(dropped) == 0 && !back {
		return nil, nil
	}
	if len(dropped) > 0 {
		q.Models = kept
		for _, m := range dropped {
			if !slices.Contains(q.Delisted, m) {
				q.Delisted = append(q.Delisted, m)
			}
		}
	}
	switch {
	case len(q.Models) > 0 || len(q.Delisted) == 0:
		q.DelistedAt = time.Time{}
	case len(dropped) > 0 && q.DelistedAt.IsZero():
		// the last pick left now: the wait for one starts
		q.DelistedAt = time.Now()
	}
	return dropped, store(f)
}

// relistPicks puts back among q's picks those of its Delisted the list now
// has, and says whether it put any back.
func relistPicks(q *Provider, now map[string]bool) bool {
	if len(q.Delisted) == 0 || len(now) == 0 {
		return false
	}
	var still, back []string
	for _, m := range q.Delisted {
		if now[m] {
			back = append(back, m)
		} else {
			still = append(still, m)
		}
	}
	if len(back) == 0 {
		return false
	}
	for _, m := range back {
		if !slices.Contains(q.Models, m) {
			q.Models = append(q.Models, m)
		}
	}
	q.Delisted = still
	return true
}

// fetch is Fetch without the picks looked after. A Remote magpie's list
// also tells whether it is this magpie (noteSelf), and that magpie is
// asked whether it serves its MCP router (noteRemoteHub).
func (p Provider) fetch(ctx context.Context) ([]catalog.Model, error) {
	ms, err := p.fetchList(ctx)
	if err != nil && p.IsRemoteMagpie() {
		// one that took another address on its network is asked there
		// (remote_moved.go)
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), seekFor)
		defer cancel()
		if q, ok := SeekMoved(sctx, p, err); ok {
			p, ctx = q, sctx
			ms, err = p.fetchList(ctx)
		}
	}
	if err == nil {
		noteSelf(p, ms)
		if len(ms) > 0 {
			noteRemoteHub(ctx, p)
		}
	}
	return ms, err
}

func (p Provider) fetchList(ctx context.Context) ([]catalog.Model, error) {
	if p.ListsOff() {
		return nil, ErrListOff
	}
	ctx = p.ownRequests(p.Via(ctx), probelog.KindList)
	if p.DecideOnly() {
		return p.fetchDecide(ctx)
	}
	if p.Account != nil && p.Account.fetch != nil {
		return p.Account.fetch(ctx)
	}
	if p.Account != nil && p.Account.models != nil {
		// a plan with no list to ask (ZCode's, WorkBuddy's): its models
		// are the ones it has, and its endpoint's /models isn't one
		return p.Account.models(), nil
	}
	// a vendor with no list to ask (Bedrock's runtime): the preset's
	// models are it, unless the user said where one is or the provider
	// sits at a region that serves one after all
	if pr := Preset(p.Preset); pr != nil && pr.NoList && strings.TrimSpace(p.ModelsURL) == "" && !p.listRegion(pr) && !p.plansMixed() {
		return catalog.Chat(p.planModels(nil)), nil
	}
	// keys on plans of their own (KeyAccount.Plan): each key's plan's
	// list, at its own endpoints, merged and marked with the keys that
	// see each model, as keys of one plan whose lists differ are
	if p.plansMixed() {
		return p.fetchPerKey(ctx, p.KeysOn())
	}
	// Cline's plan and free models, from the list its own clients take
	// theirs from; the API's list has neither, and is asked if that fails
	if p.IsCline() && strings.TrimSpace(p.ModelsURL) == "" {
		if ms, base, err := p.clineFeed(ctx); err == nil {
			return catalog.Chat(ms), catalog.SaveLive(p.ID, base, ms)
		}
	}
	// the Kilo Gateway's list as Kilo's clients ask it, which marks its
	// free models; with no key, those alone
	if p.IsKilo() && strings.TrimSpace(p.ModelsURL) == "" {
		ms, base, err := p.kiloModels(ctx)
		if err != nil {
			return nil, err
		}
		return catalog.Chat(ms), catalog.SaveLive(p.ID, base, ms)
	}
	// Only keys in use. An off key is not asked, and its list does not
	// join the catalog or take capabilities off a key that is on.
	if keys := p.KeysOn(); len(keys) > 1 {
		return p.fetchPerKey(ctx, keys)
	}
	l, err := p.fetchOne(ctx)
	if err != nil && p.IsOpenCode() && p.Key != "" {
		// OpenCode's lists are public: the vendor answers its /models
		// without a key, so a list the key is refused is asked again
		// bare, and the picker says what OpenCode serves, not what
		// models.dev remembers of it (#4900)
		bare := p
		bare.Key = ""
		if b, berr := bare.fetchOne(ctx); berr == nil {
			l, err = b, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return catalog.Chat(l.models), catalog.SaveLiveSides(p.ID, l.base, l.models, l.sides)
}

// List asks the vendor which models it serves, as Fetch does, and keeps
// nothing: a provider still being added (#578, the add form's Fetch models)
// is shown its vendor's list to pick from before it is saved.
func (p Provider) List(ctx context.Context) ([]catalog.Model, error) {
	ms, err := p.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	return catalog.Chat(ms), nil
}

// ListAll is List with the models served on an API of their own kept:
// embedding and rerank models, tagged Serves.
func (p Provider) ListAll(ctx context.Context) ([]catalog.Model, error) {
	if p.ListsOff() {
		return nil, ErrListOff
	}
	ctx = p.ownRequests(p.Via(ctx), probelog.KindList)
	if pr := Preset(p.Preset); pr != nil && pr.NoList && strings.TrimSpace(p.ModelsURL) == "" && !p.listRegion(pr) {
		// with its embedding and rerank models, marked so (Voyage AI's)
		return append(p.planModels(nil), p.PlanRetrieval("")...), nil
	}
	if p.IsCline() && strings.TrimSpace(p.ModelsURL) == "" {
		if ms, _, err := p.clineFeed(ctx); err == nil {
			return ms, nil
		}
	}
	if p.IsKilo() && strings.TrimSpace(p.ModelsURL) == "" {
		ms, _, err := p.kiloModels(ctx)
		if err != nil {
			return nil, err
		}
		return ms, nil
	}
	l, err := p.fetchOne(ctx)
	if err != nil {
		return nil, err
	}
	return l.models, nil
}

// ListAsks says List asks a vendor over the network, with p's own key,
// what p serves: a key's provider, not a subscription's account, a
// plugin's or a decision API, nor a preset with no list to ask, whose List
// answers the preset's models without asking anyone. The gateway asks it
// of a key resting after an outage, to tell whether it is back
// (gateway/rest_probe.go).
func (p Provider) ListAsks() bool {
	if p.Account != nil || p.DecideOnly() || p.ListsOff() {
		return false
	}
	pr := Preset(p.Preset)
	return pr == nil || !pr.NoList || strings.TrimSpace(p.ModelsURL) != "" || p.listRegion(pr)
}

package plugin

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// listScope is what a listing asks of the plugins. Its zero value asks
// every plugin's providers; with some set, only those of the plugins in
// specs, and the providers in with whichever plugin serves them now: a
// plugin installed, updated, removed or switched has its own providers
// listed again, and every other's keeps the list it told. Every such
// change asked every vendor, Antigravity's too. ask are the providers
// that act only when asked (ListingAskedOnly) to ask anyway: one just
// signed in to.
type listScope struct {
	some  bool
	specs map[string]bool
	with  map[string]bool
	ask   map[string]bool
}

// widen adds an invalidation's scope to s: specs nil is every plugin.
func (s *listScope) widen(specs, with, ask []string) {
	if specs == nil {
		s.some, s.specs, s.with = false, nil, nil
	} else if s.some {
		s.specs = addTo(s.specs, specs)
		s.with = addTo(s.with, with)
	}
	s.ask = addTo(s.ask, ask)
}

// addTo is m with each of add set, made when nil and add isn't empty.
func addTo(m map[string]bool, add []string) map[string]bool {
	for _, k := range add {
		if m == nil {
			m = map[string]bool{}
		}
		m[k] = true
	}
	return m
}

// clone is s with maps of its own, for a listing to read outside provMu.
func (s listScope) clone() listScope {
	s.specs, s.with, s.ask = maps.Clone(s.specs), maps.Clone(s.with), maps.Clone(s.ask)
	return s
}

// listed is s once a listing that asked it is kept: nothing waiting.
func (s *listScope) listed() { *s = listScope{some: true} }

// What the host tells (a plugin saving a sign-in) starts listings again
// at this pace at most: the first relistFree of a streak at once, then
// relistStep, doubled each time, up to relistMost. A listing that begins
// within relistGap of the last one's end is in its streak. Each listing
// asks every plugin its models, and a plugin's models hook may download
// its vendor's whole catalog: a host telling of a save as each listing
// ran had every plugin listed again at once, without end (JackChen on
// Discord: 5 GB in minutes).
var (
	relistGap  = 10 * time.Second
	relistFree = 2
	relistStep = time.Second
	relistMost = 10 * time.Minute
)

// relistWait is how long the listing about to begin waits, under
// provMu: none for magpie's own invalidation, else its place in the
// streak of listings the host's events began.
func relistWait() time.Duration {
	if provOwn {
		provOwn, provStreak = false, 0
		return 0
	}
	if !provEnd.IsZero() && time.Since(provEnd) < relistGap {
		provStreak++
	} else {
		provStreak = 0
	}
	if provStreak < relistFree {
		return 0
	}
	d := relistStep
	for i := relistFree; i < provStreak && d < relistMost; i++ {
		d *= 2
	}
	return min(d, relistMost)
}

func forgetProviders() { forgetProvidersBy(false) }

// forgetProvidersBy has the plugins listed again. One magpie made
// stops a listing under way and is listed at once; one the host told
// lets the listing under way end, and the next waits its turn
// (relistWait): a save a plugin made as it was being listed stopped that
// listing and began the next, which saved again.
func forgetProvidersBy(host bool) { forgetListing(host, nil) }

// forgetListing is forgetProvidersBy for the plugins in specs alone (nil
// every plugin), and the providers they served last, which another
// plugin may serve now (Prefer); asking the providers in ask too though
// they act only when asked (listScope).
func forgetListing(host bool, specs []string, ask ...string) {
	var with []string
	if specs != nil {
		provMu.Lock()
		last := provCache
		provMu.Unlock()
		if last == nil {
			last = savedProviders()
		}
		for _, p := range last {
			if slices.Contains(specs, p.Spec) {
				with = append(with, p.ID)
			}
		}
	}
	provMu.Lock()
	provScope.widen(specs, with, ask)
	provGood = false
	provTried = false
	provEpoch++
	if !host {
		provOwn = true
		if provCancel != nil {
			provCancel()
		}
	}
	provMu.Unlock()
}

// Providers asks the plugins for their providers, starting the host if
// need be, and keeps the answer for Cached. A provider that acts only when
// asked (ListingAskedOnly) is asked nothing, unless it was signed in to
// since the last listing: the hourly listing is magpie's own.
func Providers(ctx context.Context) ([]Provider, error) { return ProvidersAsking(ctx) }

// ProvidersAsking is Providers asking the providers in ids too, though
// they act only when asked: the user's Fetch models or Refresh of one. On
// a ctx of the user's refresh (UserRefresh), the models hooks of the
// providers in ids are told refresh: true, and are asked though switched
// off in magpie (ListingOff): the user's own Fetch models of one kept the
// list it told last, an account signed out since included, and said "0
// models · same as last time" (plugins#2199).
func ProvidersAsking(ctx context.Context, ids ...string) ([]Provider, error) {
	provMu.Lock()
	epoch, scope := provEpoch, listScope{}
	scope.widen(nil, nil, append(slices.Collect(maps.Keys(provScope.ask)), ids...))
	provMu.Unlock()
	args := listingArgs(scope)
	if userRefresh(ctx) && len(ids) > 0 {
		args["refresh"] = slices.Compact(slices.Sorted(slices.Values(ids)))
		if off, _ := args["off"].([]string); len(off) > 0 {
			off = slices.DeleteFunc(slices.Clone(off), func(id string) bool { return slices.Contains(ids, id) })
			if len(off) > 0 {
				args["off"] = off
			} else {
				delete(args, "off")
			}
		}
	}
	var ps []Provider
	if err := Call(ctx, "providers", args, &ps); err != nil {
		return nil, err
	}
	ps = commitProviders(ps, nil)
	provMu.Lock()
	if provEpoch == epoch {
		provScope.listed()
	}
	provMu.Unlock()
	return ps, nil
}

// refreshKey marks a context as the user's own refresh (UserRefresh).
type refreshKey struct{}

// UserRefresh is ctx marked as the user's own refresh of model lists:
// the editor's Fetch models, `magpie provider refresh <id>`, and the
// Refresh of every list (provider.RefreshLists: /api/sync, `magpie
// sync`). A plugin that keeps its list and asks its vendor again only
// when told (Antigravity's agy-cli, agy-tui and antigravity) is told
// refresh: true through it; a listing magpie begins itself (a start's,
// the hourly one, a new provider's first) never tells it, or the idle
// traffic Google bans for would be back.
func UserRefresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, refreshKey{}, true)
}

// userRefresh is whether ctx is the user's own refresh (UserRefresh).
func userRefresh(ctx context.Context) bool {
	v, _ := ctx.Value(refreshKey{}).(bool)
	return v
}

// refreshDeadline bounds one providers RPC after host initialization: a plugin host
// that stays alive but never answers the providers call must not leave
// the refresh (and Refreshed, and Settle) waiting for ever.
var refreshDeadline = 30 * time.Second

// refreshTries is how many times one background refresh asks before it
// gives up until the next invalidation; refreshBackoff is how long it waits
// before the second ask, doubled for each one after.
var (
	refreshTries   = 3
	refreshBackoff = 250 * time.Millisecond
)

// refreshProviders is one bounded ask of the plugins for their providers,
// kept for Cached when it was answered while the invalidation it began
// under still stood. Tests replace it to stall or fail an ask without Bun.
var refreshProviders = func(ctx context.Context, epoch uint64) error {
	provMu.Lock()
	scope := provScope.clone()
	if provCache == nil {
		// no list kept here to keep the other plugins' from (as at a
		// start: the one on disk may be older): every plugin is asked
		scope.widen(nil, nil, nil)
	}
	provMu.Unlock()
	var ps []Provider
	if err := callWithTimeout(ctx, "providers", listingArgs(scope), &ps, refreshDeadline); err != nil {
		return err
	}
	if kept, before := keepProviders(ps, &epoch); before != nil {
		relisted(before, kept)
	}
	return nil
}

// refreshProvidersWithRetry asks the plugins for their providers with
// a deadline, retrying a failure with backoff a bounded number of times.
// A failure keeps the providers already kept, as it keeps the ones on
// disk; a newer invalidation during the refresh is not overwritten by it.
func refreshProvidersWithRetry(ctx context.Context, epoch uint64) {
	wait := refreshBackoff
	for try := 0; try < refreshTries; try++ {
		if try > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
			wait *= 2
		}
		err := refreshProviders(ctx, epoch)
		if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		// a failure keeps what is kept already, and is retried; one that
		// began before a newer invalidation stops here rather than going
		// on with answers for a state that is gone
		provMu.Lock()
		stale := provEpoch != epoch
		provMu.Unlock()
		if stale {
			return
		}
	}
}

// Keep the same admission across intervening changes, so Refreshed waits for
// the latest state too. Invalidation cancels only the old listing, not startup.
func refreshProvidersInBackground(ctx context.Context, epoch uint64) {
	defer refreshing.Done()
	for {
		provMu.Lock()
		wait := relistWait()
		provWaiting = wait > 0
		provMu.Unlock()
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				// magpie's own change (listed at once) or Settle: the
				// loop below goes on to it, or ends
			}
			provMu.Lock()
			provWaiting = false
			provMu.Unlock()
		}
		if ctx.Err() == nil && (Running() || HasBun()) {
			refreshProvidersWithRetry(ctx, epoch)
		}
		provMu.Lock()
		provEnd = time.Now()
		provCancel()
		if provEpoch != epoch && !provGood && !provTried && !provSettling {
			epoch = provEpoch
			ctx, provCancel = context.WithCancel(context.Background())
			provTried = true
			provMu.Unlock()
			continue
		}
		provBusy, provCancel = false, nil
		close(provDone)
		provMu.Unlock()
		return
	}
}

// WaitListed waits, up to ctx, for the plugins' answer to the latest
// change of them or their sign-ins: at once when what Cached keeps is
// that answer, else for the background listing Cached begins (or the one
// under way) to end. It asks nothing itself: the listing is the one
// every caller waiting shares, started at the pace relistWait keeps. A
// caller that asked the plugins directly instead (OnSignIn's handler,
// told of an account it couldn't find) began a listing of every plugin
// for each thing a host said, beside the paced one (#8064).
func WaitListed(ctx context.Context) {
	Cached()
	provMu.Lock()
	busy, done := provBusy, provDone
	provMu.Unlock()
	if !busy {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Relisting is whether the plugins are being listed again after a change
// of them or their sign-ins, and the answer isn't in: what Cached gives
// meanwhile is the list from before the change. A sign-in just made had
// its provider offer the models from before it, its defaults, until a
// page read again once the listing was in (#8562).
func Relisting() bool {
	provMu.Lock()
	defer provMu.Unlock()
	return provBusy && !provGood
}

// ProxyFor is the proxy choice (netproxy.With's) of the provider's
// account at key, or of the provider for key "": set by the providers
// magpie keeps, which know them.
var ProxyFor func(provider, key string) string

// ListingOff is the plugin providers (by the plugin's own id) switched off
// in magpie: set by the providers magpie keeps, which know them. A
// listing asks none of them their models (ChangQiu on Discord): Off means no request
// goes to the provider, and a models hook asks its vendor, renewing the
// sign-in first.
var ListingOff func() []string

// ListingAskedOnly is the plugin providers (by the plugin's own id) that
// act only when asked, set by the providers magpie keeps
// (provider.AskedOnly): Google banned an Antigravity account that had
// only been added in magpie (🙌DPRK🙌 on Discord), and a listing asks
// each account's models of the vendor, renewing its sign-in first. They
// are listed on a sign-in to them (the host's auth event) and when the
// user fetches their models (ProvidersAsking), never in a listing magpie
// begins itself: at start, every hour, after a plugin's update.
var ListingAskedOnly func() []string

// listingArgs is what a providers call is given: the proxies each list is
// asked through, and the providers not to ask, which keep the list they
// told last (keepListed): those switched off (ListingOff), those that act
// only when asked unless scope asks them, and with scope.some those of
// the plugins it doesn't name (only) but for the providers it does
// (with, ask).
func listingArgs(scope listScope) map[string]any {
	args := map[string]any{"proxies": listingProxies()}
	var off []string
	if ListingOff != nil {
		off = ListingOff()
	}
	if ListingAskedOnly != nil {
		for _, id := range ListingAskedOnly() {
			if !scope.ask[id] && !slices.Contains(off, id) {
				off = append(off, id)
			}
		}
	}
	if len(off) > 0 {
		args["off"] = off
	}
	if scope.some {
		only := slices.Sorted(maps.Keys(scope.specs))
		if only == nil {
			only = []string{} // none: null would ask every plugin
		}
		args["only"] = only
		if len(scope.with) > 0 {
			args["with"] = slices.Sorted(maps.Keys(scope.with))
		}
	}
	if len(scope.ask) > 0 {
		args["ask"] = slices.Sorted(maps.Keys(scope.ask))
	}
	return args
}

// listingProxies are the proxies each provider's model list is asked
// through, by provider and account key ("" the provider's own): a
// built-in's list is fetched through the account's proxy, so a plugin's
// is too.
func listingProxies() map[string]map[string]string {
	out := map[string]map[string]string{}
	if ProxyFor == nil {
		return out
	}
	for k := range authRaw() {
		id := ProviderOf(k)
		if out[id] == nil {
			out[id] = map[string]string{"": forHost(ProxyFor(id, ""))}
		}
		out[id][k] = forHost(ProxyFor(id, k))
	}
	return out
}

// refreshing is Cached's refreshes in the background.
var refreshing sync.WaitGroup

// ListInBackground sets whether Cached, finding the plugins not asked
// since this magpie started or since they changed, asks them in the
// background: true until it is set. The app, serve, web, tray and the TUI
// do; a command that does its work and ends (magpie version, magpie group
// <id>) reads what was listed last and asks nothing. Its ask started a
// second plugin host beside the running gateway's, which the command left
// running as it exited, its call to a browser-backed plugin's models still
// pending: that orphan opened the same Chrome profiles as the gateway's
// host, and Chrome refused them (#7146). It gives what was set before.
func ListInBackground(on bool) (was bool) { return !noBackgroundList.Swap(!on) }

var noBackgroundList atomic.Bool

// Refreshed waits for Cached's refreshes in the background to end, the
// host left running: for tests that watch the providers' list on disk.
func Refreshed() { refreshing.Wait() }

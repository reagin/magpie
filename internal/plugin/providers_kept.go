package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/settings"
)

func providersPath() string { return filepath.Join(settings.Dir(), "plugin-providers.json") }

// ListedAt is when the plugins last listed their providers and models, as
// a built-in's list is dated by when it was fetched.
func ListedAt() (time.Time, bool) {
	st, err := os.Stat(providersPath())
	if err != nil {
		return time.Time{}, false
	}
	return st.ModTime(), true
}

// listFailed is whether the plugins' last list said the provider's
// account at key fell back to its defaults or failed: a sign-in saved
// again may be what it lacked.
func listFailed(provider, key string) bool {
	provMu.Lock()
	defer provMu.Unlock()
	for _, p := range provCache {
		if p.ID != provider {
			continue
		}
		for _, a := range p.Accounts {
			if a.Key == key && (a.FellBack || a.ListError != "") {
				return true
			}
		}
		return p.FellBack || p.ListError != ""
	}
	return false
}

// commitProviders keeps ps for Cached and on disk, with a list a plugin
// fell back to replaced by the one it told last, and gives what was kept.
// epoch, when given, is the invalidation the read began under: a newer
// one that went by meanwhile stands, and ps is then only given back.
func commitProviders(ps []Provider, epoch *uint64) []Provider {
	ps, _ = keepProviders(ps, epoch)
	return ps
}

// keepProviders is commitProviders, and gives the list kept before too
// when the one kept now is another: nil when it is the same, nothing was
// kept before, or a newer invalidation stood.
func keepProviders(ps []Provider, epoch *uint64) (kept, before []Provider) {
	// Serialize publishers without blocking Cached on Windows rename retries.
	provWriteMu.Lock()
	defer provWriteMu.Unlock()
	provMu.Lock()
	if epoch != nil && provEpoch != *epoch {
		provMu.Unlock()
		return ps, nil
	}
	ps = keepListed(ps, provCache)
	ps = keepUnloaded(ps, provCache)
	was := provCache
	provCache, provGood, provTried = ps, true, true
	provKeptAt = time.Now()
	if epoch != nil {
		provScope.listed()
	}
	provMu.Unlock()
	b, err := json.Marshal(ps)
	if err == nil {
		if was == nil {
			// what an earlier run kept: a start that lists the same is no
			// change
			if kept, err := steady.ReadFile(providersPath()); err == nil {
				_ = json.Unmarshal(kept, &was)
			}
		}
		if writeWhole(providersPath(), b) == nil {
			if st, err := os.Stat(providersPath()); err == nil {
				provMu.Lock()
				provKeptAt = st.ModTime()
				provMu.Unlock()
			}
		}
	}
	if err != nil || !sameList(was, b) {
		listed()
		return ps, was
	}
	return ps, nil
}

// sameList reports whether the providers was and the list b marshals to
// say the same.
func sameList(was []Provider, b []byte) bool {
	if was == nil {
		return false
	}
	w, err := json.Marshal(was)
	return err == nil && bytes.Equal(w, b)
}

// keepListed is ps with a list a plugin fell back to replaced by the one
// it told last: a built-in whose fetch fails keeps the list it fetched
// last too, so a vendor's hiccup never shrinks the models to the plugin's
// short defaults.
func keepListed(ps, last []Provider) []Provider {
	if last == nil {
		if b, err := steady.ReadFile(providersPath()); err == nil {
			_ = json.Unmarshal(b, &last)
		}
	}
	was := map[string]Provider{}
	for _, p := range last {
		was[p.Spec+"\x00"+p.ID] = p
	}
	for i, p := range ps {
		l, ok := was[p.Spec+"\x00"+p.ID]
		if p.Quiet {
			ps[i].Quiet = false
			if ok {
				ps[i] = keepQuiet(ps[i], l)
				continue
			}
		}
		if !ok {
			continue
		}
		if p.FellBack && !l.FellBack && len(l.Models) > 0 {
			ps[i].Models, ps[i].FellBack, ps[i].ListError = l.Models, false, ""
			ps[i].ListKept = true
			// the first account's list is the provider's: it is kept with it
			if len(ps[i].Accounts) > 0 && ps[i].Accounts[0].Models == nil {
				ps[i].Accounts[0].FellBack, ps[i].Accounts[0].ListError = false, ""
			}
		}
		for j, a := range p.Accounts {
			if !a.FellBack {
				continue
			}
			for _, b := range l.Accounts {
				if b.Key == a.Key && !b.FellBack && len(b.Models) > 0 {
					ps[i].Accounts[j].Models, ps[i].Accounts[j].FellBack, ps[i].Accounts[j].ListError = b.Models, false, ""
					ps[i].Accounts[j].ListKept = true
				}
			}
		}
	}
	return ps
}

// keepQuiet is p, a row the listing asked nothing (Quiet), with the
// lists l told last: the provider's and each account's, as they were,
// fallen back or not. Only the provider's and a fallen-back account's
// were kept, and an account after the first, which a quiet row tells no
// list of its own, offered every model of the provider until it was asked
// again.
func keepQuiet(p, l Provider) Provider {
	p.Models, p.FellBack, p.ListError = l.Models, l.FellBack, l.ListError
	for j, a := range p.Accounts {
		for _, b := range l.Accounts {
			if b.Key == a.Key {
				p.Accounts[j].Models, p.Accounts[j].FellBack, p.Accounts[j].ListError = b.Models, b.FellBack, b.ListError
			}
		}
	}
	return p
}

// keepUnloaded is ps with the providers last known of an installed
// plugin that told none this time: one that failed to load (a broken
// update, its files gone, Bun refusing it) keeps its providers, their
// accounts and what moved onto them in sight, its requests failing with
// why, rather than going as if it were removed.
func keepUnloaded(ps, last []Provider) []Provider {
	if last == nil {
		if b, err := steady.ReadFile(providersPath()); err == nil {
			_ = json.Unmarshal(b, &last)
		}
	}
	told, ids := map[string]bool{}, map[string]bool{}
	for _, p := range ps {
		told[p.Spec], ids[p.ID] = true, true
	}
	installed := map[string]bool{}
	for _, e := range list().Plugins {
		installed[e.Spec] = true
	}
	for _, p := range last {
		// a provider another plugin serves now (two plugins sign in to
		// it, and the other was installed or picked for it) isn't kept as
		// this one's too: it would be listed twice under one id
		if installed[p.Spec] && !told[p.Spec] && !ids[p.ID] {
			ps = append(ps, p)
		}
	}
	return ps
}

// keepListedMeanwhile is what checkList keeps for Cached while the host,
// started again with the plugins as they are now, lists them: the list
// kept here, with what another magpie listed since it (listedElsewhere)
// over it. checkList forgot the list kept here and left Cached the file
// alone, so whenever the file was missing, unreadable or older than the
// list (a write Windows refused), a plugin's models left /v1/models, the
// agents' lists and the pickers until the listing was in, though a
// request to one was still answered (#7863: two of a plugin's models
// gone for minutes on Windows as plugins updated in the background). A
// plugin removed or switched off leaves at once all the same: Cached
// gives nothing of a plugin plugins.json doesn't have on, and the next
// listing keeps nothing of one not installed (keepUnloaded).
func keepListedMeanwhile() {
	// no listing is kept meanwhile, as it would be lost under this one
	provWriteMu.Lock()
	defer provWriteMu.Unlock()
	provMu.Lock()
	last, at := provCache, provKeptAt
	provMu.Unlock()
	if last == nil {
		return // nothing kept here: Cached reads the file
	}
	saved, mod, ok := listedElsewhere(at)
	if !ok {
		return
	}
	// a list the other magpie's plugin fell back to is the one told
	// here, and a plugin it had none of keeps what it listed here
	ps := keepUnloaded(keepListed(saved, last), last)
	provMu.Lock()
	provCache, provKeptAt = ps, mod
	provMu.Unlock()
}

// listedElsewhere is plugin-providers.json, and when it was written, when
// another magpie wrote it after at: false when it was written before (this
// magpie's own list, or an older one its write didn't replace), is missing
// or can't be read. What it gives is its own to change.
func listedElsewhere(at time.Time) ([]Provider, time.Time, bool) {
	st, err := os.Stat(providersPath())
	if err != nil || !st.ModTime().After(at) {
		return nil, time.Time{}, false
	}
	b, err := steady.ReadFile(providersPath())
	var ps []Provider
	if err != nil || json.Unmarshal(b, &ps) != nil || ps == nil {
		return nil, time.Time{}, false
	}
	return ps, st.ModTime(), true
}

// UseCached is for tests: Cached answers with ps, as though the plugins
// had just been asked, without Bun; nil forgets them.
func UseCached(ps []Provider) {
	provMu.Lock()
	provCache, provGood, provTried = ps, ps != nil, ps != nil
	provKeptAt = time.Now()
	// a refresh in flight began under what this replaces: what it read
	// must not go over it
	provEpoch++
	if provCancel != nil {
		provCancel()
	}
	provMu.Unlock()
	// as asked with the plugins as they are now
	seeList(ps != nil)
}

// Listed is every provider the plugins last listed, an off plugin's among
// them, as Cached keeps them, with no sign-in read: false when no listing
// is known (none kept, plugin-providers.json missing or unreadable), which
// is never "no providers".
func Listed() ([]Provider, bool) {
	provMu.Lock()
	ps := provCache
	provMu.Unlock()
	if ps != nil {
		return slices.Clone(ps), true
	}
	b, err := steady.ReadFile(providersPath())
	if err != nil || json.Unmarshal(b, &ps) != nil {
		return nil, false
	}
	return ps, true
}

// Told waits for the hooks told of a change or a sign-in (OnChange,
// OnSignIn) to end: for tests, so that a change one test made is not told
// in the next, nor written into its folder as it goes.
func Told() {
	telling.Lock()
	for telling.n > 0 {
		telling.Wait()
	}
	telling.Unlock()
}

// Answered is whether what Cached gives now is the plugins' own answer,
// rather than what was kept from before they were last asked. A page that
// would otherwise read "signs in to nothing" out of an empty list can say
// so only when this holds: an empty list before the answer arrives means
// "not asked yet", not "none" (#1112).
func Answered() bool {
	provMu.Lock()
	defer provMu.Unlock()
	return provGood
}

// Settle waits for Cached's refreshes to end, stops the host, waits for
// the hooks told of a change (Told) and forgets the plugins (UseCached
// nil): for tests, whose folders the host runs in go when they end, so
// the next test starts with nothing of this one's running or seen. Each
// ask is bounded and the retries are few, so this waits a bounded time
// even for a host that never answers.
//
// No refresh starts meanwhile: one a hook started after the last wait
// went on once Settle had returned, and its host started in the test's
// folder as it went, or in the next test's, while that one signed in
// (#2449).
func Settle() {
	// no change to the plugins waits to start a host (staleLater), and
	// the next test's path plugins are looked at whole until loaded
	staleStop()
	forgetFiles()
	provMu.Lock()
	provSettling = true
	// a listing waiting its turn (relistWait) is not waited for
	if provWaiting && provCancel != nil {
		provCancel()
	}
	provMu.Unlock()
	defer func() {
		provMu.Lock()
		provSettling = false
		provEnd, provStreak, provOwn = time.Time{}, 0, false
		provMu.Unlock()
	}()
	refreshing.Wait()
	Restart()
	// what the host said of a sign-in is written before the folder goes
	// (#1935); a hook that read the providers to know the account's
	// started a host again, which goes too
	Told()
	refreshing.Wait()
	Restart()
	// and no host goes on finishing its calls in a folder going away
	hostMu.Lock()
	hs := make([]*host, 0, len(retiring))
	for h := range retiring {
		hs = append(hs, h)
	}
	hostMu.Unlock()
	for _, h := range hs {
		h.stop()
	}
	// nor a sync the library started when a host noted its tools, which
	// writes agents' settings in the folder (#7611)
	toolsNoting.Wait()
	// nor is the restart, or a sign-in a host saved, told in the next test
	Told()
	// and the plugins go with the folder: the next test's, in a folder of
	// its own, are not taken for the plugins changed (checkList), nor
	// answered with these
	UseCached(nil)
	cancelCatalogSyncs()
	// nor a Bun download, which writes in the test's folder
	endBunFetches()
	SetEfficiencyMode(false)
}

// Cached is the plugins' providers as last asked, without starting the
// host: what is known of them when magpie has only just started. A
// provider's sign-in is read afresh from plugin-auth.json.
func Cached() []Provider {
	checkList()
	l := list() // one read of plugins.json for the whole call
	provMu.Lock()
	ps := provCache
	good := provGood
	provMu.Unlock()
	if ps == nil {
		ps = savedProviders()
	}
	if len(l.Plugins) == 0 {
		return nil
	}
	auth := readAuth()
	out := make([]Provider, 0, len(ps))
	on := map[string]bool{}
	for _, e := range l.Plugins {
		if !e.Off {
			on[e.Spec] = true
		}
	}
	for _, p := range ps {
		if !on[p.Spec] {
			continue
		}
		was := p.Accounts
		p.Accounts = accountsOf(auth, p.ID)
		for i, a := range p.Accounts {
			for _, w := range was {
				if w.Key == a.Key {
					p.Accounts[i].Models, p.Accounts[i].FellBack, p.Accounts[i].ListError = w.Models, w.FellBack, w.ListError
				}
			}
		}
		p.SignedIn = len(p.Accounts) > 0
		p.AuthType = ""
		if p.SignedIn {
			p.AuthType = p.Accounts[0].Type
			p.AccountID = p.Accounts[0].AccountID
		}
		out = append(out, p)
	}
	if !good && len(l.Plugins) > 0 {
		// refreshed in the background: a sign-in or the plugins changed.
		// Whether one is already in flight is read and set under one lock,
		// so two callers asking at once start one refresh, not two.
		provMu.Lock()
		start := !provBusy && !provGood && !provTried && !provSettling && !noBackgroundList.Load()
		var ctx context.Context
		if start {
			ctx, provCancel = context.WithCancel(context.Background())
			provBusy, provTried = true, true
			provDone = make(chan struct{})
			refreshing.Add(1)
		}
		epoch := provEpoch
		provMu.Unlock()
		if start {
			go refreshProvidersInBackground(ctx, epoch)
		}
	}
	return out
}

// savedProviders is plugin-providers.json, what the plugins last listed,
// parsed once for each version of the file: while the host hasn't
// listed them (just started, or it can't start, offline or a plugin that
// fails), every Cached read and decoded the whole file again, a few
// hundred KB for each look at a model of a plugin. What it gives is
// shared: the caller must not change it.
func savedProviders() []Provider {
	ps, _ := filememo.Read("plugin-providers", providersPath(), func(b []byte) ([]Provider, error) {
		var ps []Provider
		_ = json.Unmarshal(b, &ps) // what decodes is kept, as it always was
		return ps, nil
	})
	return ps
}

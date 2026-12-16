package plugin

import (
	"sync"

	"github.com/yetone/magpie/internal/platform/filememo"
)

// OnChange registers f to be told when a plugin sign-in or the plugins
// change (a sign-in saved or refreshed, a plugin added).
func OnChange(f func()) {
	onChangeMu.Lock()
	onChange = append(onChange, f)
	onChangeMu.Unlock()
}

// OnChangeNow registers f to be run at once when a plugin sign-in, the
// plugins or their listing change, before anything after it is answered:
// an "auth" event is read before the reply to the sign-in that saved it,
// so a look made once the sign-in returns doesn't get what was built
// before it (#2449). OnChange's are told in the background, where a busy
// machine may run them after that look. f must be quick: the host's
// replies wait for it.
func OnChangeNow(f func()) {
	onChangeMu.Lock()
	onChangeNow = append(onChangeNow, f)
	onChangeMu.Unlock()
}

var (
	onSignInMu sync.Mutex
	onSignIn   func(provider, account, said string)
)

// OnSignIn registers f to be told what a plugin said, outside an answer,
// its account's sign-in is: "expired", "kept" or "renewed" (a models
// hook's error saying it).
func OnSignIn(f func(provider, account, said string)) {
	onSignInMu.Lock()
	onSignIn = f
	onSignInMu.Unlock()
}

var (
	onUsageMu sync.Mutex
	onUsage   func(provider, account string, u OwnCall)
)

// OnUsage registers f to be told of each request a plugin reported it
// sent on its own (OwnCall): its provider id and the account key it was
// sent for. f is told in the background.
func OnUsage(f func(provider, account string, u OwnCall)) {
	onUsageMu.Lock()
	onUsage = f
	onUsageMu.Unlock()
}

var (
	onListedMu sync.Mutex
	onListed   []func()
)

// OnListed registers f to be told when the plugins have listed their
// providers and models anew and the list is another than the one kept
// before: a plugin signed in to lists its account's models only once the
// host has answered, after OnChange was told of the sign-in.
func OnListed(f func()) {
	onListedMu.Lock()
	onListed = append(onListed, f)
	onListedMu.Unlock()
}

var (
	onRelistedMu sync.Mutex
	onRelisted   []func(before, now []Provider)
)

// OnRelisted registers f to be told the providers kept before and those
// kept now each time the listing in the background, after a sign-in, a
// sign-out, a plugin's change or its options (Cached), keeps another
// list. f runs before that listing is done (Refreshed), so a model gone
// with a removed account has left the picks by then. A listing asked for
// (Providers: Fetch models, the hourly relist) is its caller's to compare.
func OnRelisted(f func(before, now []Provider)) {
	onRelistedMu.Lock()
	onRelisted = append(onRelisted, f)
	onRelistedMu.Unlock()
}

func relisted(before, now []Provider) {
	onRelistedMu.Lock()
	fs := append([]func(before, now []Provider){}, onRelisted...)
	onRelistedMu.Unlock()
	for _, f := range fs {
		f(before, now)
	}
}

func listed() {
	changedNow()
	onListedMu.Lock()
	fs := append([]func(){}, onListed...)
	onListedMu.Unlock()
	for _, f := range fs {
		tell(f)
	}
}

func changed() { changedBy(false) }

// changedBy is changed, told by the host (a sign-in a plugin or its
// sign-in saved) or by magpie itself: what the host tells starts a
// listing again only at the pace relistWait allows (forgetProvidersBy).
func changedBy(host bool) {
	forgetProvidersBy(host)
	tellChanged()
}

// savedAgain is told of the sign-in at account, of the plugin provider
// named, saved again by the host: a token renewed, a field the plugin
// keeps beside it. The sign-ins are read again and what is built on them
// follows (OnChange), but the plugins are not asked their lists again
// for it, unless that account's last list failed, when the sign-in just
// saved may be what it lacked. Every plugin was asked again for each
// such save, and a models hook that saves its sign-in as it is asked
// then had every plugin listed again at once, over and over: 5 GB of
// model lists and catalogs in minutes (JackChen on Discord).
func savedAgain(provider, account string) {
	if listFailed(provider, account) {
		forgetProvidersBy(true)
	}
	tellChanged()
}

// addedOrRemoved is changedBy(true) for the host's word that the account
// at key of the plugin provider named was signed in to or out of: one
// signed in to is asked its list (listScope.ask), though its provider
// acts only when asked (ListingAskedOnly). A sign-out asks the provider's
// other accounts nothing.
func addedOrRemoved(provider, account string) {
	var ask []string
	filememo.Look(AuthPath())
	if _, ok := authRaw()[account]; ok && provider != "" {
		ask = append(ask, provider)
	}
	forgetListing(true, nil, ask...)
	tellChanged()
}

func tellChanged() {
	changedNow()
	onChangeMu.Lock()
	fs := append([]func(){}, onChange...)
	onChangeMu.Unlock()
	for _, f := range fs {
		tell(f)
	}
}

func changedNow() {
	// the sign-ins are read again, even by a request holding the files it
	// read (filememo.Hold): a sign-in just saved is in what comes next
	filememo.Look(AuthPath())
	onChangeMu.Lock()
	fs := append([]func(){}, onChangeNow...)
	onChangeMu.Unlock()
	for _, f := range fs {
		f()
	}
}

// tell runs a hook in the background, counted in telling until it ends.
func tell(f func()) {
	telling.Lock()
	telling.n++
	telling.Unlock()
	go func() {
		defer func() {
			telling.Lock()
			if telling.n--; telling.n == 0 {
				telling.Broadcast()
			}
			telling.Unlock()
		}()
		f()
	}()
}

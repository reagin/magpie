package provider

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/probelog"
	"github.com/yetone/magpie/internal/plugin"
)

// newFetches is when each account with no list from its vendor yet was
// last asked for one by FetchNew.
var newFetches = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

// newFetchRetry is how long FetchNew leaves an account whose list it
// couldn't get before asking again. Short: until it has its list the
// account offers magpie's fallback (Kiro's Auto alone), and one try that
// failed — the first after an update, cut short by a page's 8 seconds, or
// made before the network was up — left it so for ten minutes, while only
// the Providers page asked again (#422: Auto alone until magpie was
// restarted by hand).
var newFetchRetry = time.Minute

// newFetchMost is how long, at most, a background ask (KeepNewListed's
// minute, the panel's FetchNewSoon, the Providers page's FetchNewBehind)
// leaves an account whose list keeps failing. Each failure in a row
// doubles newFetchRetry up to it: an account its vendor refuses for good
// (a Gemini CLI sign-in Google no longer serves) was asked every minute,
// 1,440 requests and log lines a day, each answered the same. A sign-in's
// wait, start-up and the terminal still ask after newFetchRetry, and a
// list that comes resets the count.
var newFetchMost = 30 * time.Minute

// newFailed counts each account's fetches by FetchNew that failed in a
// row, by its id; newFetches held.
var newFailed = map[string]int{}

// newFailWhy is each failing account's last reason, logged when it
// changes; newFetches held.
var newFailWhy = map[string]string{}

// newFetchWait is how long after a failed try an account is left before
// it is asked again: newFetchRetry, or for a background ask (patient)
// that doubled for each failure in a row before the last, up to
// newFetchMost.
func newFetchWait(id string, patient bool) time.Duration {
	n := newFailed[id]
	if !patient || n <= 1 {
		return newFetchRetry
	}
	d := newFetchRetry
	for i := 1; i < n && d < newFetchMost; i++ {
		d *= 2
	}
	return min(d, max(newFetchMost, newFetchRetry))
}

// fetchingNew is set while a FetchNew started in the background
// (FetchNewSoon, FetchNewBehind) picks the accounts due or runs; newSoonAt
// is when the last one started.
var (
	fetchingNew atomic.Bool
	newSoonAt   atomic.Int64
)

// newSoonEvery is how often FetchNewSoon starts at most.
var newSoonEvery = 15 * time.Second

// FetchNewSoon is FetchNew in the background, for a page that shouldn't
// wait on vendors (the panel, whose model picker otherwise kept an
// account's fallback list until the Providers page was opened). It does
// nothing while one runs or within newSoonEvery of the last.
func FetchNewSoon(timeout time.Duration) {
	now := time.Now().UnixNano()
	if now-newSoonAt.Load() < int64(newSoonEvery) || !fetchingNew.CompareAndSwap(false, true) {
		return
	}
	newSoonAt.Store(now)
	// the panel reads nothing first, and /api/state?last=1 answers at once
	// (#1519): even the accounts are listed behind it, told by fetchingNew
	// until FetchNew counts itself
	go func() {
		defer fetchingNew.Store(false)
		fetchNew(timeout, true)
	}()
}

// FetchNewBehind is FetchNew in the background, started at once unless one
// started so is still running: for the Providers page, which waited on it
// (#541: ten seconds and more of placeholders, an account at a time and
// behind start-up's own run). FetchingNew says when it is done.
func FetchNewBehind(timeout time.Duration) {
	if !fetchingNew.CompareAndSwap(false, true) {
		return
	}
	newSoonAt.Store(time.Now().UnixNano())
	fetchNewGo(timeout)
}

// fetchNewGo is FetchNew in the background, counted in newRunning before
// it returns when there is work, so a page reading FetchingNew straight
// after is told; with none nothing is started or counted. Which accounts
// are due is known at once unless a CLI is still asked who is signed in
// (cursor-agent, cliIdentities): then the fetch is counted and waits for
// it in its goroutine, as the page doesn't wait on a CLI (#541), and isn't
// told nothing is coming before that account's list does (#1789).
func fetchNewGo(timeout time.Duration) {
	run := func(fetch func()) {
		newRunning.Add(1)
		go func() {
			defer newRunning.Add(-1)
			defer fetchingNew.Store(false)
			fetch()
		}()
	}
	if !newFetches.TryLock() {
		// behind a FetchNew under way, which the page doesn't wait on
		run(func() { fetchNew(timeout, true) })
		return
	}
	behind := func() {
		run(func() {
			fetchNewHeld(context.Background(), timeout, true)
			newFetches.Unlock()
			if pluginListDue(sharedAll()) {
				waitPluginLists(context.Background(), timeout)
			}
		})
	}
	if identitiesUnsettled() {
		behind()
		return
	}
	ps := sharedAll()
	// one forgotten while they were listed (a sign-in just finished): its
	// account was left out, so it is asked behind the page
	if identitiesUnsettled() {
		behind()
		return
	}
	due, _ := newDueWaiting(ps, true)
	relist := pluginListDue(ps)
	if len(due) == 0 && !relist {
		newFetches.Unlock()
		fetchingNew.Store(false)
		return
	}
	run(func() {
		fetchDue(context.Background(), due, timeout)
		newFetches.Unlock()
		if relist {
			waitPluginLists(context.Background(), timeout)
		}
	})
}

// newRunning counts the FetchNew calls under way, those started in the
// background included.
var newRunning atomic.Int32

// FetchingNew reports whether a FetchNew is under way (start-up's, or one
// started behind a page): accounts' lists may be on their way still. One
// started behind a page counts from its start, while it still picks the
// accounts due: a page whose FetchNewBehind found it so returned at once,
// and was told none was on its way until the one picking counted itself.
func FetchingNew() bool { return newRunning.Load() > 0 || fetchingNew.Load() }

// FetchNew asks each signed-in account whose vendor list magpie hasn't
// fetched yet for it, each for at most timeout. Start-up does this for the
// accounts there then; an account signed in while magpie runs (in magpie or
// in the agent's own app) otherwise showed magpie's built-in list, fewer
// models than the vendor serves, until Refresh was clicked (#204). One that
// fails is asked again after newFetchRetry, not each time. It reports
// whether an account is left without its list (one that failed, or that
// failed less than newFetchRetry ago), for a caller with no page to ask
// again from (the terminal, magpie serve) to try once more later.
func FetchNew(timeout time.Duration) (missing bool) { return fetchNew(timeout, false) }

// fetchNew is FetchNew; patient for a page's background ask, which leaves
// an account that keeps failing longer (newFetchWait).
func fetchNew(timeout time.Duration, patient bool) (missing bool) {
	newRunning.Add(1)
	defer newRunning.Add(-1)
	newFetches.Lock()
	missing = fetchNewHeld(context.Background(), timeout, patient)
	newFetches.Unlock()
	// the plugins' listing, one every caller shares, is waited for
	// outside the lock: a page's read after a sign-in isn't held behind
	// start-up's wait, nor start-up's fetches behind the page's
	if pluginListDue(All()) && !waitPluginLists(context.Background(), timeout) {
		missing = true
	}
	return missing
}

// fetchNewHeld is FetchNew with newFetches held.
func fetchNewHeld(ctx context.Context, timeout time.Duration, patient bool) (missing bool) {
	// listing them asks a CLI who is signed in, if never asked: one that
	// hasn't answered yet is waited for, and they are listed again
	answered := identitiesAnswered()
	ps := sharedAll()
	// one answered since, while they were listed (its look gave up
	// waiting) or after: an account it says is signed in was left out
	if waited, unknown := awaitIdentities(ctx, timeout); unknown {
		missing = true
	} else if waited || answered != identitiesAnswered() {
		ps = sharedAll()
	}
	due, skipped := newDueWaiting(ps, patient)
	if fetchDue(ctx, due, timeout) {
		missing = true
	}
	// one waiting to be asked again, unless another's fetch listed it
	for _, f := range skipped {
		if _, ok := f.p.Listed(); !ok || f.decide {
			missing = true
		}
	}
	return missing
}

// pluginListDue is whether a plugin's account offers the models listed
// before the plugins or their sign-ins last changed: a sign-in just made
// is listed with its vendor's models only once the plugins answer again,
// and its provider offered the plugin's defaults until then (#8562).
// plugin-providers.json being there (Listed) says nothing of it.
func pluginListDue(ps []Provider) bool {
	if plugin.Answered() {
		return false
	}
	for _, p := range ps {
		if p.IsPlugin() && !p.Off {
			return true
		}
	}
	return false
}

// waitPluginLists waits, up to timeout, for the plugins' listing under
// way (or the one it begins), the one every caller shares, and says
// whether the list kept is their answer now.
func waitPluginLists(ctx context.Context, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	plugin.WaitListed(ctx)
	return plugin.Answered()
}

// PluginListsComing is whether a plugin's account offers the models
// listed before its sign-in or the plugins changed, while the plugins are
// asked again: a page reads again until they are in (#8562).
func PluginListsComing() bool {
	// first: All may ask Cached, which begins the listing when none is
	// under way
	return pluginListDue(sharedAll()) && plugin.Relisting()
}

// newFetch is a provider FetchNew asks for its list, and whether for its
// decision models.
type newFetch struct {
	p      Provider
	decide bool
}

// newDue is those of ps FetchNew asks for their lists now, and those
// skipped as they failed less than newFetchRetry ago; newFetches held.
func newDue(ps []Provider) (due, skipped []newFetch) { return newDueWaiting(ps, false) }

// newDueWaiting is newDue, an account that failed left newFetchWait. ps
// may be sharedAll's, only read: a due one is fetched from a copy of its
// own (clone), and every other is passed over uncopied. All copied every
// provider, each model list, key and header, for the minute's look that
// fetches none (~1.3 MB a look on an idle magpie with its accounts).
func newDueWaiting(ps []Provider, patient bool) (due, skipped []newFetch) {
	for _, p := range ps {
		// a list of decision models fetched before magpie kept their
		// windows and input, or not fetched yet (ARNO on Discord)
		// one switched off isn't asked (leftAlone): a signed-in
		// agent's list asks its CLI or the vendor
		if p.Off {
			continue
		}
		decide := p.decideListDue()
		if !decide && (p.Account == nil || !p.Ready()) {
			continue
		}
		// a plugin's accounts were listed with the plugin's providers
		if _, ok := p.Listed(); ok && !decide {
			continue
		}
		// one that acts only when asked lists its models on its sign-in
		// and the user's Fetch, never on magpie's start (AskedOnly)
		if p.IsPlugin() && AskedOnly(p.PluginProvider()) && !decide {
			continue
		}
		if t, ok := newFetches.m[p.ID]; ok && time.Since(t) < newFetchWait(p.ID, patient) {
			skipped = append(skipped, newFetch{p, decide})
			continue
		}
		due = append(due, newFetch{p.clone(), decide})
	}
	return due, skipped
}

// fetchDue asks each of due for its list, each for at most timeout, and
// reports whether one failed; newFetches held.
func fetchDue(ctx context.Context, due []newFetch, timeout time.Duration) (failed bool) {
	for _, f := range due {
		if ctx.Err() != nil {
			return true
		}
		p := f.p
		// listed since by another's fetch, as a plugin's accounts are
		if _, ok := p.Listed(); ok && !f.decide {
			continue
		}
		newFetches.m[p.ID] = time.Now()
		fctx, cancel := context.WithTimeout(ctx, timeout)
		var err error
		if f.decide && p.Account == nil {
			_, err = p.fetchDecide(p.ownRequests(p.Via(fctx), probelog.KindList))
		} else {
			_, err = p.Fetch(fctx)
		}
		if err != nil {
			newFailed[p.ID]++
			// said once per change of reason, not on every try
			if newFailWhy[p.ID] != err.Error() {
				log.Println(p.ID + ": " + err.Error())
			}
			newFailWhy[p.ID] = err.Error()
			failed = true
		} else {
			delete(newFailed, p.ID)
			delete(newFailWhy, p.ID)
		}
		cancel()
	}
	return failed
}

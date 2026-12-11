package provider

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider/codex"
)

// The Codex app greys its Send for every model, magpie's too, while the
// ChatGPT account it is signed in to is used up (its composer's gate,
// XP in ChatGPT.app 26.1013's app-primary: authMethod "chatgpt" and
// rate_limit.allowed false). It reads authMethod from its app-server's
// account/read, which answers no account once magpie is Codex's provider
// (requires_openai_auth false), but it asks only as the app-server
// starts. So when magpie becomes Codex's provider for the used-up
// account (the agent package's AppOut), and again when it puts Codex
// back on the account after its reset, magpie ends the app's own
// app-server, the one it started with: the app starts another at once,
// reads account/read again, and sends (tried in ChatGPT.app 26.1013 on
// macOS; its window, threads and drafts stay). It does that on every
// system the app runs on, with nothing for the user to do, once no Codex
// turn is running: none through magpie, none open in Codex's sessions.
//
// The same holds for every change magpie makes to where Codex sends its
// requests: a Disconnect that takes openai_base_url out, a Connect that
// puts it in, failover, the gateway moved to another port. The app-server
// read config.toml as it started, and a Codex app left running kept
// sending to 127.0.0.1:3425 after Codex was disconnected (JiangLiuer222 on
// X), so each such change restarts it the same way.
//
// A change to the model list alone never does: the app takes an
// app-server's end as a crash and relaunches, and the list changes far
// more often than the route (an effort picked in the app, a provider
// renamed), which ended the app every few minutes (#4550). The app reads
// a new list at its next launch, or on the Agents row's Restart.
//
// The app-server is ended as a clean exit (proc.End): the app reads any
// other exit as a crash and shows it. A signed-in ChatGPT app can show its
// error page all the same; codex_app_crash.go reopens it then.

// codexAppGotNone is what codexAppStep does when no app-server started in
// place of the ones it ended: nothing when the app was quit meanwhile (it
// starts one as it opens), else reopen it. stuck says it runs with none
// and wasn't reopened: the user quits it and opens it again.
func codexAppGotNone(ctx context.Context) (stuck bool) {
	if open, known := codex.AppOpenNow(ctx); known && !open {
		return false
	}
	if codex.CodexAppReopen == nil {
		return true
	}
	if !codexRestartsApp() {
		// the user's app is never quit unasked (Michael25651150 on X):
		// the Agents row says to, and its Restart does it
		log.Printf("codex: the Codex app started no app-server in place of the one magpie ended; left for the user to reopen (Restart the Codex app is off)")
		return true
	}
	if err := codex.CodexAppReopen(ctx); err != nil {
		log.Printf("codex: the Codex app started no app-server in place of the one magpie ended; reopening it: %v", err)
		return true
	}
	log.Printf("codex: the Codex app started no app-server in place of the one magpie ended; reopened it")
	return false
}

// KeepCodexAppOnItsProvider runs codexAppStep every codex.AppEvery till
// ctx ends. busy says how many of Codex's requests are in flight through
// magpie and when the last ended.
//
// A Codex request this magpie didn't serve is one the magpie before it
// may still be serving: a magpie that hands the gateway over (an update)
// lets the requests in flight finish in the old one, and the new one saw
// none of them. Its start counts as a Codex request ended then, so a
// reply streaming from the old one isn't cut short by the new one's
// first look.
func KeepCodexAppOnItsProvider(ctx context.Context, busy func() (int, time.Time)) {
	started := time.Now()
	held := func() (int, time.Time) {
		n, last := busy()
		if last.Before(started) {
			last = started
		}
		return n, last
	}
	t := time.NewTicker(codex.AppEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			codexAppStep(ctx, now, held)
		}
	}
}

// codexAppStep notes the app-servers running as Codex's route changes
// (magpie becomes Codex's provider for the used-up account, or stops being
// it; Codex is connected or disconnected), and ends each of them once no
// Codex turn is running. Started with magpie on, the app may
// have opened before: its app-servers are ended too. It says which pids it
// ended.
func codexAppStep(ctx context.Context, now time.Time, busy func() (int, time.Time)) []int {
	codexAppCrashStep(ctx, now, busy)
	codexProjectsStep(ctx)
	if codex.CodexAppRoute == nil {
		return nil
	}
	route, out, known := codex.CodexAppRoute()
	if !known {
		return nil
	}
	home := codexHome()
	c := &codex.App
	c.Lock()
	switched := c.Switched
	wasOut := c.Seen && c.Out
	wasRoute := c.Route
	c.Unlock()
	// the takeover ended with Codex's config as it was, on a provider that
	// takes no ChatGPT account: the sign-in made Always magpie while magpie
	// served Codex (#6140). The app-servers the takeover started read no
	// account, as Always magpie has them, so nothing is restarted, and
	// nothing says the app is still on the takeover's (CodexAppBack)
	quietEnd := wasOut && !out && strings.TrimSuffix(wasRoute, codex.CodexRouteOut) == route && codex.NoAccountNow()
	// the takeover ending now: by the user's hand (CodexTakeoverOff), or
	// by the reset, which is magpie's own change
	offByHand := wasOut && !out && !quietEnd && codex.CodexTakeoverOff != nil && codex.CodexTakeoverOff()
	// an account switch is nothing to an app-server on a provider that
	// takes no ChatGPT account (CodexNoAccount): it is forgotten, and a
	// route change later restarts it all the same
	if switched && codex.NoAccountNow() {
		log.Printf("codex: Codex's account was switched while its provider takes no ChatGPT account; the Codex app's app-server is left running")
		c.Lock()
		c.Switched, c.Spent = false, false
		c.Unlock()
	}
	c.Lock()
	// at the first look only a used-up account's app-servers are ended:
	// what the others read before magpie started isn't known
	changed := !c.Seen && out || c.Seen && c.Route != route && !quietEnd || c.Switched
	if quietEnd && !c.Switched {
		log.Printf("codex: Codex's sign-in is now Always magpie while magpie served it; the Codex app's app-server is left running, on no ChatGPT account as before")
	}
	// magpie becoming Codex's provider for the used-up account: the
	// app-servers are on that account, and a turn left open on it when
	// quota ran out mid-turn would hold their restart, and the app's grey
	// Send, for up to codex.TurnWindow (xiaoq6285 on Discord)
	into := changed && out && (!c.Seen || !c.Out)
	// what the app works without: a switch among accounts with room,
	// magpie's own switch back or one the user made, and the takeover out
	// at the reset. The ChatGPT app shows the end of its app-server as an
	// error and relaunches (#4550), and on its new account shows that
	// account's projects, none for one that never had the app open (the
	// app keeps them per ChatGPT identity, codex_projects.go): "switching
	// the preferred account force-restarts the client, and the projects
	// are lost" (Michael25651150 on X, after 15acba534). So that waits for
	// the user to restart it unless they asked magpie to (RestartApp;
	// atom0964 on Discord: both of Codex's sign-in ticks off, and magpie
	// still restarted the app to switch accounts); the account rows say
	// the app is still on the account before (CodexAppStale), with a
	// Restart. A Connect or a Disconnect is the user's, and restarts it,
	// and so does the takeover turned off by hand (CodexTakeoverOff). So
	// does whatever leaves the app-server on a used-up account: the
	// takeover in, the first look on one and a switch off one. The app
	// greys Send for every model while that account's rate limit says not
	// allowed and reads the account only as its app-server starts
	// (8b0132b3d), so nothing magpie serves would reach it until a
	// restart; an app-server left on an account that runs out later is
	// restarted then (restartCodexAppLeftOnSpent).
	byHand := c.Seen && c.Route != route && c.Out == out || offByHand
	needed := into || c.Switched && c.Spent
	// left on the takeover: the app-servers it started while magpie was
	// Codex's provider, which show no account till they restart
	leftBack := false
	if changed && !byHand && !needed && !codexRestartsApp() {
		why := "magpie switched Codex's ChatGPT account back"
		if c.Switched && !c.Auto {
			why = "Codex's ChatGPT account was switched"
		}
		if !c.Switched {
			why = "magpie gave Codex back its ChatGPT account after the reset"
			leftBack = c.Out && !out
		}
		log.Printf("codex: %s; the Codex app's app-server is left running (Restart the Codex app to follow is off), and the app follows once it is restarted", why)
		c.Switched, c.Auto = false, false
		changed = false
	}
	if !changed {
		c.Seen, c.Route, c.Out = true, route, out
	}
	if changed {
		// whatever restarts them now ends the takeover's too
		c.Back = nil
	}
	c.Unlock()
	if leftBack {
		lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
		pids, err := codex.AppServersOn(lctx, home)
		cancel()
		if err == nil && len(pids) > 0 {
			c.Lock()
			c.Back, c.BackAt = map[int]bool{}, now
			for _, p := range pids {
				c.Back[p] = true
			}
			c.Unlock()
		}
	} else {
		codex.CheckCodexAppBack(ctx, now, home)
	}
	if !changed && !codex.AppDeskStep(ctx, now, out || wasOut, home) {
		return nil
	}
	if changed {
		lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
		pids, err := codex.AppServersOn(lctx, home)
		cancel()
		if err != nil {
			// unknown: the change is taken up again at the next look
			log.Printf("codex: listing the Codex app's app-servers: %v", err)
			return nil
		}
		c.Lock()
		switch {
		case c.Switched:
			c.Why = "Codex's ChatGPT account was switched"
		case into:
			c.Why = "Codex's account is used up, so magpie serves it"
		default:
			c.Why = "where Codex's config sends it changed"
		}
		// the first look on a used-up account: those started under the
		// takeover already read it (codex.ReadTakeover)
		var read map[int]bool
		first := into && !c.Seen && !c.Switched
		c.Unlock()
		if first {
			read = codex.ReadTakeover(home, pids)
		}
		c.Lock()
		c.Spent = c.Spent || into
		c.Seen, c.Route, c.Out, c.Switched, c.Auto = true, route, out, false, false
		c.ChangedAt = now
		c.Stale, c.Stuck = map[int]int{}, false
		for _, p := range pids {
			if !read[p] {
				c.Stale[p] = 0
			}
		}
		if len(read) > 0 {
			log.Printf("codex: the Codex app's app-server %v started under magpie's takeover and is left running", slices.Sorted(maps.Keys(read)))
		}
		c.Unlock()
	}
	c.Lock()
	n := len(c.Stale) + len(c.Ended)
	c.Unlock()
	if n == 0 {
		return nil
	}
	lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
	pids, err := codex.AppServersOn(lctx, home)
	cancel()
	if err != nil {
		return nil
	}
	running := map[int]bool{}
	for _, p := range pids {
		running[p] = true
	}
	c.Lock()
	for p := range c.Stale {
		if !running[p] {
			// gone: the one the app starts in its place reads the
			// provider afresh, once it starts (c.ended)
			delete(c.Stale, p)
		}
	}
	none := false
	if len(c.Ended) > 0 {
		// any other app-server running serves the app; one ended and
		// still running is waited for, and the wait counts from its end
		back, left := false, false
		for _, p := range pids {
			back = back || !c.Ended[p]
			left = left || c.Ended[p]
		}
		switch {
		case back:
			c.Ended = nil
		case left:
			c.BackBy = now.Add(codex.AppBackWait)
		case !now.Before(c.BackBy):
			c.Ended, none = nil, true
		}
	}
	n = len(c.Stale)
	endedAt := c.EndedAt
	c.Unlock()
	if none {
		// a Codex request through magpie since the end came from an
		// app-server magpie didn't list: the app has one, and is never
		// quit and opened under it
		if inFlight, last := busy(); inFlight > 0 || last.After(endedAt) {
			return nil
		}
		if codexAppGotNone(ctx) {
			c.Lock()
			c.Stuck = true
			c.Unlock()
		}
		return nil
	}
	if n == 0 {
		c.Lock()
		if len(c.Ended) == 0 {
			c.Spent = false
		}
		c.Unlock()
		return nil
	}
	inFlight, last := busy()
	if inFlight > 0 || now.Sub(last) < codex.AppIdle {
		return nil
	}
	c.Lock()
	stale := make([]int, 0, len(c.Stale))
	for p := range c.Stale {
		stale = append(stale, p)
	}
	spent, changedAt := c.Spent, c.ChangedAt
	c.Unlock()
	if codex.TurnRunning(home, now, codex.ServersSince(stale)) {
		// a turn Codex went on with through magpie after the change is
		// served, by a routing group's fallback or magpie's takeover, and
		// is not stuck however long a tool in it runs: only a turn that
		// sent nothing since is (Norethcy on X: the reply a group's
		// fallback served after the ChatGPT account ran out was cut short)
		goneOn := last.After(changedAt.Add(codex.AppIdle))
		if !spent || goneOn || now.Sub(last) < codex.TurnStuckAfter || !codex.SessionsQuiet(home, now, codex.TurnStuckAfter) {
			return nil
		}
		log.Printf("codex: a Codex turn left open on the used-up account has done nothing for %s; restarting the Codex app's app-server past it", codex.TurnStuckAfter)
	}
	if codex.CodexBeforeAppEnd != nil {
		codex.CodexBeforeAppEnd(home)
	}
	// a request Codex began while the turn was looked for, or the open
	// chats moved, is in flight now: the end waits for the next look
	if inFlight, again := busy(); inFlight > 0 || again.After(last) {
		return nil
	}
	var ended []int
	c.Lock()
	defer c.Unlock()
	for p, tries := range c.Stale {
		if tries >= codex.AppTries {
			c.Stuck = true
			continue
		}
		c.Stale[p] = tries + 1
		if err := codex.EndCodexAppServer(p); err != nil {
			log.Printf("codex: restarting the Codex app's app-server %d on its provider: %v", p, err)
			if errors.Is(err, proc.ErrDenied) {
				c.Stale[p], c.Stuck = codex.AppTries, true
			}
			continue
		}
		ended = append(ended, p)
		if c.Ended == nil {
			c.Ended = map[int]bool{}
		}
		c.Ended[p], c.BackBy, c.EndedAt = true, now.Add(codex.AppBackWait), now
	}
	if len(ended) > 0 {
		if c.Why == codex.AppDeskWhy {
			c.DeskEnded, c.DeskRead = now, c.DeskNext
		}
		log.Printf("codex: ended the Codex app's app-server %v for the app to start another: %s", ended, c.Why)
		codex.WatchCodexAppCrashLocked(now)
		c.CrashSpent = c.CrashSpent || spent
	}
	return ended
}

// RestartCodexAppWhenIdle ends the Codex app's own app-servers once, for a magpie
// that won't be running to watch them (magpie uninstall): the app starts
// a new one, which reads Codex's config as it is now. It waits up to wait
// for a running Codex turn to end, and cuts none short: left says an
// app-server was still on the old config when it gave up, or couldn't be
// ended, or that the app started none in its place and couldn't be
// reopened (codexAppGotNone), so the user quits and opens the app.
func RestartCodexAppWhenIdle(ctx context.Context, wait time.Duration) (ended int, left bool, err error) {
	home := codexHome()
	lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
	pids, err := codex.AppServersOn(lctx, home)
	cancel()
	if err != nil || len(pids) == 0 {
		return 0, false, err
	}
	until := time.Now().Add(wait)
	since := codex.ServersSince(pids)
	for codex.TurnRunning(home, time.Now(), since) {
		if time.Now().After(until) {
			return 0, true, nil
		}
		select {
		case <-ctx.Done():
			return 0, true, ctx.Err()
		case <-time.After(codex.AppEvery):
		}
	}
	var gone []int
	for _, p := range pids {
		if err := codex.EndCodexAppServer(p); err != nil {
			log.Printf("codex: restarting the Codex app's app-server %d: %v", p, err)
			left = true
			continue
		}
		gone = append(gone, p)
	}
	if len(gone) > 0 {
		went, back, err := codex.WaitAppBack(ctx, func(ctx context.Context) ([]int, error) {
			lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
			defer cancel()
			return codex.AppServersOn(lctx, home)
		}, gone)
		switch {
		case err != nil:
			return len(gone), true, err
		case !went:
			left = true
		case !back:
			left = left || codexAppGotNone(ctx)
		}
	}
	return len(gone), left, nil
}

// RestartSwitchedCodexApp is the Restart on Codex's accounts' "the Codex
// app is still signed in as" notice (nb5p_hQ on X): it restarts the app's
// own app-servers now, as codexAppStep does once no Codex turn runs, so
// the app reads the account Codex was switched to; the user said yes to
// cutting a running turn short. Each is ended as a clean exit, which the
// app answers by starting another (its window, threads and drafts stay;
// quitting the app and opening it again opened a new window, yoshi037070);
// it is never killed, as the app shows a kill as a crash. It waits until
// the ended ones are gone and a new one runs, and errs when either doesn't
// happen in time: a listing that fails is unknown, never success.
func RestartSwitchedCodexApp(ctx context.Context) error {
	home := codexHome()
	list := func() ([]int, error) {
		lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
		defer cancel()
		return codex.AppServersOn(lctx, home)
	}
	pids, err := list()
	if err != nil {
		return err
	}
	if len(pids) == 0 {
		codex.DismissCodexApp()
		return codex.ErrCodexAppGone
	}
	for _, p := range pids {
		if err := codex.EndCodexAppServer(p); err != nil {
			log.Printf("codex: restarting the Codex app's app-server %d for the account switched to: %v", p, err)
			return codex.ErrCodexAppNoEnd
		}
		codex.WatchCodexAppCrash(time.Now())
	}
	// waitFor lists the app-servers until ok holds of them, for at most limit
	waitFor := func(limit time.Duration, ok func([]int) bool) (bool, error) {
		end := time.Now().Add(limit)
		for {
			now, err := list()
			if err == nil && ok(now) {
				return true, nil
			}
			if time.Now().After(end) {
				return false, err
			}
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	gone, err := waitFor(codex.AppGoneWait, func(now []int) bool {
		return !slices.ContainsFunc(now, func(p int) bool { return slices.Contains(pids, p) })
	})
	if !gone {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		return codex.ErrCodexAppNoEnd
	}
	back, err := waitFor(codex.AppBackWait, func(now []int) bool { return len(now) > 0 })
	if !back {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		// the Windows app whose old app-server's stdout is held open
		// starts none till it is quit and opened again (codexAppGotNone)
		if open, known := codex.AppOpenNow(ctx); known && !open {
			return codex.ErrCodexAppGone
		}
		if codexAppGotNone(ctx) {
			return codex.ErrCodexAppNotBack
		}
	}
	codex.DismissCodexApp()
	codex.App.Lock()
	codex.App.Back = nil // the new one reads the account (CodexAppBack)
	codex.App.Unlock()
	return nil
}

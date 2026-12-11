package provider

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
)

// A signed-in ChatGPT app (26.1021 and on) can't always take the
// app-server magpie ended: the one it starts in its place answers its
// handshake, and then the app's own Hosted AppServerManager finds the
// account it had cached cleared with the old connection ("Hosted
// AppServerManager identity is not ready"), logs fatal_error_broadcasted
// and shows "ChatGPT hit a snag / Please try again" over the whole window
// till it is quit and opened again (ysm119 on Discord, #4550: sljdxde,
// wang9262, Indekkusu545). That is in the app, out of magpie's reach; the
// app-server's own exit is clean (code 0, which it counts expected).
//
// So for codex.AppCrashWait after magpie ends an app-server, its logs are
// read for that line (CodexAppCrashed, the agent package's: the app's own
// log folder, a line stamped after the end). When the app shows the page
// and no Codex turn has started since nor a request gone through magpie
// (the page has no composer: one that ran means it came back), magpie
// quits the app and opens it again, once (CodexAppRelaunch: ⌘Q's quit on
// macOS, never forced; the Agents row's Restart on Windows). After an end
// for a used-up account (crashSpent) that follows magpie's account switch
// itself, with nothing to turn on: the page is all the window shows, the
// switch is what the user asked magpie for, and only a quit and open
// clears it (RealZeroP27 on X: "只能通过手动重启 codex 解决"). After any
// other end it needs the user's "Restart the Codex app" (RestartApp):
// unasked, a quit of a working app read as magpie force-restarting it
// (Michael25651150 on X). Where it is off or can't be done, or the app
// didn't quit, the Agents row says to (snag, CodexAppSnagged) until the
// app-servers seen then are gone.

// codexAppCrashStep is codexAppStep's look at the app after an end: it
// reads the logs while a watch runs, reopens the app that shows the page,
// and forgets a snag once the app-servers running at it are gone.
func codexAppCrashStep(ctx context.Context, now time.Time, busy func() (int, time.Time)) {
	c := &codex.App
	c.Lock()
	since, by, snag, snagPids := c.CrashSince, c.CrashBy, c.Snag, slices.Clone(c.SnagPids)
	spentEnd := c.CrashSpent
	c.Unlock()
	home := codexHome()
	if snag {
		if open, known := codex.AppOpenNow(ctx); known && !open {
			codex.AppUnsnag()
			return
		}
		lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
		pids, err := codex.AppServersOn(lctx, home)
		cancel()
		// a listing that fails is unknown: the snag stays. With none
		// running at it, one that starts is the app's new start
		if err == nil && (len(snagPids) > 0 || len(pids) > 0) &&
			!slices.ContainsFunc(pids, func(p int) bool { return slices.Contains(snagPids, p) }) {
			codex.AppUnsnag()
		}
		if by.IsZero() {
			return
		}
	}
	if by.IsZero() || codex.CodexAppCrashed == nil {
		return
	}
	at, crashed, _ := codex.CodexAppCrashed(since)
	if !crashed {
		// a page not seen in the window, or logs that can't be read, end
		// the watch: an unread log never reopens the app
		if !now.Before(by) {
			c.Lock()
			if c.CrashBy.Equal(by) {
				c.CrashSince, c.CrashBy, c.CrashSpent = time.Time{}, time.Time{}, false
			}
			c.Unlock()
		}
		return
	}
	c.Lock()
	c.CrashSince, c.CrashBy, c.CrashSpent = time.Time{}, time.Time{}, false
	c.Unlock()
	// the page has no composer: a request or a turn since means the app
	// came back (its Try again) and is in use, never cut short
	if busy != nil {
		if n, last := busy(); n > 0 || last.After(at) {
			log.Printf("codex: the Codex app showed its error page after magpie restarted its app-server, and has sent since; left as it is")
			return
		}
	}
	if codex.TurnRunning(home, now, at) {
		log.Printf("codex: the Codex app showed its error page after magpie restarted its app-server, and a Codex turn runs since; left as it is")
		return
	}
	lctx, cancel := context.WithTimeout(ctx, codex.AppListWait)
	pids, _ := codex.AppServersOn(lctx, home)
	cancel()
	err := codex.ErrNoRelaunch
	switch {
	case !codexRestartsApp() && !spentEnd:
		// quitting the user's app and opening it again, unasked, takes
		// their window with it (Michael25651150 on X: "额度用尽时会强制重启
		// codex 客户端"); the Agents row says to, and its Try again or
		// Restart is theirs
		err = codex.ErrRelaunchOff
	case codex.CodexAppRelaunch != nil:
		err = codex.CodexAppRelaunch(ctx)
	}
	if err == nil {
		log.Printf("codex: the Codex app showed its error page after magpie restarted its app-server; quit it and opened it again")
		return
	}
	log.Printf("codex: the Codex app showed its error page after magpie restarted its app-server; reopening it: %v", err)
	c.Lock()
	c.Snag, c.SnagPids = true, pids
	c.Unlock()
}

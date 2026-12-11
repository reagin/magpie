package codex

import (
	"context"
	"errors"
	"time"
)

// CodexAppCrashed and CodexAppRelaunch are set by the agent package.
// CodexAppCrashed says whether the Codex app logged the page it shows
// when it can't go on (fatal_error_broadcasted) at or after since, and
// when; known false when its logs can't be read. CodexAppRelaunch quits
// the app and opens it again, erring where it can't.
var (
	CodexAppCrashed  func(since time.Time) (at time.Time, crashed, known bool)
	CodexAppRelaunch func(ctx context.Context) error
	// AppCrashWait is how long after an end the logs are read: the
	// app logs the page within seconds of the new app-server's start
	AppCrashWait = 60 * time.Second
)

// WatchCodexAppCrash starts reading the app's logs for the page, from
// now, or carries a watch already running on to now's window.
func WatchCodexAppCrash(now time.Time) {
	c := &App
	c.Lock()
	defer c.Unlock()
	WatchCodexAppCrashLocked(now)
}

func WatchCodexAppCrashLocked(now time.Time) {
	c := &App
	if c.CrashBy.IsZero() || c.CrashSince.After(now) {
		c.CrashSince = now
	}
	c.CrashBy = now.Add(AppCrashWait)
}

// CodexAppSnagged is whether the Codex app showed the page it shows when
// it can't go on after magpie restarted its app-server, and magpie
// couldn't reopen it: the user quits it and opens it again.
func CodexAppSnagged() bool {
	c := &App
	c.Lock()
	defer c.Unlock()
	return c.Snag
}

func AppUnsnag() {
	c := &App
	c.Lock()
	c.Snag, c.SnagPids = false, nil
	c.Unlock()
}

var (
	ErrNoRelaunch  = errors.New("magpie doesn't reopen the Codex app here")
	ErrRelaunchOff = errors.New("left to the user: Restart the Codex app when magpie switches its account is off")
)

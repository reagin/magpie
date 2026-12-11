package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/platform/proc"
)

// CodexAppRoute is set by the agent package: what in Codex's config the
// app-server reads as it starts and magpie writes (its provider and base
// URL: route, compared, never parsed), and whether magpie is Codex's
// provider for its used-up ChatGPT account (out, AppOut); known false
// when Codex's config can't be read. Nothing the Codex app writes itself
// (its model or effort pick) and not the model list is in route, or a
// pick would restart it.
var CodexAppRoute func() (route string, out, known bool)

// CodexRouteOut ends a CodexAppRoute route while out is true: the rest is
// Codex's config alone, so a takeover's end that left the config as it
// was is told apart (codexAppStep's quietEnd).
const CodexRouteOut = "out\n"

// CodexAppDesk is set by the agent package: when magpie named its model
// list for the Codex app in Codex's config (model_catalog_json beside the
// ChatGPT sign-in), zero while it names none or the time isn't known. The
// app-server reads model_catalog_json only as it starts and never again
// (codex-rs app-server model_catalog.rs reloads on an account change
// alone), and the app keeps one app-server for every window, so an app
// that started before the list was named shows Codex's own models alone
// until it is quit (not_4O4 on X, the Windows app: a new window and a new
// project on D: listed GPT alone). Unlike a new list, which changes with
// every pick and is left for the app's next launch (#4550), the list is
// named once, as Codex is connected or the list first becomes known: its
// app-servers from before are restarted for it once, as for a Connect.
var CodexAppDesk func() time.Time

// CodexAppDeskList is set by the agent package: the models magpie's list
// for the Codex app names now, "" while that isn't known. An app-server
// started on the list it names now is not ended for a later naming of the
// same list (plugins#1884).
var CodexAppDeskList func() string

// AppDeskGap is how long after magpie ended the Codex app's
// app-server for a list named (CodexAppDesk) another naming waits to end
// it again. A list that kept changing, as a provider's models went and
// came back, ended the app's app-server ten times in 24 minutes with the
// app idle (AlanWu-lab, plugins#1884); the app is ended at most once a
// gap for the namings magpie makes by itself now, and the list it is left
// on is the newest. The user's own changes don't wait (AppAskWindow).
var AppDeskGap = 30 * time.Minute

// AppAskWindow and AppDeskSettle: a list named within
// AppAskWindow after the user changed something in magpie (UserAsked)
// is theirs, and is not held for AppDeskGap: a provider added, or
// dragged to the top, in the window waited half an hour for the running
// app's picker after another change before it (ashh on Discord). It is
// taken up once it has stood AppDeskSettle, so the namings of one
// change, or of a few quick ones (a provider saved, then its models
// fetched), end the app once. Every naming after, of the user's or not,
// waits for the gap again, unless the user changes something again.
var (
	AppAskWindow  = 2 * time.Minute
	AppDeskSettle = 5 * time.Second
)

// AppAsked is when the user last changed something in magpie
// (UserAsked), in Unix nanoseconds; 0 for never.
var AppAsked atomic.Int64

// UserAsked notes that the user is changing something in magpie now (a
// write from magpie's window), as against magpie changing it by itself
// (a vendor's list fetched anew, an account refreshed): a list for the
// Codex app named for it reaches the app now (AppAskWindow).
func UserAsked() { AppAsked.Store(time.Now().UnixNano()) }

// LastAsked is when UserAsked was last called, zero for never.
func LastAsked() time.Time {
	if n := AppAsked.Load(); n > 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// AppDeskWhy is what the log line says of an end for a list named.
const AppDeskWhy = "magpie's model list was named for the Codex app after its app-server started"

// CodexBeforeAppEnd is set by the agent package: it is called with Codex's
// home just before the app's app-server is ended for a change of where
// Codex goes, to put the chats the app has open onto the provider Codex is
// on now. The app-server that starts in its place resumes them on their
// row's provider, and Codex refuses a chat of another one.
var CodexBeforeAppEnd func(home string)

// CodexNoAccount is set by the agent package: whether the provider Codex's
// config names takes no ChatGPT account at all (a [model_providers] table
// without requires_openai_auth = true, such as magpie's with the user's
// own requires_openai_auth = false; danzi002 on Discord). Such a provider
// sends its own key, and the app-server answers account/read with no
// account for it (codex-rs ModelProviderInfo::account_state and
// resolve_provider_auth), so which ChatGPT account auth.json holds is
// nothing the app-server, the Codex app or the daemon goes by: an account
// switch restarts none of them. false when it can't be told.
var CodexNoAccount func() bool

// CodexTakeoverOff is set by the agent package: whether the user has
// turned off magpie's takeover of Codex's used-up account (AppOutOff):
// its sign-in set to Always ChatGPT, as the takeover note's Keep on
// ChatGPT does, or Codex not connected. The takeover ending while it says
// so is the user's change, and the Codex app's app-server is restarted
// for it as for a Connect, Restart the Codex app to follow off too: the
// one the takeover started answers account/read with no account, so the
// app shows none of its ChatGPT projects or chats till it restarts, which
// the user who turned the takeover off to have them back can't tell
// (Herzz____ on X, the Windows app's project list empty). Asked only as
// the takeover ends; false while it isn't set.
var CodexTakeoverOff func() bool

// NoAccountNow is CodexNoAccount, false while it isn't set.
func NoAccountNow() bool {
	return CodexNoAccount != nil && CodexNoAccount()
}

// An app-server ended is not yet one started in its place. The app starts
// another only once it has read the end of the old one's stdout and seen
// it exit (its StdioConnection closes on both, ChatGPT.exe 26.1021's
// app.asar). On Windows every process the app-server started inherits
// that stdout (Rust's Command creates children with bInheritHandles), so
// an MCP server or tool command left running after it holds the pipe
// open: the app never sees it close, starts no other, and every send says
// "Codex app-server process is not available" until Codex is quit and
// opened again (蛋仔 on Discord, 10-30; reproduced on the Windows box
// with codex 0.164's app-server and an MCP server that outlived it: its
// stdout ended only when the MCP server did). So once the ones ended are
// gone, magpie waits AppBackWait for a new one; when none comes
// while the app still runs, it has the agent package reopen the app
// (CodexAppReopen), and says it is stuck when that can't be done.
//
// CodexAppOpen, set by the agent package, says whether the Codex desktop
// app runs here; known false when that can't be told. CodexAppReopen
// quits it and opens it again, erring where magpie doesn't (macOS, where
// a reopen opens a new window: the user does it).
var (
	CodexAppOpen   func(ctx context.Context) (open, known bool)
	CodexAppReopen func(ctx context.Context) error
	// AppBackWait is how long after the ended app-servers are gone a
	// new one has to start: the app starts one within ~1.5s of the old
	// one's end, hidden in the tray too (its own logs on the Windows box,
	// 10-27 to 10-29)
	AppBackWait = 30 * time.Second
)

// AppOpenNow is CodexAppOpen, unknown while it isn't set.
func AppOpenNow(ctx context.Context) (open, known bool) {
	if CodexAppOpen == nil {
		return false, false
	}
	return CodexAppOpen(ctx)
}

// AppEvery is how often KeepCodexAppOnItsProvider looks; AppIdle
// how long after Codex's last request through magpie a turn counts ended
// (a tool runs between two of a turn's requests); AppTries how often
// one app-server is ended before magpie says it can't.
var (
	AppEvery = 3 * time.Second
	AppIdle  = 10 * time.Second
	AppTries = 3
)

// TurnWindow is how long a session file written to last counts as a
// turn maybe still running when it has one started and not ended: a turn
// whose app-server died leaves one open for good.
const TurnWindow = 30 * time.Minute

// TurnStuckAfter is how long a turn left open on an app-server whose
// account was used up has to have written nothing to Codex's sessions,
// with no Codex request through magpie either, before it counts stuck and
// the app-server is restarted past it. Such a turn can't go on: its next
// request is refused on that account, and when quota ran out mid-turn
// the app sat on it and greyed every thread until restarted (蛋仔 on
// Discord). A tool still running in it loses only a reply that account
// would refuse.
var TurnStuckAfter = 2 * time.Minute

// codexTurnSlack is how much earlier than the app-servers' start a turn's
// timestamp may be and still count as theirs: the two clocks are read by
// different programs.
const codexTurnSlack = 2 * time.Second

// AppListWait bounds one listing of the app-servers and their homes:
// at a load of 200 a 10s bound ran out on the owner's Mac (the change was
// taken up at the next look, 9s later).
const AppListWait = 30 * time.Second

// AppServersOn are the pids of the Codex app's own app-servers that
// run on the Codex home home; vars for tests.
var (
	AppServersOn = func(ctx context.Context, home string) ([]int, error) {
		ps, err := ListProcesses(ctx)
		if err != nil {
			return nil, err
		}
		var out []int
		for _, p := range ps {
			if IsCodexAppOwnServer(p.Args) && AppHomeIs(ctx, p.PID, home) {
				out = append(out, p.PID)
			}
		}
		return out, nil
	}
	EndCodexAppServer = proc.End
	TurnRunning       = func(home string, now, since time.Time) bool { return TurnOpen(home, now, since) }
	SessionsQuiet     = func(home string, now time.Time, d time.Duration) bool { return SessionsQuietFor(home, now, d) }
	ServerStart       = proc.Started
	ConfigWritten     = func(home string) (time.Time, error) {
		fi, err := os.Stat(filepath.Join(home, "config.toml"))
		if err != nil {
			return time.Time{}, err
		}
		return fi.ModTime(), nil
	}
)

// ReadTakeover is the app-servers of pids that started after Codex's
// config.toml was last written: at magpie's first look on a used-up
// account, they read the takeover magpie is in as they started, and need
// no end. After magpie restarts (an update, a quit and open) mid-takeover,
// those are mostly the app-servers the previous magpie already restarted
// for it, and ending one again brought up the ChatGPT app's "hit a snag"
// page (#5550, bitssly on X a minute after a self-update; #6140). magpie
// writes config.toml only when its bytes change (edit.WriteAtomic), so a
// start that writes nothing new keeps its time. An app-server whose start
// or the config's time can't be read is not among them.
func ReadTakeover(home string, pids []int) map[int]bool {
	written, err := ConfigWritten(home)
	if err != nil || written.IsZero() {
		return nil
	}
	read := map[int]bool{}
	for _, p := range pids {
		if t, err := ServerStart(p); err == nil && t.After(written) {
			read[p] = true
		}
	}
	return read
}

// ServersSince is when the oldest of the app-servers pids started: a
// turn started before it can't be running in any of them. It is zero,
// "unknown", when one's start can't be read, and every open turn counts.
func ServersSince(pids []int) time.Time {
	var since time.Time
	for _, p := range pids {
		t, err := ServerStart(p)
		if err != nil || t.IsZero() {
			return time.Time{}
		}
		if since.IsZero() || t.Before(since) {
			since = t
		}
	}
	return since
}

// IsCodexAppOwnServer is whether a command line is the Codex app's own
// app-server, which it talks to over stdio: one another program starts
// from the app's bundled codex names where it listens (`app-server
// --listen stdio://`, Miyi Helper on macOS), and is that program's to end.
func IsCodexAppOwnServer(args string) bool {
	if !isCodexAppServer(args) {
		return false
	}
	_, rest := splitExe(args)
	for _, f := range strings.Fields(rest) {
		if f == "--listen" || strings.HasPrefix(f, "--listen=") {
			return false
		}
	}
	return true
}

// AppHomeIs is whether app-server pid runs on Codex home home: its
// CODEX_HOME, else its HOME's .codex. A system that doesn't tell
// (Windows) counts as yes: one Codex home is the rule there.
func AppHomeIs(ctx context.Context, pid int, home string) bool {
	env, err := proc.EnvOf(ctx, pid, "CODEX_HOME", "HOME")
	if errors.Is(err, proc.ErrNoEnv) {
		return true
	}
	if err != nil {
		return false
	}
	h := env["CODEX_HOME"]
	if h == "" && env["HOME"] != "" {
		h = filepath.Join(env["HOME"], ".codex")
	}
	return h != "" && sameDir(h, home)
}

// sameDir is whether a and b name one folder, through links too.
func sameDir(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// App is what KeepCodexAppOnItsProvider knows.
var App struct {
	sync.Mutex
	Seen  bool
	Route string
	// out: whether the route last seen was magpie as Codex's provider for
	// its used-up account (CodexAppRoute's out)
	Out bool
	// stale: the app-servers started before Codex's provider last changed,
	// each with how often it was ended
	Stale map[int]int
	// stuck: one of them outlived AppTries ends, or may not be ended
	Stuck bool
	// switched: Codex's ChatGPT account changed since the app-servers were
	// last listed (AppAccountSwitched)
	Switched bool
	// auto: every switch since then magpie made by itself
	// (SwitchWhenSpent), none the user made
	Auto bool
	// spent: the app-servers are on an account used up, so a turn they
	// left open can't be served by them any more: Codex was switched off
	// it (SwitchWhenSpent, or by hand off one known held, noteCodexSwitch),
	// or magpie became Codex's provider for it (out)
	Spent bool
	// desk: magpie's list named for the app as last handled (CodexAppDesk)
	Desk time.Time
	// deskEnded: when magpie last ended the app's app-servers for a list
	// named, and deskRead the models that list named (CodexAppDeskList),
	// read by the app-servers started since; deskNext the models of the
	// naming the app-servers in stale are to be ended for
	DeskEnded          time.Time
	DeskRead, DeskNext string
	// ended: the app-servers ended and no new one seen since, and by when
	// one has to start (AppBackWait after the last end)
	Ended  map[int]bool
	BackBy time.Time
	// endedAt: when the last of them was ended
	EndedAt time.Time
	// changedAt: when the app-servers in stale were last listed for a
	// change
	ChangedAt time.Time
	// why: what made the app-servers in stale stale, said in the log line
	// when they are ended, so a crash a user reports can be put down to
	// an account switch, a route change or a used-up account (#4550)
	Why string
	// back: the app-servers left running on magpie as Codex's provider
	// when magpie gave Codex back its ChatGPT account at the reset, with
	// Restart the Codex app to follow off (CodexAppBack), and when they
	// were last listed
	Back   map[int]bool
	BackAt time.Time
	// crashSince, crashBy: magpie last ended the app's app-server at
	// crashSince, and until crashBy its logs are read for the page the
	// app shows when it can't take another (codexAppCrashStep); snag:
	// the app showed that page and magpie couldn't reopen it, while the
	// app-servers in snagPids (those running then) run
	CrashSince, CrashBy time.Time
	// crashSpent: an end in that window was made for a used-up account
	// (spent), where the app was greyed already and what it shows after
	// is no working window to leave alone (codexAppCrashStep)
	CrashSpent bool
	Snag       bool
	SnagPids   []int
}

// AppBackEvery is how often the app-servers left on the takeover
// are listed again to see whether they went: a listing is a PowerShell
// run on Windows.
var AppBackEvery = 30 * time.Second

// CodexAppBack is whether the Codex app still runs on the app-server it
// started while magpie was Codex's provider for its used-up account, now
// that magpie gave Codex back its ChatGPT account and left the app
// running (Restart the Codex app to follow off, #4550). That app-server
// read account/read as it started, when Codex's provider took no ChatGPT
// account, so the app shows no account, no usage meter and none of its
// ChatGPT side until it restarts: the Agents row says so and offers the
// restart (練習^1.0beta by mail, 11-04: the panels loaded only after
// `magpie codex default` and a restart).
func CodexAppBack() bool {
	c := &App
	c.Lock()
	defer c.Unlock()
	return len(c.Back) > 0
}

// CheckCodexAppBack forgets the app-servers left on the takeover that are
// gone: the app started another, which reads the account afresh, or was
// quit. A listing that fails keeps what was known.
func CheckCodexAppBack(ctx context.Context, now time.Time, home string) {
	c := &App
	c.Lock()
	due := len(c.Back) > 0 && now.Sub(c.BackAt) >= AppBackEvery
	c.Unlock()
	if !due {
		return
	}
	lctx, cancel := context.WithTimeout(ctx, AppListWait)
	pids, err := AppServersOn(lctx, home)
	cancel()
	if err != nil {
		return
	}
	c.Lock()
	defer c.Unlock()
	c.BackAt = now
	for p := range c.Back {
		if !slices.Contains(pids, p) {
			delete(c.Back, p)
		}
	}
}

// CodexAppStuck is whether a Codex app is left on the provider it started
// with, which magpie couldn't restart: the user quits and opens it.
func CodexAppStuck() bool {
	c := &App
	c.Lock()
	defer c.Unlock()
	return c.Stuck
}

// AppAccountSwitched has the Codex app's own app-servers, left on the
// ChatGPT account Codex was switched away from (noteCodexSwitch), ended
// as a route change's are, once no Codex turn runs: the app starts
// another, which reads auth.json and the new account afresh, so the app
// shows that account's limits and sends on it with no quit and reopen
// (zhibukaixinyao on Discord: Windows has no Restart button). One
// switched away and back before then is restarted all the same, which
// costs the app nothing it shows.
//
// They are listed at codexAppStep's next look, as a route change's are:
// every one on Codex's home, by the test a route change uses, and listed
// again at the look after when the listing fails. The pid the switch
// itself saw was the first app-server-looking process in a five-second
// listing, which was another program's (Miyi Helper's `--listen stdio://`
// one, listed ahead of the app's on the owner's Mac) or none when ps was
// slow, and then nothing was ended and the app stayed grey on the used-up
// account till the user restarted it (danzi002 on Discord).
func AppAccountSwitched() { AppSwitched(false, false) }

// AppSpentSwitch is AppAccountSwitched for a switch off an
// account that was used up: a turn the app-server left open is restarted
// past too once it has gone quiet (TurnStuckAfter).
func AppSpentSwitch() { AppSwitched(true, false) }

// AppSwitched notes a switch of Codex's account: spent, off one used
// up; byMagpie, made by magpie itself (SwitchWhenSpent). magpie's switch
// back restarts the app only with RestartApp on; its switch off a spent
// account, and one the user made among them, restart it all the same.
func AppSwitched(spent, byMagpie bool) {
	c := &App
	c.Lock()
	defer c.Unlock()
	c.Auto = byMagpie && (!c.Switched || c.Auto)
	c.Switched, c.Spent = true, c.Spent || spent
}

// AppDeskStep notes the Codex app's app-servers that started before
// magpie last named its list for the app (CodexAppDesk) as stale, once for
// each naming, and says whether a step should go on to end them. Not
// around the takeover (takeover: magpie Codex's provider for the used-up
// account now or until this look), where the list is taken out and named
// again as it ends and the app is left on the takeover's app-server
// (c.back) as the reset leaves it (#4550): that naming is noted and
// nothing ended for it. A start that can't be read is not counted.
//
// Within AppDeskGap of an end for a naming, a new naming waits, and
// is taken up after; and app-servers that started since that end are
// left when the list names the models it named then: they read it
// (plugins#1884). One the user asked for since that end
// (AppAskWindow) doesn't wait for the gap, only to settle.
func AppDeskStep(ctx context.Context, now time.Time, takeover bool, home string) bool {
	if CodexAppDesk == nil {
		return true
	}
	at := CodexAppDesk()
	c := &App
	c.Lock()
	fresh := !at.IsZero() && !at.Equal(c.Desk)
	if fresh && (takeover || c.Back != nil) {
		c.Desk, fresh = at, false
	}
	held := fresh && !c.DeskEnded.IsZero() && now.Sub(c.DeskEnded) < AppDeskGap
	if held {
		// asked: the user changed something since that end, and the list
		// was named for it
		n := AppAsked.Load()
		if ask := time.Unix(0, n); n > 0 && ask.After(c.DeskEnded) && !at.Before(ask) && at.Sub(ask) < AppAskWindow {
			// one more of the same change's namings may follow: the
			// newest is taken up once it has stood a while
			held = now.Sub(at) < AppDeskSettle
		}
	}
	ended, read := c.DeskEnded, c.DeskRead
	c.Unlock()
	if !fresh || held {
		return true
	}
	list := ""
	if CodexAppDeskList != nil {
		list = CodexAppDeskList()
	}
	lctx, cancel := context.WithTimeout(ctx, AppListWait)
	pids, err := AppServersOn(lctx, home)
	cancel()
	if err != nil {
		// unknown: taken up again at the next look
		log.Printf("codex: listing the Codex app's app-servers: %v", err)
		return false
	}
	var before []int
	for _, p := range pids {
		t, err := ServerStart(p)
		if err != nil || t.IsZero() || !t.Before(at) {
			continue
		}
		// started after the last end for a naming, on the list named
		// then, which this naming names again
		if list != "" && list == read && !t.Before(ended) {
			continue
		}
		before = append(before, p)
	}
	c.Lock()
	defer c.Unlock()
	c.Desk = at
	if len(before) == 0 {
		return true
	}
	c.Why, c.DeskNext = AppDeskWhy, list
	if c.Stale == nil {
		c.Stale = map[int]int{}
	}
	for _, p := range before {
		if _, ok := c.Stale[p]; !ok {
			c.Stale[p] = 0
		}
	}
	return true
}

// TurnOpen is whether a Codex session under home has a turn started
// and not ended (task_started after its last task_complete or
// turn_aborted) in a file written to within TurnWindow of now: the
// app-server running it would cut it short. A turn started before since,
// when the app-servers about to be ended started, ran in an app-server
// gone since (force quit, crashed): a SIGKILLed one writes no
// turn_aborted, and opening that thread again in the app writes
// thread_settings_applied, so the file stays in the window as long as
// the user looks at it. Counting it kept a switched account from ever
// reaching the app (蛋仔 on Discord, 10-29 and 10-30: "点了会话再切换账号
// 就重启不了"). A zero since counts every open turn.
func TurnOpen(home string, now, since time.Time) bool {
	open := false
	_ = filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || open {
			if open {
				return fs.SkipAll
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := sessionFileInfo(path)
		if err != nil || now.Sub(info.ModTime()) > TurnWindow {
			return nil
		}
		open = sessionTurnOpen(path, since)
		return nil
	})
	return open
}

// SessionsQuietFor is whether no Codex session file under home was
// written in the last d. A sessions folder that can't be read counts as
// written: a turn cut short costs more than a restart a little later.
func SessionsQuietFor(home string, now time.Time, d time.Duration) bool {
	if quiet, ok := codexSessionsQuietListed(filepath.Join(home, "sessions"), now, d); ok {
		return quiet
	}
	quiet := true
	err := filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			return nil
		}
		info, err := sessionFileInfo(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if now.Sub(info.ModTime()) < d {
			quiet = false
			return fs.SkipAll
		}
		return nil
	})
	return quiet && err == nil
}

// codexSessionsQuietListed is SessionsQuietFor read with one listing
// a folder (dirent.Each) where the system has one, not a listing and an
// lstat() a file: Codex idle runs it on every look while Codex is idle,
// over every session file of the history, and each walk allocated a
// listing, a path and an lstat's answer a file. Nothing is made for a
// file now, only a path for each folder. ok is false where a folder can't
// be read so (no bulk listing, Windows, an error), and the caller walks
// the folder itself.
func codexSessionsQuietListed(dir string, now time.Time, d time.Duration) (quiet, ok bool) {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return true, true
	}
	quiet = true
	since := now.Add(-d).UnixNano()
	var in func(dir string) bool
	in = func(dir string) bool {
		var sub []string // folders, read after this one's listing is done
		if !dirent.Each(dir, func(name string, s dirent.Stat) bool {
			switch {
			case s.Mode == fs.ModeDir:
				sub = append(sub, filepath.Join(dir, name))
			case s.Mod > since && strings.HasSuffix(name, ".jsonl"):
				quiet = false
			}
			return quiet
		}) {
			return false
		}
		for _, f := range sub {
			if !quiet {
				break
			}
			if !in(f) {
				return false
			}
		}
		return true
	}
	if !in(dir) {
		return false, false
	}
	return quiet, true
}

// sessionFileInfo is the session file at path's own time and size, never
// the folder listing's (a fs.DirEntry's Info): Windows stamps a file in
// its folder only as it is closed, and Codex keeps a session's file open
// while the app-server runs it, so the listing has the time it was
// opened (os.ReadDir on the Windows box: a file held open and written
// to an hour after its stamp still listed the stamp, at its old size).
// A turn running in a thread opened more than TurnWindow before
// then counted as no turn, and its app-server was ended under it.
func sessionFileInfo(path string) (fs.FileInfo, error) { return os.Lstat(path) }

// SessionTurnTail is how much of a session file sessionTurnOpen reads at
// a time, from its end back.
const SessionTurnTail = 512 << 10

// sessionTurnMarks are the session lines that start and end a turn.
var (
	sessionTurnStarted = []byte(`"type":"task_started"`)
	sessionTurnEnds    = [][]byte{[]byte(`"type":"task_complete"`), []byte(`"type":"turn_aborted"`)}
)

// sessionTurnOpen is whether the session file at path ends inside a turn
// started at since or later. A file that can't be read, or a turn whose
// start can't be read, counts as open: a turn cut short costs more than
// an app greyed a few seconds more.
//
// The file is read back from its end until the last line that starts or
// ends a turn. Only its last 512 KB were read, and a turn that had
// written more since it started (a tool's long output, an image, a turn
// going on for an hour: the owner's run 22 MB) read as no turn at all,
// so the app's app-server was ended under it as soon as Codex had sent
// nothing through magpie for AppIdle, while a tool ran between two
// of its requests (Norethcy on X: the turn a routing group's fallback
// served after the ChatGPT account ran out was cut short).
func sessionTurnOpen(path string, since time.Time) bool {
	f, err := os.Open(path)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return true
	}
	// each read reaches into the next one's bytes by a mark's length less
	// one, so a mark across the two is found whole
	over := int64(len(sessionTurnEnds[0]))
	buf := make([]byte, min(info.Size(), SessionTurnTail+over))
	for end := info.Size(); end > 0; {
		from := max(end-SessionTurnTail, 0)
		b := buf[:min(end+over, info.Size())-from]
		if _, err := f.ReadAt(b, from); err != nil && !errors.Is(err, io.EOF) {
			return true
		}
		started := bytes.LastIndex(b, sessionTurnStarted)
		ended := -1
		for _, m := range sessionTurnEnds {
			ended = max(ended, bytes.LastIndex(b, m))
		}
		switch {
		case started < 0 && ended < 0:
			end = from
			continue
		case started <= ended:
			return false
		case since.IsZero():
			return true
		}
		at, ok := sessionTurnStartTime(f, from+int64(started))
		return !ok || !at.Before(since.Add(-codexTurnSlack))
	}
	return false
}

// sessionTurnStartTime is the time of the line holding a turn's start at
// offset off of f, read with the bytes around it: the line may begin
// before the bytes sessionTurnOpen found it in, or end after them.
func sessionTurnStartTime(f *os.File, off int64) (time.Time, bool) {
	const around = 16 << 10
	from := max(off-around, 0)
	b := make([]byte, off-from+around)
	n, err := f.ReadAt(b, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return time.Time{}, false
	}
	return sessionLineTime(b[:n], int(off-from))
}

// sessionLineTime is the "timestamp" of the session file line holding
// offset i of b, which Codex writes on every rollout line.
func sessionLineTime(b []byte, i int) (time.Time, bool) {
	line := b[bytes.LastIndexByte(b[:i], '\n')+1:]
	if j := bytes.IndexByte(line, '\n'); j >= 0 {
		line = line[:j]
	}
	var l struct {
		Timestamp time.Time `json:"timestamp"`
	}
	if json.Unmarshal(line, &l) != nil || l.Timestamp.IsZero() {
		return time.Time{}, false
	}
	return l.Timestamp, true
}

// AppGoneWait is how long RestartCodexApp waits for the app-servers
// it ended to be gone; a var for tests.
var AppGoneWait = 10 * time.Second

// RestartCodexApp restarts the app-server the Codex desktop app at bundle
// (/Applications/ChatGPT.app) runs for itself, as codexAppStep does: it is
// ended as a clean exit, and the app starts another, which reads Codex's
// config and model list afresh, while the app's window, threads and drafts
// stay as they are. The Agents row's Restart quit the app and opened it
// again, which opened a new window (yoshi037070 on Discord, 10-27). An
// app-server another program runs from the bundle (--listen) is left
// alone. It waits until the ones ended are gone and the app has started
// another (AppBackWait), and errs when none ran or none started.
func RestartCodexApp(ctx context.Context, bundle string) error {
	ps, err := ListProcesses(ctx)
	if err != nil {
		return err
	}
	in := strings.TrimSuffix(bundle, "/") + "/Contents/"
	var ended []int
	for _, p := range ps {
		if !strings.HasPrefix(strings.TrimSpace(p.Args), in) || !IsCodexAppOwnServer(p.Args) {
			continue
		}
		if err := EndCodexAppServer(p.PID); err != nil {
			return err
		}
		ended = append(ended, p.PID)
		WatchCodexAppCrash(time.Now())
	}
	if len(ended) == 0 {
		return errors.New("the Codex app's app-server isn't running")
	}
	gone, back, err := WaitAppBack(ctx, func(ctx context.Context) ([]int, error) {
		ps, err := ListProcesses(ctx)
		var pids []int
		for _, p := range ps {
			if strings.HasPrefix(strings.TrimSpace(p.Args), in) && IsCodexAppOwnServer(p.Args) {
				pids = append(pids, p.PID)
			}
		}
		return pids, err
	}, ended)
	switch {
	case err != nil:
		return err
	case !gone:
		return errors.New("the Codex app's app-server didn't end")
	case !back:
		return errors.New("the Codex app started no new app-server: quit it and open it again")
	}
	return nil
}

// AppPoll is how often codexAppBack lists the app-servers.
var AppPoll = 200 * time.Millisecond

// WaitAppBack waits for the app-servers ended to be gone, for
// AppGoneWait, and then for another of list's to run, for
// AppBackWait: gone and back say which came. A listing that fails
// is tried again.
func WaitAppBack(ctx context.Context, list func(context.Context) ([]int, error), ended []int) (gone, back bool, err error) {
	end := time.Now().Add(AppGoneWait)
	for {
		pids, err := list(ctx)
		if err == nil {
			left := slices.ContainsFunc(pids, func(p int) bool { return slices.Contains(ended, p) })
			if !gone && !left {
				gone, end = true, time.Now().Add(AppBackWait)
			}
			if slices.ContainsFunc(pids, func(p int) bool { return !slices.Contains(ended, p) }) && !left {
				return true, true, nil
			}
		}
		if time.Now().After(end) {
			return gone, false, nil
		}
		select {
		case <-ctx.Done():
			return gone, false, ctx.Err()
		case <-time.After(AppPoll):
		}
	}
}

// What RestartSwitchedCodexApp found when it couldn't restart the app's
// app-server; the agent package says each in the reader's language.
var (
	ErrCodexAppGone    = errors.New("the Codex app isn't running")
	ErrCodexAppNoEnd   = errors.New("the Codex app's app-server couldn't be ended")
	ErrCodexAppNotBack = errors.New("the Codex app didn't start another app-server")
)

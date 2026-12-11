package provider

// Codex's background app-server. Codex CLI (0.156 on) can keep one running
// for its sessions to attach to — `codex app-server --managed-daemon`,
// started by the CLI and left running — and it reads the ChatGPT sign-in
// once, when it starts. So when magpie switches the account Codex is signed
// in to, a Codex session opened after that still runs on the account before
// until the daemon is restarted. magpie doesn't restart it on its own:
// that ends the sessions running on it. It says so instead, and restarts it
// when asked (RestartCodexDaemon).
//
// The daemon is told apart by --managed-daemon: the app-servers other apps
// run for themselves (the ChatGPT app's own codex, an editor's) are started
// without it, and they are none of magpie's business.

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider/codex"
)

// codexHome is the Codex home magpie signs Codex in through.
func codexHome() string { return filepath.Dir(codexAuthPath()) }

// noteCodexSwitch remembers, when Codex's account changes from one to
// another, the app-server left running on the one before.
func noteCodexSwitch(from, to string) { noteCodexSwitchBy(from, to, false) }

// noteCodexSwitchBy is noteCodexSwitch, byMagpie saying magpie made the
// switch by itself (switchLoginBy).
func noteCodexSwitchBy(from, to string, byMagpie bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// the Codex app's app-servers are found and restarted on
	// KeepCodexAppOnItsProvider's own look, whatever this listing finds.
	// A switch by hand off an account known held is one off a used-up
	// account, as SwitchWhenSpent's is: a turn left open on it when quota
	// ran out mid-turn is restarted past once quiet (xiaoq6285 on Discord)
	codex.AppSwitched(codexHeldKnown(from), byMagpie)
	ps, err := codex.ListProcesses(ctx)
	known := err == nil
	codex.DaemonMu.Lock()
	defer codex.DaemonMu.Unlock()
	codex.DaemonChecked = time.Now()
	if !known {
		return
	}
	codex.NoteLeft(&codex.DaemonLeft, codex.FindCodexDaemon(ps, codexHome()), from, to)
	codex.NoteLeft(&codex.AppLeft, codex.FindCodexApp(ps), from, to)
}

// CodexDaemonStale answers the account Codex's app-server is still signed
// in to when Codex has been switched to another since it started, "" when
// it isn't running or is on the account Codex is.
func CodexDaemonStale() string {
	codex.DaemonMu.Lock()
	recheckLeft()
	was := codex.DaemonLeft.User
	codex.DaemonMu.Unlock()
	return codex.LeftOnAccount(was)
}

// CodexAppStale answers the account the Codex desktop app is still signed
// in to when Codex has been switched to another since the app opened, ""
// when it isn't open or is on the account Codex is. The app shows that
// account's limits, and once they are spent won't send in any thread,
// until it is quit and opened again.
func CodexAppStale() string {
	codex.DaemonMu.Lock()
	recheckLeft()
	was := codex.AppLeft.User
	codex.DaemonMu.Unlock()
	return codex.LeftOnAccount(was)
}

// recheckLeft forgets an app-server left on an account before that has
// restarted, or stopped, since: a new one reads the sign-in afresh. What
// was known stays when the processes can't be listed. codex.DaemonMu is
// held.
func recheckLeft() {
	if codex.DaemonLeft.Pid == 0 && codex.AppLeft.Pid == 0 || time.Since(codex.DaemonChecked) <= codex.DaemonRecheck {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	ps, err := codex.ListProcesses(ctx)
	cancel()
	codex.DaemonChecked = time.Now()
	if err != nil {
		return
	}
	if codex.FindCodexDaemon(ps, codexHome()) != codex.DaemonLeft.Pid {
		codex.DaemonLeft = codex.LeftDaemon{}
	}
	// one that went with none in its place left an app still on nothing
	// new while it runs (codexAppGotNone): the app read no sign-in
	// afresh, so it is still said
	if p := codex.FindCodexApp(ps); p != codex.AppLeft.Pid && (p != 0 || !codex.AppStillOpen()) {
		codex.AppLeft = codex.LeftDaemon{}
	}
}

// RestartCodexDaemon has Codex restart its app-server, which reads the
// sign-in again: `codex app-server daemon restart`, run with the codex CLI
// magpie finds and the Codex home it signs Codex in through. Codex 0.162's
// sessions attached to it reconnect to the new one, a turn running is let
// finish first (for up to a minute); an older Codex's are ended.
func RestartCodexDaemon(ctx context.Context) error {
	codex.Restarting.Lock()
	defer codex.Restarting.Unlock()
	if err := restartCodexDaemon(ctx, codexHome()); err != nil {
		return err
	}
	codex.DismissCodexDaemon()
	return nil
}

func restartCodexDaemon(ctx context.Context, home string) error {
	cmd, err := codex.DaemonCommand(ctx, home, "restart")
	if err != nil {
		return err
	}
	// run as its own responsible process: the daemon it leaves running
	// works in the folder of every codex attached to it, and macOS would
	// otherwise ask for ~/Desktop and the like in magpie's name
	// (reformed9448 on Discord)
	if out, err := proc.CombinedOutputOwn(ctx, cmd); err != nil {
		if msg := lastLine(out); msg != "" {
			return errors.New("codex app-server daemon restart: " + msg)
		}
		return errors.New("codex app-server daemon restart: " + err.Error())
	}
	return nil
}

// The daemon also builds Codex's model list once, as it starts, from
// config.toml and the catalog it names (codex-rs app-server's models
// manager): a codex session started after magpie wires Codex in, or takes
// it out, attaches to the daemon left running and shows the list from
// before — Codex's own models, or magpie's — until it restarts (luci on
// Discord, Codex 0.162). It runs per CODEX_HOME, not per terminal, and
// has no idle exit. Restarting it with no codex session attached ends
// nothing, so magpie does that itself (KeepCodexDaemonCurrent); with one
// attached, the Agents page offers it.

// KeepCodexDaemonCurrent restarts the managed app-server of the Codex home
// home when it started before changed (when magpie last changed what Codex
// reads at start) and no codex session is attached to it. One that can't
// be found or timed, or a restart already under way, is left as it is.
func KeepCodexDaemonCurrent(ctx context.Context, home string, changed time.Time) codex.CodexDaemonCheck {
	var c codex.CodexDaemonCheck
	if changed.IsZero() || !codex.PidFileBehind(home, changed) {
		return c
	}
	ps, err := codex.ListProcesses(ctx)
	if err != nil {
		return c
	}
	pid := codex.FindCodexDaemon(ps, home)
	if pid == 0 {
		return c
	}
	since, ok := codex.DaemonStarted(home, pid)
	// a second's slack: the pid file and the config are written by
	// different programs, whose clocks round differently
	if !ok || !since.Before(changed.Add(-time.Second)) {
		return c
	}
	c.Behind, c.Since, c.Attached = true, since, codex.Clients(ps, home)
	if c.Attached > 0 || !codex.Restarting.TryLock() {
		return c
	}
	defer codex.Restarting.Unlock()
	if c.Err = restartCodexDaemon(ctx, home); c.Err == nil {
		c.Restarted = true
	}
	return c
}

// CodexHome is the Codex home magpie wires and signs Codex in through.
func CodexHome() string { return codexHome() }

// StopIdleCodexDaemon stops Codex's app-server daemon for the Codex home
// magpie signs Codex in through, when it runs with no codex session on it,
// and says whether it did. An update of Codex by npm on Windows asks it
// first (agent.UpdateCLI): the daemon, which has no idle exit and which
// magpie restarts (KeepCodexDaemonCurrent), holds the package's codex.exe,
// which npm can't remove while it runs (EPERM), and the update stopped
// partway. The next codex started starts it again. One with sessions on it
// is left: they hold codex.exe too.
func StopIdleCodexDaemon(ctx context.Context) (bool, error) {
	home := codexHome()
	ps, err := codex.ListProcesses(ctx)
	if err != nil {
		return false, err
	}
	if codex.FindCodexDaemon(ps, home) == 0 || codex.Clients(ps, home) > 0 {
		return false, nil
	}
	codex.Restarting.Lock()
	defer codex.Restarting.Unlock()
	cmd, err := codex.DaemonCommand(ctx, home, "stop")
	if err != nil {
		return false, err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		if msg := lastLine(out); msg != "" {
			return false, errors.New("codex app-server daemon stop: " + msg)
		}
		return false, errors.New("codex app-server daemon stop: " + err.Error())
	}
	return true, nil
}

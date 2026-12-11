package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
)

// CodexDaemonRestart is the command that restarts Codex's app-server, for
// the user to run themselves.
const CodexDaemonRestart = "codex app-server daemon restart"

// ListProcesses lists the processes that may be Codex's; a var so tests
// can fake it.
var ListProcesses = func(ctx context.Context) ([]proc.Process, error) {
	return proc.List(ctx, "codex")
}

// SelfPID is magpie's own PID, which CodexPIDs leaves out. A var so
// tests stand in a PID no fake process list gives (#8810).
var SelfPID = os.Getpid

// ProcessCodexHome is the CODEX_HOME a process was started with, when it
// can be read (Linux, a process of the user's): "" is unset. A var so tests
// can fake it.
var ProcessCodexHome = func(pid int) (home string, ok bool) {
	if runtime.GOOS != "linux" {
		return "", false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return "", false
	}
	for _, kv := range bytes.Split(b, []byte{0}) {
		if v, found := bytes.CutPrefix(kv, []byte("CODEX_HOME=")); found {
			return string(v), true
		}
	}
	return "", true
}

// IsManagedDaemon reports whether a command line is Codex's managed
// app-server: `codex [-c k=v…] app-server --managed-daemon …`. Its helpers
// (`codex app-server daemon pid-update-loop`), other apps' app-servers and
// other programs given those words aren't.
func IsManagedDaemon(args string) bool {
	f := strings.Fields(args)
	i := slices.Index(f, "app-server")
	if i < 1 || !slices.ContainsFunc(f[:i], func(a string) bool {
		base := strings.ToLower(a[strings.LastIndexAny(a, `/\`)+1:])
		return base == "codex" || base == "codex.exe"
	}) {
		return false
	}
	return slices.ContainsFunc(f[i+1:], func(a string) bool {
		return a == "--managed-daemon" || strings.HasPrefix(a, "--managed-daemon=")
	})
}

// daemonPIDs are the ids Codex wrote down for the app-server it runs out of
// home: app-server-daemon/app-server.pid (daemon.pid before), a PidRecord
// ({"pid": …, …}) or a bare number.
func daemonPIDs(home string) []int {
	var ids []int
	for _, name := range []string{"app-server.pid", "daemon.pid"} {
		b, err := os.ReadFile(filepath.Join(home, "app-server-daemon", name))
		if err != nil {
			continue
		}
		if id, ok := ParsePIDFile(b); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func ParsePIDFile(b []byte) (int, bool) {
	b = bytes.TrimSpace(b)
	if id, err := strconv.Atoi(string(b)); err == nil && id > 0 {
		return id, true
	}
	var rec struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(b, &rec) == nil && rec.PID > 0 {
		return rec.PID, true
	}
	return 0, false
}

// FindCodexDaemon picks, among the running processes, Codex's managed
// app-server for home: 0 when none runs. One started for another
// CODEX_HOME is left out where that can be read; where it can't, the one
// home's pid file names is taken, else the first.
func FindCodexDaemon(ps []proc.Process, home string) int {
	var ids []int
	for _, p := range ps {
		if !IsManagedDaemon(p.Args) {
			continue
		}
		if h, ok := ProcessCodexHome(p.PID); ok && h != "" && filepath.Clean(h) != filepath.Clean(home) {
			continue
		}
		ids = append(ids, p.PID)
	}
	if len(ids) == 0 {
		return 0
	}
	for _, id := range daemonPIDs(home) {
		if slices.Contains(ids, id) {
			return id
		}
	}
	return ids[0]
}

// DaemonLeft is the app-server that was running when Codex's account
// last changed, and the account it was started on: it stays on that one
// until it restarts.
type LeftDaemon struct {
	Pid  int
	User string
}

var (
	DaemonMu      sync.Mutex
	DaemonLeft    LeftDaemon
	DaemonChecked time.Time
	// AppLeft is the Codex desktop app's own app-server (ChatGPT.app's
	// CodexCLI.app) that was running when Codex's account changed: it
	// keeps the account it started on until the app is quit and opened
	// again (codex-rs AuthManager reloads auth.json only for the same
	// account), so the app goes on reading that account's limits, and
	// stops sending in every thread once those are spent.
	AppLeft LeftDaemon
)

// DaemonRecheck is how long CodexDaemonStale trusts what it last saw.
const DaemonRecheck = 5 * time.Second

// NoteLeft updates what is known of the app-server pid, running as Codex's
// account changes from one to another.
func NoteLeft(left *LeftDaemon, pid int, from, to string) {
	switch {
	case pid == 0:
		*left = LeftDaemon{}
	case pid == left.Pid:
		// it is on the account it started with, whatever came between
		if strings.EqualFold(to, left.User) {
			*left = LeftDaemon{}
		}
	default:
		*left = LeftDaemon{pid, from}
	}
}

// LeftOnAccount is was, the account an app-server is left on, or "" when
// Codex's provider takes no ChatGPT account (CodexNoAccount): the
// app-server goes by none, so nothing is to be restarted for it.
func LeftOnAccount(was string) string {
	if was == "" || NoAccountNow() {
		return ""
	}
	return was
}

// AppStillOpen is whether the Codex desktop app is known to run
// (CodexAppOpen), for an app-server gone with none in its place.
func AppStillOpen() bool {
	if CodexAppOpen == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	open, known := CodexAppOpen(ctx)
	return open && known
}

// DismissCodexDaemon stops saying the app-server is on another account.
func DismissCodexDaemon() {
	DaemonMu.Lock()
	defer DaemonMu.Unlock()
	DaemonLeft = LeftDaemon{}
}

// DismissCodexApp stops saying the Codex app is on another account.
func DismissCodexApp() {
	DaemonMu.Lock()
	defer DaemonMu.Unlock()
	AppLeft = LeftDaemon{}
}

// FindCodexApp picks, among the running processes, the app-server the
// Codex desktop app runs for itself: 0 when it isn't open. On macOS that
// is ChatGPT.app's (or Codex.app's) bundled codex, `…/CodexCLI.app/
// Contents/MacOS/codex [-c k=v…] app-server --analytics-default-enabled …`;
// on Windows the Store app's (OpenAI.Codex, ChatGPT.exe), which copies its
// codex out of WindowsApps and runs it from %LOCALAPPDATA%:
// `C:\Users\…\AppData\Local\OpenAI\Codex\bin\<hash>\codex.exe -c … app-server
// --analytics-default-enabled …` (26.1021 on the Windows box); on Linux
// the official app's (the chatgpt deb, rpm or Arch package, 26.1027):
// `/usr/lib/chatgpt/resources/codex -c … app-server
// --analytics-default-enabled …`. Not the
// managed daemon, nor an app-server's helpers or proxy, nor an editor's
// codex.
func FindCodexApp(ps []proc.Process) int {
	for _, p := range ps {
		// not another program's, run from the app's codex with --listen
		if IsCodexAppOwnServer(p.Args) {
			return p.PID
		}
	}
	return 0
}

// isCodexAppServer is FindCodexApp's test of one command line.
func isCodexAppServer(args string) bool {
	if IsManagedDaemon(args) {
		return false
	}
	// the program's own path: ps leaves a path's spaces unquoted, so
	// "…/Codex Computer Use.app/Contents/MacOS/…" reads as one named Codex
	exe, rest := splitExe(args)
	if !strings.Contains(exe, ".app/Contents/") && !windowsCodexApp(exe) && !linuxCodexApp(exe) {
		return false
	}
	if base := strings.ToLower(exe[strings.LastIndexAny(exe, `/\`)+1:]); base != "codex" && base != "codex.exe" {
		return false
	}
	f := strings.Fields(rest)
	i := slices.Index(f, "app-server")
	return i >= 0 && (i+1 >= len(f) || strings.HasPrefix(f[i+1], "-"))
}

// windowsCodexApp is whether exe is the Windows Codex app's codex: the one
// it runs from %LOCALAPPDATA%\OpenAI\Codex\bin\<hash>\, or one in its
// package under WindowsApps.
func windowsCodexApp(exe string) bool {
	e := strings.ToLower(exe)
	return strings.Contains(e, `\appdata\local\openai\codex\bin\`) || strings.Contains(e, `\windowsapps\openai.`)
}

// linuxCodexApp is whether exe is the Linux Codex app's codex: the one in
// its resources, /usr/lib/chatgpt/resources/codex in OpenAI's packages
// (the deb's and the Arch package's, chatgpt 26.1027). Not a codex the
// user installed (npm's, a release's): those run from a folder of their
// own.
func linuxCodexApp(exe string) bool {
	return strings.HasPrefix(exe, "/") && strings.HasSuffix(exe, "/chatgpt/resources/codex")
}

// DaemonCommand is `codex app-server daemon <verb>`, with CODEX_HOME
// set to the home magpie switches, and nothing to read on stdin (Codex
// waits on a stdin left open).
func DaemonCommand(ctx context.Context, home, verb string) (*exec.Cmd, error) {
	exe := Executable()
	if exe == "" {
		return nil, errors.New("the codex CLI isn't installed, or magpie can't find it")
	}
	cmd := proc.CommandContext(ctx, exe, "app-server", "daemon", verb)
	env := slices.DeleteFunc(DaemonEnv(os.Environ()), func(kv string) bool { return strings.HasPrefix(kv, "CODEX_HOME=") })
	cmd.Env = append(env, "CODEX_HOME="+home)
	cmd.Stdin = nil // os/exec reads it from the null device
	return cmd, nil
}

// daemonProxyVars are the proxy variables Codex reads, as proc.ProxyVars
// names them for the login shell.
var daemonProxyVars = []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"}

// DaemonLoginEnv and DaemonLoginPath are the login shell's variables and
// PATH ("" for none); vars so tests can say.
var (
	DaemonLoginEnv  = proc.LoginEnv
	DaemonLoginPath = func() string { return strings.Join(proc.LoginPath(), string(os.PathListSeparator)) }
)

// DaemonEnv is env with the PATH and proxy variables a terminal opened
// now has, from the login shell: the daemon outlives the restart and
// serves every codex started after it, so it runs as one started from a
// terminal would. magpie opened from the desktop has neither: on Linux,
// with the proxy set in .zshrc, the daemon magpie restarted after a
// ChatGPT sign-in reached chatgpt.com directly, and every codex after it
// stopped at "account/read failed: workspace routing discovery timed out"
// until the daemon was restarted from a terminal (guotianci6 on X, Codex
// 0.164). The proxy variables are taken as a set: when the login shell
// names any, magpie's own are dropped, so a NO_PROXY only magpie has
// doesn't ride along; when it names none, env's stay.
func DaemonEnv(env []string) []string {
	if runtime.GOOS == "windows" {
		return env // a terminal's environment is the registry's, as magpie's is
	}
	var login []string
	for _, k := range daemonProxyVars {
		if v := DaemonLoginEnv(k); v != "" {
			login = append(login, k+"="+v)
		}
	}
	path := DaemonLoginPath()
	out := make([]string, 0, len(env)+len(login))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if (len(login) > 0 && slices.Contains(daemonProxyVars, k)) || (path != "" && k == "PATH") {
			continue
		}
		out = append(out, kv)
	}
	if path != "" {
		out = append(out, "PATH="+path)
	}
	return append(out, login...)
}

// A CodexDaemonCheck is what KeepCodexDaemonCurrent found and did.
type CodexDaemonCheck struct {
	// Behind: a daemon runs that started before what it reads changed
	Behind bool
	// Since is when that daemon started
	Since time.Time
	// Attached is how many codex sessions may be on it, which magpie
	// doesn't restart it under
	Attached int
	// Restarted: magpie restarted it, and new sessions get the new list
	Restarted bool
	Err       error
}

// Restarting keeps one restart of the daemon at a time.
var Restarting sync.Mutex

// PidFileBehind reports whether a pid file of home's was written before
// changed: only a daemon one names can be found behind (DaemonStarted), so
// with none the processes aren't listed at all. Listing them is a
// PowerShell run on Windows, which every look did every codexDaemonEvery
// for as long as magpie ran (#2341).
func PidFileBehind(home string, changed time.Time) bool {
	for _, pid := range daemonPIDs(home) {
		if since, ok := DaemonStarted(home, pid); ok && since.Before(changed.Add(-time.Second)) {
			return true
		}
	}
	return false
}

// DaemonStarted is when the daemon pid started: the time Codex wrote its
// pid file, which it does once, as the daemon comes up, on every OS. ok is
// false when no pid file of home's names pid.
func DaemonStarted(home string, pid int) (time.Time, bool) {
	for _, name := range []string{"app-server.pid", "daemon.pid"} {
		p := filepath.Join(home, "app-server-daemon", name)
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if id, ok := ParsePIDFile(b); !ok || id != pid {
			continue
		}
		if st, err := os.Stat(p); err == nil {
			return st.ModTime(), true
		}
	}
	return time.Time{}, false
}

// Clients counts the codex sessions that may be attached to home's
// daemon: codex run in a terminal (its TUI, exec, resume, an app-server
// proxy); not the daemon, its helpers and the commands that drive it, nor
// an app's or an editor's codex, which serve themselves. One started for
// another CODEX_HOME is left out where that can be read.
func Clients(ps []proc.Process, home string) int {
	n := 0
	for _, p := range ps {
		if !IsCodexClient(p.Args) {
			continue
		}
		if h, ok := ProcessCodexHome(p.PID); ok && h != "" && filepath.Clean(h) != filepath.Clean(home) {
			continue
		}
		n++
	}
	return n
}

// IsCodexClient reports whether a command line is a codex session that
// may attach to the daemon.
func IsCodexClient(args string) bool {
	exe, rest := splitExe(args)
	base := strings.ToLower(exe[strings.LastIndexAny(exe, `/\`)+1:])
	if base != "codex" && base != "codex.exe" {
		return false
	}
	// an app's (ChatGPT.app's CodexCLI.app) or an editor extension's; ps
	// leaves a path's spaces unquoted, so "…/Codex Computer Use.app/
	// Contents/MacOS/…" reads as a program named Codex: the whole line
	// is looked at
	if strings.Contains(args, ".app/Contents/") || strings.Contains(exe, "/extensions/") || strings.Contains(exe, `\extensions\`) {
		return false
	}
	f := strings.Fields(rest)
	if slices.Contains(f, "exec-server") || slices.Contains(f, "mcp-server") {
		return false
	}
	if i := slices.Index(f, "app-server"); i >= 0 {
		// the daemon, its helpers, `daemon restart` and other apps'
		// app-servers serve; a proxy is a client of the daemon
		return i+1 < len(f) && f[i+1] == "proxy"
	}
	return true
}

// splitExe parts a command line into the program and its arguments, the
// program quoted as Windows lists it (`"C:\Program Files\…\codex.exe" …`).
func splitExe(args string) (exe, rest string) {
	args = strings.TrimSpace(args)
	if q, ok := strings.CutPrefix(args, `"`); ok {
		if exe, rest, ok = strings.Cut(q, `"`); ok {
			return exe, rest
		}
	}
	exe, rest, _ = strings.Cut(args, " ")
	return exe, rest
}

// CodexPIDs lists the Codex processes running now that may hold a thread
// sending to magpie's gateway: the Codex app's app-server, the managed
// daemon, the CLI's sessions, an editor's codex. A relay magpie leaves at
// quit for them ends once they all have (codexrelay).
func CodexPIDs(ctx context.Context) ([]int, error) {
	ps, err := ListProcesses(ctx)
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, p := range ps {
		exe, _ := splitExe(p.Args)
		base := strings.ToLower(exe[strings.LastIndexAny(exe, `/\`)+1:])
		if p.PID != SelfPID() && (base == "codex" || base == "codex.exe" || isCodexAppServer(p.Args) || IsManagedDaemon(p.Args)) {
			pids = append(pids, p.PID)
		}
	}
	return pids, nil
}

package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
)

// Family and EnvOf are how agy's processes are listed and told
// apart, and SelfPID which of them is magpie itself; a test stands in
// for them (its own PID can be one a fake list gives agy, #8810).
var (
	Family  = proc.Family
	EnvOf   = proc.EnvOf
	SelfPID = os.Getpid
)

// WaitEvery is how often a switch waiting for agy to end looks again.
var WaitEvery = 10 * time.Second

// ProcKind is "agy" for the agy CLI, "app" for the Antigravity app's
// main process, "" for anything else: its helpers (--type=…) and the
// language server it ships end with it, and agy's own updater (agy
// --bg-updater), which agy leaves running after it quits, on Windows
// for good (#1762). The updater only fetches and installs a new agy
// (jetski/cli/updater): it never reads or writes the sign-in, so a
// switch made under it holds.
func ProcKind(args string) string {
	low, base, rest := agyCommand(args)
	if base == "agy" || base == "agy.exe" {
		for _, f := range strings.Fields(rest) {
			if f == "--bg-updater" || strings.HasPrefix(f, "--bg-updater=") {
				return ""
			}
		}
		return "agy"
	}
	if strings.Contains(rest, "--type=") {
		return ""
	}
	// macOS: Antigravity.app/Contents/MacOS/…; Windows:
	// %LOCALAPPDATA%\Programs\antigravity\Antigravity.exe; Linux:
	// …/antigravity/antigravity
	if strings.Contains(low, "/antigravity.app/contents/macos/") ||
		base == "antigravity.exe" && strings.Contains(low, "/antigravity/") ||
		base == "antigravity" && strings.Contains(low, "/antigravity/") {
		return "app"
	}
	return ""
}

// agyCommand splits a command line into its program, lowercased with
// forward slashes, the program's own name, and the rest.
func agyCommand(args string) (low, base, rest string) {
	exe := args
	if strings.HasPrefix(exe, `"`) {
		if i := strings.Index(exe[1:], `"`); i >= 0 {
			exe, rest = exe[1:1+i], exe[2+i:]
		}
	} else if i := strings.IndexByte(exe, ' '); i >= 0 {
		exe, rest = exe[:i], exe[i:]
	}
	low = strings.ToLower(strings.ReplaceAll(exe, `\`, "/"))
	return low, low[strings.LastIndexByte(low, '/')+1:], rest
}

// AgyRunning is what runs on agy's own sign-in now: the Antigravity
// app, and agy CLIs by pid, the agy-cli plugin's own apart (Plugin: kept
// for a request served before Only switch was ticked, each ends after ten
// idle minutes). As a switch's refusal it names them for the user to
// quit; the GUI says the same in the reader's language (code
// agy_running). Acp is those of PIDs that are agy's ACP server on the
// user's own folder (OwnACP), which an editor such as Orca keeps
// running between messages and starts again by itself: ended for a
// switch once idle (agy_acp.go).
type AgyRunning struct {
	App    bool
	PIDs   []int
	Plugin []int
	Acp    []int
}

func (r AgyRunning) None() bool { return !r.App && len(r.PIDs) == 0 && len(r.Plugin) == 0 }

// Names is r as the user would quit it: "the Antigravity app",
// "agy (pid 123)".
func (r AgyRunning) Names() []string {
	var out []string
	if r.App {
		out = append(out, "the Antigravity app")
	}
	for _, pid := range r.PIDs {
		out = append(out, fmt.Sprintf("agy (pid %d)", pid))
	}
	for _, pid := range r.Plugin {
		out = append(out, fmt.Sprintf("agy (pid %d, the Antigravity CLI plugin's, which ends by itself within ten minutes)", pid))
	}
	return out
}

func (r *AgyRunning) Error() string {
	return fmt.Sprintf("quit %s first: while it runs it keeps the account it started on, and writes it back over a switch; nothing was changed", strings.Join(r.Names(), ", "))
}

// AgyUnlistedError is a switch refused because the processes couldn't be
// listed: whether agy runs is unknown.
type AgyUnlistedError struct{ Err error }

func (e *AgyUnlistedError) Error() string {
	return fmt.Sprintf("magpie couldn't tell whether agy or the Antigravity app is running (%v); nothing was changed", e.Err)
}

func (e *AgyUnlistedError) Unwrap() error { return e.Err }

// RunningOwn lists what runs on agy's own sign-in now (AgyRunning's
// names). A process whose environment can't be read is counted: it may
// be on the keyring. One magpie started (the agy-cli plugin's) is told by
// its environment too; on Windows, which doesn't tell it, one of
// magpie's is the plugin's, which runs agy on the keyring for a moment
// only to read its usage.
func RunningOwn(ctx context.Context) ([]string, error) {
	r, err := RunningNow(ctx)
	return r.Names(), err
}

func RunningNow(ctx context.Context) (AgyRunning, error) {
	var r AgyRunning
	ps, err := Family(ctx)
	if err != nil {
		return r, err
	}
	me := SelfPID()
	parent := make(map[int]int, len(ps))
	for _, p := range ps {
		parent[p.PID] = p.PPID
	}
	mine := func(pid int) bool {
		for i := 0; i < 64 && pid > 1; i++ {
			if pid = parent[pid]; pid == me {
				return true
			}
		}
		return false
	}
	for _, p := range ps {
		if p.PID == me {
			continue
		}
		switch ProcKind(p.Args) {
		case "app":
			r.App = true
		case "agy":
			env, err := EnvOf(ctx, p.PID, "SSH_CONNECTION")
			if err == nil && env["SSH_CONNECTION"] != "" {
				continue // its sign-in is in a file under its HOME
			}
			if !mine(p.PID) {
				r.PIDs = append(r.PIDs, p.PID)
				if OwnACP(p.Args) {
					r.Acp = append(r.Acp, p.PID)
				}
			} else if !errors.Is(err, proc.ErrNoEnv) {
				r.Plugin = append(r.Plugin, p.PID)
			}
		}
	}
	return r, nil
}

// QuitFirst is a switch's refusal while something runs on agy's
// sign-in (*AgyRunning): nil when nothing does. A listing that fails is
// unknown, and refused (*AgyUnlistedError).
func QuitFirst(ctx context.Context) error {
	r, err := RunningNow(ctx)
	if err != nil {
		return &AgyUnlistedError{err}
	}
	if !r.None() {
		return &r
	}
	return nil
}

// Pending is the switch a running agy holds back: from the account
// it is on to the one it goes to, zero for none. picked says the user
// picked it (agy_pick.go), through agent, rather than magpie.
var Pending struct {
	sync.Mutex
	From, To string
	Agent    string
	Picked   bool
	Said     bool       // its wait was logged
	Running  AgyRunning // what it waits for
	Turn     bool       // and a turn under way
	WhyNot   string     // why no switch is made, as last logged
}

// AgyWait is a switch magpie makes by itself that a running agy or
// Antigravity app holds back: from the account agy is on, which is spent,
// to the next with room, once what runs has quit. The editor and agy's
// Agents rows say it, so a switch that hasn't come is not a mystery.
// Picked is the user's own pick held for later (agy_pick.go), Turn a
// turn under way that holds it too, Quits that magpie quits and reopens
// the idle Antigravity app for it.
type AgyWait struct {
	From   string `json:"from"`
	To     string `json:"to"`
	App    bool   `json:"app,omitempty"`
	PIDs   []int  `json:"pids,omitempty"`
	Plugin []int  `json:"plugin,omitempty"`
	Picked bool   `json:"picked,omitempty"`
	Turn   bool   `json:"turn,omitempty"`
	Quits  bool   `json:"quits,omitempty"`
}

package claude

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yetone/magpie/internal/bridge/claudecode"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/platform/wslrun"
)

// CLISignIn is a `claude auth login` magpie is running.
type CLISignIn struct {
	Mu   sync.Mutex
	In   io.WriteCloser // where the code its page shows is typed
	Port string         // where it waits for the browser, from the link it opened
}

// OpenedURLEnv names the file the browser Claude Code is given (magpie
// itself, TookOpenedURL) writes the page it was asked to open to.
const OpenedURLEnv = "MAGPIE_OPENED_URL"

// URLOpener is the browser `claude auth login` is given; a var so
// tests can give another.
var URLOpener = func() string {
	exe, _ := os.Executable()
	return exe
}

// TookOpenedURL is magpie run as the browser of a `claude auth login` it
// started: the page is written down for magpie's window to open, and
// nothing else runs.
func TookOpenedURL(args []string) bool {
	f := os.Getenv(OpenedURLEnv)
	if f == "" || len(args) != 1 || !strings.HasPrefix(args[0], "https://") {
		return false
	}
	_ = os.WriteFile(f, []byte(args[0]), 0o600)
	return true
}

// CLI is the Claude Code a sign-in runs: this machine's, or, on
// Windows without one, the one installed in a running WSL distro, which
// signs in to the config directory magpie gives it all the same (wslrun).
type CLI struct {
	Path string
	Wsl  *wslrun.Tool
}

var LookingInWSL atomic.Bool

func (c CLI) Command(ctx context.Context, args ...string) *exec.Cmd {
	if c.Wsl != nil {
		return c.Wsl.Command(ctx, args...)
	}
	return proc.CommandContext(ctx, c.Path, args...)
}

func (c CLI) Probe(ctx context.Context, args ...string) *exec.Cmd {
	if c.Wsl != nil {
		return c.Wsl.Probe(ctx, args...)
	}
	return proc.ProbeContext(ctx, c.Path, args...)
}

// Env is env for a sign-in's Claude Code: for one in WSL, what of it goes
// in, its config directory and browser told by their paths there.
func (c CLI) Env(env []string) []string {
	if c.Wsl == nil {
		return env
	}
	return c.Wsl.Env(env, "CLAUDE_CONFIG_DIR/p", "BROWSER/p", OpenedURLEnv+"/p")
}

// Proxied is env told the proxy choice names (netproxy.With), a SOCKS
// one bridged: Claude Code is built with Bun, which takes only http:// and
// https:// proxies (#2651). One in a WSL distro reaches the bridge only
// when the distro shares Windows' loopback.
func (c CLI) Proxied(choice string, env []string) ([]string, error) {
	return netproxy.EnvForBunWith(choice, env, c.Wsl == nil || c.Wsl.Host == "")
}

// Logins counts the runs of `claude auth login` still going on,
// to the end of what each does after the CLI exits (the account added, its
// folder removed). A sign-in that gave up has killed its run, but the run
// may still be letting go; tests wait for it before the next one starts.
var Logins sync.WaitGroup

// LastSaid is the last line a login command printed, which says why
// there's no link.
type LastSaid struct {
	mu   sync.Mutex
	line string
}

func (l *LastSaid) Set(s string) { l.mu.Lock(); l.line = s; l.mu.Unlock() }

func (l *LastSaid) Get() string { l.mu.Lock(); defer l.mu.Unlock(); return l.line }

// CallbackPort is the port a Claude sign-in page sends the browser
// back to on this machine, "" when it sends it elsewhere.
func CallbackPort(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	r, err := url.Parse(u.Query().Get("redirect_uri"))
	if err != nil || !IsLoopback(r.Hostname()) {
		return ""
	}
	return r.Port()
}

func IsLoopback(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// TooOld is what a sign-in says when the Claude Code it ran doesn't
// know `auth login --claudeai`: that Claude Code is too old, which one, and
// how to update it, rather than its own "error: unknown option
// '--claudeai'" (zi_xiang5806 on X: 2.1.38 first on PATH). "" when what it
// said is something else.
func TooOld(cli CLI, said []string) string {
	var why string
	for _, l := range said {
		if lo := strings.ToLower(l); strings.Contains(lo, "unknown option") || strings.Contains(lo, "unknown command") {
			why = l
			break
		}
	}
	if why == "" {
		return ""
	}
	which := "Claude Code"
	if cli.Wsl != nil {
		which += " in WSL (" + cli.Wsl.Distro + ")"
	} else if cli.Path != "" {
		if v := claudecode.VersionOf(cli.Path); v != "" {
			which += " " + v
		}
		which += " at " + cli.Path
	}
	return fmt.Sprintf("%s is too old to sign in to Claude (it said %q): update it with `claude update`, or `npm install -g @anthropic-ai/claude-code@latest` when npm installed it, then try again", which, why)
}

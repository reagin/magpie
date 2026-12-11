package copilot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/settings"
)

// CLIHeaders are what the CLI sends with its token.
var CLIHeaders = map[string]string{
	"Editor-Version":         "copilot/1.0.88",
	"Copilot-Integration-Id": "copilot-developer-cli",
	"X-GitHub-Api-Version":   "2026-07-01",
	"User-Agent":             "copilot/1.0.88",
}

// CopilotUserURL says where an account's Copilot API is; a var so tests can
// point it elsewhere.
var CopilotUserURL = "https://api.github.com/copilot_internal/user"

type CLIUser struct {
	Host  string `json:"host"`
	Login string `json:"login"`
}

// CLIHome is where the CLI keeps its settings.
func CLIHome() string {
	if h := appdir.Getenv("COPILOT_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".copilot")
}

// CopilotWSLDirs, set by internal/agent, are the Copilot CLI's folders
// (~/.copilot), as magpie opens them, in the WSL distros that run now:
// magpie on Windows finds a Copilot CLI signed in inside one (#723,
// jia2). Where ~/.copilot is a link the folder is where it leads (#4502).
// nil, or none, off Windows. A stopped distro isn't in it: reading its
// files would start it.
var CopilotWSLDirs func() []string

// WSLAge is how long a WSL distro's Copilot CLI sign-in is kept as
// read: its files are read over WSL's file share, slower than a disk's.
var WSLAge = 20 * time.Second

// WSLWait is how long a request waits for a distro's sign-in to
// be read the first time, from when that read started (a read again
// answers the last one meanwhile): one read at a time, outside
// copilotWSL's lock, and a read WSL holds up answers the sign-in read
// before. Held under the lock, a hung WSL queued every request behind
// the first, and the gateway sent 504s after 30s (vsoullai on X, #6167).
// A var for tests.
var WSLWait = 2 * time.Second

var copilotSecrets struct {
	sync.Mutex
	at  map[string]time.Time
	tok map[string]string
}

// CLISecret reads the CLI's token from the Secret Service, once in
// a while: each read may ask the user to allow it.
var CLISecret = func(account string) string {
	if settings.AccountDiscoveryOff() {
		return ""
	}
	c := &copilotSecrets
	c.Lock()
	defer c.Unlock()
	if c.at == nil {
		c.at, c.tok = map[string]time.Time{}, map[string]string{}
	}
	ttl := time.Hour
	if c.tok[account] == "" {
		ttl = 10 * time.Minute // denied or absent; don't ask again at once
	}
	if at, ok := c.at[account]; ok && time.Since(at) < ttl {
		return c.tok[account]
	}
	tok := ""
	if runtime.GOOS == "linux" {
		if p, err := exec.LookPath("secret-tool"); err == nil {
			tok = SecretTool(p, account)
		}
	}
	c.at[account], c.tok[account] = time.Now(), tok
	return c.tok[account]
}

// SecretWait bounds one secret-tool lookup: a keyring that waits on
// a prompt nobody answers would hold the sign-in that asked (#723).
var SecretWait = 5 * time.Second

// SecretTool is the CLI's token in the Secret Service, as
// secret-tool (at path) finds it. The CLI before 1.0 (keytar, libsecret)
// keyed it by service and account; 1.0's own keyring store
// (zbus-secret-service-keyring-store) by service and username, so both
// are asked (#723).
func SecretTool(path, account string) string {
	for _, attr := range []string{"account", "username"} {
		ctx, cancel := context.WithTimeout(context.Background(), SecretWait)
		cmd := proc.CommandContext(ctx, path, "lookup", "service", "copilot-cli", attr, account)
		cmd.WaitDelay = time.Second
		out, _ := cmd.Output()
		cancel()
		if tok := strings.TrimSpace(string(out)); tok != "" {
			return tok
		}
	}
	return ""
}

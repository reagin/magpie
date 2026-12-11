package copilot

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
)

// ConfigDir is where the Copilot editors keep their sign-in.
func ConfigDir() string {
	if cfg := appdir.Getenv("XDG_CONFIG_HOME"); cfg != "" {
		return cfg
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config")
}

// CopilotAccountName is how a Copilot account is known in magpie: its
// GitHub login on github.com (host ""), "<login>@<name>.ghe.com" on an
// enterprise's (#1220). One login on two hosts is two accounts, each with
// its own token, plan and usage, so the name every list, switch, card and
// routing setting goes by carries the host. A GitHub login never has an @.
func CopilotAccountName(login, host string) string {
	if host == "" || login == "" {
		return login
	}
	return login + "@" + host
}

// Renamed says the agent's own account, remembered by its login
// alone before #1220, is the one now named with its enterprise's host:
// the same account, not a new sign-in.
func Renamed(was, now string) bool {
	login, _, ok := strings.Cut(now, "@")
	return ok && !strings.Contains(was, "@") && strings.EqualFold(login, was)
}

// RenameFailedAt is when the settings of a renamed account last couldn't
// be moved; renames wait a while after it rather than write logins.json
// at every listing while providers.json can't be read or written.
var (
	RenameMu       sync.Mutex
	RenameFailedAt time.Time
)

func RenameDue() bool {
	RenameMu.Lock()
	defer RenameMu.Unlock()
	return time.Since(RenameFailedAt) > time.Minute
}

func MoveKey[V any](m map[string]V, from, to string) bool {
	v, ok := m[from]
	if !ok || from == to {
		return false
	}
	if _, taken := m[to]; taken {
		return false
	}
	m[to] = v
	delete(m, from)
	return true
}

// copilotPlans names Copilot's plans as GitHub sells them, as GitHub's own
// clients name each copilot_plan (VS Code's chatEntitlementService,
// CopilotForXcode's planDisplayName): individual_pro is Pro+ and
// individual_max is Max. individual_edu is the student plan, which the
// free_educational_quota SKU also names.
var copilotPlans = map[string]string{
	"free": "Free", "individual": "Pro", "individual_pro": "Pro+",
	"individual_max": "Max", "individual_edu": "Education",
	"business": "Business", "enterprise": "Enterprise",
}

// GitHubUserURL says whose a GitHub token is; a var so tests can point it
// elsewhere.
var GitHubUserURL = "https://api.github.com/user"

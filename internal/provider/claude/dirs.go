package claude

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// forgetClaudeDir removes a saved account's config directory altogether.
// ClaudeHandedOver is told of a saved Claude account switched in to Claude
// Code itself, whose directory forgetClaudeDir has just removed: a Claude
// Code still running there (the gateway's, waiting for its conversation's
// next turn) holds the refresh token that is Claude Code's own now, and a
// refresh of it there would leave Claude Code's copy refused, the account
// signed out (0xAncientTwo on X). The gateway sets it.
var ClaudeHandedOver func(user string)

func NoteHandedOver(user string) {
	if f := ClaudeHandedOver; f != nil {
		f(user)
	}
}

// claudeDirRuns are the runs magpie waits on in a saved Claude account's
// config directory (inSavedClaudeDir), by account: its /usage, a warm-up.
// Claude Code may refresh the sign-in it keeps there as it runs, spending
// the refresh token, so the account isn't handed over to Claude Code
// itself (switchSavedLogin) until they end: Claude Code's own copy would
// be the spent one. Two Claude Codes in one directory don't both refresh
// it: Claude Code takes a lock in its config directory to refresh, and
// reads the sign-in again once it has it.
var claudeDirRuns struct {
	sync.Mutex
	m map[string]*sync.RWMutex
}

func DirRun(user string) *sync.RWMutex {
	key := strings.ToLower(strings.TrimSpace(user))
	claudeDirRuns.Lock()
	defer claudeDirRuns.Unlock()
	if claudeDirRuns.m == nil {
		claudeDirRuns.m = map[string]*sync.RWMutex{}
	}
	mu := claudeDirRuns.m[key]
	if mu == nil {
		mu = &sync.RWMutex{}
		claudeDirRuns.m[key] = mu
	}
	return mu
}

// RunWait is how long a switch waits for runs in the account's
// directory: a /usage or a warm-up takes seconds.
var RunWait = 90 * time.Second

var RunSeq atomic.Int64

// RunMarkTag tells this process's run marks from another's with its pid.
var RunMarkTag = func() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}()

// ErrClaudeRunning is a run in the account's directory past RunWait.
var ErrClaudeRunning = errors.New("Claude Code is still running on this account for magpie (its usage or a warm-up): try again in a moment")

// TrustMu keeps two runs' ClaudeTrustFolder from writing one
// .claude.json at once.
var TrustMu sync.Mutex

// DirAccount is the profile Claude Code keeps in config directory
// dir (its oauthAccount): nil when it keeps none, or the file can't be
// read.
func DirAccount(dir string) map[string]any {
	b, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if err != nil {
		return nil
	}
	var p struct {
		Account map[string]any `json:"oauthAccount"`
	}
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return p.Account
}

// LogoutLapse is why the account Claude Code was signed in to can't
// be used once Claude Code let go of it: logged out, which revokes the
// sign-in it held, or emptied that sign-in once Anthropic refused it.
const LogoutLapse = "Claude Code is no longer signed in; sign in again in magpie"

// LegacyClaudeLogoutLapse is LogoutLapse as magpie wrote it before,
// which took every such lapse for a /logout.
const LegacyClaudeLogoutLapse = "Claude Code's /logout signed it out (it revokes the sign-in it holds); sign in again"

// GoneLapse is why a saved Claude account with no sign-in kept can't
// be used.
const GoneLapse = "its sign-in is gone; sign in again"

// ErrClaudeHeld is why the account Claude Code itself is signed in to gets
// no config directory of magpie's.
const ErrClaudeHeld = "Claude Code itself is signed in to %s; magpie runs it there, not in a folder of its own"

// UnsureGrace is how long a sign-in of Claude Code's that can't be
// read is taken for one being written. Claude Code on Windows rewrites
// .credentials.json and .claude.json in place while magpie has the file
// open (its rename over it gets EPERM), and a read between the truncate
// and the write finds it empty or cut short. A write takes milliseconds;
// one unreadable for longer is gone.
var UnsureGrace = 2 * time.Minute

var Unsure struct {
	sync.Mutex
	Since time.Time
}

// SameClaudeUser: a and b name one account, the one as magpie names a Team
// or Enterprise seat ("me@x.com · Org") and the other as its email alone,
// as `claude auth status` gives it.
func SameClaudeUser(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	if a == b {
		return true
	}
	ea, _, _ := strings.Cut(a, " · ")
	eb, _, _ := strings.Cut(b, " · ")
	return (ea == b || eb == a) && ea != ""
}

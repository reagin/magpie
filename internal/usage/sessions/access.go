package sessions

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/cursor"
	"github.com/yetone/magpie/internal/usage/sessions/devin"
	"github.com/yetone/magpie/internal/usage/sessions/droid"
	"github.com/yetone/magpie/internal/usage/sessions/dsh"
	"github.com/yetone/magpie/internal/usage/sessions/grok"
	"github.com/yetone/magpie/internal/usage/sessions/hermes"
	"github.com/yetone/magpie/internal/usage/sessions/kimi"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/workbuddy"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// Which agents' session files magpie may read (RustCats on X: a new
// install showed every agent's history before anyone agreed to it). Reads
// is the one gate: every lister asks it before it lists an agent's
// folder, the listings are filtered by it again, and so are the readers
// that take a session or a call already listed (a cache made before a
// switch was turned off). A fresh install reads nothing until the
// Sessions page's consent, or Settings, allows an agent; an install that
// already read sessions keeps reading them all.

// ErrNotRead: the session's agent is one magpie may not read.
var ErrNotRead = errors.New("magpie is not allowed to read this agent's sessions (Settings, Sessions)")

// forgetSettled is for tests that settle again in a new HOME.
func forgetSettled() {
	store.Settled.Lock()
	store.Settled.R, store.Settled.Done = nil, false
	store.Settled.Unlock()
}

// SetReads records the user's choice: all, when given, is whether an
// agent nobody named is read (allow all, Settings' "agents found later");
// each agent in agents is read or not as given; the others stay as they
// were. The lists are read again.
func SetReads(all *bool, agents map[string]bool) error {
	return setReads(all, agents, false)
}

// SetEveryRead is `magpie sessions read on|off all`: every agent is read
// or not, those found later and each in agents, and each one a choice was
// saved for too, its folder there or not. An agent's own choice is asked
// before All, so one saved on while its folder was gone stayed read
// through "off all", and its sessions showed again once the folder came
// back (#8794); one saved off stayed off through "on all".
func SetEveryRead(on bool, agents map[string]bool) error {
	return setReads(&on, agents, true)
}

// setReads is SetReads, and with every SetEveryRead: all is given then.
func setReads(all *bool, agents map[string]bool, every bool) error {
	err := settings.SetSessionReads(func(cur *settings.SessionReads) *settings.SessionReads {
		r := &settings.SessionReads{Asked: true}
		set := agents
		if cur != nil {
			r.All = cur.All
			for a, on := range cur.Agents {
				if r.Agents == nil {
					r.Agents = map[string]bool{}
				}
				r.Agents[a] = on
			}
			if every {
				// under the settings lock, so a choice saved since the
				// caller looked is turned too
				named := make(map[string]bool, len(cur.Agents)+len(agents))
				for a := range cur.Agents {
					named[a] = *all
				}
				for a, on := range agents {
					named[a] = on
				}
				set = named
			}
			for a := range cur.Kept {
				if r.Kept == nil {
					r.Kept = map[string]bool{}
				}
				r.Kept[a] = true
			}
		}
		if all != nil {
			r.All = *all
		}
		for a, on := range set {
			if r.Agents == nil {
				r.Agents = map[string]bool{}
			}
			r.Agents[a] = on
			// an agent turned off on its own (all not sent: Keep off,
			// Settings › Privacy) is kept off and not asked about again;
			// one left off in the first choice's list is (Kept)
			switch {
			case on:
				delete(r.Kept, a)
			case all == nil:
				if r.Kept == nil {
					r.Kept = map[string]bool{}
				}
				r.Kept[a] = true
			}
		}
		if len(r.Kept) == 0 {
			r.Kept = nil
		}
		return r
	})
	if err != nil {
		return err
	}
	store.Settled.Lock()
	store.Settled.R, store.Settled.Done = nil, false
	store.Settled.Unlock()
	Reset()
	return nil
}

// allowed is fs without the files of agents magpie may not read.
func allowed(fs []store.File) []store.File {
	r := store.CurrentReads()
	// most polls read every agent: fs as it is then, not a copy of each
	// file listed (#2278)
	k := slices.IndexFunc(fs, func(f store.File) bool { return !r.Reads(f.Agent) })
	if k < 0 {
		return fs
	}
	out := slices.Clone(fs[:k])
	for _, f := range fs[k+1:] {
		if r.Reads(f.Agent) {
			out = append(out, f)
		}
	}
	return out
}

// Found is the agents with a session store on this computer, by a look at
// their folders only (nothing in them is read): those the consent lists.
// WSL distros are not looked into; allow all covers them.
func Found() []string {
	// gateway mode reads none of them, so it asks about none (OwnOff)
	if store.IsOwnOff() {
		return nil
	}
	exists := func(p string) bool {
		if p == "" {
			return false
		}
		_, err := os.Stat(p)
		return err == nil
	}
	var out []string
	add := func(agent string, paths ...string) {
		for _, p := range paths {
			if exists(p) {
				out = append(out, agent)
				return
			}
		}
	}
	var claude []string
	for _, d := range ClaudeDirs() {
		claude = append(claude, filepath.Join(d, "projects"))
	}
	add("claude", claude...)
	var desktop []string
	for _, d := range callDesktopDirs() {
		desktop = append(desktop, filepath.Join(d, "local-agent-mode-sessions"), filepath.Join(d, "claude-code-sessions"))
	}
	add("claude-desktop", desktop...)
	var codex []string
	for _, h := range CodexDirs() {
		codex = append(codex, filepath.Join(h, "sessions"), filepath.Join(h, "archived_sessions"))
	}
	add("codex", codex...)
	add("opencode", opencode.Dir())
	add("pi", pi.Dir())
	add("raft", filepath.Join(SlockDir(), "agents"))
	cindy := cindySessionDirs()
	for _, d := range cindySessionDirs() {
		cindy = append(cindy, cindyRunsDir(d))
	}
	for _, h := range cindyCodexDirs() {
		cindy = append(cindy, filepath.Join(h, "sessions"), filepath.Join(h, "archived_sessions"))
	}
	for _, d := range cindyAgyDirs() {
		cindy = append(cindy, filepath.Join(d, "brain"))
	}
	add("cindy", cindy...)
	add("stepcode", filepath.Join(StepCodeDir(), "sessions"), stepcodeSessionDir())
	add("zcode", zcode.DB())
	add("dsh", filepath.Join(dsh.Dir(), "sessions"))
	add("cline", ClineSessionDir())
	add("qoder", filepath.Join(QoderDir("qoder"), "projects"))
	add("qoder-cn", filepath.Join(QoderDir("qoder-cn"), "projects"))
	add("grok", filepath.Join(grok.Dir(), "sessions"))
	add("workbuddy", filepath.Join(workbuddy.Dir(), "projects"))
	add("workbuddy-ai", filepath.Join(workbuddy.AIDir(), "projects"))
	add("codebuddy", filepath.Join(workbuddy.CodeBuddyDir(), "projects"))
	add("omp", filepath.Join(OmpDir(), "sessions"))
	add("droid", filepath.Join(droid.FactoryDir(), "sessions"))
	add("cursor", filepath.Join(cursor.Dir(), "chats"), filepath.Join(cursor.DataDir(), "projects"), cursor.EditorDB())
	add("hermes", hermes.Dirs()...)
	add("alma", almaDB())
	add("openmausbot", ombDB())
	add("catpaw", catpawDB())
	add("dim", dimDB())
	add("liveagent", liveagentSessions())
	add("minimax-code", minimaxSessions())
	kimiDirs := []string{kimi.Sessions()}
	for _, sh := range kimi.WorkShares() {
		kimiDirs = append(kimiDirs, filepath.Join(kimi.WorkRuntime(sh), "home", "sessions"))
	}
	add("kimi", kimiDirs...)
	var agyDirs []string
	for _, d := range agyDataDirs() {
		agyDirs = append(agyDirs, filepath.Join(d, "brain"))
	}
	add("agy", agyDirs...)
	add("antigravity", agy.Conversations(), filepath.Join(agy.InsidersDir(), "conversations"))
	add("gemini", geminiTmpDir())
	var devinFiles []string
	for _, d := range devin.CLIDirs() {
		devinFiles = append(devinFiles, filepath.Join(d, "sessions.db"), filepath.Join(d, "sessions"))
	}
	add("devin", devinFiles...)
	return out
}

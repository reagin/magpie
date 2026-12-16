package provider

// gateway: magpie keeps the Claude Code, Codex and Cursor CLI sign-ins its
// Claude, ChatGPT and Cursor subscriptions use in its own data folder,
// never the machine's own (~/.claude, ~/.codex, ~/.config/cursor), which
// it no longer reads as an account nor writes:
//
//	accounts/claude/current  the Claude account in use (CLAUDE_CONFIG_DIR)
//	accounts/claude/<id>     a saved one used beside it (claudeAccountDir)
//	accounts/codex/current   the ChatGPT account in use (CODEX_HOME)
//	accounts/cursor/current  cursor-agent's sign-in (cursorEnv)
//
// UseOwnAccountHomes, run as the gateway starts, points CLAUDE_CONFIG_DIR
// and CODEX_HOME at the two current folders. Every read, write and run of
// an account in use goes by them (appdir.ClaudeDir, appdir.CodexHome), so
// the code that switches accounts works as before, on magpie's folders;
// the Claude Code runs magpie starts inherit them. cursor-agent finds its
// folder by XDG_CONFIG_HOME, which magpie's own folders go by too, so only
// the cursor-agent runs are given it (cursorEnv). A saved ChatGPT account
// keeps its sign-in in logins.json, as before, and the user's other Codex
// folders (~/.codex-work, …) are read no more.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/yetone/magpie/internal/platform/appdir"
)

// ownHomes is set once UseOwnAccountHomes has pointed the agents' homes at
// magpie's folders; tests, which write the vendors' homes under their own
// HOME, leave it unset.
var ownHomes atomic.Bool

// ownAccountHomes says the agents' homes are magpie's (UseOwnAccountHomes).
func ownAccountHomes() bool { return ownHomes.Load() }

// accountsRoot is the folder of magpie's subscription sign-ins.
func accountsRoot() string { return filepath.Join(filepath.Dir(Path()), "accounts") }

// cursorHome is the XDG_CONFIG_HOME magpie runs cursor-agent with
// (cursorEnv): its sign-in and settings are in cursor/ under it.
func cursorHome() string { return filepath.Join(accountsRoot(), "cursor", "current") }

// cursorEnv is env (os.Environ() for nil) with cursor-agent pointed at
// magpie's folder for it, once UseOwnAccountHomes has run: XDG_CONFIG_HOME
// says where its auth.json is, and a CURSOR_CONFIG_DIR, which would take
// its settings elsewhere, is dropped.
func cursorEnv(env []string) []string {
	if !ownAccountHomes() {
		return env
	}
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "XDG_CONFIG_HOME=") && !strings.HasPrefix(kv, "CURSOR_CONFIG_DIR=") {
			out = append(out, kv)
		}
	}
	return append(out, "XDG_CONFIG_HOME="+cursorHome())
}

// UseOwnAccountHomes points Claude Code's and Codex's homes at magpie's
// folders for the accounts in use, moving in what an earlier magpie kept
// elsewhere first (moveIntoOwnHomes). It runs once, before anything reads
// an account.
func UseOwnAccountHomes() {
	if ownHomes.Load() {
		return
	}
	claude := filepath.Join(accountsRoot(), "claude", "current")
	codex := filepath.Join(accountsRoot(), "codex", "current")
	moved := moveIntoOwnHomes(claude, codex)
	for _, v := range [][2]string{{"CLAUDE_CONFIG_DIR", claude}, {"CODEX_HOME", codex}} {
		if was := os.Getenv(v[0]); was != "" && filepath.Clean(was) != v[1] {
			log.Printf("accounts: %s=%s is not read; magpie keeps its sign-ins in %s", v[0], was, v[1])
		}
		_ = os.Setenv(v[0], v[1])
	}
	ownHomes.Store(true)
	forgetClaudeCredential()
	forgetClaudeStatus()
	for _, dir := range []string{claude, codex, filepath.Join(cursorHome(), "cursor")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			log.Printf("accounts: %v", err)
		}
	}
	claudeOnboarded(claude, nil)
	moved.finish()
}

// movedIn is what moveIntoOwnHomes read of the homes before, to be written
// into magpie's once they are its.
type movedIn struct {
	claude *savedLogin
	codex  []byte
	cursor []byte
}

// moveIntoOwnHomes moves what magpie kept outside its accounts folder in
// before: the saved Claude accounts' folders (claude-accounts, renamed
// accounts/claude) and, the first time, the account each agent was signed
// in to, read from its own home when logins.json has that account — one
// magpie signed in or used. Cursor's sign-in, which cursor-agent alone
// keeps, is taken as it is. That home is read, never changed: on a machine
// whose own Claude Code, Codex or cursor-agent goes on using the account,
// the first to refresh it signs the other out.
func moveIntoOwnHomes(claude, codex string) movedIn {
	moveSavedClaudeDirs()
	var m movedIn
	// a Team or Enterprise Claude account is named "email · org" in
	// logins.json (claudeUser), and Claude Code's profile has the email
	known := func(agent, user string) bool {
		for _, l := range readLogins() {
			name, _, _ := strings.Cut(l.User, " · ")
			if l.Agent == agent && user != "" && (strings.EqualFold(l.User, user) || agent == "claude" && strings.EqualFold(name, user)) {
				return true
			}
		}
		return false
	}
	if _, err := os.Stat(claude); os.IsNotExist(err) {
		if c, _, ok := claudeCredential(); ok {
			if b, err := c.marshal(); err == nil {
				l := savedLogin{Agent: "claude", Auth: b}
				if p, err := readClaudeProfile(); err == nil {
					if acct, ok := p["oauthAccount"].(map[string]any); ok {
						l.User, _ = acct["emailAddress"].(string)
						l.Profile, _ = json.Marshal(acct)
					}
				}
				if known("claude", l.User) {
					m.claude = &l
				}
			}
		}
	}
	if _, err := os.Stat(codex); os.IsNotExist(err) {
		if l, ok := codexLoginIn(codexHome()); ok && known("codex", l.User) {
			if b, _, err := readCodexLogin(codexHome()); err == nil {
				m.codex = b
			}
		}
	}
	if _, err := os.Stat(filepath.Join(cursorHome(), "cursor", "auth.json")); os.IsNotExist(err) {
		if b, err := readAccountFile(cursorAuthFile()); err == nil && len(b) > 0 {
			m.cursor = b
		}
	}
	return m
}

// finish writes what moveIntoOwnHomes read into magpie's homes, now the
// agents' own.
func (m movedIn) finish() {
	if m.claude != nil {
		if err := putClaudeLogin(*m.claude); err != nil {
			log.Printf("accounts: moving Claude account %s in: %v", m.claude.User, err)
		} else {
			log.Printf("accounts: Claude account %s moved into %s", m.claude.User, appdir.ClaudeDir())
		}
	}
	if m.codex != nil {
		if err := saveCodexLogin(codexHome(), m.codex); err != nil {
			log.Printf("accounts: moving the ChatGPT account in: %v", err)
		} else {
			log.Printf("accounts: ChatGPT account moved into %s", codexHome())
		}
	}
	if m.cursor != nil {
		if err := writePrivate(cursorAuthFile(), m.cursor); err != nil {
			log.Printf("accounts: moving the Cursor sign-in in: %v", err)
		} else {
			log.Printf("accounts: Cursor sign-in moved into %s", cursorAuthFile())
		}
	}
}

// moveSavedClaudeDirs moves the saved Claude accounts' folders from
// claude-accounts, where magpie kept them before, to accounts/claude. A
// folder already there wins.
func moveSavedClaudeDirs() {
	old := filepath.Join(filepath.Dir(Path()), "claude-accounts")
	ents, err := os.ReadDir(old)
	if err != nil {
		return
	}
	root := claudeDirsRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		log.Printf("accounts: %v", err)
		return
	}
	for _, e := range ents {
		from, to := filepath.Join(old, e.Name()), filepath.Join(root, e.Name())
		if !e.IsDir() || strings.HasPrefix(e.Name(), "signin-") {
			_ = os.RemoveAll(from)
			continue
		}
		if _, err := os.Stat(to); err == nil {
			continue
		}
		if err := os.Rename(from, to); err != nil {
			log.Printf("accounts: moving %s: %v", from, err)
		}
	}
	if left, _ := os.ReadDir(old); len(left) == 0 {
		_ = os.Remove(old)
	}
}

// signOutClaudeHome signs the Claude account in use out of magpie's folder
// for it: its .credentials.json, and the profile that names it. The
// folder stays, for the next account to be signed in to.
func signOutClaudeHome() error {
	release, err := claudeRefreshLocks()
	if err != nil {
		return err
	}
	defer release()
	clearClaudeDir(appdir.ClaudeDir())
	forgetClaudeCredential()
	forgetClaudeStatus()
	unlock, err := claudeConfigLock()
	if err != nil {
		return err
	}
	defer unlock()
	m, err := readClaudeProfile()
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if _, ok := m["oauthAccount"]; !ok {
		return nil
	}
	delete(m, "oauthAccount")
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(claudeProfilePath(), append(b, '\n'))
}

// forgetCursorLogin signs cursor-agent out of magpie's folder for it, as
// `cursor-agent logout` leaves it: its auth.json and settings go, the
// account itself is untouched. A sign-in in cursor-agent's own folder,
// the machine's, is never one magpie removes.
func forgetCursorLogin(_, user string) (savedLogin, error) {
	if !ownAccountHomes() {
		return savedLogin{}, fmt.Errorf("no saved cursor account %q", user)
	}
	dir := filepath.Join(cursorHome(), "cursor")
	for _, f := range []string{"auth.json", "cli-config.json"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) {
			return savedLogin{}, err
		}
	}
	forgetCursorStatus()
	ForgetAccounts()
	return savedLogin{}, nil
}

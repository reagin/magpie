package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

// InUseLogin is the account of an agent's the gateway goes to first: the
// one the agent is signed in to, unless it is paused or has used its
// allowance up — then the next one on that still has room — else the first
// other one on; "" when the agent has none.
// Kept signed in to one of the user's choosing, it is the first in the
// order that is in use.
func InUseLogin(agent string) string {
	return inUseLogin(agent, loginRoom(agent))
}

// FirstLogin is the account of an agent's first in the gateway's order,
// as InUseLogin, by the order alone: the one the agent is signed in to
// unless it is paused, else the first other one on; kept signed in to one
// of the user's choosing, the first on in the order (#1957). An account
// spent is still named, so a list that names it isn't rewritten each time
// an allowance is read. "" when the agent has none, or is none whose
// own sign-in is paused for its others (Claude Code's and Codex's).
func FirstLogin(agent string) string {
	if !slices.Contains(loginAgents, agent) {
		return ""
	}
	return inUseLogin(agent, nil)
}

func inUseLogin(agent string, room func(user string) (known, spent bool)) string {
	ls := Logins(agent)
	if keptAs(agent) != "" {
		for _, l := range ls {
			if (l.Active || l.On) && !l.Paused && l.Lapsed == "" {
				return l.User
			}
		}
	}
	return inUseOf(ls, room)
}

func inUseOf(ls []Login, room func(user string) (known, spent bool)) string {
	for _, l := range ls {
		if (l.Active || l.first) && !l.Paused {
			// The account the agent is signed in to leads, but magpie moves
			// the sign-in only every few minutes (SwitchWhenSpent, and for
			// the agents it signs in at all), while the gateway moves its
			// requests as soon as an account is spent. So the one in use can
			// still be spent here; the menu bar watching it would show an
			// allowance already gone. When the account the agent is on has
			// used up, and another is on with room, the gateway goes to that
			// one, so report it. An allowance not known is never taken for
			// spent, so a single account or a read that failed is left as it
			// was. room is nil where the caller has no allowances to weigh.
			if room != nil {
				if known, spent := room(l.User); known && spent {
					if next, ok := nextWithRoom(ls, l.User, room); ok {
						return next
					}
				}
			}
			return l.User
		}
	}
	for _, l := range ls {
		if l.On && !l.Paused {
			return l.User
		}
	}
	return ""
}

// nextWithRoom is the account inUseOf moves to when the one in use is spent:
// the first other one the gateway could take a request to — on, not paused,
// not lapsed — whose allowance is known and not spent, the spares NextLogin
// picks among. ok is false when none has room, and the account in use is
// kept.
func nextWithRoom(ls []Login, spent string, room func(user string) (known, spent bool)) (string, bool) {
	for _, l := range ls {
		if !l.On || l.Paused || l.Lapsed != "" || strings.EqualFold(l.User, spent) {
			continue
		}
		if known, used := room(l.User); known && !used {
			return l.User, true
		}
	}
	return "", false
}

// loginRoom weighs an account against the share the gateway counts it spent
// at (loginSwitching, the same SpentShareOf its routing). It reads the
// allowances the gateway routes by, so the account reported as in use and
// the one the gateway sends to agree on which is out (#209), and the menu
// bar's "account in use" card follows the gateway rather than the sign-in
// that lags behind it.
func loginRoom(agent string) func(user string) (known, spent bool) {
	al := Allowances(agent)
	share, _ := loginSwitching(agent)
	now := time.Now()
	return func(user string) (bool, bool) {
		a, ok := al[user]
		if !ok {
			return false, false // not read yet: unknown, never taken for spent
		}
		// The account-wide windows (For's "" model), as the gateway's
		// usedPast does; a window whose reset passed is empty again there.
		used, _ := a.For("", now)
		return true, used >= share
	}
}

// SwitchLogin signs an agent in to a remembered account. Codex sessions
// that are already running keep the account they started with until they
// restart; so does Codex's background app-server, which new Codex sessions
// attach to (CodexDaemonStale says when it is). Claude Code's take the new
// sign-in up as they run, and since 2.1.32x a session records the account
// it began on (its transcript's "session-owner" line): one resumed or
// running under another may stop and ask, Copy to … and continue going on
// in a copy under the new account. That is Claude Code's own guard, never
// answered or rewritten here. Nothing magpie does by itself moves the
// sign-in of a Claude Code on the gateway (claudeOnGateway); a switch the
// user makes there asks only while it keeps its own claude.ai sign-in.
func SwitchLogin(agent, user string) error {
	if settings.AccountDiscoveryOff() {
		return errAccountDiscoveryOff
	}
	// the user's own choice: magpie doesn't sign the agent back in to the
	// account it moved it off
	if slices.Contains(loginAgents, agent) {
		setLoginReturn(agent, codex.LoginReturn{})
	}
	if err := switchLogin(agent, user); err != nil {
		return err
	}
	servedMoved()
	return nil
}

func switchLogin(agent, user string) error { return switchLoginBy(agent, user, false) }

// switchLoginBy is switchLogin, byMagpie saying magpie made the switch by
// itself (SwitchWhenSpent) rather than the user: the Codex app is then
// restarted to follow it only when the user asked for that (RestartApp).
func switchLoginBy(agent, user string, byMagpie bool) error {
	if pp, ok := pluginOfAgent(agent); ok {
		return switchPluginLogin(pp, user)
	}
	switch agent {
	case "copilot":
		return switchCopilotLogin(user)
	case ChatGPTAPIID:
		return switchSIWCLogin(user)
	case "gemini", "antigravity":
		if agent == "antigravity" && BuiltinRetired(agent) {
			// its saved list serves nothing: agy's sign-in is agy-cli's
			id, err := AntigravitySwitchesAs()
			if err != nil {
				return err
			}
			if id != agent {
				return switchLoginBy(id, user, byMagpie)
			}
		}
		return switchGoogleLogin(agent, user)
	}
	from, err := switchSavedLogin(agent, user)
	if err == nil && agent == "codex" && from != "" {
		noteCodexSwitchBy(from, user, byMagpie)
	}
	if err == nil && agent == "claude" {
		// the account's own way out goes with it (#1807)
		if p, perr := SyncClaudeProxyEnv(user); perr != nil {
			log.Printf("claude: writing %s's proxy to settings.json: %v", user, perr)
		} else if p != "" {
			log.Printf("claude: Claude Code sessions started from now on go through %s's proxy %s", user, netproxy.Redact(p))
		}
	}
	return err
}

// switchSavedLogin puts a Codex or Claude Code account magpie saved into
// the agent's own store, and answers the account it replaced: "" when there
// was none, or the agent was on that one already.
func switchSavedLogin(agent, user string) (from string, _ error) {
	if agent == "claude" {
		// nor while Claude Code runs in the account's own directory for
		// magpie (inSavedClaudeDir), which may refresh it there
		mu := claude.DirRun(user)
		mu.Lock()
		defer mu.Unlock()
		// nor while another magpie process runs it there (#4532)
		if err := waitClaudeRuns(user); err != nil {
			return "", err
		}
	}
	// not while a saved account is being refreshed: the agent would be
	// given the refresh token that refresh is spending
	savedTokenMu.Lock()
	defer savedTokenMu.Unlock()
	if agent == "codex" {
		// nor while Codex's own sign-in is being refreshed
		// (codexTokenRenewing): the one saved below as the account being
		// replaced would hold the refresh token that refresh is spending,
		// and the refresh would write its account back over the switch
		codexMu.Lock()
		defer codexMu.Unlock()
	}
	loginsMu.Lock()
	defer loginsMu.Unlock()
	ls := readLogins()
	var target *savedLogin
	for i := range ls {
		if ls[i].Agent == agent && strings.EqualFold(ls[i].User, user) {
			target = &ls[i]
		}
	}
	if target == nil {
		return "", fmt.Errorf("no saved %s account %q", agent, user)
	}
	if home := codexHeldIn(*target); home != "" {
		// Codex there keeps it signed in and refreshes it: a copy in
		// ~/.codex would be a second holder of one refresh token, and
		// whichever refreshed first would sign the other out
		return "", fmt.Errorf("%s is signed in to Codex in %s: run Codex there (CODEX_HOME=%s codex) to use it, or turn it on for magpie's requests", target.User, home, home)
	}
	// the setup-token account Claude Code itself uses now, if magpie has
	// it use one (claude_token_env.go): its stored sign-in is then not
	// the one it is on
	tokenFrom := ""
	if agent == "claude" {
		tokenFrom = claudeTokenUserIn(ls, claudeTokenInUse())
	}
	if tok := claude.SetupToken(target.Auth); agent == "claude" && tok != "" {
		// no sign-in to put in its store: Claude Code is given the token
		// in its settings.json's env, over its stored sign-in, which stays
		if why := claudeSignedOut(*target); why != "" {
			return "", fmt.Errorf("%s: %s", target.User, why)
		}
		if strings.EqualFold(tokenFrom, target.User) {
			return "", nil
		}
		from = tokenFrom
		if from == "" {
			if live, ok := liveLogin(agent); ok {
				from = live.User
			}
		}
		if err := setClaudeEnvToken(tok); err != nil {
			return "", err
		}
		loginsSeenAt.Store(0)
		forgetAccountCaches()
		return from, nil
	}
	if agent == "codex" && target.AccessOnly {
		return "", fmt.Errorf(codex.ErrAccessOnlySwitch, target.User)
	}
	if agent == "claude" {
		// as Claude Code keeps it, if it has run on the account beside the
		// one it is signed in to; never one that can't be used, which
		// Claude Code would only be refused on
		_, changed, err := syncClaudeDir(target)
		if err != nil {
			return "", err
		}
		if why := claudeSignedOut(*target); why != "" {
			if changed {
				_ = writeLogins(ls)
			}
			return "", fmt.Errorf("%s: %s", target.User, why)
		}
	}
	want := *target
	if agent == "claude" {
		// not while Claude Code refreshes its sign-in: the one read below
		// to keep would be the refresh token that refresh is spending
		// (#4532). Held till the new sign-in is written, so the refresh
		// that follows starts from it.
		release, err := claudeRefreshLocks()
		if err != nil {
			return "", err
		}
		defer release()
		// the credentials as Claude Code has them this moment, not as last
		// looked at: one it refreshed since has a new refresh token and the
		// old one is dead (0xAncientTwo on X: signed out again and again)
		forgetClaudeCredential()
	}
	if live, ok := liveLogin(agent); ok {
		if strings.EqualFold(live.User, want.User) {
			if tokenFrom == "" {
				return "", nil
			}
			// signed in to it still: the setup-token goes, and Claude
			// Code is on its sign-in again
			if err := setClaudeEnvToken(""); err != nil {
				return "", err
			}
			loginsSeenAt.Store(0)
			forgetAccountCaches()
			return tokenFrom, nil
		}
		from = live.User
		// the credentials being replaced, as fresh as the agent has them;
		// in use still if the one taking over was: it is next in line now
		live.Seen = time.Now().UTC().Truncate(time.Second)
		ls = upsertLogin(ls, live)
		for i := range ls {
			if ls[i].Agent == agent && strings.EqualFold(ls[i].User, live.User) {
				ls[i].On, ls[i].Paused, ls[i].OffUntil = want.On, false, want.OffUntil
			}
		}
		if err := writeLogins(ls); err != nil {
			return "", err
		}
	}
	var err error
	switch agent {
	case "codex":
		// where Codex's config.toml keeps it (#2367); never over a sign-in
		// there that couldn't be read
		err = saveCodexLogin(codexHome(), want.Auth)
	case "claude":
		// magpie's setup-token out of its settings.json first, or Claude
		// Code would stay on that over the sign-in; one that can't be
		// taken out (settings.json unreadable) leaves it where it is
		if err = setClaudeEnvToken(""); err != nil {
			break
		}
		if tokenFrom != "" {
			from = tokenFrom
		}
		if err = putClaudeLogin(want); err == nil {
			// Claude Code's own now: its only holder
			forgetClaudeDir(want.User)
			claude.NoteHandedOver(want.User)
		}
	default:
		err = fmt.Errorf("%s accounts can't be switched", agent)
	}
	if err != nil {
		return "", err
	}
	loginsSeenAt.Store(0)
	forgetAccountCaches()
	return from, nil
}

// putClaudeLogin signs Claude Code in to l. The caller holds Claude Code's
// refresh locks (claudeRefreshLocks).
func putClaudeLogin(l savedLogin) error {
	if claude.SetupToken(l.Auth) != "" {
		return fmt.Errorf(claude.ErrTokenSwitch, l.User)
	}
	c, ok := parseClaudeCredentials(l.Auth)
	if !ok {
		return errors.New("the saved Claude Code sign-in is unreadable")
	}
	_, loc, found := readClaudeCredential()
	if !found {
		// signed out: put it where Claude Code keeps it
		dir := appdir.ClaudeDir()
		loc = claudeCredentialLocation{path: filepath.Join(dir, ".credentials.json")}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			// Claude Code never run here yet
			return err
		}
	}
	if err := saveClaudeCredential(loc, c); err != nil {
		return err
	}
	if len(l.Profile) == 0 {
		return nil
	}
	// read and written back under the lock Claude Code saves the file
	// under, or a save of its own between the two is lost
	release, err := claudeConfigLock()
	if err != nil {
		return err
	}
	defer release()
	m, err := readClaudeProfile()
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		m = map[string]any{}
	}
	d := json.NewDecoder(bytes.NewReader(l.Profile))
	d.UseNumber()
	var acct map[string]any
	if err := d.Decode(&acct); err != nil {
		return err
	}
	m["oauthAccount"] = acct
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(claudeProfilePath(), append(b, '\n'))
}

// switchable is an account magpie signs an agent in to by itself: not a
// Claude setup-token one, which Claude Code is switched to by the user
// alone (claude_token_env.go: its allowance can't be read, so magpie
// can't tell when to move off or back), nor a ChatGPT account Codex
// keeps in another folder (codexHeldIn).
func switchable(l Login) bool { return !l.Token && !l.AccessOnly && l.home == "" }

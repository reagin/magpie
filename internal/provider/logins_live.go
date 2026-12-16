package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

// codexAuthPath is Codex's sign-in, under its home (appdir.CodexHome).
func codexAuthPath() string { return filepath.Join(appdir.CodexHome(), "auth.json") }

// CodexAPIKeySignedIn says Codex itself is signed in with an OpenAI
// API key rather than a ChatGPT account (auth.json's auth_mode): its
// sign-in is a key's, and spends no account a gateway key's list
// governs.
func CodexAPIKeySignedIn() bool {
	b, _, err := readCodexLogin(codexHome())
	if err != nil {
		return false
	}
	var a codexAuth
	return json.Unmarshal(b, &a) == nil && a.AuthMode == "apikey"
}

// claudeProfilePath is Claude Code's global state file, which holds the
// signed-in account's identity next to much else.
func claudeProfilePath() string {
	if dir := appdir.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

func readClaudeProfile() (map[string]any, error) {
	b, err := readAccountFile(claudeProfilePath())
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // numbers go back exactly as they came
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// claudeProfileAccount is the account ~/.claude.json says Claude Code is
// signed in to, read again only when the file changes: it is large, and a
// page asks for it for every provider it lists. It must not be changed.
func claudeProfileAccount() (map[string]any, bool) {
	if settings.AccountDiscoveryOff() {
		return nil, false
	}
	acct, err := filememo.Read("claude account", claudeProfilePath(), parseClaudeAccount)
	return acct, err == nil && acct != nil
}

// parseClaudeAccount is the oauthAccount of a Claude Code state file,
// numbers kept as written. The file runs to hundreds of KB and Claude
// Code rewrites it all through a session: it is scanned in place, and
// only the account (under 1 KB) is decoded, not the file copied into a
// decoder's buffer first.
func parseClaudeAccount(b []byte) (map[string]any, error) {
	var m struct {
		OAuthAccount json.RawMessage `json:"oauthAccount"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if len(m.OAuthAccount) == 0 {
		return nil, nil
	}
	var acct map[string]any
	d := json.NewDecoder(bytes.NewReader(m.OAuthAccount))
	d.UseNumber()
	err := d.Decode(&acct)
	return acct, err
}

// ClaudeTrustedProjects are the projects keys of the folders the user
// told Claude Code to trust (hasTrustDialogAccepted), in the state file of
// the account it is signed in to (claudeProfilePath, so CLAUDE_CONFIG_DIR's
// when set), read again only when the file changes. Only read, never
// written: the answers are the user's. A file that isn't there trusts
// nothing; one that can't be read or parsed, which Claude Code may be
// writing, or account discovery turned off, is an error: unknown. What it
// returns is shared and must not be changed.
func ClaudeTrustedProjects() (map[string]bool, error) {
	if settings.AccountDiscoveryOff() {
		return nil, errAccountDiscoveryOff
	}
	trusted, err := filememo.Read("claude trusted projects", claudeProfilePath(), func(b []byte) (map[string]bool, error) {
		var m struct {
			Projects map[string]struct {
				Trusted any `json:"hasTrustDialogAccepted"`
			} `json:"projects"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		out := map[string]bool{}
		for k, p := range m.Projects {
			// Claude Code counts only true (=== true, or truthy: a
			// bool either way in what it writes)
			if t, _ := p.Trusted.(bool); t {
				out[k] = true
			}
		}
		return out, nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	return trusted, err
}

// claudeSignedInUser names the account Claude Code is signed in to, by the
// one name both the account (claudeAccount) and its saved login (liveLogin)
// go by: ~/.claude.json's, or status, what `claude auth status` said, when
// that has none. plan is the credentials', or else the CLI's; acct is the
// profile it was named from.
func claudeSignedInUser(plan, statusPlan, status string) (user string, acct map[string]any) {
	if plan == "" {
		plan = statusPlan
	}
	if acct, ok := claudeProfileAccount(); ok {
		if email, _ := acct["emailAddress"].(string); strings.TrimSpace(email) != "" {
			return claudeUser(strings.TrimSpace(email), plan, acct), acct
		}
	}
	return status, nil
}

// savedButSignedOut is, for each agent with accounts saved in magpie that
// isn't signed in where magpie looks, why none of them is offered: they
// are served beside the account the agent is signed in to, and there is
// none.
func savedButSignedOut() []Exclusion {
	ls := readLogins()
	saved := map[string]int{}
	users := map[string][]string{}
	for _, l := range ls {
		saved[l.Agent]++
		users[l.Agent] = append(users[l.Agent], l.User)
	}
	var out []Exclusion
	for _, a := range loginAgents {
		// Claude Code signed out, its saved accounts are served all the
		// same (claudeStandIn)
		if saved[a] == 0 || a == "claude" {
			continue
		}
		if _, ok := liveLogin(a); ok {
			continue
		}
		// Codex signed out, an account kept access token only is served
		// in its place, the others on behind it (codexStandIn, #6141)
		if a == "codex" {
			if _, ok := codexStandIn(ls); ok {
				continue
			}
		}
		n := "1 account is"
		if saved[a] > 1 {
			n = fmt.Sprintf("%d accounts are", saved[a])
		}
		out = append(out, Exclusion{Agent: a, SignedOut: true, Users: users[a],
			Why: fmt.Sprintf("%s saved in magpie, and they are only offered beside the account Codex is signed in to. %s", n, codexSignedOutWhy())})
	}
	return out
}

// codexSignedOutWhy says why magpie sees no Codex sign-in: none where
// Codex's config.toml keeps it, or one kept where magpie doesn't read it
// (#2312, #2367, Dony2050), and what to do.
func codexSignedOutWhy() string {
	_, _, err := readCodexLogin(codexHome())
	var se *codex.StoreError
	if !errors.As(err, &se) {
		return fmt.Sprintf("Codex isn't signed in here (nothing in %s). Sign in (codex login) with this HOME.", codexAuthPath())
	}
	if se.Setting.Mode == "ephemeral" {
		return se.Error() + ". Set cli_auth_credentials_store = \"file\" there and sign in again (codex login)."
	}
	return se.Error() + fmt.Sprintf(": here it reads only %s. Set cli_auth_credentials_store = \"file\" there and sign in again (codex login).", codexAuthPath())
}

// liveLogin reads the account an agent is signed in to now.
func liveLogin(agent string) (savedLogin, bool) {
	if settings.AccountDiscoveryOff() {
		return savedLogin{}, false
	}
	switch agent {
	case "codex":
		return codexLoginIn(codexHome())
	case "claude":
		c, _, ok := claudeCredential()
		if !ok {
			return savedLogin{}, false
		}
		b, err := c.marshal()
		if err != nil {
			return savedLogin{}, false
		}
		// credentials a logout left behind are not a sign-in: Claude Code
		// says so, and the account is not a provider either (claudeAccount)
		user, plan, signedOut := claudeIdentity()
		if signedOut {
			return savedLogin{}, false
		}
		l := savedLogin{Agent: agent, Auth: b}
		var acct map[string]any
		if l.User, acct = claudeSignedInUser(c.OAuth.SubscriptionType, plan, user); acct != nil {
			l.Profile, _ = json.Marshal(acct)
			l.HeldAs = claudeProfileKey(l.Profile)
		}
		l.Plan = claudeLivePlan(c, "", acct)
		if l.User == "" {
			return savedLogin{}, false
		}
		return claudeSignInOwner(readLogins(), l), true
	}
	return savedLogin{}, false
}

// CodexSignInPlan is the plan of the ChatGPT account this machine's Codex
// is signed in to, as its ID token's chatgpt_plan_type names it ("free",
// "plus", "pro" …), "" when Codex isn't signed in or it can't be read.
// Codex's auto-review follows the session on a Free plan by default
// (codexcat.AutoReviewModel).
func CodexSignInPlan() string {
	l, _ := liveLogin("codex")
	return l.Plan
}

// CodexSignInWho names the ChatGPT account this machine's Codex is signed
// in to now and its plan, "" when it isn't: what the backend's model list
// (CodexLiveList) is the list of. A Pro account lists models a Plus one
// doesn't (chzbz on X: GPT-6.1 Sol).
func CodexSignInWho() string {
	l, ok := liveLogin("codex")
	if !ok {
		return ""
	}
	return l.User + "\x00" + l.Plan
}

// CodexSignInListed is the models the account Codex is signed in to listed
// when magpie last asked for its list (KeepAccountsListed), and when that
// was; ok is false while none is kept. The Codex app's list beside the
// sign-in (gateway.CodexDesktopCatalog) is the same backend's list for the
// same account, asked apart: one older than this that lacks a model this
// has is asked for again, or the app's picker went without a model
// magpie's own lists had (ANAGABRIELRLki on X: GPT-6.2 Astra).
func CodexSignInListed() (ids []string, fetched time.Time, ok bool) {
	l, found := liveLogin("codex")
	if !found {
		return nil, time.Time{}, false
	}
	ms, at, ok := catalog.Live(accountModels("codex", l.User))
	if !ok {
		return nil, time.Time{}, false
	}
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	return ids, at, true
}

// codexLoginIn is the ChatGPT account Codex is signed in to in its folder
// home, as Codex keeps it there (auth.json).
func codexLoginIn(home string) (savedLogin, bool) {
	b, _, err := readCodexLogin(home)
	if err != nil {
		return savedLogin{}, false
	}
	// read once for the bytes, as codexWho is: liveLogin is asked from
	// four loops at rest, each a parse and a JWT decode of one auth.json
	w := codexLogins.of(b, func() [2]string {
		var a codexAuth
		if json.Unmarshal(b, &a) != nil || a.Tokens.AccessToken == "" || a.AuthMode == "apikey" {
			return [2]string{}
		}
		id := jwtClaims(a.Tokens.IDToken)
		user := codexUser(id)
		if user == "" {
			user = a.Tokens.AccountID
		}
		return [2]string{user, claimString(id, "https://api.openai.com/auth", "chatgpt_plan_type")}
	})
	user := w[0]
	if user == "" {
		return savedLogin{}, false
	}
	l := savedLogin{Agent: "codex", User: user, Plan: w[1], Auth: json.RawMessage(bytes.TrimSpace(b))}
	l.User = codexLiveName(user, l.Auth)
	return l, true
}

var codexLogins authMemo[[2]string]

// codexOtherHomes are the user's Codex folders but the one magpie and
// Codex run with (appdir.CodexHomes): one ChatGPT account each, Codex run
// in it with CODEX_HOME set.
func codexOtherHomes() []string {
	if ownAccountHomes() {
		// gateway: no Codex folder of the user's is read (account_homes.go)
		return nil
	}
	return appdir.CodexHomes()[1:]
}

// codexHomeLogins are the accounts Codex is signed in to in the user's
// other Codex folders, each with its folder as Home: one Codex keeps
// signed in itself, as it does the one in ~/.codex. The one ~/.codex is
// signed in to is that one's, wherever else it is too, and an account in
// two other folders is the first's. A folder's sign-in the user removed
// from magpie is passed over (codexSetAside); with that record unreadable,
// which ones were removed is unknown, and none is read this time.
func codexHomeLogins(live savedLogin, haveLive bool) []savedLogin {
	aside, err := readCodexAside()
	if err != nil {
		return nil
	}
	var out []savedLogin
	for _, home := range codexOtherHomes() {
		l, ok := codexLoginIn(home)
		if !ok || haveLive && sameLogin(live, l) || slices.ContainsFunc(out, func(o savedLogin) bool { return sameLogin(o, l) }) {
			continue
		}
		l.Home = home
		if codexSetAside(l, aside) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// codexHeldIn is the other Codex folder the saved account l is signed in
// to now, as rememberLogins recorded it in Home: the same login, or the
// same refresh token. "" when it is in none.
func codexHeldIn(l savedLogin) string {
	if l.Agent != "codex" || l.Home == "" || ownAccountHomes() {
		return ""
	}
	in, ok := codexLoginIn(l.Home)
	if !ok {
		return ""
	}
	if sameLogin(in, l) || sameRefresh(in.Auth, l.Auth) {
		return l.Home
	}
	return ""
}

// rememberLogins saves the accounts the agents are signed in to now. The
// copy of an active account is only a bookmark: the agent keeps refreshing
// its own, and a switch saves that fresher one first.
// accountRemoved: the user removed the agent's account from magpie, which
// then neither saves its sign-ins nor keeps them renewed.
func accountRemoved(agent string) bool {
	return slices.ContainsFunc(storedFile().Providers, func(p Provider) bool { return p.ID == agent && p.Hidden })
}

func rememberLogins(force bool) {
	if settings.AccountDiscoveryOff() {
		return
	}
	// the time first, and the lock only for a look that is due: taken
	// first, every ask (each list of accounts, each page's read) made and
	// locked logins.json.lock, ~370 times in a start's first 25s on
	// Windows, where an antivirus' filter driver works on each (#1665)
	if !force && !loginsLookDue() {
		return
	}
	loginsMu.Lock()
	defer loginsMu.Unlock()
	// another ask may have looked while this one waited for the lock
	if !force && !loginsLookDue() {
		return
	}
	loginsSeenAt.Store(time.Now().UnixNano())
	was := readLogins()
	ls := slices.Clone(was)
	now := time.Now().UTC().Truncate(time.Second)
	changed := false
	for _, agent := range loginAgents {
		if accountRemoved(agent) {
			continue
		}
		l, ok := liveLogin(agent)
		if agent == "codex" {
			// Codex's other folders' accounts (phantom3792 on X: only the
			// default profile's account read a quota)
			for _, h := range codexHomeLogins(l, ok) {
				h.Seen = now
				ls = upsertLogin(ls, h)
				changed = true
			}
		}
		if !ok {
			// half-written as Claude Code rewrites it on Windows: unknown,
			// not a sign-out (claudeSignInUnsure)
			if agent == "claude" && !claudeSignInUnsure() && claudeLoggedOut(ls) {
				changed = true
			}
			continue
		}
		l.Seen = now
		if agent == "claude" {
			for i := range ls {
				ls[i].Held, ls[i].HeldAs = false, ""
			}
			l.Held = true
		}
		ls = upsertLogin(ls, l)
		changed = true
	}
	// every magpie run from a terminal is a new process, which the 30
	// seconds above don't hold for: one that would only move Seen on, and
	// that recently, writes nothing (#1674)
	if changed && !onlySeenMoved(was, ls, now) {
		_ = writeLoginsTold(ls, !sameButSeen(was, ls))
	}
}

// seenEvery is how often an account still signed in has the time it was
// last seen written, when nothing else of it changed.
const seenEvery = 10 * time.Minute

// onlySeenMoved says next is was with nothing changed but the times
// accounts were last seen, each of them less than seenEvery before now.
func onlySeenMoved(was, next []savedLogin, now time.Time) bool {
	return seenApart(was, next, func(a, b time.Time) bool {
		return !a.IsZero() && now.Sub(a) < seenEvery && !b.Before(a)
	})
}

// sameButSeen says that next differs from was in when accounts were last
// seen alone, however long ago.
func sameButSeen(was, next []savedLogin) bool {
	return seenApart(was, next, func(a, b time.Time) bool { return !a.IsZero() })
}

// seenApart says that next is was with Seen moved, each move one that
// let allows.
func seenApart(was, next []savedLogin, let func(was, next time.Time) bool) bool {
	if len(was) != len(next) {
		return false
	}
	norm := func(ls []savedLogin) []savedLogin {
		out := slices.Clone(ls)
		for i := range out {
			out[i].ID = loginID(out[i])
		}
		sortLogins(out)
		return out
	}
	a, b := norm(was), norm(next)
	for i := range b {
		if a[i].ID != b[i].ID {
			return false
		}
		if !b[i].Seen.Equal(a[i].Seen) {
			if !let(a[i].Seen, b[i].Seen) {
				return false
			}
			b[i].Seen = a[i].Seen
		}
	}
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

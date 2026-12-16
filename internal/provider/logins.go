package provider

// Several subscriptions per agent. magpie keeps following each agent's own
// sign-in; it also remembers every Codex and Claude Code account it has
// seen signed in, so the user can switch back to one without signing in
// again. A switch moves the saved credentials into the agent's own store
// and saves the ones they replace, so each account's refresh token lives in
// exactly one place: the vendor rotates it on every refresh, and two holders
// of the same one would sign each other out.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/platform/filelock"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/provider/workbuddy"
	"github.com/yetone/magpie/internal/settings"
)

// Login is a remembered subscription account, without its secrets.
type Login struct {
	Agent  string    `json:"agent"`
	User   string    `json:"user"`
	Plan   string    `json:"plan,omitempty"`
	Seen   time.Time `json:"seen"`
	Active bool      `json:"active"` // the agent is signed in to this one now
	On     bool      `json:"on"`     // in use: the active one, or next in line
	// Lapsed says the vendor refused to refresh a saved account's sign-in:
	// it has to be signed in again before it can be used.
	Lapsed string `json:"lapsed,omitempty"`
	// Until is when the account's paid plan ends, as its sign-in says (a
	// ChatGPT one's chatgpt_subscription_active_until, codexUntil): nil
	// when it doesn't, or names a time gone by.
	Until *time.Time `json:"until,omitempty"`
	// Own is the agent's own sign-in, which magpie only reads: removed, it
	// is hidden rather than deleted (side_logins.go).
	Own bool `json:"own,omitempty"`
	// Paused is the account the agent is signed in to, passed over by the
	// gateway while another is on (savedLogin.Paused).
	Paused bool `json:"paused,omitempty"`
	// Returns is the account magpie signed the agent out of when it was
	// spent, and signs it back in to once it has room again (#408).
	Returns bool `json:"returns,omitempty"`
	// Token is a Claude account added by a setup-token: magpie's
	// requests use it, and Claude Code itself only through its
	// settings.json (Uses).
	Token bool `json:"token,omitempty"`
	// Uses is the setup-token account Claude Code itself uses now, its
	// token put in its settings.json by magpie (claude_token_env.go). The
	// account Claude Code's stored sign-in is (Active) stays as it is.
	Uses bool `json:"uses,omitempty"`
	// AccessOnly is a ChatGPT account kept access token only
	// (codex_access_only.go): magpie never renews its sign-in, nor signs
	// Codex in to it.
	AccessOnly bool `json:"accessOnly,omitempty"`
	// OffUntil is when an account the user stopped using for a while is
	// used again by itself (login_off_until.go); nil for one that is on,
	// or off until turned on again.
	OffUntil *time.Time `json:"offUntil,omitempty"`

	// first is the saved account served in the place of the agent's own
	// while it is signed out: Claude's (claudeStandIn), or a Codex one
	// kept access token only (codexStandIn).
	first bool
	// home is the other Codex folder a ChatGPT account is signed in to
	// in, Codex's own there (codexHomeLogins): not one to switch ~/.codex to.
	home string
}

type savedLogin struct {
	// ID is the account's stable id (#905): set once it is written, and
	// kept as it is when the account is renamed or its plan changes — a
	// gateway key held to accounts names it by this, not by a name that
	// moves. Until the logins are next written, one made of the name
	// stands in, so an entry made before stands.
	ID string `json:"id,omitempty"`
	// Order is the user-arranged routing order within this agent. Zero keeps
	// the original alphabetical order for accounts not arranged yet.
	Order     int       `json:"order,omitempty"`
	Agent     string    `json:"agent"`
	User      string    `json:"user"`
	Plan      string    `json:"plan,omitempty"`
	AccessSKU string    `json:"accessSku,omitempty"`
	Seen      time.Time `json:"seen"`
	// On puts the account in use beside the one the agent is signed in to:
	// requests go to it when that one is out of quota (see logins_on.go).
	On bool `json:"on,omitempty"`
	// Auth is the agent's credential blob as the agent stores it: Codex's
	// auth.json, Claude Code's .credentials.json.
	Auth json.RawMessage `json:"auth"`
	// Profile is Claude Code's oauthAccount from .claude.json, which says
	// whose credentials those are.
	Profile json.RawMessage `json:"profile,omitempty"`
	// Home is where a Grok account magpie signed in keeps its sign-in; the
	// Grok CLI's own account has none (see grok_accounts.go). First puts a
	// Grok or Copilot account ahead of the agent's own (side_logins.go).
	Home  string `json:"home,omitempty"`
	First bool   `json:"first,omitempty"`
	// Project is the Google Cloud project a Gemini CLI or Antigravity
	// account's requests go to, when the user named one (google.go).
	Project string `json:"project,omitempty"`
	// Renewed is when magpie last refreshed a saved account's sign-in (a
	// Claude one: when Claude Code last refreshed it, or ran on it for the
	// keep-alive), and Lapsed why the vendor last refused to (logins_on.go,
	// keepalive.go).
	Renewed time.Time `json:"renewed,omitzero"`
	Lapsed  string    `json:"lapsed,omitempty"`
	// AccessOnly keeps a ChatGPT account access token only: its sign-in
	// is never refreshed, which would sign out the place it came from
	// (codex_access_only.go).
	AccessOnly bool `json:"accessOnly,omitempty"`
	// Refused is the Claude credential Anthropic refused (its version, in
	// claude_auth.go): Lapsed holds while the account has that one, and
	// says nothing of the one it is refreshed or signed in to next.
	Refused string `json:"refused,omitempty"`
	// Hidden is the agent's own sign-in removed in magpie, with the mark
	// of the sign-in it was (side_logins.go): it is listed and tried no
	// more until the agent signs in anew. The agent's files stay as they are.
	Hidden string `json:"hidden,omitempty"`
	// Paused is set on the account the agent is signed in to when the user
	// paused it in magpie (#263): the gateway passes over it while another
	// of the agent's accounts is on, the agent staying signed in to it.
	Paused bool `json:"paused,omitempty"`
	// OffUntil is when an account turned off (On) or paused (Paused) for
	// a while is used again, RFC 3339 (login_off_until.go). A string, so
	// one that doesn't read never fails the whole file: it reads as due.
	OffUntil string `json:"offUntil,omitempty"`
	// Held is the Claude account Claude Code itself was signed in to when
	// magpie last looked: its saved copy is that very sign-in, which
	// Claude Code's /logout revokes (claudeLoggedOut).
	Held bool `json:"held,omitempty"`
	// HeldAs is, on the Held account, the account ~/.claude.json named
	// when magpie last looked (claudeProfileKey): it can be another's, a
	// Claude Code started on that one writing its profile after a switch
	// (claudeSignInOwner). A sign-in renewed under that same profile is
	// the Held account's still (claudeRenewedHeld).
	HeldAs string `json:"heldAs,omitempty"`
	// was is the name a Copilot account read under a new one had in the
	// file (#1220): its per-account settings are still kept by it, and
	// move to the new one before the new name is written (renameSettled).
	was string
}

var (
	// loginsMu is held for every read of logins.json a change is made
	// from, and the write: in this magpie, and across magpies (#1674), so
	// a refresh the gateway writes is never written back over with what a
	// magpie run from a terminal read before it. Taken, it has logins.json
	// read afresh.
	loginsMu = filelock.Mutex{
		Path:   func() string { return loginsPath() + ".lock" },
		Locked: func() { filememo.Look(loginsPath()) },
	}
	// loginsSeenAt is when rememberLogins last looked at the agents'
	// sign-ins (UnixNano), 0 for not since this magpie started or since
	// a change made the next look due at once. It is read without
	// loginsMu, so a look not yet due takes no lock (#1665).
	loginsSeenAt atomic.Int64
)

// loginsLookDue says the 30 seconds since the last look are up.
func loginsLookDue() bool {
	at := loginsSeenAt.Load()
	return at == 0 || time.Since(time.Unix(0, at)) >= 30*time.Second
}

// switchable agents: those whose sign-in magpie can save and put back.
var loginAgents = []string{"claude", "codex"}

// loginID is the account's stable id (#905): the one saved with it, or a
// stand-in made of its name until the logins are next written — set then,
// and kept through renames.
func loginID(l savedLogin) string {
	if l.ID != "" {
		return l.ID
	}
	sum := sha256.Sum256([]byte("magpie login\n" + l.Agent + "\n" + accountKey(l.User)))
	return hex.EncodeToString(sum[:8])
}

// LoginID is the stable id of an agent's account known by its name
// (#905): the login's, kept through renames, or one made of the name
// for an account whose logins haven't been written since — and for an
// agent that keeps its accounts elsewhere, made of the name always.
func LoginID(agent, user string) string {
	for _, l := range readLogins() {
		if l.Agent == agent && accountKey(l.User) == accountKey(user) {
			return loginID(l)
		}
	}
	return loginID(savedLogin{Agent: agent, User: user})
}

func init() { codexcat.SignInPlan = CodexSignInPlan }

// SignedOut says that p is a signed-in account whose every account in use
// (on, or the one the agent is signed in to) has had its sign-in refused:
// listed, so it can be signed in again, but not "signed in". It is what
// the app's Providers row says as "{user} is signed out", for magpie
// providers and the TUI to say the same (LeeHom on Discord: Claude Code
// listed on two lapsed accounts).
func (p Provider) SignedOut() bool {
	if p.Account == nil {
		return false
	}
	ls := Logins(p.Account.Agent)
	if _, ok := PluginOf(p.ID); ok && p.IsPlugin() {
		ls = Logins(p.ID)
	}
	n := 0
	for _, l := range ls {
		if !l.On && !l.Active {
			continue
		}
		if l.Lapsed == "" {
			return false
		}
		n++
	}
	return n > 0
}

// Logins lists the remembered accounts of an agent ("" for every one),
// the active one flagged. A request lists an agent's once: /api/providers
// asks it of every provider, twice with its account models, and each
// took logins.json's lock, a file opened across magpies (a seventh of
// the list's CPU). The caller gets its own copy.
func Logins(agent string) []Login {
	return slices.Clone(heldOf("logins\x00"+agent, func() []Login { return loginsNow(agent) }))
}

// loginsRuns counts the lists Logins made (a test reads it).
var loginsRuns atomic.Int64

func loginsNow(agent string) []Login {
	loginsRuns.Add(1)
	if settings.AccountDiscoveryOff() {
		return nil
	}
	if pp, ok := pluginOfAgent(agent); ok {
		return pluginLoginList(pp)
	}
	var side []Login
	switch agent {
	case "copilot":
		return copilotLoginList()
	case ChatGPTAPIID:
		return siwcLoginList()
	case "gemini", "antigravity":
		return googleLoginList(agent)
	case "":
		// a plugin's accounts go by its provider's id (a moved built-in's
		// by the built-in's), the one in use first marked, as its own page
		// lists them
		byPlugin := map[string][]Login{}
		for _, pp := range plugin.Cached() {
			for _, l := range pluginLoginList(pp) {
				l.Agent = PluginID(pp.ID)
				byPlugin[pp.ID] = append(byPlugin[pp.ID], l)
			}
		}
		// a built-in moved onto its plugin lists its accounts there (an
		// agent's own sign-in, which the built-in still finds, too); a
		// retired one (no list) keeps its place, its plugin serving it
		for _, b := range []struct {
			id   string
			list func() []Login
		}{
			{"grok", nil}, {"copilot", copilotLoginList}, {"zcode", nil}, {"kiro", nil},
			{"devin", nil}, {"workbuddy", nil}, {workbuddy.AIID, nil}, {CommandCodePlanID, nil},
			{"qoder", nil}, {QoderCNID, nil}, {"zed", nil}, {"factory", nil},
			{MiMoID, nil}, {ChatGPTAPIID, siwcLoginList}, {"gemini", func() []Login { return googleLoginList("gemini") }},
			{"antigravity", func() []Login { return googleLoginList("antigravity") }},
		} {
			if !PluginServes(b.id) {
				side = append(side, b.list()...)
				continue
			}
			// a moved built-in's, from its plugin, where the built-in's stood
			side = append(side, byPlugin[b.id]...)
			delete(byPlugin, b.id)
		}
		// the other plugins' after them
		for _, pp := range plugin.Cached() {
			side = append(side, byPlugin[pp.ID]...)
			delete(byPlugin, pp.ID)
		}
	}
	rememberLogins(false)
	loginsMu.Lock()
	defer loginsMu.Unlock()
	active := map[string]string{}
	var liveCodex json.RawMessage
	for _, a := range loginAgents {
		if l, ok := liveLogin(a); ok {
			active[a] = l.User
			if a == "codex" {
				liveCodex = l.Auth
			}
		}
	}
	var out []Login
	ls := readLogins()
	if _, ok := active["claude"]; !ok && claudeSignInUnsure() {
		// read as Claude Code writes it: the account it held is still its own
		if u := claudeHeldUser(ls); u != "" {
			active["claude"] = u
		}
	}
	tokenUser := ""
	if agent == "" || agent == "claude" {
		tokenUser = claudeTokenUserIn(ls, claudeTokenInUse())
	}
	standIn := ""
	if _, ok := active["claude"]; !ok {
		// the one the provider is listed on (claudeStandInAccount), a
		// signed-out one too, which the row then says is signed out
		standIn = claudeListed(ls)
	}
	codexFirst := ""
	if _, ok := active["codex"]; !ok {
		// the one codexStandInAccount lists the provider on
		if l, ok := codexStandIn(ls); ok {
			codexFirst = l.User
		}
	}
	back := map[string]string{}
	for a, user := range active {
		// only where magpie goes back to it (returnsToFirst): a return
		// kept from before stays on record, for In order or KeepLogin
		if r, ok := loginReturnOf(a, user); ok && returnsToFirst(a) {
			back[a] = r.Back
		}
	}
	for _, l := range ls {
		if (agent != "" && l.Agent != agent) || sideAgent(l.Agent) || strings.HasPrefix(l.Agent, "plugin:") {
			continue
		}
		using := strings.EqualFold(active[l.Agent], l.User)
		first := l.Agent == "claude" && strings.EqualFold(standIn, l.User) ||
			l.Agent == "codex" && strings.EqualFold(codexFirst, l.User)
		lg := Login{Agent: l.Agent, User: l.User, Plan: l.Plan, Seen: l.Seen, Active: using, On: using || first || l.On,
			Paused: (using || first) && pausedOwn(ls, l.Agent, l.User), first: first}
		lg.OffUntil = offUntilOf(l, lg.On && !lg.Paused)
		if !using && l.Agent == "codex" {
			lg.home = l.Home
		}
		if l.Agent == "codex" {
			// from the sign-in Codex holds, where it holds this one: it
			// refreshes it there, and logins.json's copy may be older
			auth := l.Auth
			if using {
				auth = liveCodex
			} else if home := codexHeldIn(l); home != "" {
				// as long as there it is this account's workspace
				if in, ok := codexLoginIn(home); ok && !codexOtherWorkspace(l, in.Auth) {
					auth = in.Auth
				}
			}
			lg.Until = codexUntil(auth, time.Now())
		}
		if l.Agent == "claude" {
			lg.Lapsed = claudeSignedOut(l)
			lg.Token = claude.SetupToken(l.Auth) != ""
			lg.Uses = lg.Token && strings.EqualFold(tokenUser, l.User)
		} else {
			// the one in use too, its sign-in revoked (#1793)
			lg.Lapsed = revokedLapse(l)
		}
		if !using {
			if l.Agent != "claude" {
				lg.Lapsed = l.Lapsed
			}
			if l.Agent == "codex" && l.AccessOnly {
				lg.AccessOnly = true
				// run out with no request to say so yet: passed over now
				if lg.Lapsed == "" && accessOnlyExpired(l.Auth, time.Now()) {
					lg.Lapsed = codex.AccessOnlyLapse(l.User)
				}
			}
			lg.Returns = l.On && strings.EqualFold(back[l.Agent], l.User)
		}
		out = append(out, lg)
	}
	return append(out, side...)
}

// loginAgentName is a switchable agent's name as its accounts list says it.
func loginAgentName(agent string) string {
	switch agent {
	case "codex":
		return "Codex"
	case "claude":
		return "Claude Code"
	}
	return agent
}

// ForgetAccounts makes the next look at the accounts read them afresh, for
// a caller that changed a sign-in behind magpie's back (a test's home).
func ForgetAccounts() {
	loginsMu.Lock()
	loginsSeenAt.Store(0)
	loginsMu.Unlock()
	// an account asked for its list a moment ago is asked again: the
	// accounts read afresh may be others under the same id
	newFetches.Lock()
	clear(newFetches.m)
	newFetches.Unlock()
	forgetAccountCaches()
	// the revoked sign-ins known are read from logins.json again
	resetRevoked()
}

// forgetAccountCaches makes the next look at the accounts read them afresh.
func forgetAccountCaches() {
	Changed() // the providers a request holds (All)
	forgetClaudeCredential()
	forgetClaudeStatus()
	forgetCursorStatus()
	subscriptionUsageCache.Lock()
	subscriptionUsageCache.at = time.Time{}
	subscriptionUsageCache.data = nil
	subscriptionUsageCache.Unlock()
}

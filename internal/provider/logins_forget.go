package provider

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider/claude"
)

// forgetKept drops an account kept in logins.json (Claude's, Codex's, a
// retired built-in's). The one an agent is signed in to now would only be
// remembered again, so Codex and Claude Code are signed in to another of
// their accounts first (nextOnForget), as its Use would (StringKe, #4532:
// Claude's was refused while Codex's switched). Codex's last one is signed
// out instead, as `codex logout` does (mamba on Discord: a single Codex
// account couldn't be removed at all). Claude Code's last one that it can
// be signed in to is kept, and the removal refused (SignedInError, Only):
// magpie never signs the user's own Claude Code out. In magpie's own
// folders (account_homes.go) the last Claude account is signed out of them
// instead, as Codex's is.
func forgetKept(agent, user string) (savedLogin, error) {
	if agent == "claude" {
		// nor while a run is in the account's own directory: magpie's own
		// (a /usage, a warm-up) ends first, and another magpie process's
		// is refused past the wait (#4532's run marks) — the removal here
		// would take the directory from under that run (#3254)
		mu := claude.DirRun(user)
		mu.Lock()
		defer mu.Unlock()
		if err := waitClaudeRuns(user); err != nil {
			return savedLogin{}, err
		}
	}
	if agent == "codex" || agent == "claude" {
		// the account the agent is signed in to, with another saved: the
		// agent is signed in to that one first, as its Use would, and this
		// one is forgotten then, rather than Codex left signed out or the
		// removal refused (vincentzhang1_55530 on Discord: a Team account
		// removed beside a Plus one, and Codex was at its sign-in screen).
		// A switch that fails removes nothing: the agent is still on user.
		if next := nextOnForget(agent, user); next != "" {
			if err := SwitchLogin(agent, next); err != nil {
				return savedLogin{}, fmt.Errorf("%s is signed in to %s now, and signing it in to %s first failed, so %s is kept: %w", loginAgentName(agent), user, next, user, err)
			}
		}
	}
	gone, signedOut, err := forgetLogin(agent, user)
	if signedOut {
		// gone from the agent too: nothing of it is served any more
		ForgetAccounts()
	}
	return gone, err
}

// nextOnForget is the account an agent is signed in to in place of user,
// which is being removed: "" when it isn't signed in to user, or has no
// other saved that it can be signed in to (switchable). The first other in
// the order that is on, else one whose sign-in still holds, else any other.
func nextOnForget(agent, user string) string {
	ls := Logins(agent)
	if !slices.ContainsFunc(ls, func(l Login) bool { return l.Active && strings.EqualFold(l.User, user) }) {
		return ""
	}
	ls = slices.DeleteFunc(ls, func(l Login) bool { return !switchable(l) })
	for _, fit := range []func(Login) bool{
		func(l Login) bool { return l.On && !l.Paused && l.Lapsed == "" },
		func(l Login) bool { return l.Lapsed == "" },
		func(Login) bool { return true },
	} {
		for _, l := range ls {
			if !strings.EqualFold(l.User, user) && fit(l) {
				return l.User
			}
		}
	}
	return ""
}

func forgetLogin(agent, user string) (gone savedLogin, signedOut bool, err error) {
	loginsMu.Lock()
	defer loginsMu.Unlock()
	ls := readLogins()
	live, isLive := liveLogin(agent)
	isLive = isLive && strings.EqualFold(live.User, user)
	if isLive {
		other := slices.ContainsFunc(ls, func(l savedLogin) bool { return l.Agent == agent && !strings.EqualFold(l.User, user) })
		if agent == "claude" && !ownAccountHomes() {
			// Claude Code is never signed out: magpie serves its saved
			// accounts while it is signed out (claudeStandIn). Still on user, after a switch
			// to another (ForgetLogin): that one couldn't be signed in to.
			other = slices.ContainsFunc(ls, func(l savedLogin) bool {
				return l.Agent == agent && !strings.EqualFold(l.User, user) && claude.SetupToken(l.Auth) == ""
			})
			return savedLogin{}, false, &SignedInError{Agent: agent, User: user, Only: !other}
		}
		if agent == "claude" {
			// gateway: the account in use is in magpie's own folder
			// (account_homes.go), no sign-in of the machine's: it is
			// signed out of it, as Codex's is below
			if err := signOutClaudeHome(); err != nil {
				return savedLogin{}, false, err
			}
			signedOut = true
		} else {
			if agent == "codex" {
				// nor one Codex keeps in another folder, which ~/.codex
				// can't be signed in to (codexHeldIn)
				other = slices.ContainsFunc(ls, func(l savedLogin) bool {
					return l.Agent == agent && !strings.EqualFold(l.User, user) && codexHeldIn(l) == ""
				})
			}
			if agent != "codex" || other {
				return savedLogin{}, false, &SignedInError{Agent: agent, User: user}
			}
			// as `codex logout` does: auth.json goes (#2367)
			if err := deleteCodexLogin(codexHome()); err != nil {
				return savedLogin{}, false, err
			}
			signedOut = true
		}
	}
	for _, l := range ls {
		if l.Agent == agent && strings.EqualFold(l.User, user) {
			if home := codexHeldIn(l); home != "" {
				// it would be read again from there at the next look: that
				// folder's sign-in is set aside instead, its files left as
				// they are (charliepu's .codex-db-backup-…, which no Codex
				// runs in, refused with "codex logout")
				in, _ := codexLoginIn(home)
				if err := setCodexAside(home, in.Auth); err != nil {
					return savedLogin{}, false, fmt.Errorf("removing %s, signed in to Codex in %s: %w", l.User, home, err)
				}
			}
		}
	}
	out := ls[:0]
	found := false
	for _, l := range ls {
		if l.Agent == agent && strings.EqualFold(l.User, user) {
			found, gone = true, l
			continue
		}
		out = append(out, l)
	}
	if !found {
		if signedOut {
			return live, true, nil // signed in, not saved yet
		}
		return savedLogin{}, false, fmt.Errorf("no saved %s account %q", agent, user)
	}
	// the sign-out's vendor is asked to end the freshest copy of the sign-in
	// (SignOutLogin): the agent's own while it is in use, the saved one a
	// bookmark of it, and of a Claude account's, its folder's
	if isLive && claude.SetupToken(gone.Auth) == "" {
		gone.Auth = freshestSignIn(agent, gone.Auth, live.Auth)
	}
	if agent == "claude" {
		// a setup-token Claude Code uses: taken out of its settings.json,
		// and Claude Code is on its own sign-in again
		if err := claudeTokenGone(gone); err != nil {
			return savedLogin{}, false, fmt.Errorf("removing %s, which Claude Code uses: %w", user, err)
		}
		if c, ok := readClaudeDir(claudeAccountDir(user)); ok && claude.SetupToken(gone.Auth) == "" {
			if b, err := c.marshal(); err == nil {
				gone.Auth = freshestSignIn(agent, gone.Auth, b)
			}
		}
		forgetClaudeDir(user)
	}
	return gone, signedOut, writeLogins(out)
}

// freshestSignIn is the newer of two copies of one account's sign-in:
// other, the agent's own or its folder's, which the agent keeps refreshing,
// over saved, magpie's bookmark of it; of Claude's, whichever expires last.
func freshestSignIn(agent string, saved, other json.RawMessage) json.RawMessage {
	if len(other) == 0 {
		return saved
	}
	if agent == "claude" {
		a, aok := parseClaudeCredentials(saved)
		b, bok := parseClaudeCredentials(other)
		if aok && (!bok || b.OAuth.ExpiresAt < a.OAuth.ExpiresAt) {
			return saved
		}
	}
	return other
}

// SignedInError is ForgetLogin's refusal of the account an agent is
// signed in to now while it has another: that one is signed in to first
// (its Use), and this one removed then. Only is Claude Code's last account
// it can be signed in to, which magpie keeps rather than sign Claude Code
// out. The GUI says it in the reader's language (codes signed_in and
// signed_in_only).
type SignedInError struct {
	Agent, User string
	Only        bool
}

func (e *SignedInError) Error() string {
	who := AccountShownOf(e.Agent, e.User) // as the user named it
	if e.Only {
		return fmt.Sprintf("%s is signed in to %s, the only account in magpie it can be signed in to, and magpie doesn't sign it out: add another account first, or sign out in %s itself, then remove this one", loginAgentName(e.Agent), who, loginAgentName(e.Agent))
	}
	return fmt.Sprintf("%s is signed in to %s now: sign it in to another of its accounts first (Use on that account), then remove this one", loginAgentName(e.Agent), who)
}

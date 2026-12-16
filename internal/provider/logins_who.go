package provider

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/provider/claude"
)

// dedupeLogins keeps one record per Claude or Codex account, which
// sameLogin tells by email and organization or workspace. Other agents'
// accounts are told by name alone: a Grok account magpie signed in and the
// CLI's own sign-in to the same one are two records (side_logins.go), and
// folding them would lose the first's sign-in at the next write.
func dedupeLogins(ls []savedLogin) []savedLogin {
	out := make([]savedLogin, 0, len(ls))
	for _, l := range ls {
		if !slices.Contains(loginAgents, l.Agent) {
			out = append(out, l)
			continue
		}
		found := -1
		for i := range out {
			if sameLogin(out[i], l) {
				found = i
				break
			}
		}
		if found < 0 {
			out = append(out, l)
			continue
		}
		// keep the one seen later, and if either is on or first, keep that too.
		previous := out[found]
		keep := previous
		if l.Seen.After(previous.Seen) {
			keep = l
		}
		keep.On = previous.On || l.On
		keep.Paused = previous.Paused || l.Paused
		keep.OffUntil = cmp.Or(keep.OffUntil, previous.OffUntil, l.OffUntil)
		keep.First = previous.First || l.First
		keep.Order = previous.Order
		if keep.Order == 0 {
			keep.Order = l.Order
		}
		out[found] = keep
	}
	return out
}

// sameLogin says whether two saved logins are one account. A Claude
// account is its email within an organization, a ChatGPT one its email
// within a workspace: one email can be a personal Plus or Max and a seat on
// a Team, two subscriptions side by side.
func sameLogin(a, b savedLogin) bool {
	if a.Agent != b.Agent {
		return false
	}
	var ea, oa, eb, ob string
	switch a.Agent {
	case "claude":
		ea, oa = claudeWho(a.Profile)
		eb, ob = claudeWho(b.Profile)
	case "codex":
		ea, oa = codexWho(a.Auth)
		eb, ob = codexWho(b.Auth)
	}
	if ea != "" && eb != "" && oa != "" && ob != "" {
		return strings.EqualFold(ea, eb) && oa == ob
	}
	return strings.EqualFold(a.User, b.User)
}

// codexWho reads the email and workspace of a Codex auth.json. What it
// reads is the bytes' alone, so it is kept by them (authMemo): codexName
// asks it of every saved account for each one it compares, and every look
// at the signed-in account (liveLogin, from four loops at rest) asks it
// again, each a JSON parse and a JWT decode of the same few accounts.
func codexWho(auth json.RawMessage) (email, workspace string) {
	w := codexWhos.of(auth, func() [2]string {
		var a codexAuth
		if json.Unmarshal(auth, &a) != nil {
			return [2]string{}
		}
		id := jwtClaims(a.Tokens.IDToken)
		ws := a.Tokens.AccountID
		if ws == "" {
			ws = claimString(id, "https://api.openai.com/auth", "chatgpt_account_id")
		}
		return [2]string{claimString(id, "email"), ws}
	})
	return w[0], w[1]
}

var codexWhos authMemo[[2]string]

// authMemo keeps what is read from a credential's bytes, by those bytes:
// a few accounts' worth, emptied when it reaches authMemoMax, so a token
// renewed every hour leaves nothing behind for long. The lookup by the
// bytes makes no string, so a hit allocates nothing.
type authMemo[T any] struct {
	sync.Mutex
	m map[string]T
}

const authMemoMax = 64

func (c *authMemo[T]) of(b []byte, read func() T) T {
	c.Lock()
	v, ok := c.m[string(b)]
	c.Unlock()
	if ok {
		return v
	}
	v = read()
	c.Lock()
	if c.m == nil || len(c.m) >= authMemoMax {
		c.m = make(map[string]T)
	}
	c.m[string(b)] = v
	c.Unlock()
	return v
}

// codexName is the name a Codex account goes by among the saved ones ls:
// codexUser's, unless another account goes by that already — two seats of
// one email in two Team workspaces read alike — and then the one it was
// saved under, or for a new one the name with its workspace after it.
// Every account is told by its name (switched to, refreshed, removed), and
// two by one name were taken as one: removing the one not in use signed
// Codex out of the other, as the last account, and a refresh of one was
// written over the other's credentials (vincentzhang on Discord).
func codexName(ls []savedLogin, l savedLogin) string {
	if l.Agent != "codex" {
		return l.User
	}
	taken := func(user string) bool {
		return slices.ContainsFunc(ls, func(x savedLogin) bool {
			return x.Agent == "codex" && strings.EqualFold(x.User, user) && !sameLogin(x, l)
		})
	}
	for _, x := range ls {
		// told apart once, it keeps that name; else it takes a new plan's
		if x.Agent == "codex" && sameLogin(x, l) && (taken(l.User) || strings.HasPrefix(strings.ToLower(x.User), strings.ToLower(l.User)+" · ")) {
			return x.User
		}
	}
	if !taken(l.User) {
		return l.User
	}
	_, ws := codexWho(l.Auth)
	if len(ws) > 8 {
		ws = ws[:8]
	}
	name := l.User
	if ws != "" {
		name += " · " + ws
	}
	for n := 2; taken(name); n++ {
		name = fmt.Sprintf("%s · %s (%d)", l.User, ws, n)
	}
	return name
}

// nameAlike gives each Codex account in ls a name of its own (codexName),
// the first by a name keeping it: two saved by one name before are told
// apart from the next write on. A Copilot account on an enterprise's host
// is named with it (copilotSavedName, #1220).
func nameAlike(ls []savedLogin) []savedLogin {
	for i := range ls {
		if ls[i].Agent == "codex" {
			ls[i].User = codexName(ls[:i], ls[i])
		}
		if ls[i].Agent == "copilot" {
			if now := copilotSavedName(ls[i]); now != ls[i].User {
				ls[i].renameTo(now)
			}
		}
	}
	return ls
}

// codexLiveName is the name the ChatGPT account Codex is signed in to
// (auth, as auth.json has it; user, codexUser's) goes by: the one it is
// saved under, which may not be codexUser's (codexName). Two seats of one
// email in two Team workspaces read alike by codexUser's, and everything
// that goes by the account's name — its allowance, its rests, its cap,
// the Routing page — took the one Codex is on for the other one (#1424).
func codexLiveName(user string, auth json.RawMessage) string {
	return codexName(readLogins(), savedLogin{Agent: "codex", User: user, Auth: auth})
}

// codexUser names a ChatGPT account from its ID token's claims: its email,
// and for a seat in a workspace the plan too, so it reads apart from a
// personal plan of the same email.
func codexUser(id map[string]any) string {
	email := claimString(id, "email")
	switch plan := claimString(id, "https://api.openai.com/auth", "chatgpt_plan_type"); plan {
	case "team", "business", "enterprise", "edu":
		if email != "" {
			return email + " · " + strings.ToUpper(plan[:1]) + plan[1:]
		}
	}
	return email
}

// claudeWho reads the email and organization of Claude Code's oauthAccount.
func claudeWho(profile json.RawMessage) (email, org string) {
	var acct struct {
		Email string `json:"emailAddress"`
		Org   string `json:"organizationUuid"`
	}
	if json.Unmarshal(profile, &acct) != nil {
		return "", ""
	}
	return acct.Email, acct.Org
}

// claudeUser names a Claude account: its email, and for a seat on a Team
// or Enterprise the organization too, so it reads apart from a personal
// subscription of the same email.
func claudeUser(email, plan string, acct map[string]any) string {
	if email == "" || (plan != "team" && plan != "enterprise") {
		return email
	}
	org, _ := acct["organizationName"].(string)
	if org = strings.TrimSpace(org); org == "" || strings.Contains(org, email) {
		org = strings.ToUpper(plan[:1]) + plan[1:]
	}
	return email + " · " + org
}

// codexWorkspacesApart says two Codex auth.json are for two workspaces,
// each known: one sign-in, its refresh token the same, can be routed to
// either (the Codex app's workspace switch), and is two accounts then.
func codexWorkspacesApart(x, y json.RawMessage) bool {
	_, a := codexWho(x)
	_, b := codexWho(y)
	return a != "" && b != "" && a != b
}

// sameRefresh says two Codex auth.json hold one refresh token.
func sameRefresh(x, y json.RawMessage) bool {
	var a, b codexAuth
	return json.Unmarshal(x, &a) == nil && json.Unmarshal(y, &b) == nil &&
		a.Tokens.RefreshToken != "" && a.Tokens.RefreshToken == b.Tokens.RefreshToken
}

// claudeSignInOfAnother says the Claude sign-in l carries is another saved
// account's, not the one its profile names: Claude Code's credential and
// ~/.claude.json were read from two moments, as when magpie switches
// Claude Code (keeping it signed in to one account) and a Claude Code
// started on the account before writes that one's profile after. Saved,
// it put the one account's sign-in and plan under the other's name, whose
// runs and Usage card then were the first's (netfishx on X). The account
// the profile names holding the sign-in already, it is that one's.
func claudeSignInOfAnother(ls []savedLogin, l savedLogin) bool {
	same, others := claudeHolders(ls, l)
	return !same && len(others) > 0
}

// claudeHolders are the saved Claude accounts holding the sign-in l
// carries: same when l's own record (sameLogin) is one of them, others the
// rest.
func claudeHolders(ls []savedLogin, l savedLogin) (same bool, others []savedLogin) {
	if l.Agent != "claude" {
		return false, nil
	}
	c, ok := parseClaudeCredentials(l.Auth)
	tok := claude.SetupToken(l.Auth)
	if !ok && tok == "" {
		return false, nil
	}
	holds := func(x savedLogin) bool {
		if tok != "" {
			return claude.SetupToken(x.Auth) == tok
		}
		o, ok := parseClaudeCredentials(x.Auth)
		return ok && (c.OAuth.AccessToken != "" && o.OAuth.AccessToken == c.OAuth.AccessToken ||
			c.OAuth.RefreshToken != "" && o.OAuth.RefreshToken == c.OAuth.RefreshToken)
	}
	for _, x := range ls {
		if x.Agent != "claude" || !holds(x) {
			continue
		}
		if sameLogin(x, l) {
			return true, nil
		}
		others = append(others, x)
	}
	return false, others
}

// claudeSignInOwner is the account Claude Code is signed in to by its
// sign-in, l named by its profile: when the profile is another's
// (claudeSignInOfAnother) and one saved account alone holds the sign-in,
// that one. Named by the profile, the account switched to was taken for
// the one before: its /usage went through the other's proxy and was shown
// on the other's card (#1938).
//
// Held by none, the sign-in is new: Claude Code signed in anew, or renewed
// the one it had, whose tokens are new too. Under a profile that names
// another account than the one Claude Code held at the last look, and the
// very profile it named then (HeldAs), it is the held account's renewed:
// a /login writes its own account's profile, while a Claude Code started
// on the other account before a switch kept writing that one's. Named by
// the profile, the account the user made first was saved with the other's
// name and shown as that one, and the other's record took its tokens
// (motui9535: made first in Providers, then a refresh of Usage, whose
// /usage renewed the sign-in, turned the first back).
func claudeSignInOwner(ls []savedLogin, l savedLogin) savedLogin {
	same, others := claudeHolders(ls, l)
	switch {
	case !same && len(others) == 1:
		l.User, l.Profile = others[0].User, others[0].Profile
	case !same && len(others) == 0:
		if h, ok := claudeRenewedHeld(ls, l); ok {
			l.User, l.Profile = h.User, h.Profile
		}
	}
	return l
}

// claudeRenewedHeld is the Held account whose sign-in Claude Code renewed,
// when l, held by no saved account, is that (claudeSignInOwner): its
// profile is the one read at the last look, and names another account
// than the held one; the plan, when both say one, the held one's.
func claudeRenewedHeld(ls []savedLogin, l savedLogin) (savedLogin, bool) {
	key := claudeProfileKey(l.Profile)
	if l.Agent != "claude" || key == "" {
		return savedLogin{}, false
	}
	c, ok := parseClaudeCredentials(l.Auth)
	if !ok {
		return savedLogin{}, false
	}
	for _, h := range ls {
		if h.Agent != "claude" || !h.Held || h.HeldAs != key || sameLogin(h, l) || claude.SetupToken(h.Auth) != "" {
			continue
		}
		if plan := c.OAuth.plan(); plan != "" && h.Plan != "" && !strings.EqualFold(plan, h.Plan) {
			return savedLogin{}, false
		}
		return h, true
	}
	return savedLogin{}, false
}

// claudeProfileKey is the account a ~/.claude.json profile names, by
// email and organization: "" for none.
func claudeProfileKey(profile json.RawMessage) string {
	email, org := claudeWho(profile)
	if strings.TrimSpace(email) == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(email)) + " " + org
}

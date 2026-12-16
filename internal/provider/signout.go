package provider

// Signing an account out of a subscription (SignOutLogin). magpie removes
// all it keeps of the account, its sign-in and the settings the user gave
// it, and then, where the vendor offers a way to end a sign-in, asks it to
// end this one, so the credential is dead there too.
//
// Each subscription's part is one entry of signOuts: how its account is
// removed from magpie (forget) and how its vendor ends the sign-in
// (revoke). A vendor that offers no way, or none that ends this sign-in
// alone, has no revoke, and its accounts are signed out of magpie only:
//
//   - Cursor: cursor-agent's own logout clears its files and asks Cursor
//     nothing.
//   - Copilot: GitHub ends an app's token for the app's owner, with its
//     client secret; the endpoint open to anyone (POST
//     /credentials/revoke) is for leaked credentials, and tells the owner
//     of a leak.
//   - Gemini CLI, Antigravity: Google's revoke ends every token of the
//     user's grant to the app's OAuth client, which every install of the
//     app shares, so it would sign the user's own Gemini CLI or
//     Antigravity out everywhere; Gemini CLI's own logout deletes its file
//     alone.
//
// A plugin's subscription signs out through the plugin (forgetPluginLogin),
// whose signOut does what the plugin does with its vendor.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/settings"
)

// Revocation is what became of the vendor's side of a sign-out. The
// account is gone from magpie whatever its State.
type Revocation struct {
	// State is "revoked" (the vendor ended the sign-in), "local" (no vendor
	// was asked: the subscription's offers no way to end one), "skipped"
	// (not asked, for Reason) or "failed" (asked, and it didn't say the
	// sign-in ended; Reason says why).
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

const (
	revokedState = "revoked"
	localState   = "local"
	skippedState = "skipped"
	failedState  = "failed"
)

// revokeSkip is a revoke's reason not to ask the vendor: the sign-in is
// not magpie's alone to end.
type revokeSkip string

func (s revokeSkip) Error() string { return string(s) }

// revokeTimeout bounds asking a vendor to end a sign-in: past it the
// vendor's side is reported failed.
const revokeTimeout = 30 * time.Second

// signOut is one subscription's part in signing an account out.
type signOut struct {
	// forget removes the account from magpie, and gives the record it had,
	// its Auth the freshest copy of the sign-in magpie held; a zero record
	// for an account magpie kept no sign-in of (the agent's own, hidden).
	forget func(agent, user string) (savedLogin, error)
	// revoke asks the vendor to end the sign-in gone carried; nil where
	// the vendor offers no way to. A revokeSkip says why it didn't ask.
	revoke func(ctx context.Context, gone goneLogin) error
}

// signOuts are the subscriptions whose sign-out is their own, by agent.
// One not here is a plugin's (signOutOf), or an account kept in logins.json
// alone (forgetKept), signed out of magpie only.
var signOuts = map[string]signOut{
	"claude":      {forget: forgetKept, revoke: revokeClaude},
	"codex":       {forget: forgetKept, revoke: revokeCodex},
	ChatGPTAPIID:  {forget: forgetSIWCLogin, revoke: revokeSIWC},
	"cursor":      {forget: forgetCursorLogin},
	"copilot":     {forget: forgetCopilotLogin},
	"gemini":      {forget: forgetGoogleLogin},
	"antigravity": {forget: forgetGoogleLogin},
}

// signOutOf is the sign-out of agent's accounts.
func signOutOf(agent string) signOut {
	if pp, ok := pluginOfAgent(agent); ok {
		return signOut{forget: func(_, user string) (savedLogin, error) {
			return savedLogin{}, forgetPluginLogin(pp, user)
		}}
	}
	if s, ok := signOuts[agent]; ok {
		return s
	}
	return signOut{forget: forgetKept}
}

// goneLogin is an account just removed from magpie, as its vendor is asked
// to end its sign-in.
type goneLogin struct {
	saved savedLogin   // its record, Auth the freshest copy of its sign-in
	proxy string       // the way its requests went out, read before its settings went
	left  []savedLogin // the subscription's accounts still kept, whose sign-ins stay
}

// signedOut is an account removed from magpie whose vendor is still to be
// asked to end its sign-in (revoke).
type signedOut struct {
	agent, user string
	how         signOut
	gone        goneLogin
}

// SignOutLogin signs agent's account user out: removed from magpie with
// every setting the user gave it, then ended at its vendor where the
// vendor offers a way (signOuts). The vendor's side never stops the
// removal; what became of it is the Revocation. A removal refused (the
// account in use with no other, a run in its folder) removes nothing and
// asks the vendor nothing.
func SignOutLogin(agent, user string) (Revocation, error) {
	out, err := removeLogin(agent, user)
	if out.how.forget == nil {
		return Revocation{}, err
	}
	return out.revoke(), err
}

// ForgetLogin is SignOutLogin for a caller with no use for the vendor's
// side.
func ForgetLogin(agent, user string) error {
	_, err := SignOutLogin(agent, user)
	return err
}

// removeLogin takes agent's account user out of magpie, its settings with
// it, the vendor not asked yet. A zero signedOut, with the error, is an
// account not removed; one with an error is removed, its settings not.
func removeLogin(agent, user string) (signedOut, error) {
	if settings.AccountDiscoveryOff() {
		return signedOut{}, errAccountDiscoveryOff
	}
	how := signOutOf(agent)
	id := accountProviderID(agent)
	// read while the account still has them
	proxy, ref := ProxyOfLogin(id, user), LoginID(id, user)
	saved, err := how.forget(agent, user)
	if err != nil {
		return signedOut{}, err
	}
	out := signedOut{agent: agent, user: user, how: how, gone: goneLogin{saved: saved, proxy: proxy}}
	if how.revoke != nil {
		out.gone.left = keptLogins(agent)
	}
	if err := forgetAccountSettings(id, user, ref); err != nil {
		return out, fmt.Errorf("%s was removed, but its settings couldn't be cleared: %w", user, err)
	}
	return out, nil
}

// revoke asks the vendor to end the sign-in the removed account carried.
func (o signedOut) revoke() Revocation {
	if o.how.revoke == nil {
		return Revocation{State: localState}
	}
	if len(o.gone.saved.Auth) == 0 {
		return Revocation{State: skippedState, Reason: "magpie kept no sign-in of its own for it"}
	}
	ctx, cancel := context.WithTimeout(netproxy.With(context.Background(), o.gone.proxy), revokeTimeout)
	defer cancel()
	err := o.how.revoke(ctx, o.gone)
	var skip revokeSkip
	switch {
	case err == nil:
		return Revocation{State: revokedState}
	case errors.As(err, &skip):
		return Revocation{State: skippedState, Reason: skip.Error()}
	}
	log.Printf("sign-out: %s account %s removed, but its vendor didn't end the sign-in: %v", o.agent, o.user, err)
	return Revocation{State: failedState, Reason: err.Error()}
}

// revokesAtOnce is how many vendors revokeAll asks at once.
const revokesAtOnce = 4

// revokeAll asks the vendors of the accounts outs removed to end their
// sign-ins, a few at once, and gives what became of each, in outs' order.
func revokeAll(outs []signedOut) []Revocation {
	rs := make([]Revocation, len(outs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, revokesAtOnce)
	for i, out := range outs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			rs[i] = out.revoke()
		})
	}
	wg.Wait()
	return rs
}

// accountProviderID is the provider whose settings hold agent's accounts:
// a built-in's is the agent's own id, a plugin's its provider's.
func accountProviderID(agent string) string {
	if pp, ok := pluginOfAgent(agent); ok {
		return PluginID(pp.ID)
	}
	return agent
}

// keptLogins are agent's accounts kept in logins.json, and the one the
// agent is signed in to when that one isn't among them.
func keptLogins(agent string) []savedLogin {
	var out []savedLogin
	for _, l := range readLogins() {
		if l.Agent == agent {
			out = append(out, l)
		}
	}
	if live, ok := liveLogin(agent); ok && !slices.ContainsFunc(out, func(l savedLogin) bool { return strings.EqualFold(l.User, live.User) }) {
		out = append(out, live)
	}
	return out
}

// forgetAccountSettings drops what the user set on the account user of
// the provider id, kept by its name in lower case (proxy, models, caps,
// lanes, weight, name), and the agents set to use it (AgentAccounts, by
// its id ref or name): signed in again, it starts afresh. providers.json
// is written only when one went.
func forgetAccountSettings(id, user, ref string) error {
	f, err := read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(f.Providers, func(p Provider) bool { return p.ID == id })
	if i < 0 {
		return nil
	}
	p, k := &f.Providers[i], accountKey(user)
	gone := dropAccount(p.AccountProxies, k)
	gone = dropAccount(p.AccountModels, k) || gone
	gone = dropAccount(p.AccountModelsAll, k) || gone
	gone = dropAccount(p.AccountModelsSeen, k) || gone
	gone = dropAccount(p.AccountCaps, k) || gone
	gone = dropAccount(p.AccountWindowCaps, k) || gone
	gone = dropAccount(p.AccountWindowAmounts, k) || gone
	gone = dropAccount(p.AccountConcurrency, k) || gone
	gone = dropAccount(p.AccountWeights, k) || gone
	gone = dropAccount(p.AccountNames, k) || gone
	for agent, r := range p.AgentAccounts {
		if strings.EqualFold(r, ref) || accountKey(r) == k {
			delete(p.AgentAccounts, agent)
			gone = true
		}
	}
	if !gone {
		return nil
	}
	return store(f)
}

// dropAccount takes the account known by k out of m, and says whether it
// was there.
func dropAccount[V any](m map[string]V, k string) bool {
	gone := false
	for key := range m {
		if accountKey(key) == k {
			delete(m, key)
			gone = true
		}
	}
	return gone
}

// codexRevokeURL is where OpenAI ends a ChatGPT sign-in, as `codex logout`
// asks it (openai/codex, codex-rs/login/src/auth/revoke.rs); a var for
// tests.
var codexRevokeURL = "https://auth.openai.com/oauth/revoke"

// revokeCodex has OpenAI end a ChatGPT account's sign-in as `codex logout`
// does: its refresh token revoked under Codex's OAuth client, which ends
// the access tokens it gave too.
func revokeCodex(ctx context.Context, gone goneLogin) error {
	if gone.saved.AccessOnly {
		return revokeSkip("it was imported with its access token only, which is the sign-in of the tool it came from")
	}
	var a codexAuth
	if json.Unmarshal(gone.saved.Auth, &a) != nil || a.Tokens.RefreshToken == "" {
		return revokeSkip("it holds no refresh token to revoke")
	}
	// one sign-in routed to two workspaces is two accounts (codexWorkspacesApart)
	for _, l := range gone.left {
		if sameRefresh(l.Auth, gone.saved.Auth) {
			return revokeSkip(l.User + " still uses the same sign-in")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"token": a.Tokens.RefreshToken, "token_type_hint": "refresh_token", "client_id": codexClientID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, codexRevokeURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	codexClientHeaders(req.Header, codexVersion())
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		return fmt.Errorf("OpenAI answered %d%s", res.StatusCode, saidBy(b))
	}
	return nil
}

// revokeSIWC has OpenAI end a ChatGPT API account's sign-in: its refresh
// token revoked under the client OpenAI issued it (siwcRevoke).
func revokeSIWC(ctx context.Context, gone goneLogin) error {
	c, ok := siwcSaved(gone.saved)
	if !ok {
		return revokeSkip("it holds no refresh token to revoke")
	}
	return siwcRevoke(ctx, c)
}

// claudeLogoutCLI is the Claude Code that ends a Claude sign-in
// (revokeClaude); tests stand in for it.
var claudeLogoutCLI = findClaudeCLI

// revokeClaude has Claude Code end a Claude account's sign-in: Anthropic
// publishes no endpoint for it, and Claude Code's own `claude auth logout`
// revokes the sign-in it holds (claudeLogout).
func revokeClaude(ctx context.Context, gone goneLogin) error {
	if claude.SetupToken(gone.saved.Auth) != "" {
		return revokeSkip("a setup token is no sign-in Claude Code can end")
	}
	c, ok := parseClaudeCredentials(gone.saved.Auth)
	if !ok || c.OAuth.RefreshToken == "" {
		return revokeSkip("it holds no refresh token to revoke")
	}
	if _, others := claudeHolders(gone.left, gone.saved); len(others) > 0 {
		return revokeSkip(others[0].User + " still uses the same sign-in")
	}
	cli, ok := claudeLogoutCLI()
	if !ok {
		return errors.New("Claude Code isn't installed here to end the sign-in at Anthropic")
	}
	return claudeLogout(ctx, cli, gone.saved.Auth, gone.proxy)
}

// claudeLogout runs `claude auth logout` in a config folder of its own
// holding the sign-in auth alone, through proxy, as the account's
// requests went, and says whether Anthropic confirmed the sign-in ended.
// The folder goes as it ends, its credential with it.
func claudeLogout(ctx context.Context, cli claude.CLI, auth json.RawMessage, proxy string) error {
	root := claudeDirsRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	sweepClaudeSignOuts(root)
	dir, err := os.MkdirTemp(root, claudeSignOutPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := writePrivate(filepath.Join(dir, ".credentials.json"), auth); err != nil {
		return err
	}
	env, err := cli.Proxied(proxy, claudeSignInEnv(os.Environ(), dir))
	if err != nil {
		return err
	}
	cmd := cli.Command(ctx, "auth", "logout")
	cmd.Dir = dir
	cmd.Env = cli.Env(env)
	b, err := cmd.CombinedOutput()
	out := string(b)
	switch {
	// Claude Code 2.1.x: "Logged out on this computer, but Anthropic
	// didn't confirm the login was revoked."
	case strings.Contains(out, "didn't confirm"):
		return errors.New("Anthropic didn't confirm the sign-in was revoked")
	case err != nil:
		return fmt.Errorf("claude auth logout: %v%s", err, saidBy(b))
	case !strings.Contains(out, "Successfully logged out"):
		return fmt.Errorf("Claude Code didn't say the sign-in was revoked%s", saidBy(b))
	}
	return nil
}

// claudeSignOutPrefix names claudeLogout's folders.
const claudeSignOutPrefix = "signout-"

// sweepClaudeSignOuts removes claudeLogout's folders a magpie that ended
// mid-run left behind, each with the credential it was ending: older than
// any run.
func sweepClaudeSignOuts(root string) {
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), claudeSignOutPrefix) {
			continue
		}
		if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > 2*revokeTimeout {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// saidBy is what a vendor or CLI said, as an error's end: ": " and the
// message of a JSON error (OpenAI's error.message, OAuth's
// error_description), else the last line said; "" for nothing said.
func saidBy(b []byte) string {
	said := ""
	if gjson.ValidBytes(b) {
		for _, k := range []string{"error.message", "error_description", "message", "error"} {
			if v := gjson.GetBytes(b, k); v.Type == gjson.String && v.String() != "" {
				said = v.String()
				break
			}
		}
	}
	if said == "" {
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		said = strings.TrimSpace(lines[len(lines)-1])
	}
	if said == "" {
		return ""
	}
	if r := []rune(said); len(r) > 200 {
		said = string(r[:200]) + "…"
	}
	return ": " + said
}

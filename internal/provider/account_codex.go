package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filelock"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

const codexClientID = "app_EMoamEEZ73f0CkXaXp7hrann" // Codex CLI's own OAuth client

// codexTokenURL is where ChatGPT's tokens are issued and refreshed; a var
// so tests can point it elsewhere.
var codexTokenURL = "https://auth.openai.com/oauth/token"

// CodexTokenURLForTest points ChatGPT's token endpoint at a test server,
// for the CLI's tests; the func it returns puts it back.
func CodexTokenURLForTest(u string) func() {
	old := codexTokenURL
	codexTokenURL = u
	return func() { codexTokenURL = old }
}

// CodexBase is where a ChatGPT account's Codex requests go; a var so tests
// can point it elsewhere.
var CodexBase = "https://chatgpt.com/backend-api/codex"

// codexMu keeps two refreshes of a Codex sign-in from running at once,
// in this magpie and across magpies: the refresh token rotates, and the
// second would send the one the first spent (refresh_token_reused). Two
// magpies run at once while a restart hands the gateway over (xuanwo on
// X), and beside a magpie run from a terminal. The sign-in is read after
// it is taken, so one refreshed meanwhile is used as it is.
var codexMu = filelock.Mutex{Path: func() string { return loginsPath() + ".codex.lock" }}

type codexAuth struct {
	AuthMode string `json:"auth_mode"`
	Tokens   struct {
		IDToken      string `json:"id_token"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		AccountID    string `json:"account_id"`
	} `json:"tokens"`
}

func codexAccount(home string) (Provider, bool) {
	if settings.AccountDiscoveryOff() {
		return Provider{}, false
	}
	dir := appdir.CodexHomeIn(home)
	b, _, err := readCodexLogin(dir)
	var a codexAuth
	if err != nil || json.Unmarshal(b, &a) != nil || a.Tokens.AccessToken == "" || a.AuthMode == "apikey" {
		return codexStandInAccount()
	}
	id := jwtClaims(a.Tokens.IDToken)
	acct := &Account{Agent: "codex", Stream: true,
		User: codexUser(id), Plan: claimString(id, "https://api.openai.com/auth", "chatgpt_plan_type")}
	if acct.User == "" {
		acct.User = "ChatGPT"
	} else {
		// as it is saved, as liveLogin names it: a second Team seat of
		// the email is "email · Team · <workspace>" (#1424)
		acct.User = codexLiveName(acct.User, bytes.TrimSpace(b))
	}
	acct.sign = codexSign(func(ctx context.Context) (string, string, error) { return codexToken(ctx, dir) })
	acct.renew = func(ctx context.Context, stale string) (string, string, error) {
		return codexTokenRenewing(ctx, dir, stale)
	}
	return codexProvider(acct), true
}

// codexProvider is the Codex provider of acct: Codex's own sign-in, or
// the saved account in its place (codexStandInAccount).
func codexProvider(acct *Account) Provider {
	acct.body, acct.uncapped = codex.Body, true
	acct.models = catalog.Codex
	acct.listedOnly = true
	acct.fetch = func(ctx context.Context) ([]catalog.Model, error) {
		ms, ver, err := codexModelsAsked(ctx, acct.sign)
		if err != nil {
			return nil, err
		}
		catalog.SaveLiveAsked(accountModels("codex", acct.User), CodexBase, ver, ms)
		codexFetchSaved(ctx)
		ms = codexPoolModels(ms)
		return ms, catalog.SaveLive("codex", CodexBase, ms)
	}
	return Provider{ID: "codex", Name: "ChatGPT", Icon: "codex-color", Responses: CodexBase, Website: "https://chatgpt.com/codex", Account: acct}
}

// codexToken returns a usable access token for the Codex home dir,
// refreshing it through OpenAI when it is about to expire. A refresh
// rotates the tokens, so the new ones go back to auth.json
// (codexStore.write) for Codex to find.
func codexToken(ctx context.Context, dir string) (tok, accountID string, err error) {
	return codexTokenRenewing(ctx, dir, "")
}

// codexTokenAsKept is the access token Codex keeps in dir, as it is: an
// expired one is an error, not refreshed, for a sign-in magpie leaves to
// Codex (leftAlone), which renews it itself.
func codexTokenAsKept(dir string) (tok, accountID string, err error) {
	b, _, err := readCodexLogin(dir)
	if err != nil {
		return "", "", err
	}
	var a codexAuth
	if json.Unmarshal(b, &a) != nil || a.Tokens.AccessToken == "" {
		return "", "", errors.New("Codex is signed out; run codex login")
	}
	if exp, _ := jwtClaims(a.Tokens.AccessToken)["exp"].(float64); exp != 0 && !time.Now().Before(time.Unix(int64(exp), 0)) {
		return "", "", errors.New("Codex's sign-in has expired; Codex renews it as it runs")
	}
	return a.Tokens.AccessToken, codexAccountID(a), nil
}

// CodexSignInAsKept is the access token and account id of the ChatGPT
// sign-in Codex keeps, as it is (codexTokenAsKept): an expired one is an
// error, left to Codex to renew.
func CodexSignInAsKept() (tok, accountID string, err error) {
	return codexTokenAsKept(codexHome())
}

// codexTokenRenewing is codexToken, and with stale, the access token the
// backend just answered 401 "token expired" for while its exp was still
// ahead (willz on Discord, #2973: a Team account's), refreshes the
// sign-in all the same. Unless the store holds another token by now,
// refreshed meanwhile by Codex or another request, which is returned
// instead: its refresh token is the one spent already.
func codexTokenRenewing(ctx context.Context, dir, stale string) (tok, accountID string, err error) {
	codexMu.Lock()
	defer codexMu.Unlock()
	b, st, err := readCodexLogin(dir)
	var a codexAuth
	if err == nil && json.Unmarshal(b, &a) == nil && a.Tokens.AccessToken != "" {
		if stale != "" {
			if a.Tokens.AccessToken != stale {
				return a.Tokens.AccessToken, codexAccountID(a), nil
			}
		} else if exp, _ := jwtClaims(a.Tokens.AccessToken)["exp"].(float64); exp == 0 || time.Until(time.Unix(int64(exp), 0)) > 5*time.Minute {
			return a.Tokens.AccessToken, codexAccountID(a), nil
		}
	}
	var se *codex.StoreError
	if errors.As(err, &se) {
		return "", "", se
	}
	var raw map[string]any
	if err != nil || a.Tokens.AccessToken == "" || json.Unmarshal(b, &raw) != nil {
		return "", "", errors.New("Codex is signed out; run codex login")
	}
	accountID = codexAccountID(a)
	reason := codexRefreshExpiry
	if stale != "" {
		reason = codexRefreshRecovery
	}
	tok, err = codexRefresh(ctx, raw, reason)
	if err != nil {
		// OpenAI refused this sign-in for good: Codex is signed out to
		// magpie's wiring until it is signed in again (#4308)
		if errors.As(err, new(codex.RefreshGoneError)) {
			noteCodexSignInGone(dir, a.Tokens.RefreshToken)
		}
		return "", "", err
	}
	forgetCodexSignInGone(dir)
	// keep every other field as Codex wrote it. auth.json is the user's
	// own sign-in, which Codex CLI and the Codex app read: written beside
	// it, flushed and renamed in, never truncated in place, so a machine
	// going down mid-write leaves the old one whole and a file held for a
	// moment on Windows is waited out (#2239, #1505). A write that still
	// fails loses the rotation, said in the log; the fresh access token in
	// hand still serves this request.
	//
	// Only over the sign-in this refresh started from, though. The refresh
	// is a network round trip, and the store may hold another sign-in by
	// now: Codex signed in to another account (the Codex app's own
	// sign-in, or a magpie outside codexMu), or signed out. Writing the
	// refreshed one over it switched Codex back to the account it had
	// been switched off (darwish4021 on Discord: "switched my account").
	// The fresh access token still serves the request in hand.
	if now, _, err := readCodexLogin(dir); err != nil || !sameRefreshToken(now, a.Tokens.RefreshToken) {
		log.Printf("codex: the sign-in in %s changed while %s was being refreshed; the refresh is not written over it", dir, accountID)
		return tok, accountID, nil
	}
	if out, err := json.MarshalIndent(raw, "", "  "); err == nil {
		if werr := st.write(out); werr != nil {
			log.Printf("codex: the refreshed sign-in didn't reach %s: %v", st.file(), werr)
		}
	}
	return tok, accountID, nil
}

// codexAccountID is the ChatGPT account a sign-in's requests name.
func codexAccountID(a codexAuth) string {
	if a.Tokens.AccountID != "" {
		return a.Tokens.AccountID
	}
	return claimString(jwtClaims(a.Tokens.IDToken), "https://api.openai.com/auth", "chatgpt_account_id")
}

// Why a ChatGPT sign-in is refreshed, in the words codex-rs sends with
// its own refresh (refresh_reason, login/src/oauth/client.rs).
const (
	codexRefreshExpiry    = "proactive_expiry"      // its access token is about to run out
	codexRefreshScheduled = "scheduled"             // not refreshed for keepAliveEvery
	codexRefreshRecovery  = "unauthorized_recovery" // the backend called its token expired
	codexRefreshForced    = "forced"                // asked for: an import, a check
)

type refreshReasonKey struct{}

// refreshingFor has a forced refresh made under ctx say why it is made,
// when it is more than "forced" (the keep-alive's "scheduled").
func refreshingFor(ctx context.Context, reason string) context.Context {
	return context.WithValue(ctx, refreshReasonKey{}, reason)
}

// forcedReason is why ctx forces a refresh: what refreshingFor said, else
// "forced".
func forcedReason(ctx context.Context) string {
	if r, _ := ctx.Value(refreshReasonKey{}).(string); r != "" {
		return r
	}
	return codexRefreshForced
}

// codexRefresh renews the tokens of an auth.json-shaped sign-in in place,
// every other field left as it was, and returns the new access token.
// It is asked as codex-rs asks it (request_chatgpt_token_refresh): a JSON
// body of client_id, grant_type, refresh_token and refresh_reason, with
// no scope (a refresh keeps the scopes granted), and Codex's originator
// and User-Agent.
// sameRefreshToken says the sign-in b still holds refresh, the refresh
// token a refresh started from.
func sameRefreshToken(b []byte, refresh string) bool {
	var a codexAuth
	return json.Unmarshal(b, &a) == nil && refresh != "" && a.Tokens.RefreshToken == refresh
}

func codexRefresh(ctx context.Context, raw map[string]any, reason string) (string, error) {
	toks, _ := raw["tokens"].(map[string]any)
	if toks == nil {
		toks = map[string]any{}
	}
	refresh, _ := toks["refresh_token"].(string)
	// Once sent, a refresh is waited for even when whoever asked gives up
	// (a request the agent cancelled, a usage read's or the keep-alive's
	// deadline): OpenAI rotates the refresh token as it answers, and an
	// answer dropped leaves magpie holding the spent one, which the next
	// refresh is refused for (refresh_token_reused). The account then
	// read as signed out while its access token still served (willz on
	// Discord). The ChatGPT API's refresh waits so already (siwcFresh).
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"client_id": codexClientID, "grant_type": "refresh_token",
		"refresh_token": refresh, "refresh_reason": reason})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, codexTokenURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	codexClientHeaders(req.Header, codexVersion())
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return "", errors.New("Codex token refresh: " + err.Error())
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var fresh struct {
		IDToken      string `json:"id_token"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if res.StatusCode != 200 || json.Unmarshal(b, &fresh) != nil || fresh.AccessToken == "" {
		err := refreshFailed(res.StatusCode, "Codex", "Codex is signed out (token refresh failed); sign in to this account again")
		if res.StatusCode != 200 && codex.RefreshGone(res.StatusCode, b) {
			// refused for good, by Codex's own rule (#4308)
			err = codex.RefreshGoneError{Err: err}
		}
		return "", err
	}
	toks["access_token"] = fresh.AccessToken
	if fresh.IDToken != "" {
		toks["id_token"] = fresh.IDToken
	}
	if fresh.RefreshToken != "" {
		toks["refresh_token"] = fresh.RefreshToken
	}
	raw["tokens"] = toks
	raw["last_refresh"] = time.Now().UTC().Format(time.RFC3339Nano)
	return fresh.AccessToken, nil
}

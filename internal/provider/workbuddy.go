package provider

// PLUGIN-SERVED (see AGENTS.md): WorkBuddy ("workbuddy") and WorkBuddy AI
// ("workbuddy-ai") are retired built-in subscriptions served by their
// plugin, @magpie-community/opencode-workbuddy-auth, moved or not. Their
// built-in sign-in, models, requests and usage are gone; what is left here
// reads the built-in accounts for the move (migrate_workbuddy.go), checks
// the plugin's accounts in (workbuddy_checkin.go), and tells a restricted
// account's refusal (WBRestricted). A fix belongs in the plugin
// (github.com/magpie-community/plugins, packages/workbuddy), with the
// movers' min raised in internal/provider/migrate_workbuddy.go.

// A WorkBuddy subscription is Tencent's CodeBuddy plan, which WorkBuddy
// (its desktop app, packaged from CodeBuddy Code) signs in to. WorkBuddy's
// own account is read from its auth store, <shared
// data>/auth/workbuddy-desktop.info (plain JSON while credential protection
// is off, which it is by default), and changed only when the user switches
// the app to another of its sign-ins (workbuddy_appswitch.go); accounts magpie
// signed in keep their tokens in logins.json.
//
// WorkBuddy AI, the international build (www.workbuddy.ai, the CodeBuddy
// plan sold at www.codebuddy.ai), is its own subscription, workbuddy-ai: the
// same API at its own endpoint, and its own account file
// (workbuddy-desktop-ai.info) beside the other. A workbuddy.Site is which of the two
// an account belongs to.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// wbAccount is a signed-in WorkBuddy account: which login it is (who, its
// plan, and whether it is the one in use), its tokens, and whether it is
// WorkBuddy's own sign-in (read-only) or one magpie added (in logins.json).
type wbAccount struct {
	Login
	site  *workbuddy.Site
	creds workbuddy.Creds
	own   bool
	// via, for an account on the plugin, sends a request as the plugin
	// does, signed with its sign-in, which magpie never renews itself
	via func(*http.Request) (*http.Response, error)
	// card is the provider id its Usage card has, when not the site's:
	// the plugin's signed in under its own id, "workbuddy-plugin"
	card string
}

// ---- WorkBuddy's own account --------------------------------------------------

// wbOwn is the account WorkBuddy is signed in to and its tokens; ok is
// false when it has none, or they are encrypted at rest.
func wbOwn(w *workbuddy.Site) (who string, c workbuddy.Creds, ok bool) {
	var s workbuddy.StoredSession
	if !readJSON(workbuddy.AuthPath(w), &s) {
		return "", workbuddy.Creds{}, false
	}
	access, refresh := workbuddy.PlainString(s.Auth.AccessToken), workbuddy.PlainString(s.Auth.RefreshToken)
	if s.Account.UID == "" || access == "" {
		return "", workbuddy.Creds{}, false
	}
	c = workbuddy.Creds{
		UID:              s.Account.UID,
		Access:           access,
		Refresh:          refresh,
		ExpiresAt:        s.Auth.ExpiresAt,
		RefreshExpiresAt: s.Auth.RefreshExpiresAt,
		Domain:           s.Auth.Domain,
		TokenType:        s.Auth.TokenType,
	}
	now := time.Now().UnixMilli()
	if c.ExpiresAt == 0 && s.Auth.ExpiresIn > 0 {
		c.ExpiresAt = now + s.Auth.ExpiresIn*1000
	}
	if c.RefreshExpiresAt == 0 && s.Auth.RefreshExpiresIn > 0 {
		c.RefreshExpiresAt = now + s.Auth.RefreshExpiresIn*1000
	}
	return wbWho(workbuddy.PlainString(s.Account.Nickname), workbuddy.PlainString(s.Account.PhoneNumber), s.Account.UID), c, true
}

// wbWho names a WorkBuddy account: its nickname, its phone number, or its id.
func wbWho(nickname, phone, id string) string {
	return firstNonEmpty(strings.TrimSpace(nickname), strings.TrimSpace(phone), id, "WorkBuddy")
}

// ---- the accounts -------------------------------------------------------------

func wbSavedCreds(l savedLogin) (workbuddy.Creds, bool) {
	var c workbuddy.Creds
	if json.Unmarshal(l.Auth, &c) != nil || c.Access == "" || c.UID == "" {
		return workbuddy.Creds{}, false
	}
	return c, true
}

// wbLogins is every account of w signed in, the first in use first.
func wbLogins(w *workbuddy.Site) []wbAccount {
	ownUser, own, hasOwn := wbOwn(w)
	if !hasOwn {
		ownUser = ""
	}
	var out []wbAccount
	for _, l := range sideLogins(w.ID, ownUser, func(l savedLogin) bool {
		_, ok := wbSavedCreds(l)
		return ok
	}) {
		a := wbAccount{Login: l.Login, site: w, own: l.saved.own()}
		if a.own {
			a.creds = own
		} else {
			a.creds, _ = wbSavedCreds(l.saved)
		}
		out = append(out, a)
	}
	// one magpie signed in under the desktop's name stands for the
	// desktop's only when it is the same uid: a nickname is no one's own, so
	// another account of that name leaves the desktop's its own place
	// (wakkana on Discord), as the plugin keeps both
	// (one removed in magpie stays out)
	if hasOwn && !slices.ContainsFunc(out, func(a wbAccount) bool { return a.own || a.creds.UID == own.UID }) &&
		slices.ContainsFunc(out, func(a wbAccount) bool { return strings.EqualFold(a.User, ownUser) }) &&
		!slices.ContainsFunc(readLogins(), func(l savedLogin) bool { return l.Agent == w.ID && l.own() && l.Hidden != "" }) {
		out = append(out, wbAccount{Login: Login{Agent: w.ID, User: ownUser, On: true, Own: true}, site: w, own: true, creds: own})
	}
	return out
}

// ---- tokens -------------------------------------------------------------------

// ---- WorkBuddy's API ----------------------------------------------------------

func wbCallVia(ctx context.Context, do func(*http.Request) (*http.Response, error), method, u string, headers map[string]string, body, dst any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "WorkBuddy/"+workbuddy.UAVersion)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var env struct {
		Code json.Number     `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(b, &env)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if code, _ := env.Code.Int64(); code != 0 {
			return &workbuddy.BusinessError{Code: int(code), Msg: env.Msg}
		}
		if env.Msg != "" {
			return &workbuddy.BusinessError{Code: res.StatusCode, Msg: env.Msg}
		}
		return &accountStatusError{status: res.StatusCode}
	}
	if code, _ := env.Code.Int64(); code != 0 {
		return &workbuddy.BusinessError{Code: int(code), Msg: env.Msg}
	}
	if dst == nil || len(env.Data) == 0 || string(env.Data) == "null" {
		return nil
	}
	return json.Unmarshal(env.Data, dst)
}

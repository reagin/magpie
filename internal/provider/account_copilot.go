package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// CopilotTokenURL trades the GitHub OAuth token for a short-lived Copilot
// session token; a var so tests can point it elsewhere.
var CopilotTokenURL = "https://api.github.com/copilot_internal/v2/token"

const copilotBase = "https://api.githubcopilot.com"

var copilotHeaders = map[string]string{
	"Editor-Version":         "vscode/1.140.0",
	"Editor-Plugin-Version":  "copilot-chat/0.68.0",
	"Copilot-Integration-Id": "vscode-chat",
	"User-Agent":             "GitHubCopilotChat/0.68.0",
}

// copilotAPIHeaders are what the editors' sign-in sends Copilot's API
// (api.githubcopilot.com, not GitHub's): Copilot Chat's API version, which
// it sends on every chat request (networking.ts). Without one Copilot
// leaves Auto's Copilot-Session-Token unread and takes the request as a
// model picked by hand, which a Student plan is refused for Auto's pick
// (#256: gpt-5.6-luna, "The requested model is not supported.", served to
// VS Code on the same account); with it the session is held to its pick.
var copilotAPIHeaders = func() map[string]string {
	h := maps.Clone(copilotHeaders)
	h["X-GitHub-Api-Version"] = "2026-01-09"
	return h
}()

// copilotModelsVersion is the API version the editors' sign-in asks
// /models at: the one Copilot Chat 0.68's @vscode/copilot-api (0.5.2)
// sends on every Copilot API request it makes, Models among them, over
// networking.ts's 2026-01-09. At 2026-01-09 Copilot lists a model with a
// long-context tier at its default tier alone (claude-opus-5.5's
// max_prompt_tokens 200000); from 2026-06-01 on at its whole window
// (1000000) with billing.token_prices' default and long_context tiers
// (gtliuu on X). Chat requests keep copilotAPIHeaders' version: Copilot
// served a 240K prompt above the default tier at either.
const copilotModelsVersion = "2026-08-01"

type copilotSession struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
	Endpoints struct {
		API string `json:"api"`
	} `json:"endpoints"`
	direct bool // the Copilot CLI's token, sent as is
}

// headers are what a request with this session carries.
func (s copilotSession) headers() map[string]string {
	if s.direct {
		return copilot.CLIHeaders
	}
	return copilotAPIHeaders
}

var (
	copilotMu       sync.Mutex
	copilotSessions = map[string]copilotSession{} // by GitHub token
)

type copilotApp struct {
	User  string `json:"user"`
	Token string `json:"oauth_token"`
	// Host is an enterprise's <name>.ghe.com the account is on, "" for
	// github.com (copilot_ghe.go)
	Host string `json:"host,omitempty"`
	cli  bool   // the standalone Copilot CLI's sign-in
	src  string // the editors' file it was read from, "" for any other
}

// copilotLogin finds the GitHub token Copilot's editors and CLI keep: an
// editor's github.com sign-in first, then the Copilot CLI's, then an
// editor's on an enterprise's GHE.com. An editor's token GitHub has
// refused (copilotRefusedToken) gives way to the CLI's sign-in of the same
// account, never to another account's (#1238).
func copilotLogin(cfg string) (copilotApp, bool) {
	gh, ghe := copilotEditorLogins(cfg)
	if gh != nil && !copilotRefusedToken(gh.Token) {
		return *gh, true
	}
	if gh != nil {
		if cli, ok := copilotCLILogin(); ok && copilotSameAccount(cli, *gh) {
			return cli, true
		}
		return *gh, true
	}
	if app, ok := copilotCLILogin(); ok || ghe == nil {
		return app, ok
	}
	return *ghe, true
}

// copilotEditorLogins are the sign-ins Copilot's editors keep: the first on
// github.com and the first on an enterprise's <name>.ghe.com, each with the
// file it was read from.
func copilotEditorLogins(cfg string) (gh, ghe *copilotApp) {
	for _, name := range []string{"apps.json", "hosts.json"} {
		var apps map[string]copilotApp
		src := filepath.Join(cfg, "github-copilot", name)
		if !readJSON(src, &apps) {
			continue
		}
		var keys []string
		for k := range apps {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if strings.HasPrefix(k, "github.com") && apps[k].Token != "" {
				app := apps[k]
				app.Host, app.src = "", src
				return &app, ghe
			}
			// "acme.ghe.com:Iv1…", as copilot.lua keeps one (#723)
			host, _, _ := strings.Cut(k, ":")
			if h, err := copilot.Host(host); ghe == nil && err == nil && h != "" && apps[k].Token != "" {
				app := apps[k]
				app.Host, app.src = h, src
				ghe = &app
			}
		}
	}
	return nil, ghe
}

// copilotSameAccount says two sign-ins are one GitHub account: the same
// login on the same host. An editor's sign-in that names no user is no
// one's to stand in for.
func copilotSameAccount(a, b copilotApp) bool {
	return a.User != "" && strings.EqualFold(a.User, b.User) && a.Host == b.Host
}

// copilotRefusals is when GitHub last turned away the trade of an editor's
// GitHub token for a session token (401 Bad credentials, or 403), by
// token: a stale sign-in left in apps.json, or a CLI token put there
// (#1238). It is tried again after an hour, or at once when traded.
var copilotRefusals = struct {
	sync.Mutex
	at     map[string]time.Time
	status map[string]int
	said   map[string]error
}{at: map[string]time.Time{}, status: map[string]int{}, said: map[string]error{}}

// copilotRefusedQuiet is how long a token GitHub refused isn't traded
// again: every try of a request, and an agent's own retries, traded it
// anew, 15 times a request, each one refused the same.
const copilotRefusedQuiet = 5 * time.Minute

// copilotRefusedLately is the error GitHub's refusal of token gave, while
// it is under copilotRefusedQuiet old.
func copilotRefusedLately(token string) error {
	copilotRefusals.Lock()
	defer copilotRefusals.Unlock()
	at, ok := copilotRefusals.at[token]
	if err := copilotRefusals.said[token]; ok && err != nil && time.Since(at) < copilotRefusedQuiet {
		return err
	}
	return nil
}

func copilotRefusedToken(token string) bool {
	copilotRefusals.Lock()
	defer copilotRefusals.Unlock()
	at, ok := copilotRefusals.at[token]
	return ok && time.Since(at) < time.Hour
}

// copilotStaleToken says GitHub answered the token's trade 401: the token
// itself is no good. A 403 can be an account without Copilot as well, so
// it isn't called stale.
func copilotStaleToken(token string) bool {
	copilotRefusals.Lock()
	defer copilotRefusals.Unlock()
	return copilotRefusals.status[token] == http.StatusUnauthorized
}

func copilotRefuse(token string, status int) { copilotRefuseSaying(token, status, nil) }

// copilotRefuseSaying is copilotRefuse with the error the trade gave, given
// again without asking for a while (copilotRefusedLately).
func copilotRefuseSaying(token string, status int, said error) {
	copilotRefusals.Lock()
	defer copilotRefusals.Unlock()
	copilotRefusals.at[token] = time.Now()
	copilotRefusals.status[token] = status
	if copilotRefusals.said == nil {
		copilotRefusals.said = map[string]error{}
	}
	copilotRefusals.said[token] = said
}

// copilotStandIn is the Copilot CLI's sign-in of the same account as a,
// an editor's sign-in GitHub refused (#1238).
func copilotStandIn(a copilotApp) (copilotApp, bool) {
	if a.cli || a.src == "" {
		return copilotApp{}, false
	}
	cli, ok := copilotCLILogin()
	return cli, ok && copilotSameAccount(cli, a)
}

// session is what this sign-in's requests carry, and what GitHub said of
// it is kept on its account: refused, it is signed out; served, it isn't
// (copilotSessionDone).
func (a copilotApp) session(ctx context.Context) (copilotSession, error) {
	s, err := a.trade(ctx)
	copilotSessionDone(a, err)
	return s, err
}

// trade gets this sign-in's session. An editor's token GitHub refuses is
// replaced by the Copilot CLI's sign-in of the same account, sent as the
// CLI sends it; with none, the error names the file the refused token is
// in, since it is read before the CLI's (#1238).
func (a copilotApp) trade(ctx context.Context) (copilotSession, error) {
	if a.cli {
		return copilotDirect(ctx, a)
	}
	// refused before: not asked again at every request
	if copilotRefusedToken(a.Token) {
		if cli, ok := copilotStandIn(a); ok {
			return copilotDirect(ctx, cli)
		}
	}
	s, err := copilotToken(ctx, a)
	if err == nil || a.src == "" || !copilotRefusedToken(a.Token) {
		return s, err
	}
	cli, ok := copilotCLILogin()
	if ok && copilotSameAccount(cli, a) {
		return copilotDirect(ctx, cli)
	}
	if !copilotStaleToken(a.Token) {
		return s, err
	}
	who := ""
	if a.User != "" {
		who = " for " + copilot.AccountName(a.User, a.Host)
	}
	msg := strings.TrimSuffix(err.Error(), "; sign in to Copilot again") + ": the GitHub token Copilot's editors keep in " + a.src + who + " was refused, and it is read before any other sign-in; sign in to Copilot again in your editor or in magpie, or move that file aside"
	if ok {
		msg += " (the Copilot CLI is signed in to " + copilot.AccountName(cli.User, cli.Host) + ", another account, so it isn't used in its place)"
	}
	return copilotSession{}, errors.New(msg)
}

// copilotProvider is Copilot as one GitHub account serves it.
func copilotProvider(app copilotApp, plan string) Provider {
	acct := &Account{Agent: "copilot", User: app.User, Plan: plan}
	if acct.User == "" {
		acct.User = "GitHub"
	}
	acct.sign = func(ctx context.Context, req *http.Request, body []byte) error {
		s, err := app.session(ctx)
		if err != nil {
			return err
		}
		if s.Endpoints.API != "" || app.Host != "" {
			if u, err := url.Parse(s.apiBase(app.Host) + req.URL.Path); err == nil {
				req.URL, req.Host = u, u.Host
			}
		}
		model, err := copilotAutoSign(ctx, app, req, body)
		if err != nil {
			return err
		}
		copilotAccept(ctx, app, s, model)
		req.Header.Set("Authorization", "Bearer "+s.Token)
		for k, v := range s.headers() {
			req.Header.Set(k, v)
		}
		req.Header.Set("Openai-Intent", "conversation-panel")
		// a turn the user typed is billed as one; a tool's reply is not
		req.Header.Set("X-Initiator", "agent")
		if lastRole(body) == "user" {
			req.Header.Set("X-Initiator", "user")
		}
		if bytes.Contains(body, []byte(`"image_url"`)) || bytes.Contains(body, []byte(`"input_image"`)) || bytes.Contains(body, []byte(`"type":"image"`)) {
			req.Header.Set("Copilot-Vision-Request", "true")
		}
		return nil
	}
	acct.auto = func(ctx context.Context) (copilot.AutoSession, error) {
		// the list says which APIs the picked model is served on
		copilotTermsMu.Lock()
		_, known := copilotTerms[app.Token]
		copilotTermsMu.Unlock()
		if !known {
			copilotModels(ctx, app)
		}
		return copilotAutoResolve(ctx, app, false)
	}
	acct.retry = func(ctx context.Context, model string, status int, body []byte) bool {
		return copilotRefused(ctx, app, model, status, body)
	}
	acct.unusable = func(model string) bool { return copilot.Refuses(app.Token, model) }
	acct.explain = copilotExplain
	acct.fetch = func(ctx context.Context) ([]catalog.Model, error) {
		ms, err := copilotModels(ctx, app)
		if err != nil {
			return nil, err
		}
		// with what the other accounts' plans add (copilot_pool.go)
		ms = copilotPoolModels(ctx, acct.User, ms)
		return ms, catalog.SaveLive("copilot", copilotBase, ms)
	}
	// each model is served on some of these: the newest GPT models on
	// /responses alone, Claude's on /v1/messages and /chat/completions (its
	// model list says; see Provider.APIs)
	base := copilotBaseOf(app.Host)
	return Provider{ID: "copilot", Name: "Copilot", Icon: "githubcopilot", Chat: base, Responses: base, Anthropic: base, Website: "https://github.com/features/copilot", Account: acct}
}

// copilotNoEndpoint is Copilot's /v1/messages turning away a model it
// serves on other APIs alone; it reads as if the plan were refused (#754).
const copilotNoEndpoint = "no model endpoints available given user constraints"

// copilotExplain says what Copilot's own words leave out.
func copilotExplain(status int, body []byte) string {
	if status == http.StatusBadRequest && bytes.Contains(body, []byte(copilotNoEndpoint)) {
		return "Copilot doesn't serve this model on Anthropic's Messages API; it isn't about your plan"
	}
	return ""
}

func copilotToken(ctx context.Context, app copilotApp) (copilotSession, error) {
	github := app.Token
	copilotMu.Lock()
	defer copilotMu.Unlock()
	if s, ok := copilotSessions[github]; ok && time.Until(time.Unix(s.ExpiresAt, 0)) > 2*time.Minute {
		return s, nil
	}
	// GitHub turned it away under its terms, or refused it a moment ago:
	// not asked again till then (copilot_tos.go)
	if err := copilot.Held(github); err != nil {
		return copilotSession{}, err
	}
	if err := copilotRefusedLately(github); err != nil {
		return copilotSession{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, copilotTokenURL(app.Host), nil)
	if err != nil {
		return copilotSession{}, err
	}
	req.Header.Set("Authorization", "token "+github)
	req.Header.Set("Accept", "application/json")
	for k, v := range copilotHeaders {
		req.Header.Set(k, v)
	}
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return copilotSession{}, errors.New("Copilot sign-in: " + err.Error())
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var s copilotSession
	if res.StatusCode != 200 || json.Unmarshal(b, &s) != nil || s.Token == "" {
		if copilot.ToSRefused(res.StatusCode, b) {
			// the account's use, not its token: held, not signed out
			return copilotSession{}, copilotToSHeld(github, res.Header, res.Status, b)
		}
		// only GitHub refusing the token signs it out; a 429, a 5xx or a
		// reply that can't be read is a trade to try again, the sign-in kept
		if res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden {
			return copilotSession{}, errors.New("Copilot couldn't renew its session (" + APIError(b, res.Status) + "); magpie tries again on the next request")
		}
		err := errors.New("Copilot is signed out (" + APIError(b, res.Status) + "); sign in to Copilot again")
		copilotRefuseSaying(github, res.StatusCode, err)
		return copilotSession{}, err
	}
	copilotSessions[github] = s
	copilotRefusals.Lock()
	delete(copilotRefusals.at, github)
	delete(copilotRefusals.status, github)
	delete(copilotRefusals.said, github)
	copilotRefusals.Unlock()
	return s, nil
}

// copilotAPIs names the APIs of Copilot's supported_endpoints; the
// websocket one is left out, as is anything magpie doesn't speak. A chat
// model the list gives no supported_endpoints (GPT-4.1, GPT-4o and the other
// models before them, what a Student plan is served) is served on chat
// completions alone: Copilot's /v1/messages answers it "no model endpoints
// available given user constraints" and its /responses "not supported via
// Responses API" (#754).
func copilotAPIs(endpoints []string) []string {
	if len(endpoints) == 0 {
		return []string{string(Chat)}
	}
	return catalog.EndpointAPIs(endpoints)
}

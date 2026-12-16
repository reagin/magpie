package provider

// Accounts: agents the user has signed in to, offered as providers.
//
// Claude Code, Codex CLI (ChatGPT), and Copilot logins are subscriptions with
// models behind them. magpie reads the credentials the agent itself keeps on
// disk, so every other agent can use those models
// through the gateway. Nothing is stored twice: sign out of the agent and the
// provider is gone.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/provider/workbuddy"
	"github.com/yetone/magpie/internal/settings"
)

// Account is the signed-in agent behind a provider.
type Account struct {
	Agent string `json:"agent"`          // the agent's id: codex, copilot
	User  string `json:"user"`           // who is signed in: an email, a GitHub login
	Plan  string `json:"plan,omitempty"` // the subscription, when the agent says

	// Stream is set when the backend only streams; magpie then translates
	// a non-streaming request instead of relaying it.
	Stream bool `json:"-"`

	// Home is where a Grok, Kiro or Devin account keeps its sign-in: the
	// agent's own (the CLI's home for Grok, "" for Kiro and Devin), or one
	// of magpie's for a further account (grok_accounts.go, kiro_accounts.go,
	// devin_accounts.go).
	Home string `json:"-"`

	// token is set on a saved sign-in in use beside the agent's own (see
	// logins_on.go): the access token to run the agent's binary with.
	token func(ctx context.Context) (string, error)

	// standIn is a saved account served in the place of the agent's own
	// while the agent is signed out: Claude's (claude_dirs.go), or a
	// Codex one kept access token only (codex_access_only.go).
	standIn bool

	// off is an account the user turned off, made only for a test sent
	// to it before it is turned on (testAccounts): routing never takes
	// one (AlsoOn leaves them out).
	off bool

	// unnamed is Claude Code's own sign-in while it is known by no name:
	// User is a name made from its plan ("Claude Max") until Claude Code
	// puts the account's profile in its config, as its first run does.
	unnamed bool

	// codeAssist is where a Gemini CLI or Antigravity account's requests
	// go (google.go).
	codeAssist string

	sign func(ctx context.Context, req *http.Request, body []byte) error
	// renew is set on a ChatGPT account: its sign-in refreshed in place of
	// stale, the access token the backend just called expired while it
	// had time left (codexTokenRenewing, renewSavedLogin).
	renew func(ctx context.Context, stale string) (tok, accountID string, err error)
	body  func(body []byte) []byte // request tweaks the backend insists on
	// uncapped: body drops the reply limit the client named, as the
	// ChatGPT backend refuses max_output_tokens (codex.Body, siwcBody), so
	// a reply asked for one token runs whole (DropsOutputCap)
	uncapped bool
	models   func() []catalog.Model
	fetch    func(ctx context.Context) ([]catalog.Model, error)
	// magpieList is set on an account whose fetch asks no vendor and
	// keeps a copy of models, magpie's own list (Claude's, from the
	// models.dev catalog; Factory's, compiled in): the list served is
	// always models as it is now, never the copy, which held a model
	// listed after it out until the next Refresh (wakaka on Discord:
	// Claude Haiku 5.5, in Claude Code on the same account, missing from
	// magpie).
	magpieList bool

	// auto is set on a Copilot account: the session of Copilot's Auto,
	// the model it picks for the account (copilot_auto.go).
	auto func(ctx context.Context) (copilot.AutoSession, error)

	// retry is asked about a refusal the backend answered to a request for
	// model: true when the account has put right what it names and the
	// request is worth sending once more (a Factory org the server can't
	// reach, factory.go; another model for Copilot's Auto, copilot_refused.go).
	retry func(ctx context.Context, model string, status int, body []byte) bool
	// unusable is set on a Copilot account: whether a model its list offers
	// is one the account was refused (copilot_refused.go); and on a ZCode
	// account on the Start Plan: whether it is one only the Coding Plan has.
	unusable func(model string) bool
	// listedOnly is set on a ChatGPT account: the backend serves none of
	// the models its list leaves out ("The 'gpt-5.5' model is not
	// supported when using Codex with a ChatGPT account", #4772), so a
	// pick the fetched list doesn't have isn't offered.
	listedOnly bool
	// explain adds what the user can do about a refusal the account's
	// backend answered, "" when there is nothing to add (factory.go).
	explain func(status int, body []byte) string

	// plugin is set on a plugin's provider (plugins.go), and transport
	// carries its requests: the plugin's fetch.
	plugin    *plugin.Provider
	pluginKey string // the account's key in plugin-auth.json
	// wasHost is the built-in's API host, for a moved one's to show as it
	// did; moved says there is one to show ("" too: Zed's had none).
	wasHost   string
	moved     bool
	transport func(req *http.Request) (*http.Response, error)
	// clientFor is the client a request of the account's goes through in
	// place of the one it was given, nil for that one (zcode_start.go).
	clientFor func(req *http.Request) *http.Client
}

// APIs lists the APIs model is served on, as the provider's last model
// list said: Copilot serves its GPT models on Responses alone and its
// Claude models on Chat and Anthropic's. nil is not known, and every API
// the provider speaks may be tried. One the user set for the model
// (SetModelAPI) is the only one.
func (p Provider) APIs(model string) []Protocol { return p.apisAmong(p.Speaks(), model) }

// apisAmong is APIs with the protocols p speaks found already.
func (p Provider) apisAmong(speaks []Protocol, model string) []Protocol {
	// the one the user said it is asked on, whatever the list says
	if proto, ok := p.apiSet(model); ok {
		if proto, ok := p.modelAPIAmong(len(speaks), proto); ok {
			return []Protocol{proto}
		}
	}
	return p.ListedAPIs(model)
}

// ListedAPIs are the APIs model is served on as its vendor says, whatever
// the user set: what APIs gives with nothing set (the editor's Auto).
func (p Provider) ListedAPIs(model string) []Protocol {
	if p.IsPlugin() {
		return p.pluginAPIs(model)
	}
	// asked for every model of every agent: looked up, not the list
	// copied and scanned for each (2,500 models' /v1/models took 3s)
	for _, m := range p.liveByID(model) {
		if len(m.APIs) > 0 {
			out := make([]Protocol, len(m.APIs))
			for i, a := range m.APIs {
				out[i] = Protocol(a)
			}
			return out
		}
	}
	// the model Copilot's Auto picked may be one it lists for no picker
	if p.ID == "copilot" {
		if apis := copilotSeenAPIs(model); len(apis) > 0 {
			return apis
		}
	}
	// Vertex AI serves Gemini on generateContent, its partner models
	// (publisher/model) on chat completions alone, and Claude on
	// Anthropic's Messages API alone
	if p.IsVertex() {
		if VertexPartner(model) {
			return []Protocol{Chat}
		}
		if VertexClaude(model) {
			return []Protocol{Anthropic}
		}
		return []Protocol{Gemini}
	}
	// Factory serves each model on the one API droid sends it on
	if p.ID == "factory" && p.Account != nil {
		return factoryAPIs(model)
	}
	// Bedrock has no list to say it: Claude is served on Anthropic's
	// messages alone, OpenAI's GPT models on Responses and chat
	// completions, every other model (gpt-oss too) on chat completions
	// alone
	if p.IsBedrock() {
		if bedrockClaude(model) {
			return []Protocol{Anthropic}
		}
		if bedrockGPT(model) && p.Responses != "" {
			return []Protocol{Responses, Chat}
		}
		return []Protocol{Chat}
	}
	// OpenCode serves some models on OpenAI's Responses API only (Grok,
	// GPT) or Anthropic's (Claude, MiniMax), and turns the others away:
	// models.dev says which, in the list of the gateway its URL is at,
	// whatever catalog the provider was saved with (#1215)
	if p.IsOpenCode() {
		cats := p.openCodeCatalogs()
		if p.ZenFreeOnGo(model) {
			// one of Zen's free models, asked at Zen's free tier
			// (opencode_go_zen.go)
			cats = []string{"opencode"}
		}
		for _, c := range cats {
			if a := catalog.APIOf(c, model); a != "" {
				return []Protocol{Protocol(a)}
			}
		}
	}
	return nil
}

// Sign authenticates a request to the provider, refreshing what needs it.
// Plain providers get their key; accounts get the agent's tokens.
func (p Provider) Sign(ctx context.Context, req *http.Request, proto Protocol, body []byte) error {
	if p.Account != nil && settings.AccountDiscoveryOff() && !p.publicAccount() {
		return errAccountDiscoveryOff
	}
	ctx = p.Via(ctx) // a sign-in refreshed on the way goes through its proxy
	// the agent's own headers the provider lists (PassHeaders), before an
	// account's signing, which has the last word on its own
	passed := p.passClientHeaders(ctx, req.Header)
	if p.Account != nil && p.Account.sign != nil {
		return p.Account.sign(ctx, req, body)
	}
	// OpenCode's gateway routes nothing that names no session; the user's
	// own header, below, still has the last word
	OpenCodeSession(req.Header, req.URL.String())
	if p.IsVertex() {
		// a Google token, which goes nowhere but the project's own address (a key,
		// nowhere but where the provider is asked)
		if base := p.vertexBase(); base == "" || !strings.HasPrefix(req.URL.String(), base+"/") {
			return fmt.Errorf("%s is asked only at Vertex AI, at its project's address", p.Name)
		}
		if p.Key != "" {
			// an API key (express mode), in the header Google's docs name
			req.Header.Set("x-goog-api-key", p.Key)
		} else {
			tok, err := p.vertexAccessToken(ctx)
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	for k, v := range AuthHeaders(p, proto) {
		req.Header.Set(k, v)
	}
	if proto == Gemini && p.Key != "" && p.geminiBearerAt(req.URL) {
		// a relay's Gemini API that took the key as a Bearer token alone
		// after refusing it in x-goog-api-key (gemini_relay.go, #9764)
		req.Header.Del("x-goog-api-key")
		req.Header.Set("Authorization", "Bearer "+p.Key)
	}
	// The user's own headers ride on plain key+URL providers, after auth so
	// they can override a default when a gateway insists on a private scheme.
	// Written with the name as the user typed it — some gateways match
	// header names case-sensitively — in place of the same header in any
	// other case (PutUserHeader), so it is sent once, theirs.
	// A list the request has its own of (anthropic-beta) is added to, not
	// replaced: the user's betas go after those the agent asked.
	// ${sessionId} and ${threadId} in a value are the conversation's
	// (conversation.go).
	for k, v := range p.SentHeaders(ctx) {
		if slices.ContainsFunc(passed, func(n string) bool { return strings.EqualFold(n, k) }) {
			continue // the agent sent its own, which stands over the user's fixed one
		}
		if ListHeader(k) {
			MergeList(req.Header, k, v)
			continue
		}
		catalog.PutUserHeader(req.Header, k, v)
	}
	// a remote magpie is always sent its key as x-api-key, which no header
	// of the user's replaces: their Authorization (a proxy's) goes on
	// without taking the key away (remoteKey)
	if p.IsRemoteMagpie() && p.Key != "" {
		remoteKey(req.Header, p.Key)
	}
	// Bedrock with an AWS access key: signed last, over what is sent
	// (#7687)
	if p.SignsWithAccessKey() {
		return p.signAWS(req, body)
	}
	return nil
}

// ListHeader is a header whose value is a comma-separated list the request
// has its own of, which a provider's header of the same name adds to:
// anthropic-beta, the betas an agent asks on each request.
func ListHeader(name string) bool { return strings.EqualFold(name, "anthropic-beta") }

// MergeList writes name in h as the items h has under it, in any case,
// followed by those of add: comma-separated, each once, empty ones left
// out, under name as written.
func MergeList(h http.Header, name, add string) {
	var vals []string
	for _, k := range slices.Sorted(maps.Keys(h)) {
		if strings.EqualFold(k, name) {
			vals = append(vals, h[k]...)
			delete(h, k)
		}
	}
	var out []string
	for _, v := range append(vals, add) {
		for _, it := range strings.Split(v, ",") {
			if it = strings.TrimSpace(it); it != "" && !slices.Contains(out, it) {
				out = append(out, it)
			}
		}
	}
	if len(out) > 0 {
		h[name] = []string{strings.Join(out, ",")}
	}
}

// Retries is whether the account can mend a refusal (Retry), so the
// refusal's body is worth reading before it is passed on.
func (p Provider) Retries() bool { return p.Account != nil && p.Account.retry != nil }

// Retry is whether a request (sent) the backend refused with status and
// body is worth sending once more, the account having mended what it named.
func (p Provider) Retry(ctx context.Context, sent []byte, status int, body []byte) bool {
	if p.Account == nil || p.Account.retry == nil {
		return false
	}
	return p.Account.retry(p.Via(ctx), bodyModel(sent), status, body)
}

// Explain is the error a refusal is passed on as: msg, with what the
// user can do about it when the account knows.
func (p Provider) Explain(msg string, status int, body []byte) string {
	if hint := p.RefusalHint(status, body); hint != "" {
		// a key at Anthropic's own API out of its organization's credit
		// (anthropic_credit.go), or a ClinePass key Cline doesn't take
		// (ClineKeyHint)
		return msg + " — " + hint
	}
	if p.Account == nil || p.Account.explain == nil {
		return msg
	}
	if more := p.Account.explain(status, body); more != "" {
		return msg + " — " + more
	}
	return msg
}

// Prepare adjusts a request body the way the backend wants it.
func (p Provider) Prepare(body []byte) []byte {
	if p.Account != nil && p.Account.body != nil {
		return p.Account.body(body)
	}
	return body
}

// Exclusion is a sign-in magpie found but will not offer as a provider.
type Exclusion struct {
	Agent    string `json:"agent"`
	Provider string `json:"provider,omitempty"` // set when the user removed it; saving it brings it back
	// Name is the removed provider's, for a sign-in no agent names: a
	// plugin's, whose Agent is "plugin" (#694)
	Name string `json:"name,omitempty"`
	Why  string `json:"why"`
	// SignedOut: the agent has accounts saved in magpie but isn't signed
	// in where magpie looks, and so none of them is offered.
	SignedOut bool `json:"signedOut,omitempty"`
	// Users names those saved accounts (no secrets), so they can be
	// removed from magpie while none of them is offered.
	Users []string `json:"users,omitempty"`
	// Quiet: the user asked not to be reminded of it; only the Add sheet
	// offers it back.
	Quiet bool `json:"quiet,omitempty"`
	// Tucked: hidden from the Add sheet too, but for its "Show N hidden"
	// and a search by name (#116).
	Tucked bool `json:"tucked,omitempty"`
}

// Excluded lists sign-ins magpie detects but leaves out: the accounts the
// user removed from magpie, and the saved accounts of an agent that isn't
// signed in here (a magpie serve under another HOME, say).
func Excluded() []Exclusion {
	var out []Exclusion
	forgot := map[string]bool{}
	for _, p := range storedFile().Providers {
		forgot[p.ID] = p.Forgot
	}
	for _, a := range Hidden() {
		if forgot[a.ID] {
			continue
		}
		x := Exclusion{Agent: a.Account.Agent, Provider: a.ID, Why: "You removed it from magpie.", Quiet: a.Quiet, Tucked: a.Tucked}
		if a.IsPlugin() {
			x.Name = a.Name
		}
		out = append(out, x)
	}
	return append(out, savedButSignedOut()...)
}

// Unnamed says the account is Claude Code's own sign-in known by no name
// yet: its User is made from its plan, and it is named by its email once
// Claude Code's first run has put its profile in Claude Code's config.
func (a *Account) Unnamed() bool { return a != nil && a.unnamed }

// StandIn says the account is a saved one served in the place of the
// agent's own sign-in, which is signed out.
func (a *Account) StandIn() bool { return a != nil && a.standIn }

// refreshRefused is a refresh the vendor answered and turned down: the
// sign-in is gone, where a refresh that got no answer may yet go through.
type refreshRefused string

func (e refreshRefused) Error() string { return string(e) }

// refreshFailed is a refresh that didn't go through: refused when the vendor
// turned the token down (400 invalid_grant, 401), a hiccup otherwise — a 403
// is as likely a proxy or bot check in the way as the vendor's answer.
func refreshFailed(status int, agent, msg string) error {
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		return refreshRefused(msg)
	}
	return fmt.Errorf("%s token refresh failed (HTTP %d)", agent, status)
}

// Accounts lists the signed-in agents as providers.
func Accounts() []Provider {
	if settings.AccountDiscoveryOff() {
		return pluginAccounts() // the public plugins' alone (publicPlugin)
	}
	rememberLogins(false)
	home, _ := os.UserHomeDir()
	cfg := appdir.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	var out []Provider
	if p, ok := claudeAccount(); ok {
		out = append(out, p)
	}
	if p, ok := codexAccount(home); ok {
		out = append(out, p)
	}
	if p, ok := copilotAccount(cfg); ok {
		out = append(out, p)
	}
	// gateway: Cursor stays a built-in (cursor.go)
	if p, ok := cursorAccount(); ok {
		out = append(out, p)
	}
	if p, ok := siwcAccount(); ok {
		out = append(out, p)
	}
	for _, agent := range []string{"gemini", "antigravity"} {
		if p, ok := googleAccountOf(agent); ok {
			out = append(out, p)
		}
	}
	// a built-in moved onto its plugin is the plugin's now (migrate.go)
	out = slices.DeleteFunc(out, func(p Provider) bool { return PluginServes(p.ID) })
	return placeMoved(out, pluginAccounts())
}

// builtinOrder is the built-ins' ids in the order Accounts lists them.
var builtinOrder = slices.Concat([]string{"claude", "codex", "copilot", "cursor", "grok", "devin", "kiro", "zcode",
	"workbuddy", workbuddy.AIID, CommandCodePlanID}, qoderAgents, []string{"zed", "factory", MiMoID, ChatGPTAPIID, "gemini", "antigravity"})

// placeMoved adds the plugins' accounts to the built-ins': one a built-in
// was moved onto stands where the built-in stood, the others go last.
func placeMoved(out, plugins []Provider) []Provider {
	at := func(id string) int {
		if i := slices.Index(builtinOrder, id); i >= 0 {
			return i
		}
		return len(builtinOrder)
	}
	var rest []Provider
	for _, p := range plugins {
		if !PluginServes(p.ID) || !slices.Contains(builtinOrder, p.ID) {
			rest = append(rest, p)
			continue
		}
		// moved ones placed already count too: two moved in the plugins'
		// order (WorkBuddy AI before WorkBuddy) keep the built-ins'
		i := slices.IndexFunc(out, func(q Provider) bool { return at(q.ID) > at(p.ID) })
		if i < 0 {
			i = len(out)
		}
		out = slices.Insert(out, i, p)
	}
	return append(out, rest...)
}

func readJSON(path string, v any) bool {
	b, err := readAccountFile(path)
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// jwtClaims decodes the payload of a JWT without checking it; the
// tokens are the user's own, only their expiry and subject matter here.
func jwtClaims(tok string) map[string]any {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

func claimString(m map[string]any, keys ...string) string {
	var v any = m
	for _, k := range keys {
		mm, ok := v.(map[string]any)
		if !ok {
			return ""
		}
		v = mm[k]
	}
	s, _ := v.(string)
	return s
}

// bodyModel is the model a request asks for.
func bodyModel(body []byte) string {
	var v struct {
		Model string `json:"model"`
	}
	json.Unmarshal(body, &v)
	return v.Model
}

// lastRole is the role of the last message in a chat, Anthropic or
// Responses request. Tool results are "tool" in Anthropic's, where they
// ride in a user message, and have none in Responses.
func lastRole(body []byte) string {
	var v struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	if len(v.Messages) > 0 {
		last := v.Messages[len(v.Messages)-1]
		var blocks []struct {
			Type string `json:"type"`
		}
		if last.Role == "user" && json.Unmarshal(last.Content, &blocks) == nil && len(blocks) > 0 {
			results := 0
			for _, b := range blocks {
				if b.Type == "tool_result" {
					results++
				}
			}
			if results == len(blocks) {
				return "tool"
			}
		}
		return last.Role
	}
	var text string
	if json.Unmarshal(v.Input, &text) == nil {
		return "user"
	}
	var items []struct {
		Role string `json:"role"`
	}
	if json.Unmarshal(v.Input, &items) != nil || len(items) == 0 {
		return ""
	}
	return items[len(items)-1].Role
}

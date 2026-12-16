package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudecode"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/settings"
)

// claudeBase is Anthropic's API root, which Claude Code asks; magpie never
// does with a Claude sign-in.
var claudeBase = "https://api.anthropic.com"

var (
	claudeStatusMu   sync.Mutex
	claudeStatusAt   time.Time
	claudeStatusUser string
	claudeStatusPlan string
	claudeStatusOut  bool // Claude Code says nobody is signed in
	claudeStatusGen  int  // bumped when forgotten: an answer asked before is dropped
	claudeStatusBusy bool // asked again behind the last answer

	claudeCacheMu  sync.Mutex
	claudeCacheAt  time.Time
	claudeCacheC   claudeCredentials
	claudeCacheLoc claudeCredentialLocation
	claudeCacheOK  bool
	// claudeCacheReadAt is when the sign-in was last read, and claudeCacheStamp
	// what its files were then (claudeSourceStamp); claudeCacheAt is when
	// it was last read or found unchanged
	claudeCacheReadAt time.Time
	claudeCacheStamp  string
)

// claudeCacheTTL keeps All() from reading the sign-in on every gateway
// request while still noticing a fresh login quickly.
const claudeCacheTTL = 10 * time.Second

// claudeKeptFor is how long a read is kept while the file it came from is
// unchanged (claudeSourceStamp, looked at every claudeCacheTTL).
const claudeKeptFor = 10 * time.Minute

// claudeSourceStamp is .credentials.json's path, time and size. It is ""
// when the file can't be looked at, or was written in the last two
// seconds, a time a file system may not tell apart from the read's own:
// the sign-in is then read again.
func claudeSourceStamp() string {
	path := claudeCredentialsPath()
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return path + "|-"
	}
	if err != nil || time.Since(fi.ModTime()) < 2*time.Second {
		return ""
	}
	return fmt.Sprintf("%s|%d:%d", path, fi.ModTime().UnixNano(), fi.Size())
}

type claudeAuth struct {
	AccessToken      string   `json:"accessToken"`
	RefreshToken     string   `json:"refreshToken"`
	ExpiresAt        int64    `json:"expiresAt"` // milliseconds since the Unix epoch
	RefreshExpiresAt int64    `json:"refreshTokenExpiresAt"`
	Scopes           []string `json:"scopes"`
	SubscriptionType string   `json:"subscriptionType"`
	RateLimitTier    string   `json:"rateLimitTier"`
}

// plan names the Claude subscription as Anthropic sells it now:
// Max 20x is Claude Ultra, while Claude Code still says "max" for it
// and tells the two apart only by the rate-limit tier.
func (a claudeAuth) plan() string { return claudePlan(a.SubscriptionType, a.RateLimitTier) }

func claudePlan(sub, tier string) string { return claudePlanShown(sub, tier, "") }

// claudePlanShown is claudePlan with the name Claude itself shows the
// plan by: /api/oauth/profile's organization.plan_display_name, which
// Claude Code keeps as oauthAccount.planDisplayName and shows as
// "Claude <name>" ("Ultra" for a Max 20x account, none for Max 5x). A
// known tier decides; the name is read only when the tier doesn't say,
// so a profile left from another account can't rename this one.
//
// The tier decides a Pro account too: Claude Code keeps the subscription
// type it was signed in with (subscriptionType, "the stored login plan")
// and may renew the tier from the profile, so an account upgraded from
// Pro to Max can say "pro" beside a Max tier (CoderMaurice on X: the
// editor read "Claude Pro" while the account drew Max's Fable window).
// When it renews neither, the profile it read since may still say Ultra
// (claudeUltraSince).
// A Team or Enterprise seat is named as it is, whatever its seat's tier.
func claudePlanShown(sub, tier, shown string) string {
	if sub != "max" && sub != "pro" {
		return sub
	}
	switch {
	case strings.Contains(tier, "max_20x"):
		return "ultra"
	case strings.Contains(tier, "max_5x"):
		return "max"
	}
	switch name := strings.ToLower(strings.TrimSpace(shown)); {
	case name == "ultra" && (sub == "max" || tier == ""):
		return "ultra"
	case name == "max" && tier == "":
		return "max"
	}
	return sub
}

// claudeShownPlan is the plan name in a Claude Code oauthAccount profile.
func claudeShownPlan(acct map[string]any) string {
	s, _ := acct["planDisplayName"].(string)
	return s
}

// claudeProfileFetched says Claude Code stamped the profile acct as read
// from /api/oauth/profile (profileFetchedAt), so it is newer than the
// credentials it signed in with.
func claudeProfileFetched(acct map[string]any) bool {
	switch at := acct["profileFetchedAt"].(type) {
	case json.Number:
		n, err := at.Float64()
		return err == nil && n > 0
	case float64:
		return at > 0
	default:
		return false
	}
}

// claudeMaxTier is the Max tier (max_5x or max_20x) a stamped profile
// acct names its organization at, "" for any other. Claude Code keeps an
// upgrade's tier there while the credentials still name the Pro plan it
// signed in on, and Max 5x has no planDisplayName (#8150).
func claudeMaxTier(acct map[string]any) string {
	if !claudeProfileFetched(acct) {
		return ""
	}
	tier, _ := acct["organizationRateLimitTier"].(string)
	tier = strings.ToLower(strings.TrimSpace(tier))
	if strings.Contains(tier, "max_5x") || strings.Contains(tier, "max_20x") {
		return tier
	}
	return ""
}

// claudeProfileTier is claudeMaxTier for the profile acct of the account
// magpie names user, "" when the profile is another account's.
func claudeProfileTier(acct map[string]any, user string) string {
	if t := claudeMaxTier(acct); t != "" && claudeProfileIs(acct, user) {
		return t
	}
	return ""
}

// claudeUltraSince says a Pro or Max account (plan, as its credentials
// name it) is Ultra now by the profile Claude Code read for it, acct.
// Claude Code reads /api/oauth/profile again at most a day apart and
// stamps it (profileFetchedAt), keeping plan_display_name as
// planDisplayName, which it shows the plan by ("Claude Ultra"). The
// credentials it keeps aren't renewed with it: a login it signed in
// ("subscriptionTypeSource": "sign_in") keeps its subscription type, and
// a refresh with the profile's fields kept reads no profile, so its
// rate-limit tier stays the one signed in with (2.1.316's Xae and _L).
// A Pro account upgraded to Ultra is "pro" beside "default_claude_ai" for
// good while its allowance is Ultra's (GuanM on Discord: the page kept
// showing Pro after an upgrade to Ultra). A profile Claude Code didn't
// stamp renames no known tier (claudePlanShown); one beside another
// account's sign-in is the caller's to rule out (claudeProfileHolds).
func claudeUltraSince(plan string, acct map[string]any) bool {
	if plan != "pro" && plan != "max" || !strings.EqualFold(strings.TrimSpace(claudeShownPlan(acct)), "ultra") {
		return false
	}
	return claudeProfileFetched(acct)
}

// claudeProfileHolds says the profile acct is that of the account whose
// sign-in c is, as far as magpie knows: no saved account but the
// profile's own holds the sign-in. A Claude Code started on one account
// can write its profile after magpie signed it in to another (netfishx
// on X, claudeSignInOwner), and that profile names no plan of this one.
func claudeProfileHolds(c claudeCredentials, acct map[string]any) bool {
	email, _ := acct["emailAddress"].(string)
	b, err := c.marshal()
	if strings.TrimSpace(email) == "" || err != nil {
		return false
	}
	l := savedLogin{Agent: "claude", User: strings.TrimSpace(email), Auth: b}
	if l.Profile, err = json.Marshal(acct); err != nil {
		return false
	}
	same, others := claudeHolders(sharedLogins(), l)
	return same || len(others) == 0
}

// claudeProfileIs says the profile acct is the one of the account magpie
// names user ("email" or "email · Org"): its email is the account's.
func claudeProfileIs(acct map[string]any, user string) bool {
	email, _ := acct["emailAddress"].(string)
	mine, _, _ := strings.Cut(user, " · ")
	return email != "" && strings.EqualFold(strings.TrimSpace(email), strings.TrimSpace(mine))
}

// claudeLivePlan is the plan of Claude Code's own sign-in c: the
// credentials', or `claude auth status`'s when it said one, named by the
// tier (claudePlanShown), or Ultra when the profile Claude Code read
// since says so (claudeUltraSince); acct is Claude Code's profile, nil
// when unread.
func claudeLivePlan(c claudeCredentials, statusPlan string, acct map[string]any) string {
	sub := c.OAuth.SubscriptionType
	if statusPlan != "" {
		sub = statusPlan
	}
	tier := c.OAuth.RateLimitTier
	// the cheap check first: the profile's owner is looked up in the
	// saved accounts only for a Max tier it may raise the plan to
	if t := claudeMaxTier(acct); t != "" && claudeProfileHolds(c, acct) {
		tier = t
	}
	plan := claudePlanShown(sub, tier, claudeShownPlan(acct))
	// the cheap checks first: the profile's owner is looked up in the
	// saved accounts only for an account it may rename
	if claudeUltraSince(plan, acct) && claudeProfileHolds(c, acct) {
		return "ultra"
	}
	return plan
}

// claudeCredentials keeps the whole credential blob in raw, so refreshing a
// token writes back everything else — MCP OAuth state included — untouched.
type claudeCredentials struct {
	raw   map[string]any
	OAuth claudeAuth
}

func parseClaudeCredentials(b []byte) (claudeCredentials, bool) {
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		return claudeCredentials{}, false
	}
	c := claudeCredentials{raw: raw}
	if o, ok := raw["claudeAiOauth"].(map[string]any); ok {
		ob, _ := json.Marshal(o)
		json.Unmarshal(ob, &c.OAuth)
	}
	return c, c.OAuth.AccessToken != ""
}

// marshal writes into copies: c.raw is shared with every copy of c, the
// cached one included, which other goroutines marshal at the same time.
func (c claudeCredentials) marshal() ([]byte, error) {
	raw := maps.Clone(c.raw)
	if raw == nil {
		raw = map[string]any{}
	}
	oauth, _ := raw["claudeAiOauth"].(map[string]any)
	oauth = maps.Clone(oauth)
	if oauth == nil {
		oauth = map[string]any{}
	}
	oauth["accessToken"] = c.OAuth.AccessToken
	oauth["refreshToken"] = c.OAuth.RefreshToken
	oauth["expiresAt"] = c.OAuth.ExpiresAt
	if c.OAuth.RefreshExpiresAt != 0 {
		oauth["refreshTokenExpiresAt"] = c.OAuth.RefreshExpiresAt
	}
	if len(c.OAuth.Scopes) > 0 {
		oauth["scopes"] = c.OAuth.Scopes
	}
	if c.OAuth.SubscriptionType != "" {
		oauth["subscriptionType"] = c.OAuth.SubscriptionType
	}
	if c.OAuth.RateLimitTier != "" {
		oauth["rateLimitTier"] = c.OAuth.RateLimitTier
	}
	raw["claudeAiOauth"] = oauth
	return json.MarshalIndent(raw, "", "  ")
}

type claudeCredentialLocation struct {
	path string
}

// claudeCredentialsPath is Claude Code's credentials file, its sign-in.
func claudeCredentialsPath() string {
	return filepath.Join(appdir.ClaudeDir(), ".credentials.json")
}

func readClaudeCredential() (claudeCredentials, claudeCredentialLocation, bool) {
	if settings.AccountDiscoveryOff() {
		return claudeCredentials{}, claudeCredentialLocation{}, false
	}
	path := claudeCredentialsPath()
	if b, err := readAccountFile(path); err == nil {
		if c, ok := parseClaudeCredentials(b); ok {
			return c, claudeCredentialLocation{path: path}, true
		}
	}
	return claudeCredentials{}, claudeCredentialLocation{}, false
}

func claudeCredential() (claudeCredentials, claudeCredentialLocation, bool) {
	if settings.AccountDiscoveryOff() {
		return claudeCredentials{}, claudeCredentialLocation{}, false
	}
	claudeCacheMu.Lock()
	defer claudeCacheMu.Unlock()
	if time.Since(claudeCacheAt) < claudeCacheTTL {
		return claudeCacheC, claudeCacheLoc, claudeCacheOK
	}
	// taken before the read: a write during it changes the stamp seen next
	stamp := claudeSourceStamp()
	if stamp != "" && stamp == claudeCacheStamp && time.Since(claudeCacheReadAt) < claudeKeptFor {
		claudeCacheAt = time.Now()
		return claudeCacheC, claudeCacheLoc, claudeCacheOK
	}
	c, loc, ok := readClaudeCredential()
	now := time.Now()
	claudeCacheC, claudeCacheLoc, claudeCacheOK, claudeCacheAt, claudeCacheReadAt, claudeCacheStamp = c, loc, ok, now, now, stamp
	return c, loc, ok
}

func cacheClaudeCredential(c claudeCredentials, loc claudeCredentialLocation) {
	claudeCacheMu.Lock()
	claudeCacheC, claudeCacheLoc, claudeCacheOK, claudeCacheAt = c, loc, true, time.Now()
	claudeCacheStamp = "" // its own write: read again once the TTL is past
	claudeCacheMu.Unlock()
}

// forgetClaudeCredential drops the cache; tests use it between homes.
func forgetClaudeCredential() {
	claudeCacheMu.Lock()
	claudeCacheAt = time.Time{}
	claudeCacheStamp = ""
	claudeCacheMu.Unlock()
}

func saveClaudeCredential(loc claudeCredentialLocation, c claudeCredentials) error {
	if err := writeClaudeCredential(loc, c); err != nil {
		return err
	}
	cacheClaudeCredential(c, loc)
	return nil
}

// writeClaudeCredential writes c where loc says, leaving the cache alone.
func writeClaudeCredential(loc claudeCredentialLocation, c claudeCredentials) error {
	if discoveryOff() {
		return errAccountDiscoveryOff
	}
	b, err := c.marshal()
	if err != nil {
		return err
	}
	// Claude Code's own sign-in: never truncated in place, so a machine
	// going down mid-write or a file held for a moment on Windows leaves
	// the old one whole, not an empty file (#2239, #1505)
	return writePrivate(loc.path, append(b, '\n'))
}

// claudeExecutable finds the claude CLI (tool.Find: claude.exe in
// ~/.local/bin on Windows too, #839), else the one magpie downloaded
// (claudecode.Find); a var so tests can fake it.
var claudeExecutable = claudecode.Find

// ClaudeExecutableForTest has the account-status read use find until the
// returned restore is called.
func ClaudeExecutableForTest(find func() string) (restore func()) {
	old := claudeExecutable
	claudeExecutable = find
	return func() { claudeExecutable = old }
}

// claudeIdentity asks Claude Code itself which account is active. Its credential
// blob intentionally contains tokens and plan metadata but no display identity;
// `claude auth status --json` is the authoritative, non-secret view shown by the
// CLI. Cache it briefly because the providers screen refreshes often.
//
// It also says when Claude Code is signed out even though credentials are
// still lying around (a file logout left behind), so a signed-out
// account stops showing up as a provider.
func claudeIdentity() (user, plan string, signedOut bool) {
	// switched off or removed, Claude Code isn't asked: what it said last
	// is served (leftAlone)
	quiet := leftAlone("claude")
	claudeStatusMu.Lock()
	defer claudeStatusMu.Unlock()
	switch {
	case quiet:
	case claudeStatusAt.IsZero():
		claudeStatusAt = time.Now()
		if u, p, out, ok := askClaudeStatus(); ok {
			claudeStatusUser, claudeStatusPlan, claudeStatusOut = u, p, out
		}
	case time.Since(claudeStatusAt) >= 30*time.Second && !claudeStatusBusy:
		// the CLI takes up to seconds and the accounts are read by every page
		// and request: the last answer is served while it is asked again (#123)
		claudeStatusBusy = true
		gen := claudeStatusGen
		go func() {
			u, p, out, ok := askClaudeStatus()
			claudeStatusMu.Lock()
			defer claudeStatusMu.Unlock()
			if gen != claudeStatusGen {
				return
			}
			claudeStatusAt, claudeStatusBusy = time.Now(), false
			if ok {
				claudeStatusUser, claudeStatusPlan, claudeStatusOut = u, p, out
			}
		}()
	}
	return claudeStatusUser, claudeStatusPlan, claudeStatusOut
}

// askClaudeStatus runs `claude auth status`; ok is false when it gave no answer.
func askClaudeStatus() (user, plan string, signedOut, ok bool) {
	if settings.AccountDiscoveryOff() {
		return "", "", false, false
	}
	path := claudeExecutable()
	if path == "" {
		return "", "", false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// signed out, `claude auth status` exits 1 but still prints the JSON.
	// Not with a token or endpoint from magpie's own environment: the CLI
	// would tell of that, not of its sign-in. magpie's wiring in
	// settings.json it applies itself (auth status takes no
	// --setting-sources), and then answers with no email; claudeSignedInUser
	// names the account from ~/.claude.json instead (#177).
	cmd := proc.ProbeContext(ctx, path, "auth", "status", "--json")
	cmd.Env = withoutClaudeWiring(os.Environ())
	out, _ := cmd.Output()
	var status struct {
		LoggedIn         *bool  `json:"loggedIn"`
		Email            string `json:"email"`
		SubscriptionType string `json:"subscriptionType"`
	}
	if json.Unmarshal(out, &status) != nil || status.LoggedIn == nil {
		return "", "", false, false
	}
	if !*status.LoggedIn {
		return "", "", true, true
	}
	return strings.TrimSpace(status.Email), strings.TrimSpace(status.SubscriptionType), false, true
}

// withoutClaudeWiring is env less what points Claude Code at another
// endpoint or token than its own sign-in.
func withoutClaudeWiring(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func claudeAccount() (Provider, bool) {
	c, _, ok := claudeCredential()
	if !ok {
		return claudeStandInAccount()
	}
	user, statusPlan, signedOut := claudeIdentity()
	if signedOut {
		return claudeStandInAccount()
	}
	// named as its saved login is (liveLogin): it is then the account Logins
	// flags Active, not served a second time beside itself, and its
	// allowances and limits are found under its name (#177)
	user, acct := claudeSignedInUser(c.OAuth.SubscriptionType, statusPlan, user)
	plan := claudeLivePlan(c, statusPlan, acct)
	if b, err := c.marshal(); err == nil && user != "" {
		// by its sign-in when its profile is another's (claudeSignInOwner)
		l := savedLogin{Agent: "claude", User: user, Auth: b}
		if acct != nil {
			l.Profile, _ = json.Marshal(acct)
		}
		user = claudeSignInOwner(readLogins(), l).User
	}
	unnamed := user == ""
	if unnamed {
		user = "Claude account"
		if plan != "" {
			user = "Claude " + strings.ToUpper(plan[:1]) + plan[1:]
		}
	}
	return claudeProvider(&Account{Agent: "claude", User: user, Plan: plan, unnamed: unnamed}), true
}

// ClaudeOwnName is the name Claude Code's own sign-in is served by now,
// and false while it has none (Unnamed) or Claude Code is signed out.
func ClaudeOwnName() (string, bool) {
	p, ok := claudeAccount()
	if !ok || p.Account == nil || !p.Account.AgentsOwn() || p.Account.standIn || p.Account.unnamed {
		return "", false
	}
	return p.Account.User, true
}

// claudeProvider is the Claude Code provider of acct.
func claudeProvider(acct *Account) Provider {
	// nothing is sent to Anthropic in Claude Code's name: a request on the
	// account runs Claude Code itself (the gateway's bridge, a test), so
	// one that would go straight to the API with its sign-in is refused
	acct.sign = func(context.Context, *http.Request, []byte) error { return claude.ErrViaCLI }
	acct.models = claudeModels
	acct.magpieList = true
	// Claude's models are the ones magpie knows and the ones Claude Code
	// was told an account has (claude_models.go): listing them would ask
	// Anthropic with the account's sign-in, which magpie never does
	acct.fetch = func(ctx context.Context) ([]catalog.Model, error) {
		// models.dev's list, fetched again first when it is older than
		// a few minutes: a model launched since the day's sync is listed
		catalog.Asked(ctx)
		ms := claudeModels()
		return ms, catalog.SaveLive("claude", claudeBase, ms)
	}
	return Provider{ID: "claude", Name: "Claude Code", Icon: "claudecode-color", Anthropic: claudeBase,
		Catalog: "anthropic", Website: "https://claude.ai", Account: acct}
}

// forgetClaudeStatus drops what `claude auth status` said; tests use it.
func forgetClaudeStatus() {
	claudeStatusMu.Lock()
	claudeStatusAt, claudeStatusUser, claudeStatusPlan, claudeStatusOut = time.Time{}, "", "", false
	claudeStatusGen++
	claudeStatusBusy = false
	claudeStatusMu.Unlock()
}

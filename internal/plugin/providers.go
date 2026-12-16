package plugin

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// Method is a way a plugin signs in: "oauth" (a browser, then a code
// pasted back or not) or "api" (a key).
type Method struct {
	Type  string `json:"type"`
	Label string `json:"label"`
	// Labels is Label by the window's language ("zh", "zh-TW", "ja",
	// "de"), magpie's own field beside OpenCode's (host.js byLang)
	Labels map[string]string `json:"labels,omitempty"`
	// Placeholder is the hint an "api" method gives in its key's field
	// (magpie's own field: OpenCode's says "API key")
	Placeholder string `json:"placeholder,omitempty"`
	// Keyless skips personal-key entry; authorize supplies the credential.
	Keyless bool `json:"keyless,omitempty"`
	// KeyAsked is an "api" method whose own prompts ask its key: its
	// authorize turns their answers into it (host.js keyAsked), so no key
	// is asked beside them.
	KeyAsked bool `json:"keyAsked,omitempty"`
}

// NoKey is whether an "api" method is signed in to with no key of
// magpie's asking: keyless, or its prompts ask the key.
func (m Method) NoKey() bool { return m.Keyless || m.KeyAsked }

// KeyTitle is what an "api" method's key is asked as: its label, as
// OpenCode's dialog titles it, unless that only says "API key" (or
// nothing), when it is name's API key.
func (m Method) KeyTitle(name string) string {
	l := strings.TrimSpace(m.Label)
	if l == "" || strings.EqualFold(l, "API key") {
		return name + " API key"
	}
	return l
}

// Cost is a model's price as a plugin gives it: OpenCode's cost, in USD
// per 1M tokens, 0 where it gives none.
type Cost struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
	Cache  struct {
		Read  float64 `json:"read"`
		Write float64 `json:"write"`
	} `json:"cache"`
}

// Model is a model a plugin's provider serves, as OpenCode lists it.
type Model struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	NPM       string   `json:"npm"` // the AI SDK package it is spoken to with
	URL       string   `json:"url"`
	APIID     string   `json:"apiId"`
	Context   int      `json:"context"`
	Input     int      `json:"input"`
	Output    int      `json:"output"`
	Reasoning bool     `json:"reasoning"`
	Image     bool     `json:"image"`
	Released  string   `json:"released"`
	Variants  []string `json:"variants"`
	// Free is set by the plugin on a model the plan serves at no cost to
	// its allowance (WorkBuddy's "credits": "x0.00")
	Free bool `json:"free"`
	// Rate is set by the plugin on a model whose price its vendor lists:
	// the credits a request costs, as a multiple (Qoder's price_factor
	// 0.5, WorkBuddy's "credits": "x0.03"), and RateWas the price before a
	// discount running now. The plugin gives either as a number or as the
	// vendor writes it ("x0.03"), on the model it lists (m.rate,
	// m.rateWas); 0 is none.
	Rate    float64 `json:"rate"`
	RateWas float64 `json:"rateWas"`
	// Cost is the model's price as the plugin gives it (Devin's own list,
	// 0.1.18)
	Cost *Cost `json:"cost"`
	// ImageSaid is whether the plugin (or models.dev) said if it takes
	// images: Image false without it is not known
	ImageSaid bool `json:"imageSaid"`
	// Inputs and Outputs are the kinds capabilities.input and .output say
	// the model takes and gives (text, image, audio, video, pdf), in
	// OpenCode's order: not image alone (#1595)
	Inputs  []string `json:"inputs,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
	// OutputsSaid is whether capabilities.output said yes or no to any
	// kind: an embedding's {"text": false} gives no Outputs and is still
	// said (#3279), where a model said nothing of gives none and isn't
	OutputsSaid bool `json:"outputsSaid,omitempty"`
	// Temperature is whether the model takes temperature and top_p, where
	// something said so: the config model's temperature (Factory's OpenAI
	// route, plugins#154), models.dev's own, or the models hook's. Unsaid
	// is nil, which keeps what the client sent.
	Temperature *bool `json:"temperature,omitempty"`
	// InputsSaid is whether capabilities.input is someone's word on what
	// the model takes (models.dev, the config, the plugin's own models
	// hook): the host's default for a config model said nothing of, input
	// {"text": true} alone, is nobody's word (#1595, #4436)
	InputsSaid bool `json:"inputsSaid,omitempty"`
	// Fast is set by the plugin on a model it runs in its vendor's fast
	// mode when the request says service_tier "priority" (m.fast: Cursor's
	// plugin from 0.2.2, for a model Cursor has a fast variant of)
	Fast bool `json:"fast"`
	// ServiceTiers are the service tiers the plugin says its vendor serves
	// the model at (m.serviceTiers: "priority", "ultrafast"): Codex is
	// offered them, and a request asking for one reaches the plugin's
	// fetch with its service_tier (#2514)
	ServiceTiers []string `json:"serviceTiers,omitempty"`
	// Decides is set by the plugin on a model that answers System One's
	// questions rather than a conversation (m.decides: a decision model
	// not named jev-…, Clef or a vendor's own). It counts only where the
	// provider says it serves a decision API (Provider.Decide).
	Decides bool `json:"decides,omitempty"`
	// Searches is set by the plugin on a model that searches the web by
	// itself when asked in plain words (m.searches: Trae's search model),
	// which magpie may then search with for other models.
	Searches bool `json:"searches,omitempty"`
	// SearchTool is set by the plugin on a model its upstream runs a web
	// search tool for, offered on the model's Anthropic or Responses API
	// (m.searchTool): Provider.Searches for that model alone, for a
	// provider only some of whose models search (Command Code's, #1836).
	SearchTool bool `json:"searchTool,omitempty"`
	// Tag is the plugin's own few words on the model (m.tag: "1M context",
	// "fast, cheap"), drawn beside its load badge to tell it apart (Axel
	// Burks on Discord). The host gives it as one line of plain text of at
	// most 16 characters; "" is none.
	Tag string `json:"tag,omitempty"`
	// Also are the AI SDK packages of the other APIs the plugin says its
	// vendor serves the model on besides its own (NPM), as the packages
	// name them (m.also: Open Design's amr-link serves every model on
	// chat completions, Responses and Anthropic's messages, plugins#888).
	// A client's request on one of them is relayed there as it was sent,
	// not translated to the model's own API (gaubeebangeel on X).
	Also []string `json:"also,omitempty"`
	// Former are the ids the plugin listed this model by before (m.former):
	// a model it lists once with its efforts as variants where it listed
	// one model for each effort (agy-tui's claude-opus-5-5 for its -low and
	// -high, baranwang on X). A pick, a routing group's member, an agent's
	// setting or a key's list naming one is this model's, and a request
	// for one still reaches the plugin's fetch under that id.
	Former []string `json:"former,omitempty"`
}

// Provider is a provider a plugin signs in to.
type Provider struct {
	ID      string   `json:"id"`   // OpenCode's: google, github-copilot
	Spec    string   `json:"spec"` // the plugin
	Name    string   `json:"name"`
	NPM     string   `json:"npm"`
	API     string   `json:"api"`
	Website string   `json:"website,omitempty"`
	Methods []Method `json:"methods"`
	// Icon is the picture the plugin gives the provider, as it said it:
	// an https URL or a data:image URI (internal/provider keeps it)
	Icon string `json:"icon,omitempty"`
	// Usage says the plugin tells each account's allowance (auth.usage)
	Usage bool `json:"usage"`
	// Checkin says the plugin presses its vendor's daily check-in for each
	// account (auth.checkin)
	Checkin bool `json:"checkin,omitempty"`
	// Calls says the plugin lists each account's calls made outside
	// magpie, for the Usage page (auth.calls)
	Calls bool `json:"calls,omitempty"`
	// Actions says the plugin runs the buttons its usage cards name, on
	// the user's click (auth.action; Usage.Actions)
	Actions bool `json:"actions,omitempty"`
	// Renews says the plugin renews its accounts' sign-ins through magpie
	// (auth.refresh) and lets the gateway's magpie do it in the background
	// as each comes due (auth.keepAlive not false); RenewLead is how long
	// before a token expires it is due, in milliseconds (auth.refreshLead,
	// 5 minutes when not said), as the host reckons it (RenewAt).
	Renews    bool  `json:"renews,omitempty"`
	RenewLead int64 `json:"renewLead,omitempty"`
	// Rotating is the auth hook declaring that the vendor spends a refresh
	// token once (auth.rotating): renewed, the old one is refused
	// (invalid_grant). Two computers holding a copy would race to renew it
	// and the loser is signed out for good, so its sign-ins are never
	// carried by a backup or a sync (provider.CollectSignIns, #5583).
	Rotating bool `json:"rotating,omitempty"`
	// UsageCmdOnly is the auth hook declaring that its usage hook takes
	// usageCmdOnly (auth.usageCmdOnly): agy-cli then checks the agy it
	// runs itself and reads with `agy usage` alone, or answers NotRead
	// with no command run (AccountUsageCmdOnly, #9577). A declaration, not
	// a version, so no agy-cli that doesn't know the option is sent it.
	UsageCmdOnly bool `json:"usageCmdOnly,omitempty"`
	// Options are the switches the plugin declares for the provider
	// (auth.options, #2038), as the host checked them
	Options []Option `json:"options,omitempty"`
	// Decide says the plugin serves a decision API (TypeSafe's System
	// One) for this provider: its config hook set decide on it. magpie
	// posts the questions to the provider's own base, at /systemone,
	// through the plugin's fetch (#1514).
	Decide bool `json:"decide,omitempty"`
	// Searches says the provider's upstream answers a web search tool
	// offered on its API (Anthropic's, Responses', or a chat-only plugin's
	// chat completions) by itself, as a custom provider's Searches does
	// (#825): its config hook set searches on it (#2027).
	Searches bool `json:"searches,omitempty"`
	// DeferredTools says the provider's upstream takes Claude Code's
	// deferred tools on its Anthropic API as Anthropic's does: a tool
	// marked defer_loading, a tool_reference in a tool_result, the
	// tool_addition blocks. Its config hook set deferredTools on it. A
	// plugin that doesn't say so is sent them declared (#7350): a plugin
	// that writes the tools into its vendor's prompt reads none of them.
	DeferredTools bool `json:"deferredTools,omitempty"`
	// Passthrough says the provider's upstream wants the agent's request
	// as the agent sent it: its config hook set passthrough on it. A
	// request relayed in the agent's own API reaches the plugin's fetch
	// with the agent's bytes (the model alone named as the plugin knows
	// it), its path's query and its headers, none of magpie's changes;
	// the reply goes back as it came (gateway/plugin_as_sent.go).
	Passthrough bool    `json:"passthrough,omitempty"`
	SignedIn    bool    `json:"signedIn"`
	AuthType    string  `json:"authType"`
	AccountID   string  `json:"accountId"`
	Models      []Model `json:"models"`
	// ListKept says Models are the last good list, kept because this
	// answer fell back (keepListed). The relist loop asks soon once, then
	// leaves a plugin that keeps falling back on its normal interval.
	// Never written: an answer kept so lists the same as the one before,
	// with no change to tell (sameList).
	ListKept bool `json:"-"`
	// FellBack says the plugin's models hook couldn't fetch its vendor's
	// list and gave the default one back.
	FellBack bool `json:"fellBack,omitempty"`
	// ListError is why it fell back, as the models hook threw it or its
	// last fetch failed: the editor says so over the short list.
	ListError string `json:"listError,omitempty"`
	// Quiet says the listing asked it nothing (listingArgs): its lists
	// are the ones told before (keepListed), and it is never kept.
	Quiet bool `json:"quiet,omitempty"`
	// Accounts are the accounts signed in to it, the one kept under its
	// own id first; SignedIn, AuthType and AccountID are that one's.
	Accounts []Account `json:"accounts"`
	// Single is the auth hook declaring that sign-in replaces one identity.
	Single bool `json:"single,omitempty"`
	// Importable says the plugin takes accounts from a file the user picks
	// (auth.import, magpie's own hook); ImportFrom is which file, as the
	// plugin says it, and ImportFroms the same in other languages.
	Importable  bool              `json:"importable,omitempty"`
	ImportFrom  string            `json:"importFrom,omitempty"`
	ImportFroms map[string]string `json:"importFroms,omitempty"`
	// CLI is the vendor CLI the plugin runs through and can install itself
	// (auth.cli, magpie's own hook): a sign-in on a machine without it,
	// magpie in a container above all, installs it first (CLIInstalled,
	// InstallCLI). nil for a plugin that names none.
	CLI *CLI `json:"cli,omitempty"`
	// MaxConcurrency is how many requests the plugin says each of its
	// accounts takes at once (magpie's own field, which OpenCode ignores:
	// the auth hook's maxConcurrency, else package.json's
	// magpie.maxConcurrency); 0 for none said. The user's setting on the
	// provider goes over it.
	MaxConcurrency int `json:"maxConcurrency,omitempty"`
	// MaxAccounts is how many of its accounts the plugin says may take
	// requests at the same time (the auth hook's maxAccounts, else
	// package.json's magpie.maxAccounts: a vendor that blocks an address
	// asking for more accounts at once); 0 for none said. The user's
	// setting on the provider goes over it.
	MaxAccounts int `json:"maxAccounts,omitempty"`
}

// Option is a switch a plugin declares for its provider (auth.options,
// #2038): magpie shows it, keeps the user's value in settings'
// PluginOptions and hands it to the plugin (input.magpie.option). A change
// has the providers listed again (SetProviderOptions); nothing else runs.
type Option struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Default     bool   `json:"default,omitempty"`
	// Confirm is asked before the switch is turned on, when the plugin
	// says turning it on does something the user should agree to
	Confirm string `json:"confirm,omitempty"`
	// Labels, Descriptions and Confirms are the same words in the window's
	// other languages, by its language ("zh", "zh-TW", "ja", "de"), as a
	// page's Titles are (plugins#590); the plain ones are the fallback
	Labels       map[string]string `json:"labels,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
	Confirms     map[string]string `json:"confirms,omitempty"`
	// FiltersModels says the plugin's model list leaves models out while
	// the switch is on (WorkBuddy's "Free models only"): the editor says
	// so by the models
	FiltersModels bool `json:"filtersModels,omitempty"`
	// Placement is where the editor draws the switch: "top" under the
	// accounts, above Routing, for a switch about the whole plugin
	// (#5269); "" under the models
	Placement string `json:"placement,omitempty"`
}

// OptionOn is option o of a provider as it stands with the user's values
// in chosen (settings' PluginOptions): theirs, else the plugin's default.
func OptionOn(chosen map[string]map[string]bool, provider string, o Option) bool {
	if v, ok := chosen[provider][o.Key]; ok {
		return v
	}
	return o.Default
}

// SetProviderOptions hands the user's option values (settings' PluginOptions) to
// the host running now; a host started later reads them at its start. The
// providers kept are asked again after: a models hook may list by an
// option (WorkBuddy's "Free models only", plugins#430), and the list
// follows the switch without a restart.
func SetProviderOptions(ctx context.Context) error {
	if !Running() {
		forgetProviders()
		return nil
	}
	opts := settings.Load().PluginOptions
	err := Call(ctx, "setProviderOptions", map[string]any{"options": opts}, nil)
	if err == nil {
		noteHanded(opts)
	}
	forgetProviders()
	return err
}

// handedOpts are the user's option values the running host was last
// handed, by its init or setProviderOptions, as JSON: what noticeOptions
// compares settings' PluginOptions with. One host runs at a time, and a
// host started anew records its own.
var handedOpts struct {
	sync.Mutex
	json string
	set  bool
}

func noteHanded(opts map[string]map[string]bool) {
	b, err := json.Marshal(opts)
	handedOpts.Lock()
	handedOpts.json, handedOpts.set = string(b), err == nil
	handedOpts.Unlock()
}

// noticeOptions hands the running host the user's option values when
// settings.json has others than it was handed. `magpie plugin options` in
// a terminal writes them from another process, whose host (if any) isn't
// this one's, so the running plugin went on with the old values until it
// was restarted (jjaychen1e, plugins#1402); the window's switch hands them
// over itself (POST /api/settings/plugin-option). An unreadable
// settings.json is no change: its values are unknown, not none. With no
// host up, the next one reads them at its init. The host's lock is waited
// for only when the values differ. It says whether the host was handed
// new values.
func noticeOptions(ctx context.Context) bool {
	handedOpts.Lock()
	set, was := handedOpts.set, handedOpts.json
	handedOpts.Unlock()
	if !set {
		return false
	}
	s, err := settings.SharedChecked()
	if err != nil {
		return false
	}
	b, err := json.Marshal(s.PluginOptions)
	if err != nil || string(b) == was {
		return false
	}
	if !Running() {
		// unless a host started since, and recorded its own
		handedOpts.Lock()
		if handedOpts.json == was {
			handedOpts.set = false
		}
		handedOpts.Unlock()
		return false
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return SetProviderOptions(c) == nil
}

// Account is one account a provider is signed in to: Key is where
// plugin-auth.json keeps it (the provider's id, else id#slot).
type Account struct {
	Key       string `json:"key"`
	Type      string `json:"type"`
	AccountID string `json:"accountId"`
	// Hint tells an account with no id from another: the end of its key.
	Hint string `json:"hint,omitempty"`
	// Models are the ids of the provider's models this account has, when
	// the provider has more than one account; none, it has them all.
	Models    []string `json:"models,omitempty"`
	ListKept  bool     `json:"-"` // the last good list, kept as Provider.ListKept says
	FellBack  bool     `json:"fellBack,omitempty"`
	ListError string   `json:"listError,omitempty"`
}

var (
	provMu      sync.Mutex
	provWriteMu sync.Mutex
	provCache   []Provider
	// Failed reads keep the old list. Cached tries once per invalidation,
	// with bounded retries, then waits for a sign-in or plugin change.
	provGood   bool
	provBusy   bool
	provTried  bool
	provCancel context.CancelFunc
	// provEpoch counts the invalidations (forgetProviders), so a refresh
	// that began before one doesn't put what it read over the newer state.
	provEpoch uint64
	// provSettling is set while Settle runs: no refresh starts, nor goes
	// on to a newer invalidation, to start a host in a folder going away.
	provSettling bool
	// provOwn is set by an invalidation of magpie's own (a plugin added,
	// an account signed in from magpie) since the last listing began,
	// which is listed at once; one the host told (forgetProvidersBy)
	// waits its turn (relistWait). provEnd is when the last listing
	// ended, and provStreak how many began, each this soon after the one
	// before, for what the host told alone. provWaiting is set while a
	// listing waits its turn.
	provOwn     bool
	provEnd     time.Time
	provStreak  int
	provWaiting bool
	// provDone is closed when the background listing under way (provBusy)
	// ends, for WaitListed
	provDone chan struct{}
	// provScope is what the next listing asks, gathered from the
	// invalidations since the last one (listScope)
	provScope listScope
	// provKeptAt is when provCache was kept: plugin-providers.json's
	// time once this magpie wrote it, else when the list was kept. A
	// file another magpie wrote later is its newer listing
	// (listedElsewhere); one from before is no news, its own write
	// having failed (a rename Windows refused) or not.
	provKeptAt time.Time
)

// Options is what the provider's auth loader gave: where its requests
// go, the key the AI SDK would send, and whether it carries them itself.
type Options struct {
	BaseURL string            `json:"baseURL"`
	APIKey  string            `json:"apiKey"`
	Headers map[string]string `json:"headers"`
	Fetch   bool              `json:"fetch"`
}

var (
	optMu    sync.Mutex
	optCache = map[string]optEntry{}
	optGen   int64
)

// optEntry is a loader's options, with the sign-in they were made from
// (signInOf). Another magpie may save the account again (the window while
// the gateway runs as a service): its host's "auth" event reaches only
// its own magpie, so what was made from the old sign-in is made again
// when the sign-in on disk reads otherwise (mayne_wong on X).
type optEntry struct {
	o    Options
	from string
}

// signInOf is account's sign-in as plugin-auth.json has it, every one of
// the provider's for account "" (its first, which may change).
func signInOf(provider, account string) string {
	raw := authRaw()
	if account != "" {
		return string(raw[account])
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		if ProviderOf(k) == provider {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(0)
		b.Write(raw[k])
		b.WriteByte(0)
	}
	return b.String()
}

// LoaderOptions runs the provider's auth loader for account (once per
// sign-in and host) and gives what it returned; account "" is the
// provider's first.
func LoaderOptions(ctx context.Context, provider, account string) (Options, error) {
	ck := provider + "\x00" + account
	from := signInOf(provider, account)
	optMu.Lock()
	if optGen != generation.Load() {
		optCache, optGen = map[string]optEntry{}, generation.Load()
	}
	e, ok := optCache[ck]
	optMu.Unlock()
	if ok && e.from == from {
		return e.o, nil
	}
	var o Options
	if err := Call(ctx, "load", map[string]any{"provider": provider, "account": account, "proxy": proxyOf(ctx)}, &o); err != nil {
		return Options{}, err
	}
	optMu.Lock()
	if optGen == generation.Load() {
		optCache[ck] = optEntry{o, from}
	}
	optMu.Unlock()
	return o, nil
}

func init() {
	OnChange(func() {
		optMu.Lock()
		optCache = map[string]optEntry{}
		optMu.Unlock()
	})
}

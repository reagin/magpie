package provider

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/provider/cursor"
	"github.com/yetone/magpie/internal/provider/grok"
	"github.com/yetone/magpie/internal/settings"
)

// All lists the configured providers in the order they were added, then
// the signed-in agents. An entry in the file with no URL is only the
// model picks for one of those accounts. A request that holds the catalog
// (Hold) builds it once: each build reads every agent's sign-in, a CLI's
// among them, and Codex's /models asked for it seven times
// over, past the 5 s Codex waits for the list (#746).
func All() []Provider {
	shared := sharedAll()
	out := make([]Provider, len(shared))
	for i, p := range shared {
		out[i] = p.clone() // callers change theirs, Keys[i] and Headers included
	}
	return out
}

// sharedAll is All without its copies, only for reading: the providers a
// request holds, less the accounts discovery off leaves out. Find, a
// model's price and a value resolved each copied every provider, every
// account's keys and headers, to read one (~15 MB in 2 minutes of an
// idle magpie with its window open).
func sharedAll() []Provider {
	held := heldOf("all", allProviders)
	// asked once, from the settings a held look has read already: asked for
	// each account, settings.json was parsed for every account of every
	// model's price (agent.magpieModels, the GUI's drift every 15s and dsh's
	// round every 30s), most of an idle magpie's CPU (xsw on Discord)
	off := sync.OnceValue(func() bool { return settings.AccountDiscoveryOffIn(heldSettings()) })
	for i, p := range held {
		if p.Account != nil && off() && !p.publicAccount() {
			out := held[:i:i] // the first append copies
			for _, p := range held[i+1:] {
				if p.Account == nil || p.publicAccount() {
					out = append(out, p)
				}
			}
			return out
		}
	}
	return held
}

// clone is p with its settings unshared: slices, maps and pointers copied.
func (p Provider) clone() Provider {
	p.Was = slices.Clone(p.Was)
	p.Gave = slices.Clone(p.Gave)
	p.Keys = slices.Clone(p.Keys)
	p.Fallback = slices.Clone(p.Fallback)
	p.Models = slices.Clone(p.Models)
	p.PickedFrom = slices.Clone(p.PickedFrom)
	p.Delisted = slices.Clone(p.Delisted)
	p.AutoInclude = slices.Clone(p.AutoInclude)
	p.Headers = maps.Clone(p.Headers)
	p.ExtraBody = maps.Clone(p.ExtraBody)
	p.ReplyHeaders = slices.Clone(p.ReplyHeaders)
	p.PassHeaders = slices.Clone(p.PassHeaders)
	p.AccountProxies = maps.Clone(p.AccountProxies)
	p.AccountCaps = maps.Clone(p.AccountCaps)
	p.AccountNames = maps.Clone(p.AccountNames)
	p.KeySpendCaps = maps.Clone(p.KeySpendCaps)
	p.Budgets = slices.Clone(p.Budgets)
	p.KeyOwnBalances = maps.Clone(p.KeyOwnBalances)
	p.KeyPriceRates = maps.Clone(p.KeyPriceRates)
	p.KeyRateFactors = maps.Clone(p.KeyRateFactors)
	p.EndpointPriceRates = maps.Clone(p.EndpointPriceRates)
	p.KeyBalanceAuth = maps.Clone(p.KeyBalanceAuth)
	p.KeyAccessKeys = maps.Clone(p.KeyAccessKeys)
	p.QuotaGroups = cloneQuotaGroups(p.QuotaGroups)
	p.AgentAccounts = maps.Clone(p.AgentAccounts)
	if p.AccountWindowCaps != nil {
		m := make(map[string]map[string]float64, len(p.AccountWindowCaps))
		for k, v := range p.AccountWindowCaps {
			m[k] = maps.Clone(v)
		}
		p.AccountWindowCaps = m
	}
	if p.AccountWindowAmounts != nil {
		m := make(map[string]map[string]float64, len(p.AccountWindowAmounts))
		for k, v := range p.AccountWindowAmounts {
			m[k] = maps.Clone(v)
		}
		p.AccountWindowAmounts = m
	}
	p.AccountConcurrency = maps.Clone(p.AccountConcurrency)
	p.AccountWeights = maps.Clone(p.AccountWeights)
	p.Contexts = maps.Clone(p.Contexts)
	p.MaxImages = maps.Clone(p.MaxImages)
	p.AccountModelsAll = maps.Clone(p.AccountModelsAll)
	if p.AccountModels != nil {
		m := make(map[string][]string, len(p.AccountModels))
		for k, v := range p.AccountModels {
			m[k] = slices.Clone(v)
		}
		p.AccountModels = m
	}
	if p.AccountModelsSeen != nil {
		m := make(map[string][]string, len(p.AccountModelsSeen))
		for k, v := range p.AccountModelsSeen {
			m[k] = slices.Clone(v)
		}
		p.AccountModelsSeen = m
	}
	p.RateWindows = slices.Clone(p.RateWindows)
	p.Addresses = slices.Clone(p.Addresses)
	p.HiddenDrawers = slices.Clone(p.HiddenDrawers)
	p.HiddenVideomakers = slices.Clone(p.HiddenVideomakers)
	p.HiddenAPIModels = slices.Clone(p.HiddenAPIModels)
	if p.Resolve != nil {
		m := make(map[string][]string, len(p.Resolve))
		for k, v := range p.Resolve {
			m[k] = slices.Clone(v)
		}
		p.Resolve = m
	}
	if p.MaxConcurrency != nil {
		v := *p.MaxConcurrency
		p.MaxConcurrency = &v
	}
	if p.MaxAccounts != nil {
		v := *p.MaxAccounts
		p.MaxAccounts = &v
	}
	if p.ZhipuTeam != nil {
		v := *p.ZhipuTeam
		p.ZhipuTeam = &v
	}
	if p.Vertex != nil {
		v := *p.Vertex
		p.Vertex = &v
	}
	return p // Account, the sign-in's runtime, stays shared
}

// AllBuilt counts the times All built the list anew, for tests.
var AllBuilt atomic.Int64

// AllBuiltAt is when the build All last counted was asked for (allProviders
// entered, the hold's rule read at once after), for a test to judge a build
// by when it was asked, not by when the request that asked began (#2965).
var AllBuiltAt atomic.Int64

func allProviders() []Provider {
	AllBuilt.Add(1)
	AllBuiltAt.Store(time.Now().UnixNano())
	own := ownStored()
	// the kept list is every build's: a list of this build's own, which
	// the accounts are added to and ordered
	out, picks := slices.Clone(own.own), own.picks
	if own.timed {
		// a key whose timed stop is over is on again for every reader at
		// once, before the next write keeps it so (key_off_until.go)
		wakeKeysDue(out, offClock())
	}
	for _, a := range Accounts() {
		if _, taken := find(out, a.ID); taken || picks[a.ID].Hidden {
			continue
		}
		a = withPicks(a, picks[a.ID])
		if a.ID == "cursor" { // picked before its efforts were one model
			a.Models = cursor.Picks(a.Models)
		}
		if a.ID == "antigravity" { // picked before its levels were one model
			a.Models = antigravityPicks(a.Models)
		}
		// a plugin's, picked before its plugin listed them as one model
		// (plugin_former.go)
		a = withFormerPicks(a)
		out = append(out, a)
	}
	return ordered(out, own.order)
}

// ownFile is providers.json's own providers, normalized, the picks it
// keeps for signed-in accounts, and its order.
type ownFile struct {
	own   []Provider
	picks map[string]Provider
	order []string
	// timed: a key of own is off for a while (keysTimed), so a build
	// looks for one whose time is up
	timed bool
}

// ownStored is ownOf the file, parsed and normalized once until the file
// changes (filememo), not at each build of the list: a build is asked
// for by every request and every poll, and the whole file's parse and
// normalize were most of what it allocated (~10 MB of the ~110 MB two
// minutes of an open Usage page allocated). What it returns is shared:
// no caller changes it, nor a list or map in it. A file that is missing
// or doesn't decode is read's way, its last good generation.
func ownStored() ownFile {
	f, err := filememo.Read("providers-own", Path(), parseOwn)
	if err != nil {
		f := load()
		own, picks := ownOf(f)
		return ownFile{own, picks, f.Order, keysTimed(own)}
	}
	return f
}

func parseOwn(b []byte) (ownFile, error) {
	f, err := parseProviders(b)
	if err != nil {
		return ownFile{}, err
	}
	own, picks := ownOf(f)
	return ownFile{own, picks, f.Order, keysTimed(own)}, nil
}

// ownOf is f's providers of the user's own, and the model picks it keeps
// for the signed-in accounts by id.
func ownOf(f file) (own []Provider, picks map[string]Provider) {
	picks = map[string]Provider{}
	for _, p := range f.Providers {
		p = normalize(p)
		if !hasEndpoint(p) {
			picks[p.ID] = p
			continue
		}
		own = append(own, p)
	}
	return own, picks
}

// withPicks is the signed-in account a with what the user set on its
// provider (pk, as providers.json keeps it): its models, routing, limits
// and queue. The account the agent is signed in to gets them in All, and
// each other account in use beside it in AlsoOn, so that every account of
// the provider keeps the same settings (#1899: a second WorkBuddy AI
// account queued 62s with the wait set to 1s).
func withPicks(a, pk Provider) Provider {
	return accountSettings(a, pk)
}

// accountSettings is a with every setting a signed-in account keeps in
// providers.json taken from pk. It is the one list both ways go through:
// Save writes what it copies, and withPicks reads the same back. Two lists
// drifted apart, and a setting on one alone was lost: #4738's
// additional-tools=on on a Codex account was on neither, PaulT's price
// rate on neither, an account's extraBody and reply headers were read
// back but never written, and its rests out of quota and after failures
// written but never read back.
func accountSettings(a, pk Provider) Provider {
	a.PickedFrom, a.Delisted, a.DelistedAt = pk.PickedFrom, pk.Delisted, pk.DelistedAt
	a.Models, a.Unlisted, a.Off, a.Fallback, a.Routing, a.Affinity, a.KeepLogin, a.KeepLoginAs, a.Contexts, a.Family = pk.Models, pk.Unlisted, pk.Off, pk.Fallback, pk.Routing, pk.Affinity, pk.KeepLogin, pk.KeepLoginAs, pk.Contexts, pk.Family
	a.SwitchOnly, a.RestartApp, a.AutoSwitch, a.AutoSwitchSet = pk.SwitchOnly, pk.RestartApp, pk.AutoSwitch, pk.AutoSwitchSet
	a.Sink, a.NoModels, a.BestInFamily, a.FreeOnly = pk.Sink, pk.NoModels, pk.BestInFamily, pk.FreeOnly
	a.NativeCompaction = pk.NativeCompaction
	// ChatGPT's socket=, and a Copilot account's socket=off (#9074)
	a.Socket = pk.Socket
	a.PromptAsWritten = pk.PromptAsWritten
	// a deferred tool a tool search loaded goes where it was loaded, set
	// with `magpie provider set <id> additional-tools=on` (#2660, #4738)
	a.AdditionalTools, a.AdditionalToolsOff = pk.AdditionalTools, pk.AdditionalToolsOff
	// Send requests unmasked, the user's for a subscription and a
	// plugin's provider too (isee1_1 on Discord)
	a.Unredacted = pk.Unredacted
	a.Proxy, a.AccountProxies, a.AccountModels, a.AccountModelsAll, a.AccountModelsSeen = pk.Proxy, pk.AccountProxies, pk.AccountModels, pk.AccountModelsAll, pk.AccountModelsSeen
	a.AccountCaps, a.AccountWindowCaps, a.AccountWindowAmounts = pk.AccountCaps, pk.AccountWindowCaps, pk.AccountWindowAmounts
	a.CapStop, a.CapCareful = pk.CapStop, pk.CapCareful
	a.UseFirst = pk.UseFirst
	a.NoStandIn = pk.NoStandIn
	a.AccountNames = pk.AccountNames
	a.AgentAccounts = pk.AgentAccounts // the account each agent uses
	a.MaxConcurrency, a.PinUpstream = pk.MaxConcurrency, pk.PinUpstream
	a.MaxAccounts = pk.MaxAccounts
	a.AccountConcurrency, a.QueueLimit, a.QueueWait = pk.AccountConcurrency, pk.QueueLimit, pk.QueueWait
	a.NoQueue = pk.NoQueue
	a.AccountWeights = pk.AccountWeights
	a.MaxRPM = pk.MaxRPM
	a.MaxSessions = pk.MaxSessions
	a.MaxImages = pk.MaxImages
	// how long a request to it alone is kept while it is busy
	a.Patience = pk.Patience
	// and how long its replies may take to begin (FirstToken)
	a.FirstToken = pk.FirstToken
	// how long its accounts rest out of quota, and the most they rest
	// while they keep failing (#2008); or not at all for a limit
	a.QuotaRest, a.QuotaResetAt, a.RestCap, a.LimitRestOff = pk.QuotaRest, pk.QuotaResetAt, pk.RestCap, pk.LimitRestOff
	// and the most they rest for a limit, and whether one is asked again
	// in place
	a.LimitRestCap, a.RetryInPlaceOff = pk.LimitRestCap, pk.RetryInPlaceOff
	// what it bills against the official price (#819): an account's editor
	// sets it as a key provider's does (PaulT on Discord, Codex)
	a.PriceRate = pk.PriceRate
	// counted free by the user's word, every account alike
	a.CountFree = pk.CountFree
	// and how it bills, by the user's word (BillingKind)
	a.Billing = pk.Billing
	// the hours the provider bills at its own rate (#2463), as the editor
	// keeps them for the account like the rest of these
	a.RateWindows = pk.RateWindows
	// the extra body fields written for it, which a ChatGPT account's
	// requests take (WithExtraBody, magpie-releases#18)
	a.ExtraBody = pk.ExtraBody
	// the image models unticked in its editor (HiddenDrawers)
	a.HiddenDrawers = pk.HiddenDrawers
	a.HiddenVideomakers = pk.HiddenVideomakers
	a.HiddenAPIModels = pk.HiddenAPIModels
	// and the headers of its replies passed on (#4145)
	a.ReplyHeaders = pk.ReplyHeaders
	// and the headers of the agent's requests passed on
	a.PassHeaders = pk.PassHeaders
	return a
}

// Hidden lists the signed-in accounts the user removed from magpie. The
// file is read once, as parsed until it changes: a parse of it for each
// account was 68 MB of the Providers page's 1.4 GB in twenty loads.
func Hidden() []Provider {
	var out []Provider
	saved := storedFile().Providers
	// most users removed none: then no account is made at all (Accounts
	// reads every sign-in, ~0.6 MB each poll of the Providers page,
	// which asks twice, here and through Excluded)
	if !slices.ContainsFunc(saved, func(p Provider) bool { return p.Hidden }) {
		return nil
	}
	for _, a := range Accounts() {
		for _, p := range saved {
			if p.ID == a.ID && p.Hidden {
				a.Quiet, a.Tucked = p.Quiet, p.Tucked
				out = append(out, a)
			}
		}
	}
	return out
}

func find(ps []Provider, id string) (Provider, bool) {
	for _, p := range ps {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// Find looks a provider up by id (or name, case-insensitively).
func Find(id string) (*Provider, error) {
	p, err := findIn(sharedAll(), id)
	if p != nil {
		c := p.clone() // the caller's to change, as All's are
		p = &c
	}
	return p, err
}

func findIn(all []Provider, id string) (*Provider, error) {
	if p := lookIn(all, id); p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("no provider %q — magpie providers lists them%s", id, readElsewhere())
}

// lookIn is findIn without its error, which looks on disk for where else
// this magpie's files may be (readElsewhere): a request's model not found
// among the providers asked it twice, for nothing (#3394).
func lookIn(all []Provider, id string) *Provider {
	q := strings.ToLower(strings.TrimSpace(id))
	// an id before a name: a provider of the user's called WorkBuddy isn't
	// the workbuddy subscription
	if i := slices.IndexFunc(all, func(p Provider) bool { return p.ID == q }); i >= 0 {
		return &all[i]
	}
	// by index, and copied only when found: ranged by value and returned
	// by address, every provider looked at was copied to the heap
	for i := range all {
		if lowerIs(all[i].Name, q) {
			p := all[i]
			return &p
		}
	}
	for i := range all {
		if slices.Contains(all[i].Was, q) {
			p := all[i]
			return &p
		}
	}
	return nil
}

// lowerIs is strings.ToLower(s) == lower without making the lowered
// string, which lookIn made for every provider it looked at by name. Each
// of s's runes lowered as ToLower lowers it (an invalid byte read as
// U+FFFD, as ToLower writes it) is the next rune of lower.
func lowerIs(s, lower string) bool {
	for _, r := range s {
		got, n := utf8.DecodeRuneInString(lower)
		if n == 0 || got == utf8.RuneError && n == 1 || got != unicode.ToLower(r) {
			return false
		}
		lower = lower[n:]
	}
	return lower == ""
}

// readElsewhere says, for a provider not found, that this magpie reads its
// files from another folder than the app's when XDG_CONFIG_HOME moves them
// and the app's has some (蒙面人 on Discord: a terminal's magpie had no
// Antigravity, which the window showed signed in).
func readElsewhere() string {
	def := appdir.Redirected()
	if def == "" || !grok.IsFile(filepath.Join(def, "providers.json")) && !grok.IsFile(filepath.Join(def, "logins.json")) {
		return ""
	}
	return fmt.Sprintf("\n  this magpie reads its files from %s, as XDG_CONFIG_HOME says; the app opened from the Dock or Start menu keeps them in %s. Run it with XDG_CONFIG_HOME unset (env -u XDG_CONFIG_HOME magpie …) to use those", appdir.Config(), def)
}

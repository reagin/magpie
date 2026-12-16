package api

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/antigravity"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/workbuddy"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// One provider as the page shows it (providerInfo): its models, keys,
// accounts, plans, rates and the agents it serves.

// presetAccessKey is whose account access key a preset's plans are read
// with ("volcengine", "tencent", "" for none) and, when only some of its
// regions are such a plan (Tencent Cloud's Token Plan 企业版 beside its
// personal plan and pay as you go, #1574), their ids; nil when all are.
func presetAccessKey(pr provider.PresetDef) (string, []string) {
	vendor := provider.AccessKeyVendor(provider.Provider{Chat: pr.Chat, Responses: pr.Responses, Anthropic: pr.Anthropic})
	var ids []string
	for _, r := range pr.Regions {
		if v := provider.AccessKeyVendor(provider.Provider{Chat: r.Chat, Responses: r.Responses, Anthropic: r.Anthropic}); v != "" {
			ids = append(ids, r.ID)
			if vendor == "" {
				vendor = v
			}
		}
	}
	if vendor == "" || len(ids) == len(pr.Regions) {
		return vendor, nil
	}
	return vendor, ids
}

// accountLabel is the name and logo an account is shown with: its agent's,
// the subscription's for one no agent magpie configures, and a plugin's
// provider's for a plugin's sign-in, whose agent is "plugin" (#694 listed a
// removed Qoder as "plugin", with no logo).
func accountLabel(p provider.Provider) (name, icon string) {
	a := p.Account
	if a == nil {
		return p.Name, p.Icon
	}
	name, icon = a.Agent, "generic"
	if a.Agent == "factory" {
		// a Factory subscription is magpie's own sign-in, not Droid's
		name, icon = "Factory", "factory"
	} else if a.Agent == provider.MiMoID {
		// a Xiaomi MiMo account, not MiMo Code (the agent "mimo" also names)
		name, icon = "Xiaomi MiMo", "mimocode"
	} else if a.Agent == provider.ChatGPTAPIID {
		// a ChatGPT plan through OpenAI's API, not Codex's backend
		name, icon = "ChatGPT API", "openai"
	} else if a.Agent == "cursor" {
		// a Cursor subscription is served by the gateway, not an agent magpie configures
		name, icon = "Cursor CLI", "cursor"
	} else if a.Agent == "kiro" {
		// Kiro's sign-in is magpie's own, kiro-cli's or the Kiro IDE's
		name, icon = "Kiro", "kiro-color"
	} else if a.Agent == "antigravity" {
		name, icon = "Antigravity", "antigravity-color"
	} else if a.Agent == workbuddy.AIID {
		// WorkBuddy AI, the international build, isn't an agent magpie configures
		name, icon = "WorkBuddy AI", "workbuddy-color"
	} else if a.Agent == provider.CommandCodePlanID {
		// Command Code's CLI keeps the key its sign-in made
		name, icon = "Command Code", "commandcode"
	}
	if !p.IsPlugin() {
		return name, icon
	}
	if pp, ok := provider.PluginOf(p.ID); ok {
		// a plugin's sign-in: named for the provider it signs in to
		name, icon = pp.Name, pluginIcon(pp)
		if name == "" {
			name = p.Name
		}
		if provider.PluginServes(pp.ID) {
			icon = p.Icon // the built-in's, as it was
		}
		return name, icon
	}
	// its plugin not listed now: the provider's own name and logo
	name, icon = p.Name, p.Icon
	if icon == "" {
		icon = "generic"
	}
	return name, icon
}

// pluginPartners are the Plugins page's partners listed now, each new
// until Discover has shown it, unless its plugin is installed already.
func pluginPartners() []pluginPartnerJSON {
	pps := provider.PluginPartners()
	if len(pps) == 0 {
		return nil
	}
	installed := plugin.Load().Plugins
	out := make([]pluginPartnerJSON, 0, len(pps))
	for _, pa := range pps {
		have := slices.ContainsFunc(installed, func(e plugin.Entry) bool { return plugin.PackageName(e.Spec) == pa.Plugin })
		out = append(out, pluginPartnerJSON{ID: pa.ID, Name: pa.Name, Plugin: pa.Plugin, Icon: pa.Icon, Notes: pa.Notes, Langs: pa.Langs, Website: pa.Website, SiteHost: pa.SiteHost, New: !have && !provider.PartnerNoticed(pa.ID)})
	}
	return out
}

// groupFollows is gwGroupJSON.Follows for g.
func groupFollows(g provider.Group) string {
	switch {
	case g.Context == provider.ContextSmallest:
		return "smallest"
	case g.Context > 0:
		return "own"
	}
	return ""
}

// mediaInputs is which of video and audio a model's input kinds hold, in
// that order: what the Gateway list shows beside its images (images have
// their own flag, and pdf and text go without saying).
func mediaInputs(kinds []string) []string {
	var out []string
	for _, k := range []string{"video", "audio"} {
		if slices.Contains(catalog.Kinds(kinds), k) {
			out = append(out, k)
		}
	}
	return out
}

// groupsOnce is find with each group's members found once: every agent
// on a group, and the gateway's list after them, asked for the same
// group's again, a Member over a kilobyte each (8 MB of forty polls of
// the Providers page with real accounts). The page only reads them.
func groupsOnce(find func(string) (provider.Group, []provider.Member, bool)) func(string) (provider.Group, []provider.Member, bool) {
	type found struct {
		g  provider.Group
		ms []provider.Member
		ok bool
	}
	seen := map[string]found{}
	return func(id string) (provider.Group, []provider.Member, bool) {
		if f, ok := seen[id]; ok {
			return f.g, f.ms, f.ok
		}
		g, ms, ok := find(id)
		seen[id] = found{g, ms, ok}
		return g, ms, ok
	}
}

// presetOwnClient says a provider added from pr goes as a client of its
// vendor's own (provider.OwnClient): OpenCode's, Cline's, Kilo's, another
// magpie.
func presetOwnClient(pr provider.PresetDef) bool {
	return provider.Provider{Preset: pr.ID, Chat: pr.Chat, Responses: pr.Responses, Anthropic: pr.Anthropic}.OwnClient()
}

// markAgyOn is provider.MarkAgyOn, which a test replaces: it reads agy's
// keyring.
var markAgyOn = provider.MarkAgyOn

func providerInfo(p provider.Provider) providerJSON {
	return providerInfoWith(p, p.Listing(), nil, nil)
}

// providerInfoWith is providerInfo with the Claude Desktop numbers read
// once for the whole list (desktopNumbers), and the provider's models
// given: the vendor's list read once for the picks, what is exposed and
// the newest of each family, as each read builds it whole.
func providerInfoWith(p provider.Provider, ls provider.Listing, agents []agentUse, desktop map[string]string) providerJSON {
	pv := &providerView{p: p, ls: ls, agents: agents, desktop: desktop}
	pv.avail = ls.Available
	pv.out = providerJSON{
		ID: p.ID, Name: p.Name, Icon: p.Icon, IconFrom: p.IconFrom, Preset: p.Preset, Host: p.Host(),
		Chat: p.Chat, Responses: p.Responses, Anthropic: p.Anthropic, Gemini: p.Gemini, Decide: p.Decide, BaseAPI: p.BaseAPI, ModelTest: p.ModelTest(), TestsAs: p.TestClients(), TestPicks: p.TestPicks(), DecideTest: p.AsksDecideModels(), MarksKinds: p.MarksKinds(),
		Catalog: p.Catalog, Website: p.Website, KeysURL: p.KeysURL,
		Proxy: p.Proxy, AccountProxies: p.AccountProxies, AccountModels: p.AccountModels, AccountCaps: p.AccountCaps, AccountWindowCaps: p.AccountWindowCaps, AccountWindowAmounts: p.AccountWindowAmounts, AccountNames: p.AccountNames, Headers: p.Headers, ExtraBody: p.ExtraBody, ReplyHeaders: p.ReplyHeaders, PassHeaders: p.PassHeaders, Searches: p.Searches, Cline: p.ClinePinnable(), PinUpstream: p.PinUpstream, Unredacted: p.Unredacted, CountFree: p.CountFree, Billing: p.Billing, BillingKind: p.BillingKind(), InsecureTLS: p.InsecureTLS, TakesInsecureTLS: p.TakesInsecureTLS(), HTTP1: p.HTTP1, TakesHTTP1: p.TakesHTTP1(), ClientCert: tilde(p.ClientCert), ClientKey: tilde(p.ClientKey), ServerCA: tilde(p.ServerCA), TakesClientCert: p.TakesClientCert(), ServerPin: p.ServerPin, TakesServerPin: p.TakesServerPin(), Resolve: p.Resolve, TakesResolve: p.TakesResolve(), Addresses: p.Addresses, TakesAddresses: p.TakesAddresses(), Socket: p.Socket, TakesSocket: p.TakesSocket(), LimitRestOff: p.LimitRestOff, TakesLimitRestOff: p.TakesLimitRestOff(), LimitRestCap: p.LimitRestCap, RetryInPlaceOff: p.RetryInPlaceOff, UpstreamProviders: p.UpstreamProviders, ImageFilesOff: p.ImageFilesOff, TakesImageFiles: p.TakesImageFiles(), Flex: p.Flex, TakesFlex: p.TakesFlex(), TakesCheckin: provider.RelayCheckinTakes(p), NativeCompaction: p.NativeCompaction, CarriesCompaction: p.CarriesCompaction(), PassUserAgent: !p.MagpieUserAgent, OwnClient: p.OwnClient(), PassErrors: p.PassErrors, TakesPassErrors: p.TakesPassErrors(), StreamOff: p.StreamOff, AuthHeader: p.AuthHeader, BothAuth: p.BothAuth(), BalanceURL: p.BalanceURL, BalancePath: p.BalancePath, BalanceMethod: p.BalanceMethod, QuotaGroups: p.QuotaGroups, NoBalanceProbe: p.NoBalanceProbe, ModelsURL: p.ModelsURL, MediaURL: p.MediaURL, MediaAPI: p.MediaAPI, ListOff: p.ListsOff(), TakesListOff: p.Account == nil && !p.IsPlugin() && !p.DecideOnly(), TakesModelHeaders: p.Account == nil, PicksUpstream: p.PicksUpstream(), DecideAPIKind: p.DecideAPIKind(),
		Ready: p.Ready(), Chosen: p.PicksOf(pv.avail), Agents: make([]providerAgent, 0, len(agents)),
		Fallback: p.Fallback, Routing: p.Routing, Sink: p.Sink, UseFirst: p.UseFirst, NoStandIn: p.NoStandIn, Affinity: p.Affinity, KeepLogin: p.KeepLogin, KeepLoginAs: p.KeepLoginAs, SwitchOnly: p.SwitchOnly, RestartApp: p.RestartApp, AutoSwitch: p.AutoSwitchOn(), Self: p.SelfAnswered(), KeepSelf: p.KeepSelf, ThisDevice: p.OnThisDevice(), CapStop: p.CapStop, CapCareful: p.CapCareful, Unlisted: p.Unlisted, NoModels: p.ServesNone(), BestInFamily: p.BestInFamily && len(p.Models) == 0 && !p.NoModels, FreeOnly: p.FreeOnly && len(p.Models) == 0 && !p.NoModels, Off: p.Off, Contexts: p.Contexts,
		MaxConcurrency: p.MaxConcurrency, PluginConcurrency: p.PluginConcurrency(), MaxAccounts: p.MaxAccounts, PluginAccounts: p.PluginAtOnce(), PriceRate: p.PriceRate, KeyPriceRates: p.KeyPriceRates, TopUpRate: p.TopUpRate, RateReadHours: p.RateReadHours, KeyGroupRates: keyGroupRatesOf(p), KeyRateFactors: p.KeyRateFactors, EndpointPriceRates: p.EndpointPriceRates, RateEndpoints: rateEndpointsOf(p), AgentAccounts: p.AgentAccounts,
		RateWindows: p.RateWindows, RateNow: rateNowOf(p, time.Now()),
		AccountConcurrency: p.AccountConcurrency, AccountWeights: p.AccountWeights, QueueLimit: p.QueueLimit, QueueWait: p.QueueWait, NoQueue: p.NoQueue, FirstToken: p.FirstToken, MaxRPM: p.MaxRPM, MaxSessions: p.MaxSessions, MaxImages: p.MaxImages,
		Outputs: provider.OutputsOf(p.ID), Compacts: provider.CompactsOf(p.ID),
	}
	pv.accountInfo()
	pv.credentials()
	pv.keyRows()
	pv.modelSetup()
	pv.modelRows()
	return pv.out
}

// providerView is one provider's row of the Providers page as it is made:
// the provider, what was read once for the list, and what each part works
// out for the parts after it.
type providerView struct {
	// what providerInfoWith was given
	p       provider.Provider
	ls      provider.Listing
	agents  []agentUse
	desktop map[string]string

	// set by providerInfoWith
	avail []catalog.Model
	out   providerJSON

	// set by modelSetup
	exposed     map[string]bool
	exposedList []catalog.Model
	held        settings.Settings
	named       func(m catalog.Model, on bool) modelJSON

	// each model's provider/model ref, made once: the settings' maps and
	// every agent's hidden list are looked up by it
	refs []string
}

// accountInfo adds what the provider's account, key and balance say
// beyond its fields: its seats and users, the key as the editor shows it,
// and how its balance is read.
func (pv *providerView) accountInfo() {
	p := pv.p
	if p.Account != nil && p.Account.Agent == p.ID {
		pv.out.SignInMoves = provider.SignInMovesOf(p.ID)
	}
	if p.KeptToAgent() {
		pv.out.KeptTo = p.KeptAgentName()
	}
	if p.AutoSwitch && p.ID == "agy-cli" {
		pv.out.AgyWait = provider.AgyWaiting()
	}
	pv.out.AgentChoices = agentChoicesOf(p)
	if p.Account != nil {
		for _, r := range p.AccountRefs() {
			if s := provider.SeatNameOf(p.ID, r); s != "" {
				if pv.out.AccountSeats == nil {
					pv.out.AccountSeats = map[string]string{}
				}
				pv.out.AccountSeats[strings.ToLower(strings.TrimSpace(r))] = s
			}
			if u := p.PluginUser(r); u != "" {
				if pv.out.AccountUsers == nil {
					pv.out.AccountUsers = map[string]string{}
				}
				pv.out.AccountUsers[strings.ToLower(strings.TrimSpace(r))] = u
			}
		}
	}
	pv.out.BalanceQuery = provider.TakesBalanceQuery(p)
	if p.BalanceURL == "" {
		pv.out.BalanceFound, pv.out.BalanceFoundField, _ = provider.BalanceFound(p)
		pv.out.BalanceProbe, pv.out.BalanceUndetected = provider.BalanceProbeState(p)
	}
	if pv.out.Fallback == nil {
		pv.out.Fallback = []string{}
	}
	if p.Account == nil {
		for _, s := range p.Speaks() {
			pv.out.Speaks = append(pv.out.Speaks, string(s))
		}
	}
	if pv.out.Chosen == nil {
		pv.out.Chosen = []string{}
	}
	pv.out.HideWords = hideWords(p)
	if pr := provider.Preset(p.Preset); pr != nil {
		pv.out.Sponsored = pr.Sponsored
		pv.out.Key.Optional = pr.NoKey
	}
	pv.out.BalanceToken.Takes, pv.out.BalanceToken.Set = provider.TakesBalanceToken(p), p.BalanceToken != ""
	pv.out.KeyBalanceAuth = provider.TakesKeyBalanceAuth(p)
	pv.out.KeyAccessKey = provider.TakesKeyAccessKey(p)
	if provider.TakesZhipuTeam(p) {
		pv.out.ZhipuTeam = &provider.ZhipuTeam{}
		if p.ZhipuTeam != nil {
			*pv.out.ZhipuTeam = *p.ZhipuTeam
		}
	}
}

// credentials adds the access key and plan a preset's vendor asks for,
// the proxy and egress, and the keys.
func (pv *providerView) credentials() {
	p := pv.p
	// a provider of a preset with such a plan among its regions takes one
	// wherever it is, the editor showing it at those regions; a custom
	// provider none until it has one (provider.AsksAccessKey, ysm119)
	vendor := provider.AsksAccessKey(p)
	if pr := provider.Preset(p.Preset); vendor == "" && pr != nil {
		vendor, _ = presetAccessKey(*pr)
	}
	if vendor != "" || p.AccessKeyID != "" || p.SecretAccessKey != "" {
		pv.out.AccessKey = &accessKeyJSON{Vendor: vendor, ID: p.AccessKeyID, SecretSet: p.SecretAccessKey != "", TokenSet: p.SessionToken != ""}
	}
	if p.IsVertex() {
		pv.out.Vertex = &provider.Vertex{}
		if p.Vertex != nil {
			*pv.out.Vertex = *p.Vertex
		}
	}
	if site := provider.StepFunSite(p); site != "" {
		pv.out.StepPlan = &stepPlanJSON{site, provider.StepFunSignedIn(p.ID), provider.StepFunSignInURL(site), provider.StepFunBookmarklet(), false, provider.StepPlanByKey(p)}
	}
	if provider.QianwenPlan(p) {
		pv.out.QianwenPlan = &qianwenPlanJSON{provider.QianwenSignedIn(p.ID), provider.QianwenAccount(p.ID)}
	}
	if provider.OpenCodeAccountFor(p) {
		a := provider.OpenCodeAccountNow()
		pv.out.OpenCodeAccount = &a
	}
	if provider.QianfanPlan(p) {
		pv.out.QianfanPlan = &stepPlanJSON{"", provider.QianfanSignedIn(p.ID), provider.QianfanSignInURL, provider.QianfanBookmarklet(), provider.QianfanEnded(p.ID), false}
	}
	pv.out.Key.Set = p.Key != ""
	pv.out.Key.Masked = provider.Mask(p.Key)
	pv.out.ProxyGone = provider.ProxyGone(p)
	if p.ID == "claude" {
		if cs := provider.ClaudeProxies(); len(cs) > 0 {
			r := egress.Worst(cs)
			pv.out.Egress = &r
		}
	}
	if provider.BuiltinRetired(p.ID) {
		// only its plugin's row is listed now: built-in accounts not moved
		// yet are providersJSON.Unmoved's
		pv.out.Move = &moveJSON{Package: provider.MovePackage(p.ID), State: provider.MovePlugin}
	} else if provider.Movable(p.ID) {
		m, _ := provider.MigrationOf(p.ID)
		pv.out.Move = &moveJSON{Package: provider.MovePackage(p.ID), State: m.State, Error: m.Err, Why: m.Why}
		if m.State == provider.MoveMoving {
			pv.out.Move.State = ""
		}
	}
	if anon := p.AnonymousKey(); anon != "" && p.Account == nil && !p.HasKey(anon) {
		pv.out.AnonKey = anon
	}
	pv.out.KeyList = p.KeyList()
	if pv.out.KeyList == nil {
		pv.out.KeyList = []provider.KeyInfo{}
	}
}

// keyRows says on each key's row why it rests, what it has spent of its
// caps and budgets and what is left of its balance, and the account's
// rests.
func (pv *providerView) keyRows() {
	p := pv.p
	// a key the gateway passes over after a failure says so on its row,
	// with the vendor's words, as an account's row does (accountRests):
	// without them a key's "400 · out of credit" said nothing of what its
	// vendor answered (@YsiCing on X)
	restKey := p.RestKeys()
	for i, k := range pv.out.KeyList {
		if !k.On {
			continue
		}
		key := restKey(k)
		if r, ok := keyRestOf(key); ok {
			pv.out.KeyList[i].Rest = &provider.KeyRest{Why: r.Why, Status: r.Status, Until: r.Until, Key: key, Probed: r.Probed, By: r.By, Vendor: r.Vendor, Error: r.Error, Rate: r.Rate}
		} else if n, ok := limitNoticeOf(key); ok {
			pv.out.KeyList[i].Rest = noticeRest(n)
		}
	}
	keyModelRests(p.ID, pv.out.KeyList, restKey)
	// and one with a spend cap, what it has spent of it (the gateway
	// holds it at the cap by the same count, gateway.spendHeld)
	for i, k := range pv.out.KeyList {
		sc, ok := p.KeySpendCap(k.ID)
		if !ok {
			continue
		}
		start, reset := sc.Window(time.Now())
		ks := &provider.KeySpend{SpendCap: sc, Spent: usage.KeySpent(k.ID, start)}
		ks.Held = ks.Spent >= sc.USD
		if !reset.IsZero() {
			ks.Reset = &reset
		}
		pv.out.KeyList[i].Spend = ks
	}
	// and its budgets, what it has spent of each (the gateway holds the
	// provider at them by the same count, gateway.budgetHeld)
	for _, b := range p.BudgetsOn() {
		start, reset := b.Window(time.Now())
		spent, _, ok := usage.ProviderSpent(p.ID, start)
		pv.out.Budgets = append(pv.out.Budgets, budgetJSON{SpendCap: b, Spent: spent, Reset: reset, Held: !ok || spent >= b.USD, Unknown: !ok})
	}
	// a key whose windows magpie reads takes a usage cap as an account
	// does, and says when the cap holds it (the gateway holds it by the
	// same reading, gateway.keyCapHeld)
	if p.TakesUsageCap() && p.Account == nil {
		now := time.Now()
		for i, k := range pv.out.KeyList {
			pv.out.KeyList[i].UsageCap = true
			ka, ok := p.KeyAccountOf(k.ID)
			if !ok {
				continue
			}
			if h := p.KeyCapHeld(ka, "", now, keyAllowance); h != nil {
				// and the models it still serves at the cap: OpenCode
				// Go's free ones, which no window counts (#7773)
				pv.out.KeyList[i].CapHeld = &provider.KeyCapState{Used: h.Used, Cap: h.Cap, Back: h.Back, Free: p.KeyCapLeaves(ka, now, keyAllowance)}
			}
		}
	}
	// and one with a balance typed, what is left of it (the card on the
	// Usage page shows the same, provider.ownBalanceCard)
	pv.out.TakesOwnBalance = p.TakesOwnBalance()
	for i, k := range pv.out.KeyList {
		if e, ok := p.OwnBalanceEstimate(k.ID); ok {
			pv.out.KeyList[i].Balance = &e
		}
	}
	if !pv.out.Key.Set && p.Ready() {
		pv.out.Key.Optional = true
	}
	for id, gs := range provider.MemberGroups() {
		if m, ok := strings.CutPrefix(id, p.ID+"/"); ok {
			if pv.out.Groups == nil {
				pv.out.Groups = map[string][]string{}
			}
			pv.out.Groups[m] = gs
		}
	}
	for id, gs := range provider.GroupKept() {
		if m, ok := strings.CutPrefix(id, p.ID+"/"); ok {
			if pv.out.KeptBy == nil {
				pv.out.KeptBy = map[string][]string{}
			}
			pv.out.KeptBy[m] = gs
		}
	}
	if a := p.Account; a != nil {
		pv.out.Account = &accountJSON{Account: *a, Agent: a.Agent}
		pv.out.Account.Name, pv.out.Account.Icon = accountLabel(p)
		pv.out.Account.Logins = provider.Logins(a.Agent)
		if a.Agent == "claude" {
			pv.out.Account.WSL = provider.ClaudeInWSL()
		}
		if pp, ok := provider.PluginOf(p.ID); ok && p.IsPlugin() {
			// a plugin's sign-in: the page follows it by the provider's id
			pv.out.Account.Agent, pv.out.Account.Builtin = p.ID, pp.ID
			// agy-cli's and agy-tui's rows are read when the user refreshes
			// each one, as any other plugin's row is refreshed, once its
			// plugin reads usage at all (agy-tui 0.1.14): before, agy-tui's
			// rows still say magpie doesn't read it (#8908)
			asked := provider.UsageReadWhenAsked(p.ID) && (pp.ID == antigravity.CLIID || pp.Usage)
			pv.out.Account.NoUsage = provider.UsageWithheld(pp.ID) && !asked
			pv.out.Account.Logins = provider.Logins(p.ID)
			if pp.ID == antigravity.CLIID {
				pv.out.Account.SignIn = markAgyOn(pv.out.Account.Logins)
			}
			if pv.out.Icon == "" || pv.out.Icon == "generic" {
				pv.out.Icon = pv.out.Account.Icon
			}
		}
	}
	if p.Account != nil {
		pv.out.AccountRests = accountRests(p.ID)
	}
}

// modelSetup reads once for the list what each model's row is made from,
// and makes named, which makes a row.
func (pv *providerView) modelSetup() {
	p, ls, desktop := pv.p, pv.ls, pv.desktop
	pv.exposed = map[string]bool{}
	pv.exposedList = ls.Exposed
	for _, m := range pv.exposedList {
		pv.exposed[m.ID] = true
	}
	newest := map[string]bool{}
	for _, m := range ls.Newest {
		newest[m.ID] = true
	}
	names, kept := p.ModelNames(), p.ModelEfforts()
	// only read, so the settings every look shares: a copy of its own for
	// each provider was 16 MB of what twenty window polls allocated
	pv.held = settings.Shared()
	sames := pv.held.ModelSameAs
	// a list fetched before magpie kept each model's most: the one Codex
	// CLI keeps says it
	var most []catalog.Model
	if p.Account != nil && p.Account.Agent == "codex" {
		most = catalog.Codex()
	}
	// read once for the list: read for each model, three times over, it
	// was most of the Providers page's wait with many models (lml on
	// Discord, Windows)
	set := pv.held
	noAPI := p.NoAPI()
	ultraModels := sync.OnceValue(provider.UltraModels)
	// the provider's catalogs worked out once, and each model priced once
	// for its list price and whether it is free
	pricer := p.Pricer()
	disabled := provider.DisabledPattern()
	// the keys in use, whose lists say which model each has (fetchPerKey)
	var onKeys []string
	for _, k := range pv.out.KeyList {
		if k.On {
			onKeys = append(onKeys, k.ID)
		}
	}
	keyAt := make(map[string]int, len(onKeys))
	for i, id := range onKeys {
		keyAt[id] = i
	}
	// each model's load over the accounts, the accounts read once
	loadSpan := p.ModelLoadSpans(time.Now())
	if loadSpan == nil {
		loadSpan = func(string) (provider.LoadSpan, bool) { return provider.LoadSpan{}, false }
	}
	// the names the agents' lists show, counted once for the list (Twin)
	listedNames := sync.OnceValue(func() map[string]provider.NameCount { return provider.NamesListed("") })
	pv.named = func(m catalog.Model, on bool) modelJSON {
		ref := p.ID + "/" + m.ID
		pv.refs = append(pv.refs, ref)
		images := m.Images || catalog.SeesImages(m.ID)
		if m.ImageInput != nil {
			images = *m.ImageInput
		}
		own := images
		said, imageSet := provider.ImageOverrideIn(set, p.ID, m.ID)
		if imageSet {
			images = said
		}
		window := p.WindowIn(m, set)
		j := modelJSON{ID: m.ID, Name: m.Name, Efforts: provider.EffortsOf(m), On: on, Context: window, Output: p.PublishedReplyLimitIn(m, set, window), Listed: provider.ListedWindow(m), ListedOutput: p.PublishedReplyLimitIn(m, settings.Settings{}, provider.ListedWindow(m)), Max: m.MaxContext, Free: m.Free, Rate: m.Rate, RateWas: m.RateWas, Tag: m.Tag, Images: images, ImageSet: imageSet, Own: own, Best: newest[m.ID], Inputs: mediaInputs(provider.InputsOf(m))}
		j.Released = cmp.Or(m.Released, catalog.ReleasedOf(m.ID))
		if levels := pv.held.ModelEffortOverrides[ref]; len(levels) > 0 {
			j.ListedEfforts, j.Efforts, j.Override = j.Efforts, slices.Clone(levels), true
		}
		j.FastOffered, j.Offers = pv.held.ModelFastOffered[ref], provider.FastOfferable(p)
		list, listed, free := pricer.Prices(set, m.ID)
		j.Zero = !m.Free && free
		if j.Keys, j.KeyCount = keysApart(m.Keys, onKeys, keyAt); j.KeyCount == len(j.Keys) {
			j.KeyCount = 0
		}
		// a plugin reports a model's load by its own id, not one the user
		// lists it by (axelburks on Discord), and by the account
		ownID := p.OwnModelID(m.ID)
		// the tag its plugin changed since it listed the model (magpie.tag)
		if tag, ok := p.PluginTag(m.ID); ok {
			listed := j.Tag
			j.Tag, j.TagListed = tag, &listed
		}
		if s, ok := loadSpan(m.ID); ok {
			j.Load = &s.Lo
			if s.Hi != s.Lo {
				j.LoadTo = &s.Hi
			}
			j.Loads = s.Named()
		}
		if i := slices.IndexFunc(most, func(c catalog.Model) bool { return c.ID == m.ID }); j.Max == 0 && i >= 0 {
			j.Max = most[i].MaxContext
		}
		if n, ok := names[m.ID]; ok {
			j.Default = cmp.Or(m.Name, m.ID)
			j.Name = n
		} else if pv.held.IDNames {
			// Model IDs as names: by its id, as the agents' lists name it
			// (#8645)
			j.Name = ref
		} else {
			j.Plain = m.Plain
		}
		j.Twin = on && !pv.held.IDNames && listedNames()[strings.ToLower(cmp.Or(j.Plain, j.Name, m.ID))].Models > 1
		if p.IsRemoteMagpie() {
			j.By = m.By
			if m.RoutingGroup() {
				// drawn first, with no maker (modelOrder)
				j.Route, j.Maker, j.Released = true, "", ""
			}
			j.Local = m.Local != "" && !m.RoutingGroup() && m.By != ""
		}
		if api, ok := p.ModelAPI(m.ID); ok {
			j.API = string(api)
		}
		for _, a := range p.ListedAPIs(m.ID) {
			if slices.Contains(provider.Protocols, a) {
				j.Auto = append(j.Auto, string(a))
			}
		}
		j.NoAPI = noAPI(m.ID)
		j.Same = sames[ref]
		if ownID != m.ID {
			j.Vendor = ownID
		}
		j.IDs = p.TakesModelIDs()
		j.Kind = p.ModelKind(m.ID)
		if p.Account == nil {
			j.Headers = pv.held.ModelHeaders[ref]
		}
		j.System = pv.held.ModelSystemPrompts[ref]
		j.Upstream = pv.held.ModelUpstreams[ref]
		j.Proxy = pv.held.ModelProxies[ref]
		j.EffortBy = pv.held.ModelEffortDeciders[ref]
		if j.CanFast = provider.CanFast(p, m.ID); j.CanFast {
			j.Tier = pv.held.ModelTiers[ref]
			j.CanUltra = provider.UltraOn(p, m.ID, ultraModels())
		}
		// a value the page reads as its default isn't sent: the window and
		// reply limit the vendor listed are the ones in use unless the user
		// set their own, and most models merge by their own id
		if j.Merge = provider.MergeName(p, m.ID); j.Merge == m.ID {
			j.Merge = ""
		}
		if j.Listed == j.Context {
			j.Listed = 0
		}
		// GPT-5.4 and later: 922,000 of prompt (Context), 1,050,000 in
		// all, as OpenAI names it; a window the user set is its own
		if w := catalog.WholeOf(m.ID, j.Context); j.Listed == 0 && w > j.Context {
			j.Whole = w
		}
		if j.ListedOutput == j.Output {
			j.ListedOutput = 0
		}
		j.Desktop = desktop[ref]
		j.Disabled = disabled(p.ID, m.ID)
		if mp, ok := pv.held.ModelPrices[ref]; ok {
			if pr, bad := mp.Price(); bad == "" {
				j.Price = &pr
			}
		}
		if listed {
			j.List, j.RemoteList = &list, p.RemotePriced(m.ID)
		} else if pr, ok := provider.MakerPrice(m.ID); ok {
			j.List = &pr
		}
		if j.List != nil {
			// an off-peak price, doubled at peak hours: the editor says so
			if k := p.PeakOf(m.ID); k != "" {
				j.List.Peak = k
			}
		} else if pr, ok := provider.SamePriceIn(pv.held, p.ID, m.ID); ok {
			j.List = &pr // the model it is the same as, beside it (#2344)
		}
		if len(j.Efforts) == 0 {
			j.Efforts, j.Given = provider.Levels, true
		}
		if k, ok := kept[m.ID]; ok {
			j.Kept = slices.DeleteFunc(slices.Clone(j.Efforts), func(e string) bool { return !slices.Contains(k, e) })
		}
		if provider.Reasonless(p.ID, m.ID) {
			// none of its levels is kept: each is there to tick again
			j.Reasonless, j.Kept = true, nil
		}
		return j
	}
}

// modelRows makes the list's rows: the picks the vendor's list lacks
// first, the decision models, then the image, video and API models apart.
func (pv *providerView) modelRows() {
	p, ls, agents := pv.p, pv.ls, pv.agents
	avail, exposed, exposedList := pv.avail, pv.exposed, pv.exposedList
	held, named := pv.held, pv.named
	// the rows counted before any is made, so the list is made once at its
	// size: grown by append for the decision models and the picks it
	// lacked, and again to put those picks in front, it was 8 MB of what
	// twenty polls of the Providers page allocated with real accounts
	seen := make(map[string]bool, len(avail))
	for _, m := range avail {
		seen[m.ID] = true
	}
	// Keep an explicit empty list for remote magpie: the editor must not
	// guess that a Jev Router chat model answers System One.
	var deciders []string
	if p.IsRemoteMagpie() {
		deciders = []string{}
	}
	var unlisted []catalog.Model // decision models the vendor list lacks
	for _, m := range p.DecisionModels() {
		deciders = append(deciders, m.ID)
		if !seen[m.ID] {
			seen[m.ID] = true
			unlisted = append(unlisted, m)
		}
	}
	// picks the vendor list does not know go first, so they are visible,
	// the last one picked foremost
	// counted first: a catalog.Model is large, and growing the list by
	// append for a provider whose picks the vendor list lacks was 6 MB of
	// what forty polls of the Providers page allocated with real accounts
	nFront := 0
	for _, m := range exposedList {
		if !seen[m.ID] {
			nFront++
		}
	}
	var front []catalog.Model
	if nFront > 0 {
		front = make([]catalog.Model, 0, nFront)
	}
	for _, m := range exposedList {
		if !seen[m.ID] {
			front = append(front, m)
			// one picked by hand that is a decision model all the same
			// (OpenRouter's inception/mercury-decide:free, coeo91 on
			// Discord) is tested and marked as one in the editor
			if deciders != nil && p.DecidesModel(m.ID) {
				deciders = append(deciders, m.ID)
			}
		}
	}
	pv.out.Models = make([]modelJSON, 0, len(front)+len(avail)+len(unlisted))
	pv.refs = make([]string, 0, cap(pv.out.Models))
	for i := len(front) - 1; i >= 0; i-- {
		pv.out.Models = append(pv.out.Models, named(front[i], true))
	}
	for _, m := range avail {
		pv.out.Models = append(pv.out.Models, named(m, exposed[m.ID]))
	}
	for _, m := range unlisted {
		pv.out.Models = append(pv.out.Models, named(m, exposed[m.ID]))
	}
	if deciders != nil {
		pv.out.Deciders = &deciders
	}
	pv.out.Exposed = len(exposed)
	for _, m := range gateway.RetrievalModels(p, catalog.ServesEmbedding) {
		pv.out.EmbedIDs = append(pv.out.EmbedIDs, m.ID)
	}
	for _, m := range gateway.RetrievalModels(p, catalog.ServesRerank) {
		pv.out.RerankIDs = append(pv.out.RerankIDs, m.ID)
	}
	for _, m := range p.AudioModelsWithAvailable(ls.Available) {
		if m.Serves == catalog.ServesTranscription {
			pv.out.TranscribeIDs = append(pv.out.TranscribeIDs, m.ID)
		} else {
			pv.out.SpeechIDs = append(pv.out.SpeechIDs, m.ID)
		}
		if m.Name != "" && m.Name != m.ID {
			if pv.out.AudioNames == nil {
				pv.out.AudioNames = map[string]string{}
			}
			pv.out.AudioNames[m.ID] = m.Name
		}
	}
	pv.out.APIModels = len(pv.out.EmbedIDs)+len(pv.out.RerankIDs)+len(pv.out.TranscribeIDs)+len(pv.out.SpeechIDs) > 0
	for _, ids := range [][]string{pv.out.EmbedIDs, pv.out.RerankIDs, pv.out.TranscribeIDs, pv.out.SpeechIDs} {
		for _, id := range ids {
			if p.APIModelHidden(id) {
				pv.out.HiddenAPIModels = append(pv.out.HiddenAPIModels, id)
			}
		}
	}
	if len(pv.out.Models) == 0 {
		// a vendor of embedding and rerank models alone (heatonz)
		pv.out.Retrieval = len(pv.out.EmbedIDs) + len(pv.out.RerankIDs)
	}
	// its image models aren't among those agents chat with; the editor
	// lists them apart, as Settings → Models → Images is where one is picked
	for _, m := range gateway.DrawersOf(p, func() []catalog.Model { return ls.Available }) {
		pv.out.DrawIDs = append(pv.out.DrawIDs, m.ID)
		if held.IDNames {
			// by its id too, as the chat models above (#8645)
			m.Name = provider.ShownName(held, p.ID+"/"+m.ID, m.Name)
		}
		if m.Name != "" && m.Name != m.ID {
			if pv.out.DrawNames == nil {
				pv.out.DrawNames = map[string]string{}
			}
			pv.out.DrawNames[m.ID] = m.Name
		}
	}
	pv.out.Draws = len(pv.out.DrawIDs)
	pv.out.DrawPicks = pv.out.Draws > 0 && gateway.VendorPicksDrawer(p)
	for _, id := range pv.out.DrawIDs {
		if p.DrawerHidden(id) {
			pv.out.HiddenDrawers = append(pv.out.HiddenDrawers, id)
		}
	}
	// its video models likewise (axelburks on Discord: an Ark key's
	// Seedance had nowhere to be ticked)
	for _, m := range gateway.VideomakersOf(p, func() []catalog.Model { return ls.Available }) {
		pv.out.FilmIDs = append(pv.out.FilmIDs, m.ID)
		if p.VideomakerHidden(m.ID) {
			pv.out.HiddenVideomakers = append(pv.out.HiddenVideomakers, m.ID)
		}
	}
	for _, id := range append(slices.Clone(pv.out.DrawIDs), pv.out.FilmIDs...) {
		if k := p.ModelKind(id); k != "" {
			if pv.out.MediaKinds == nil {
				pv.out.MediaKinds = map[string]string{}
			}
			pv.out.MediaKinds[id] = k
		}
	}
	if t, ok := p.Listed(); ok {
		pv.out.Fetched = &t
	}
	pv.out.ListError = p.ListError()
	for _, a := range agents {
		pa := providerAgent{ID: a.ID, Name: a.Name, Icon: a.Icon, Current: a.pid == p.ID, Model: a.model}
		if a.inGroup {
			for _, m := range a.members {
				if m.Provider.ID == p.ID {
					pa.Current, pa.Model, pa.Group = true, m.Model, a.group.Name
					break
				}
			}
		}
		if a.off != nil {
			for i, m := range pv.out.Models {
				if a.off(pv.refs[i]) {
					pa.Hides = append(pa.Hides, m.ID)
				}
			}
		}
		pv.out.Agents = append(pv.out.Agents, pa)
	}
}

// keyGroupRatesOf is each of p's keys' group rate read from its relay, by
// the key's id: nil when none was read.
func keyGroupRatesOf(p provider.Provider) map[string]float64 {
	if p.Account != nil || p.Key == "" {
		return nil
	}
	var out map[string]float64
	for _, k := range p.KeyList() {
		if g, ok := p.KeyGroupRate(k.ID); ok {
			if out == nil {
				out = map[string]float64{}
			}
			out[k.ID] = g
		}
	}
	return out
}

// rateNowOf is what p bills at at t (#2463): its price rate times the
// rate of the window holding t, 0 when that comes to 1× or p has no
// windows (a price rate alone is the editor's to show).
func rateNowOf(p provider.Provider, t time.Time) float64 {
	if len(p.RateWindows) == 0 {
		return 0
	}
	r := 1.0
	if p.PriceRate > 0 {
		r = p.PriceRate
	}
	if w := p.RateAt(t); w > 0 {
		r *= w
	}
	if r == 1 {
		return 0
	}
	return r
}

// fetchedCount is the number of models a refetch says it found: the
// models the editor lists from it, not the vendor's ids. Antigravity lists
// a model once per thinking level, which the editor shows as one model
// with those levels (and Cursor and Devin fold theirs the same way), so
// "Antigravity: 23 models" sat over 17 chips (#2069). The ids counted
// stand when the provider offers none.
func fetchedCount(p provider.Provider, ids int) int {
	if n := len(p.Available()); n > 0 {
		return n
	}
	return ids
}

// withdrawnLines are the withdrawn plugins still on. One turned off
// sends nothing anywhere, so it gets no line.
func withdrawnLines() []withdrawnJSON {
	list := plugin.Load().Plugins
	var out []withdrawnJSON
	for _, w := range plugin.WithdrawnKept() {
		if w.Off {
			continue
		}
		// the plugin to use instead (w.Package), on
		insteadOn := slices.ContainsFunc(list, func(e plugin.Entry) bool { return !e.Off && plugin.PackageName(e.Spec) == w.Package })
		out = append(out, withdrawnJSON{Withdrawal: w, Beside: insteadOn && w.ID == "antigravity" && provider.AgyHasEvery()})
	}
	return out
}

// agentChoicesOf is p's accounts and keys to set an agent to, none when
// it has one only: there is nothing to choose.
func agentChoicesOf(p provider.Provider) []agentChoiceJSON {
	ids := p.AccountIDs()
	if len(ids) < 2 {
		return nil
	}
	out := make([]agentChoiceJSON, 0, len(ids))
	for _, a := range ids {
		out = append(out, agentChoiceJSON{ID: a.ID, Name: a.Shown(p)})
	}
	return out
}

// rateEndpointsOf is the APIs p's editor rates apart, chat, responses,
// anthropic or gemini: none where it has fewer than two, there being
// nothing to tell apart from its price rate.
func rateEndpointsOf(p provider.Provider) []string {
	if p.Account != nil {
		return nil
	}
	eps := p.RateEndpoints()
	if len(eps) < 2 {
		return nil
	}
	out := make([]string, len(eps))
	for i, ep := range eps {
		out[i] = string(ep)
	}
	return out
}

package provider

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider/devin"
)

// openAIEndpoints are the paths magpie asks under an OpenAI base (Chat's
// and Responses'), which a base given whole is cut of (openAIBase).
var openAIEndpoints = [...]string{"/chat/completions", "/responses"}

// openAIBase is u, an OpenAI base URL (Chat's or Responses'), without the
// endpoint it was given with: …/v1/responses or …/v1/chat/completions,
// any case, a trailing slash or none, is …/v1, which magpie asks
// /responses and /chat/completions under. Only an address with a host
// left is cut (https://host/responses is https://host). A base is never
// given back with a trailing slash, which would have its path asked as
// …/v1//responses. Every result is a part of u, so a base already right
// costs no allocation (Base is asked on every look, TestHostBuildsNoList).
func openAIBase(u string) string {
	t := trimBase(u)
	for _, end := range openAIEndpoints {
		if len(t) <= len(end) || !strings.EqualFold(t[len(t)-len(end):], end) {
			continue
		}
		if b := trimBase(t[:len(t)-len(end)]); hasHost(b) {
			return b
		}
	}
	return t
}

// anthropicBase is u, an Anthropic base URL, as the root /v1/messages is
// asked at: one given as …/v1 or …/v1/messages, as vendors' docs often
// show it, would have the version sent twice and every message turned
// away (404) while the model list, asked at both, still answers.
func anthropicBase(u string) string {
	t := trimBase(u)
	for _, end := range [...]string{"/v1/messages", "/v1"} {
		if len(t) <= len(end) || !strings.EqualFold(t[len(t)-len(end):], end) {
			continue
		}
		if b := trimBase(t[:len(t)-len(end)]); hasHost(b) {
			return b
		}
		break
	}
	return t
}

// DecideBase is u, a System One base, as POST …/systemone is asked under
// it. One given as the endpoint itself (…/v1/systemone, as a vendor's docs
// show it), any case, would have /systemone asked twice, a 404 on every
// question and on every model's test (bbdzdll15 on X: OpenRouter's Jev,
// "右键测试模型的时候提示404"). OpenRouter's API is under /api/v1 alone:
// its bare host, its /api (its Anthropic base) or a /v1 the editor added
// to the bare host is that. Every other base is as given, trimmed.
func DecideBase(u string) string {
	t := trimBase(u)
	const end = "/systemone"
	if len(t) > len(end) && strings.EqualFold(t[len(t)-len(end):], end) {
		// …/systemone cut off a path, never off the host (https://systemone)
		if b := trimBase(t[:len(t)-len(end)]); hasHost(b) && HostOf(b) == HostOf(t) {
			t = b
		}
	}
	if HostOf(t) == "openrouter.ai" {
		if i := strings.Index(t, "://"); i >= 0 {
			rest := t[i+3:]
			host, path, _ := strings.Cut(rest, "/")
			switch strings.ToLower("/" + path) {
			case "/", "/api", "/v1":
				return t[:i+3] + host + "/api/v1"
			}
		}
	}
	return t
}

// trimBase is u without the slashes it ends in, unless they are all the
// address has after its scheme ("https://" stays as it is).
func trimBase(u string) string {
	if t := strings.TrimRight(u, "/"); t != "" && !strings.HasSuffix(t, ":") {
		return t
	}
	return u
}

// hasHost reports whether u, a URL with its path cut, still names a host:
// a scheme with something after it, or with no scheme, anything at all.
func hasHost(u string) bool {
	if i := strings.Index(u, "://"); i >= 0 {
		return len(u) > i+len("://")
	}
	return u != ""
}

func normalize(p Provider) Provider {
	p.ID = strings.ToLower(strings.TrimSpace(p.ID))
	p.Name = strings.TrimSpace(p.Name)
	if p.Patience < 0 {
		p.Patience = PatienceOff
	}
	p.Patience = min(p.Patience, PatienceLongest)
	p.FirstToken = min(max(p.FirstToken, 0), FirstTokenLongest)
	if v, ok := ParseSocket(p.Socket); ok {
		p.Socket = v
	} else {
		p.Socket = ""
	}
	p.Key = strings.TrimSpace(p.Key)
	p.Proxy = strings.TrimSpace(p.Proxy)
	p.AccountProxies = normalAccountProxies(p.AccountProxies)
	p.AccountModels = normalAccountModels(p.AccountModels)
	p.AccountModelsAll = normalModelsAll(p.AccountModelsAll, p.AccountModels)
	p.AccountModelsSeen = normalModelsSeen(p.AccountModelsSeen, p.AccountModels)
	p.AccountCaps = normalAccountCaps(p.AccountCaps)
	p.AccountWindowCaps = normalWindowCaps(p.AccountWindowCaps)
	p.AccountWindowAmounts = normalWindowAmounts(p.AccountWindowAmounts)
	p.AccountNames = normalAccountNames(p.AccountNames)
	p.KeySpendCaps = normalKeySpendCaps(p.KeySpendCaps)
	p.Budgets = normalBudgets(p.Budgets)
	p.KeyOwnBalances = normalKeyOwnBalances(p.KeyOwnBalances)
	p.KeyPriceRates = normalKeyPriceRates(p.KeyPriceRates)
	p.KeyRateFactors = normalKeyRateFactors(p.KeyRateFactors)
	p.EndpointPriceRates = normalEndpointPriceRates(p)
	p.AgentAccounts = normalAgentAccounts(p.AgentAccounts)
	p.KeyBalanceAuth = normalKeyBalanceAuth(p.KeyBalanceAuth, p)
	p.KeyAccessKeys = normalKeyAccessKeys(p.KeyAccessKeys, p)
	p.QuotaGroups = normalQuotaGroups(p.QuotaGroups)
	if TopUpRateOK(p.TopUpRate) != "" {
		p.TopUpRate = 0
	}
	if RateReadHoursOK(p.RateReadHours) != "" {
		p.RateReadHours = 0
	}
	if len(p.Models) > 0 {
		p.NoModels = false // a pick is no longer Select none
	}
	if len(p.Models) > 0 || p.NoModels {
		p.BestInFamily = false // nor Best in family
		p.FreeOnly = false     // nor Free only
	}
	if p.BestInFamily {
		p.FreeOnly = false // one way of following the list at a time
	}
	p.ZhipuTeam = p.ZhipuTeam.normal()
	p.Vertex = p.Vertex.Normal()
	if !p.IsVertex() {
		p.Vertex = nil
	} else {
		// asked only at the address its project and location make (or its
		// BaseURL, with a key), with a Google token that no other address
		// is to be sent: the URLs of a provider put in providers.json by
		// hand are dropped. It has one key, or none.
		p.Chat, p.Responses, p.Anthropic, p.Gemini, p.Decide, p.MediaURL = "", "", "", "", "", ""
		p.Key = strings.TrimSpace(p.Key)
		p.KeyName, p.Keys, p.KeyProtocol, p.KeyWeight, p.KeyPlan = "", nil, "", 0, ""
		if p.Key == "" && p.Vertex != nil && p.Vertex.BaseURL != "" {
			// no key to go with it: Google's token must not go there
			v := *p.Vertex
			v.BaseURL = ""
			p.Vertex = v.Normal()
		}
	}
	p.remoteMagpieEndpoints()
	for _, u := range []*string{&p.Chat, &p.Responses, &p.Anthropic, &p.Gemini, &p.Decide, &p.MediaURL, &p.Website, &p.KeysURL} {
		// a scheme already there stays (WithScheme), whatever its case; one
		// saved twice by an older editor is one again
		*u = strings.TrimRight(WithScheme(*u, "https"), "/")
	}
	// an OpenAI base given as the endpoint itself (…/v1/responses,
	// …/v1/chat/completions), as a relay's docs often show it, would have
	// the endpoint asked twice (@roeaeor on X: POST /v1/responses/responses,
	// a 404, whatever was typed); and the Anthropic base is the root
	// /v1/messages is asked at (anthropicBase)
	p.Chat, p.Responses = openAIBase(p.Chat), openAIBase(p.Responses)
	p.Anthropic = anthropicBase(p.Anthropic)
	p.Gemini = GeminiBase(p.Gemini)
	p.Decide = DecideBase(p.Decide)
	p.MediaAPI = MediaAPIOf(p.MediaAPI)
	p.aiStudioNative()
	// a pick whose URL is gone (cleared from the CLI) is no pick
	if p.BaseAPI != "" && p.baseOf(p.BaseAPI) == "" {
		p.BaseAPI = ""
	}
	if !p.IsRemoteMagpie() {
		p.customAddresses() // against its base URL as written above
	}
	p.Models = cleanList(p.Models)
	if p.ID == "devin" {
		// picked from the built-in's list before its API was served
		// (ce8d0e065), which had Adaptive and Fusion: Devin's chat API
		// serves neither, and they were listed, and refused, ever after
		p.Models = devin.WithoutRouters(p.Models)
		p.Delisted = devin.WithoutRouters(p.Delisted)
	}
	p.Fallback = cleanList(p.Fallback)
	// a provider saved under an id a preset carried before (presetAliases:
	// qianfan's first day's, Tencent Cloud's plan and TokenHub's two) is
	// the preset since: its endpoints say the region, and its own id
	// stays, so whatever the agents, groups and usage named it by keeps
	// finding it
	if a, ok := presetAliases[p.Preset]; ok {
		p.Preset = a.preset
	}
	// a preset's endpoints its vendor has moved since (Tencent Cloud's
	// Token Plan 个人版, ysm119) are where they are now
	p.moveEndpoints()
	// OpenCode Zen serves its free models (-free) signed out, to the key
	// OpenCode itself sends then: a Zen provider saved with no key of its
	// own asks with that one
	if anon := p.AnonymousKey(); anon != "" && p.Key == "" {
		p.Key = anon
	}
	// a Zen or Go provider saved before its preset had System One for its
	// decision models (01huadalang: Zen's Jev was asked as a chat model,
	// and failed), an OpenRouter one before its decision models were listed
	// (ARNO), or a Vercel one before its evaluation models were offered at
	// the OpenAI-compatible Decisions API (#8377)
	if (p.Preset == "opencode-zen" || p.Preset == "opencode-go" || p.Preset == "openrouter" || p.Preset == "vercel") && p.Decide == "" && p.Chat != "" {
		if pr := Preset(p.Preset); pr != nil {
			p.Decide = pr.Decide
		}
	}
	// an oMLX, MLX-Serve, Ollama or llama.cpp provider saved before its preset had
	// System One (#1641; Nanka on Discord) asks it where its chat
	// completions are, at whatever address it was given
	if (p.Preset == OMLXPreset || p.Preset == MLXServePreset || p.Preset == "ollama" || p.Preset == "ollama-cloud" || p.Preset == LlamaCppPreset) && p.Decide == "" && p.Chat != "" {
		p.Decide = p.Chat
	}
	// one asked at Volcengine Ark's pay as you go, its preset's or a
	// custom one of either protocol, answers System One on the same key:
	// its decision model is offered with no URL to type (a user on
	// Discord found no System One endpoint for Ark, custom or preset)
	if p.Decide == "" {
		p.Decide = p.arkSystemOne()
	}
	// one asked at the Gemini Developer API on an AI Studio key, the
	// google preset's or a custom one, answers gemini-decision-1 at its
	// Decisions API on the same key (WangYeruo on X: it was asked at
	// OpenRouter instead, this provider having no decision API)
	if p.Decide == "" {
		p.Decide = p.googleDecisions()
	}
	if p.Routing != Ordered && p.Routing != Rotate && p.Routing != LeastUsed && p.Routing != Pace && p.Routing != Weighted && p.Routing != FreeFirst && p.Routing != Fastest && p.Routing != Drain && p.Routing != PaceDrain && !PluginRouting(p.Routing) {
		p.Routing = ""
	}
	if !slices.Contains(Affinities, p.Affinity) {
		p.Affinity = ""
	}
	if !slices.Contains(AuthChoices, p.AuthHeader) {
		p.AuthHeader = AuthBoth
	}
	if p.MaxConcurrency != nil && *p.MaxConcurrency < 0 {
		p.MaxConcurrency = new(int)
	}
	if p.MaxAccounts != nil {
		v := min(max(*p.MaxAccounts, 0), MaxLimit)
		p.MaxAccounts = &v
	}
	p.AccountConcurrency = normalAccountConcurrency(p.AccountConcurrency)
	p.AccountWeights = normalAccountWeights(p.AccountWeights)
	p.QueueLimit, p.QueueWait = min(max(p.QueueLimit, 0), MaxQueueLimit), min(max(p.QueueWait, 0), MaxQueueWait)
	p.MaxRPM = min(max(p.MaxRPM, 0), MaxRPMLimit)
	p.MaxSessions = min(max(p.MaxSessions, 0), MaxSessionsLimit)
	p.MaxImages = normalMaxImages(p.MaxImages)
	p.QuotaRest = min(max(p.QuotaRest, 0), MaxQuotaRest)
	if p.RestCap != RestCapOff {
		p.RestCap = min(max(p.RestCap, 0), MaxQuotaRest)
	}
	p.LimitRestCap = min(max(p.LimitRestCap, 0), MaxQuotaRest)
	if _, err := ParseResetAt(p.QuotaResetAt); err != nil {
		p.QuotaResetAt = ""
	}
	p.Catalog = strings.Join(p.Catalogs(), ", ")
	// a Bedrock provider saved before the preset had its Responses API
	// (#176) gets it where its chat completions are: the runtime serves both
	// at /openai/v1
	if p.Responses == "" && strings.HasSuffix(p.Chat, "/openai/v1") && p.IsBedrock() {
		p.Responses = p.Chat
	}
	// and a Mistral provider saved before the preset had its Responses
	// API, where its chat completions are (mistral_responses.go)
	p.mistralResponsesFilled()
	// Azure OpenAI's resource, however its endpoint was pasted, is asked
	// on its v1 API, chat completions and Responses both (azure.go)
	p.azureEndpoints()
	// OpenCode Zen's or Go's other APIs, beside the one it was given (#1215)
	p.openCodeEndpoints()
	// Bedrock Mantle's other APIs, beside the one it was given
	p.mantleEndpoints()
	// a preset's provider keeps its headers too: the preset gives the
	// endpoints and catalog, the headers say which workspace or app it is
	p.Headers = cleanHeaders(p.Headers)
	p.ExtraBody = cleanExtraBody(p.ExtraBody)
	p.ReplyHeaders = cleanReplyHeaders(p.ReplyHeaders)
	p.PassHeaders = cleanRequestHeaders(p.PassHeaders)
	if pr := Preset(p.Preset); pr != nil {
		if p.Icon == "" {
			p.Icon = pr.Icon
		}
		if p.Catalog == "" {
			p.Catalog = pr.Catalog
		}
		if p.Website == "" {
			p.Website = pr.Website
		}
		if p.KeysURL == "" {
			p.KeysURL = pr.KeysURL
		}
		// a region's own key page goes with its endpoints (Qianfan's pay
		// as you go makes its keys on the IAM page, the plans at the
		// plan console), and its own docs and catalog (Tencent Cloud's
		// TokenHub, models.dev's tencent-tokenhub, beside China's
		// tencent-token-plan)
		if r := p.regionOf(pr); r != nil {
			p.KeysURL = cmp.Or(r.KeysURL, p.KeysURL)
			p.Website = cmp.Or(r.Website, p.Website)
			// the catalog follows the region unless the user gave one
			// of their own: the preset's or a region's is magpie's, and
			// so are Z.ai's from before it read its own dollar prices
			// (#8599), Zhipu's yuan catalog alone
			oldZai := p.Preset == "zai" && (p.Catalog == "zhipuai" || p.Catalog == "zai-coding-plan, zhipuai")
			if slices.ContainsFunc(pr.Regions, func(x Region) bool { return x.Catalog != "" }) &&
				(oldZai || p.Catalog == pr.Catalog || slices.ContainsFunc(pr.Regions, func(x Region) bool { return x.Catalog == p.Catalog })) {
				p.Catalog = cmp.Or(r.Catalog, pr.Catalog)
			}
		}
	}
	return p
}

func cleanList(xs []string) []string {
	var out []string
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" && !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// cleanHeaders trims header names and values and drops entries with an empty
// name, returning nil when nothing is left so the field stays out of the JSON.
func cleanHeaders(h map[string]string) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		if k = strings.TrimSpace(k); k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	out = userIDHeader(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// userIDHeader is h with a header named by digits alone and no value
// read as the new-api user id it is, New-Api-User: the user id typed in
// a header's name box, where magpie's old hint asked for a header
// (zxc56823 on Discord, "272298" with its value left empty). Sent as it
// was, the relay is told a header it never reads and still no user. One
// with a New-Api-User of its own already has it; the digits are dropped.
// h itself when it has none.
func userIDHeader(h map[string]string) map[string]string {
	var out map[string]string
	for k, v := range h {
		if strings.TrimSpace(v) != "" || !allDigits(strings.TrimSpace(k)) {
			continue
		}
		if out == nil {
			out = maps.Clone(h)
		}
		delete(out, k)
		has := false
		for n, w := range out {
			if strings.EqualFold(n, NewAPIUserHeader) && strings.TrimSpace(w) != "" {
				has = true
			}
		}
		if !has {
			for n := range out {
				if strings.EqualFold(n, NewAPIUserHeader) {
					delete(out, n)
				}
			}
			out[NewAPIUserHeader] = strings.TrimSpace(k)
		}
	}
	if out == nil {
		return h
	}
	return out
}

// NewAPIUserHeader is where a new-api relay's /api/user/self wants the
// user's id, beside the access token.
const NewAPIUserHeader = "New-Api-User"

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

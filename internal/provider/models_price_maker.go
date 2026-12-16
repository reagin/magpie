package provider

import (
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// membershipCatalogs are models.dev catalogs of a membership's own
// endpoints that list every model at $0: what the membership charges per
// token, not what the model costs (#1370, maicent: the Usage page counted
// 937K tokens of Kimi Code's kimi-for-coding at ¥0.000). No price is read
// from them, so a call there is priced at its model's API price, as a
// Claude or Codex account's is, or left unpriced when it has none. Xiaomi
// MiMo's three Token Plan catalogs list all nine of its models at $0 too,
// and stood before xiaomi's own prices, so a pay-as-you-go call was
// counted at $0 (#1873, mengyianx).
// Zhipu's and Z.ai's GLM Coding Plan catalogs list theirs at $0 too.
// Volcengine's, MiniMax's, Alibaba's and Tencent's Coding Plans, Alibaba's
// Token Plans, Kuae's, SCnet's and Umans' do too (#7571). Tencent's Token
// Plan has nonzero list prices and remains a price source.
var membershipCatalogs = append(slices.Clone(kimiCodePlans), "xiaomi-token-plan-cn", "xiaomi-token-plan-sgp", "xiaomi-token-plan-ams",
	"zhipuai-coding-plan", "zai-coding-plan", "volcengine-coding-plan", "minimax-coding-plan", "minimax-cn-coding-plan",
	"alibaba-coding-plan", "alibaba-coding-plan-cn", "alibaba-token-plan", "alibaba-token-plan-cn", "tencent-coding-plan",
	"kuae-cloud-coding-plan", "scnet-token-plan", "umans-ai-coding-plan")

// kimiCodePlans are Kimi Code's membership catalogs, whose models are
// priced as the Kimi API's (kimiCodeAPI).
var kimiCodePlans = []string{"kimi-code-plan-global", "kimi-code-plan-cn"}

// priceCatalogs are cs without the membershipCatalogs.
func priceCatalogs(cs []string) []string {
	return slices.DeleteFunc(slices.Clone(cs), func(c string) bool { return slices.Contains(membershipCatalogs, c) })
}

var makerPriceCatalogs = sync.OnceValue(func() []string { return priceCatalogs(makerCatalogs()) })

// kimiCodeMember is whether p is served at a Kimi Code membership's
// endpoints, by its catalog.
func (p Provider) kimiCodeMember() bool {
	return slices.ContainsFunc(p.Catalogs(), func(c string) bool { return slices.Contains(kimiCodePlans, c) })
}

// kimiCodeAPI is the Kimi API model a Kimi Code model id is, as Kimi
// Code's docs name it (https://www.kimi.com/code/docs/en/, 2026-11-01):
// k3 is K3, k3-256k "K3 256K context version … the same results as K3",
// k3.1-pro "K3.1 Pro", k3.1-pro-highspeed "K3.1 Pro Highspeed", and
// kimi-for-coding-highspeed "K2.7 Code HighSpeed". Kimi's API prices them
// per token (https://platform.kimi.ai/docs/pricing/chat, as models.dev's
// moonshotai entry lists them, read 2026-10-31: kimi-k3 $3 in, $15 out,
// $0.30 cached; kimi-k3.1-pro $2, $10, $0.20; kimi-k3.1-pro-highspeed
// $4, $20, $0.20; kimi-k2.7-code-highspeed $1.90, $8, $0.38).
// kimi-for-coding is "K2.8 Preview", which the API doesn't sell, so it has
// no API price and stays unpriced.
var kimiCodeAPI = map[string]string{
	"k3":                        "kimi-k3",
	"k3-256k":                   "kimi-k3",
	"k3.1-pro":                  "kimi-k3.1-pro",
	"k3.1-pro-highspeed":        "kimi-k3.1-pro-highspeed",
	"kimi-for-coding-highspeed": "kimi-k2.7-code-highspeed",
}

// MakerPrice is a model's list price as the first vendor among the presets
// that makes the models it serves lists it; for a call whose provider has
// gone since, or never was one of magpie's (Claude Code's own session).
// A Claude model no catalog lists is at Anthropic's price as it told
// Claude Code (claudeCodePrice), as ListPrice prices it for the anthropic
// provider: Anthropic makes it, so that is its maker's price, and a call
// made from Claude Code itself is not left unpriced (hagimix on X).
func MakerPrice(model string) (catalog.Price, bool) {
	names := pricedNames(model)
	for _, m := range names {
		if pr, ok := makerListPrice(m); ok {
			return agyScoped(model, pr), true
		}
	}
	for _, m := range names {
		// as a vendor spells it too: anthropic/claude-mythos-5-3
		if i := strings.LastIndexByte(m, '/'); i >= 0 {
			m = m[i+1:]
		}
		if pr, ok := claudeCodePrice(m); ok {
			return pr, true
		}
	}
	if f, ok := mythosFable(model); ok {
		return MakerPrice(f)
	}
	return catalog.Price{}, false
}

// KimiCodeSessionModel is the Kimi Code model a call in Kimi Code's own
// session file was made on, when it names one: its wire file names the
// call's model by the key of its [models."…"] table, and a Kimi Code
// sign-in keys them "kimi-code/<model>" ("kimi-code/k3-256k", its
// provider "managed:kimi-code"). The part before the slash is Kimi Code's
// own name, not a provider of magpie's: the reporter's sign-in is magpie's
// Kimi Code (China), "kimi-code-cn".
func KimiCodeSessionModel(model string) (string, bool) {
	pid, id, ok := strings.Cut(strings.TrimSpace(model), "/")
	if !ok || (pid != "kimi-code" && pid != "kimi-code-cn") || id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return id, true
}

// KimiCodeSessionPrice is what a call Kimi Code made on its own sign-in,
// not through magpie, costs the user (#3331, westlinkin): its model as the
// session file names it, "kimi-code/k3-256k". It is priced as a call to a
// Kimi Code membership the user has added, the one whose id the name
// begins with first: the price they set for the model there (or for every
// model of it, or for the model at any provider), the first membership
// with one, else the first membership's price for it (the Kimi API model
// it is, kimiCodeAPI), each with that membership's windows. With none
// added it is the Kimi API model's list price (VectorLu), and a model the
// API doesn't sell (kimi-for-coding) stays unpriced. A model that isn't a
// Kimi Code sign-in's is false.
func KimiCodeSessionPrice(s settings.Settings, model string) (catalog.Price, bool, []RateWindow) {
	id, ok := KimiCodeSessionModel(model)
	if !ok {
		return catalog.Price{}, false, nil
	}
	pid, _, _ := strings.Cut(strings.TrimSpace(model), "/")
	// the one named first, then the rest in the user's order
	var members, rest []Provider
	for _, p := range All() {
		switch {
		case !p.kimiCodeMember():
		case p.ID == pid:
			members = append(members, p)
		default:
			rest = append(rest, p)
		}
	}
	members = append(members, rest...)
	for _, p := range members {
		if pr, ok := userPrice(s, p, id); ok {
			pr.Peak = p.PeakOf(id)
			return pr, true, p.RateWindowsForModel(id)
		}
	}
	for _, p := range members {
		if pr, ok := tariffOf(s, p, true, id); ok {
			return pr, true, p.RateWindowsForModel(id)
		}
	}
	if api, ok := kimiCodeAPI[strings.ToLower(id)]; ok {
		if pr, ok := makerListPrice(api); ok {
			return pr, true, nil
		}
	}
	return catalog.Price{}, false, nil
}

// MakerPeak is the hours a maker bills its own list price by, for pr,
// the price MakerPrice gave model: DeepSeek's peak hours when pr is the
// price DeepSeek's own API lists the model at (its off-peak one, as
// models.dev gives it, catalog.Peak), else none. A model DeepSeek's API
// doesn't list, or lists at another price than pr, is "". Usage asks it
// of a call read from a session file (tariffOf), and the Sessions page of
// a model a session names bare, which it prices at its maker's.
func MakerPeak(model string, pr catalog.Price) catalog.Peak {
	for _, m := range pricedNames(model) {
		if ds, ok := catalog.PricedBy([]string{deepSeekCatalog}, m); ok {
			if ds.Same(pr) {
				return catalog.PeakDeepSeek
			}
			return ""
		}
	}
	return ""
}

// deepSeekCatalog is DeepSeek's own API in models.dev, the deepseek
// preset's catalog.
const deepSeekCatalog = "deepseek"

// SessionFileProvider is the provider of a call usage read from an agent's
// own session file rather than the gateway's log (usage.UnknownProvider):
// no provider of magpie's made it, and the file doesn't say whose API it
// went to.
const SessionFileProvider = "session-unknown"

// makerListPrice is a model id's list price at its maker: the price of
// the models.dev provider that lists it as its own model
// (catalog.MakerPriced), else the first maker preset's that lists it. The
// lab's own comes first, so a model a maker preset resells (Mistral's
// DeepSeek V4.1 Flash) is costed at what its lab charges, the official
// price a subscription's call is estimated at (bestony on Discord, on
// Command Code).
func makerListPrice(m string) (catalog.Price, bool) {
	if pr, ok := catalog.MakerPriced(makerPriceCatalogs(), m); ok {
		return pr, true
	}
	return catalog.PricedBy(makerPriceCatalogs(), m)
}

// SamePriceIn is the maker's list price of the model the user said
// providerID's model is the same as (settings' ModelSameAs, #2344): for an
// id of the provider's own that no list prices, as WorkBuddy's kimi-k3-1
// or a plugin's qfmodel. It is the last place a price is looked for, after
// the user's own, the provider's list and the model's maker's by its own
// id, and is never another provider's tariff. MakerPrice reads the id as
// any vendor spells it, with its prefix ("moonshotai/kimi-k3") or not.
func SamePriceIn(s settings.Settings, providerID, model string) (catalog.Price, bool) {
	same := strings.TrimSpace(s.ModelSameAs[providerID+"/"+model])
	if same == "" {
		return catalog.Price{}, false
	}
	return MakerPrice(same)
}

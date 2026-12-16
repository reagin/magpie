package provider

import (
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// userPrice is the price the user set for p's model (settings'
// ModelPrices): for that model, for every model of p, then for the model
// from any provider (*/model), still the user's word, so before any list
// price.
func userPrice(s settings.Settings, p Provider, model string) (catalog.Price, bool) {
	if len(s.ModelPrices) == 0 {
		return catalog.Price{}, false
	}
	// the keys made on the stack and looked up without a copy: made as
	// strings, for every model of every provider on each Providers ask,
	// they were most of what pricing a model allocated
	var buf [256]byte
	for i := range 3 {
		k := buf[:0]
		switch i {
		case 0:
			k = append(append(append(k, p.ID...), '/'), model...)
		case 1:
			k = append(append(k, p.ID...), "/*"...)
		default:
			k = append(append(k, settings.AnyProvider...), strings.ToLower(strings.TrimSpace(model))...)
		}
		if m, ok := s.ModelPrices[string(k)]; ok {
			if pr, bad := m.Price(); bad == "" {
				// a Claude model's 1-hour cache write left out: 2× input,
				// but where Copilot bills it at the 5-minute price
				if !p.cacheWritesAlike() {
					catalog.OneHourFor(model, &pr)
				}
				return pr, true
			}
		}
	}
	return catalog.Price{}, false
}

// ListPrice is a model's list price as its vendor's models.dev entry gives
// it, else as its maker's does (#224): a subscription (Codex's ChatGPT
// account, Copilot) or a relay with no models.dev id of its own is priced
// at gpt-6-astra's or gemini-3.8-flash's maker's price, as a Claude
// account is at Anthropic's. A remote magpie's is what that magpie counts
// the model at, as its list says (remotePrice). A model no catalog prices
// is at its vendor's own list price where a moved built-in's plugin serves
// it (vendorListPrice), else at the price its plugin lists it at
// (pluginListPrice), else, when the
// plugin says the plan serves it free, costs nothing (pluginFree). Codex's
// auto-review through the Codex subscription costs nothing too, as OpenAI
// serves it a ChatGPT sign-in (codexReviewFree).
func (p Provider) ListPrice(model string) (catalog.Price, bool) {
	pr, ok, _ := p.listPrice(model)
	return pr, ok
}

// Where ListPrice found a price: p's own word (its catalog, its plugin,
// its vendor's code), the catalog p names, or the model's maker's
// catalog, which says nothing of what p charges.
const (
	pricedOwn = iota
	pricedCatalog
	pricedMaker
)

// Pricer prices a provider's models as ListPrice and PricedFree do, with
// what is the provider's alone (the catalogs it is priced from) worked
// out once: the Providers page prices every model of every provider on
// each ask, and worked out for each model, twice, it was 4 MB of what
// forty asks allocated with real accounts.
type Pricer struct {
	p Provider
	c priceCats
}

// Pricer is p's Pricer.
func (p Provider) Pricer() Pricer { return Pricer{p, p.priceCatsOf()} }

// Prices is model's ListPrice on the Pricer's provider, and its
// PricedFree under s.
func (r Pricer) Prices(s settings.Settings, model string) (list catalog.Price, listed, free bool) {
	pr, ok, from := r.p.listPriceIn(r.c, model)
	if up, set := userPrice(s, r.p, model); set {
		free = zeroPrice(up)
	} else {
		free = r.p.listedFree(r.c, model, pr, ok, from)
	}
	return pr, ok, free
}

// priceCats are the catalogs listPrice prices p's models from
// (priceCatalogsOf), and the same without the membership catalogs.
// kimi is p.kimiCodeMember().
type priceCats struct {
	raw, priced []string
	kimi        bool
}

func (p Provider) priceCatsOf() priceCats {
	raw := p.priceCatalogsOf()
	return priceCats{raw, priceCatalogs(raw), p.kimiCodeMember()}
}

// listPrice is ListPrice, and where it found the price.
func (p Provider) listPrice(model string) (catalog.Price, bool, int) {
	return p.listPriceIn(p.priceCatsOf(), model)
}

// listPriceIn is listPrice with p's catalogs given, Gemini 4 Carbon and
// Argon at Antigravity's original price on an Antigravity route, and under
// its own ids anywhere (antigravityOriginal).
func (p Provider) listPriceIn(c priceCats, model string) (catalog.Price, bool, int) {
	pr, ok, from := p.listPriceBase(c, model)
	if ok {
		if p.servedByAntigravity() {
			pr = atLeastOriginal(model, pr)
		} else {
			pr = agyScoped(model, pr)
		}
	}
	return pr, ok, from
}

// listPriceBase is listPriceIn before Antigravity's original prices.
func (p Provider) listPriceBase(c priceCats, model string) (catalog.Price, bool, int) {
	if own := p.OwnModelID(model); own != model {
		// a model listed by an id the user gave it is priced as the
		// provider's own id of it first, then as the id it is listed by
		if pr, ok, from := p.listPriceIn(c, own); ok {
			return pr, true, from
		}
	}
	if pr, ok := p.remotePrice(model); ok {
		return pr, true, pricedOwn
	}
	if pr, ok := p.copilotListPrice(model); ok {
		return pr, true, pricedOwn
	}
	if p.clineFreeModel(model) || p.kiloFreeModel(model) || p.codexReviewFree(model) {
		// served at no cost: not at the price of the model it is free of
		return catalog.Price{}, true, pricedOwn
	}
	if pr, ok := p.cursorFastPrice(model); ok {
		return pr, true, pricedOwn
	}
	if pr, ok := p.factoryFastPrice(model); ok {
		return pr, true, pricedOwn
	}
	if pr, ok := p.grokFastPrice(model); ok {
		return pr, true, pricedOwn
	}
	if pr, ok := p.openDesignSamePrice(model); ok {
		return pr, true, pricedOwn
	}
	// the names on the stack: made for each model priced, they were
	// 1.5 MB of forty Providers asks
	var buf [4]string
	for _, m := range c.priceNames(buf[:0], model) {
		if pr, ok := catalog.PricedBy(c.priced, m); ok {
			return pr, true, pricedCatalog
		}
		if pr, ok := makerListPrice(m); ok {
			return pr, true, pricedMaker
		}
	}
	if slices.Contains(c.raw, "anthropic") {
		// a gated Claude model models.dev prices nowhere (Claude Mythos
		// 5.1): Anthropic's price, as it told Claude Code
		if pr, ok := claudeCodePrice(model); ok {
			return pr, true, pricedMaker
		}
	}
	if pr, ok := p.vendorListPrice(model); ok {
		return pr, true, pricedOwn
	}
	if pr, ok := p.pluginListPrice(model); ok {
		return pr, true, pricedOwn
	}
	if p.pluginFree(model) {
		return catalog.Price{}, true, pricedOwn
	}
	if f, ok := mythosFable(model); ok {
		return p.listPriceIn(c, f)
	}
	return catalog.Price{}, false, pricedOwn
}

// priceNames are the ids ListPrice looks model up by in a catalog,
// appended to dst.
func (c priceCats) priceNames(dst []string, model string) []string {
	if slices.Contains(c.raw, "tencent-token-plan") {
		for alias, documented := range tencentPlanCatalogAliases {
			if strings.EqualFold(model, documented) {
				dst = append(dst, alias)
			}
		}
	}
	names := pricedNamesTo(dst, model)
	if c.kimi {
		if id, ok := kimiCodeAPI[strings.ToLower(strings.TrimSpace(model))]; ok {
			names = append(names, id)
		}
	}
	return names
}

// priceCatalogsOf are the catalogs ListPrice prices p's models from: the
// ones it names, else the one at its endpoint (EndpointCatalog).
func (p Provider) priceCatalogsOf() []string {
	if c := p.EndpointCatalog(); c != "" {
		return []string{c}
	}
	return p.Catalogs()
}

// vendorCatalogs are the models.dev catalogs of the vendors a moved
// built-in's plugin sends its calls to, by the subscription's id: what
// the vendor's own API lists a model at, as its preset is priced
// (EndpointCatalog). A plugin's provider has no such catalog of its own.
var vendorCatalogs = map[string]string{CommandCodePlanID: "commandcode"}

// vendorListPrice is model's price in its vendor's own catalog
// (vendorCatalogs), for a model no maker's price is found for: Command
// Code's deepseek/deepseek-v4.1-flash, which models.dev's DeepSeek lists
// only as deepseek-flash, a canonical of deepseek-v4.1-flash-1017, so its
// calls on the plan were counted at no price at all (treeman on Discord).
// Only after the maker's, so a model its maker prices keeps that price.
func (p Provider) vendorListPrice(model string) (catalog.Price, bool) {
	c, ok := vendorCatalogs[p.ID]
	if !ok {
		return catalog.Price{}, false
	}
	return catalog.PricedBy([]string{c}, model)
}

// pluginListPrice is the price the plugin serving p lists model at
// (pluginPrice): Devin's own, from GetCliModelConfigs, for its SWE models
// that no catalog has. Only where no catalog prices the model, as with
// pluginFree, so no price a catalog gave changes.
func (p Provider) pluginListPrice(model string) (catalog.Price, bool) {
	pp, ok := PluginOf(p.ID)
	if !ok {
		return catalog.Price{}, false
	}
	m, ok := pluginModel(pp, model)
	if !ok {
		return catalog.Price{}, false
	}
	return pluginPrice(m)
}

// pluginFree is whether the plugin serving p lists model as one its plan
// serves at no cost (plugin.Model.Free): Devin's SWE-2, which Devin gives
// the "Free" cost tier and no allowance counts, Qoder's and WorkBuddy's
// x0 models. Such a model is the vendor's own, sold per token nowhere, so
// no catalog prices it, and without this its calls showed no cost at all
// (太陽と向日葵 on Discord, on SWE-2 after Devin's quota was used up).
// Only where no list price is known: a free model a catalog prices keeps
// that price, as it did.
func (p Provider) pluginFree(model string) bool {
	pp, ok := PluginOf(p.ID)
	if !ok {
		return false
	}
	m, ok := pluginModel(pp, model)
	return ok && m.Free
}

// EndpointCatalog is the models.dev catalog a provider the user added by
// its endpoint alone is priced from: the one models.dev says serves its
// models at that address, when exactly one does (#2052, mengyianx: a
// provider at AMD's own https://developer.amd.com.cn/radeon/api/v1 had no
// price for Qwen3.8-27B, which models.dev's amd lists at $0 there, while
// its maker sells no such model). Only a key's provider with no catalog
// named counts: a catalog the user or a preset gave stands, and a
// subscription's account is priced as its own code says. A plan's catalog
// is never one: it lists what its membership charges per token, $0, not
// what the model costs (membershipCatalogs).
func (p Provider) EndpointCatalog() string {
	if p.Account != nil || len(p.Catalogs()) > 0 {
		return ""
	}
	var found []string
	// the Anthropic base is kept as its root (normalize), where models.dev
	// writes an Anthropic API's with its /v1
	urls := []string{p.Chat, p.Responses, p.Anthropic, p.Gemini}
	if p.Anthropic != "" {
		urls = append(urls, p.Anthropic+"/v1")
	}
	for _, u := range urls {
		for _, id := range catalog.AtEndpoint(u) {
			if !slices.Contains(found, id) {
				found = append(found, id)
			}
		}
	}
	if len(found) != 1 || strings.Contains(found[0], "-plan") || slices.Contains(membershipCatalogs, found[0]) {
		return ""
	}
	return found[0]
}

// cursorFast is a Cursor id of a Grok model in its fast mode, at an effort
// or not, at a window or not: grok-4.7-fast, grok-4.7-low-fast,
// grok-4.7-xhigh-fast@500k. m[1] is the model it is fast of.
var cursorFast = lazyre.New(`^((?:.*/)?grok-[0-9][^/@]*?)(?:-(?:minimal|low|medium|high|xhigh|extra-high))?-fast(?:@[0-9]+k)?$`)

// cursorFastPrices are what Cursor bills a Grok model in its fast mode
// per million tokens, as its own model list says
// (https://cursor.com/docs/models, read 2026-10-12): Grok 4.7 (Fast) $4
// input, $1 cache read, $12 output ("Fast mode is available at 2x
// pricing"), and "Fast mode for long context (>256k) is billed at 3x
// standard rates" ($6, $1.5, $18). No catalog lists these ids, so a call
// on Cursor's grok-4.7-fast, or on a routing group of it, had no cost at
// all (TradingLife on Discord).
var cursorFastPrices = map[string]catalog.Price{
	"grok-4.7": {Input: 4, CacheRead: 1, Output: 12,
		Tiers: []catalog.Tier{{Above: 256000, Input: 6, CacheRead: 1.5, Output: 18}}},
}

// servedByCursor is whether p is a Cursor account: the built-in's or the
// Cursor plugin's.
func (p Provider) servedByCursor() bool {
	if p.Account == nil {
		return false
	}
	return p.Account.Agent == "cursor" || p.PluginProvider() == "cursor"
}

// cursorFastPrice is Cursor's price for its fast id of a Grok model
// (cursorFastPrices), on a Cursor account only: elsewhere a "-fast" Grok
// id is a model of its own (xAI's grok-4-fast is $0.2 / $0.5), not this
// mode, and Grok Build's grok-4.7-build-fast has no published price.
func (p Provider) cursorFastPrice(model string) (catalog.Price, bool) {
	if !p.servedByCursor() {
		return catalog.Price{}, false
	}
	m := cursorFast.FindStringSubmatch(strings.ToLower(strings.TrimSpace(model)))
	if m == nil {
		return catalog.Price{}, false
	}
	base := m[1]
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	pr, ok := cursorFastPrices[base]
	if ok {
		pr.Tiers = slices.Clone(pr.Tiers)
	}
	return pr, ok
}

// grokBuildFast is Grok Build's id of a Grok model's fast variant, as its
// own model list offers it (grok-4.7-build-fast, and at a window of its
// own, grok-4.7-build-fast@500k). m[1] is the model it is fast of.
var grokBuildFast = lazyre.New(`^(grok-[0-9][0-9.]*)-build-fast(?:@[0-9]+k?)?$`)

// grokFastPrice is a Grok account's (the built-in's or the Grok plugin's)
// price for its fast variant of a Grok model: twice the model's own, every
// tier with it, as xAI says it sells it ("We also serve a fast variant
// with twice the output speed at twice the price",
// https://x.ai/news/grok-4-7, read 2026-10-15). No catalog lists
// grok-4.7-build-fast, so every call a routing group of Cursor's and
// Grok's Grok 4.7 fast sent to Grok was unpriced, and the group's cost
// left out half its calls (TradingLife on Discord, after cbc96b599 priced
// Cursor's half). Only on a Grok account: no other vendor serves the id.
func (p Provider) grokFastPrice(model string) (catalog.Price, bool) {
	if p.Account == nil || p.Account.Agent != "grok" && p.PluginProvider() != "grok" {
		return catalog.Price{}, false
	}
	base, ok := GrokBuildFast(model)
	if !ok {
		return catalog.Price{}, false
	}
	pr, ok := p.ListPrice(base)
	if !ok {
		return catalog.Price{}, false
	}
	return pr.Times(GrokFastTimes), true
}

// openDesignSame are the Open Design plugin's ids of a model it serves
// under another of its ids too, on another schedule: deepseek-v4.1-flash-eco
// is DeepSeek V4.1 Flash on the low-priority, high-quota schedule, the same
// weights ("Yes, same weights as DeepSeek V4.1 Flash", Open Design on X,
// read 2026-11-13; the plugin's models.mjs seeds it as the same model). No
// catalog lists the -eco id, so its calls had no estimated cost (#6352,
// Winnie7572 on X).
var openDesignSame = map[string]string{"deepseek-v4.1-flash-eco": "deepseek-v4.1-flash"}

// openDesignSamePrice is an Open Design model's price as the model it is
// the same as (openDesignSame), on the Open Design plugin only: elsewhere
// an -eco id is another vendor's to price.
func (p Provider) openDesignSamePrice(model string) (catalog.Price, bool) {
	if p.PluginProvider() != "opendesign" {
		return catalog.Price{}, false
	}
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "opendesign/")
	base, ok := openDesignSame[m]
	if !ok {
		return catalog.Price{}, false
	}
	return p.ListPrice(base)
}

// GrokFastTimes is how many times its model's price xAI sells a Grok
// model's fast variant at (grokFastPrice).
const GrokFastTimes = 2

// GrokBuildFast is the Grok model id is Grok Build's fast variant of
// (grok-4.7-build-fast is grok-4.7's), and whether it is one: for a Grok
// CLI session, which names it bare, priced as grokFastPrice prices it.
func GrokBuildFast(id string) (string, bool) {
	m := grokBuildFast.FindStringSubmatch(strings.ToLower(strings.TrimSpace(id)))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// factoryFastTimes is how many times its base model's list price each
// Fast Mode model Factory offers is billed at by the model's maker
// (droid's ids, the factory plugin's MODELS): Anthropic's fast mode is 2x
// on Opus 5.5 ($8 / $40), Opus 5 and Opus 4.8 ($10 / $50), cache prices
// with it; OpenAI's priority tier is 2.5x on GPT-5.5 and 2x on GPT-5.4 and
// GPT-5.3-Codex, cache with it (models.dev's vercel gpt-5.5-fast $12.5 /
// $75 / $1.25 cached, gpt-5.4-fast $5 / $30, gpt-5.3-codex-fast $3.5 /
// $28). No catalog lists Factory's -fast ids, so a call on one was priced
// at its served model's standard price, Factory naming the base model in
// its reply (plugins#119, psylch).
var factoryFastTimes = map[string]float64{
	"claude-opus-5-5": 2, "claude-opus-5": 2, "claude-opus-4-8": 2,
	"gpt-5.5": 2.5, "gpt-5.4": 2, "gpt-5.3-codex": 2,
}

// servedByFactory is whether p is a Factory account: the built-in's or the
// Factory plugin's.
func (p Provider) servedByFactory() bool {
	if p.Account == nil {
		return false
	}
	return p.Account.Agent == "factory" || p.PluginProvider() == "factory"
}

// factoryFastPrice is a Factory Fast Mode model's list price: its base
// model's at factoryFastTimes, tiers and cache included, on a Factory
// account only. Elsewhere a "-fast" id is a model of its own.
func (p Provider) factoryFastPrice(model string) (catalog.Price, bool) {
	if !p.servedByFactory() {
		return catalog.Price{}, false
	}
	base, ok := strings.CutSuffix(strings.ToLower(strings.TrimSpace(model)), "-fast")
	times := factoryFastTimes[base]
	if !ok || times == 0 {
		return catalog.Price{}, false
	}
	pr, ok := p.ListPrice(base)
	if !ok {
		return catalog.Price{}, false
	}
	return pr.Times(times), true
}

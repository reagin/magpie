package sessions

import (
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// PriceOf is the effective price of a model as a session names it, at the
// settings given. Tests swap it; the settings are the ones the listing read,
// so a swapped one prices against the same copy as the default does.
var PriceOf = priceOf

// pricer looks up the price of each model once, out of one read of the
// settings: a listing names the same handful of models over and over, and
// each of them otherwise read the file and parsed it again. Every model is
// priced against the copy read here, so a listing is one snapshot of the
// prices rather than a reading per row, and a price changed while it is
// read takes effect in the next listing rather than halfway through this
// one.
func pricer() func(string) *catalog.Price {
	prices := map[string]*catalog.Price{}
	s := settings.Load()
	return func(model string) *catalog.Price {
		if p, ok := prices[model]; ok {
			return p
		}
		// held: a model's price looks its provider up among every
		// provider, and with nothing held each look built them all again
		// (~40 MB in 4 minutes of the Sessions page open, a check of every
		// kept price on each 10 s refresh); held, a pass builds them once
		defer provider.Hold()()
		var pp *catalog.Price
		if p, ok := PriceOf(s, model); ok {
			pp = &p
		}
		prices[model] = pp
		return pp
	}
}

// priceOf prices a model as a session names it: one through magpie as
// "<provider>/<model>" at the price the gateway counts it at — what the user
// set for that provider and model, else that provider's own list price, else
// its maker's on models.dev — and a bare id only ever at its maker's, which is
// a different question from what one provider charges.
//
// The settings are the ones passed in rather than read here: a listing reads
// them once and prices every model of it against that same copy, so a
// listing is one snapshot of the prices and reads the file once, not once
// per model.
func priceOf(s settings.Settings, model string) (catalog.Price, bool) {
	m := strings.TrimSpace(model)
	if m == "" {
		return catalog.Price{}, false
	}
	// Kimi Code's own sign-in names its models "kimi-code/<model>", and
	// "kimi-code" there is Kimi Code's name, not magpie's provider: the
	// call is priced as one to the user's Kimi Code membership (#3331),
	// as the ledger prices it
	if pr, ok, _ := provider.KimiCodeSessionPrice(s, m); ok {
		return pr, true
	}
	if pid, rest, ok := strings.Cut(m, "/"); ok {
		// without a rate window's rate (#2463): a session sums its calls by
		// model, not by time, so the window of the hour it is read in
		// would price all of them at it, and the same session read 3× at
		// the peak and 1× off it
		if pr, ok, _ := provider.BasePriceIn(s, pid, rest); ok {
			return pr, true
		}
	}
	bare := strings.ToLower(m[strings.LastIndexByte(m, '/')+1:])
	// what the user said the model costs from any provider (*/model): the
	// only price a bare id, or one models.dev has stopped listing, can take
	// from them
	if p, ok := s.ModelPrices[provider.AnyPriceKey(bare)]; ok {
		if pr, bad := p.Price(); bad == "" {
			catalog.OneHourFor(bare, &pr)
			return pr, true
		}
	}
	// a Grok id at an effort (grok-4.7-high) at its model's price, and a
	// version spelled with a dot (Copilot's claude-opus-4.6) at its maker's
	// claude-opus-4-6
	for _, id := range []string{bare, dated.ReplaceAllString(bare, ""), provider.PricedName(bare)} {
		if pr, ok := catalog.PricedBy(makers(id), id); ok {
			// at DeepSeek's list price, by DeepSeek's peak hours, as Usage
			// prices a call read from a session file (#8256)
			pr.Peak = provider.MakerPeak(id, pr)
			// an Antigravity role id at what Antigravity counts it at
			return provider.AgyScoped(m, pr), true
		}
	}
	// a Claude id models.dev doesn't price under its name, at Anthropic's
	// own price as Usage counts it (MakerPrice): what Anthropic told the
	// user's Claude Code it costs, or a Mythos at its Fable's. PricedName
	// above gives such an id back as it is once Claude Code has priced it,
	// and models.dev has no entry for it: Claude Code's claude-mythos-5-2
	// sessions were unpriced here while Usage priced their calls
	// (shangyuan0818 on X). Only a Claude id: another maker's bare id is
	// priced by the catalog above alone, as before.
	for _, id := range []string{bare, dated.ReplaceAllString(bare, "")} {
		if !strings.HasPrefix(id, "claude-") {
			continue
		}
		if pr, ok := provider.MakerPrice(id); ok {
			return provider.AgyScoped(m, pr), true
		}
	}
	// Grok Build's fast variant (grok-4.7-build-fast), which only the Grok
	// CLI names, at twice its model's price, as a Grok account's call on it
	// is (TradingLife on Discord)
	if base, ok := provider.GrokBuildFast(bare); ok {
		if pr, ok := catalog.PricedBy(makers(base), base); ok {
			return pr.Times(provider.GrokFastTimes), true
		}
	}
	return catalog.Price{}, false
}

// makers are the models.dev providers that make a model of this id.
func makers(id string) []string {
	for _, m := range []struct{ prefix, provider string }{
		{"claude", "anthropic"}, {"gpt", "openai"}, {"o1", "openai"}, {"o3", "openai"}, {"o4", "openai"},
		{"codex", "openai"}, {"gemini", "google"}, {"deepseek", "deepseek"}, {"grok", "xai"},
		{"glm", "zai"}, {"kimi", "moonshotai"}, {"qwen", "alibaba"}, {"mistral", "mistral"},
		{"devstral", "mistral"}, {"minimax", "minimax"},
	} {
		if strings.HasPrefix(id, m.prefix) {
			return []string{m.provider}
		}
	}
	return nil
}

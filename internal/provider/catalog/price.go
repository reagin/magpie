package catalog

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Price is what a model costs, in USD per million tokens.
type Price struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	// CacheWrite1h is what a cache write kept for an hour costs, Anthropic's
	// 1-hour TTL, which it bills at 2× input where a 5-minute write (the
	// CacheWrite above) is 1.25×. 0 is not given: such a write is then
	// counted at the 5-minute price, as no other vendor has an hour's
	// writes to bill apart; a Claude model's is 2× input (OneHourFor).
	CacheWrite1h float64 `json:"cache_write_1h,omitempty"`
	// Tiers are the prices a request is billed at, whole, once its input
	// goes over a size (OpenAI's gpt-6-astra: 2× input and cache, 1.5×
	// output above 272K), lowest first. models.dev lists them as "tiers" of
	// type "context".
	Tiers []Tier `json:"tiers,omitempty"`
	// Peak, when set, says this is an off-peak price, billed at PeakFactor
	// times it in Peak's hours (Price.In): a DeepSeek model's list price at
	// a provider that bills by DeepSeek's hours. A price the user set has
	// none.
	Peak Peak `json:"peak,omitempty"`
}

// Tier is a price from a request's input size on: what the whole request
// costs once its input, cached and cache-written tokens included, is over
// Above tokens.
type Tier struct {
	Above        int     `json:"above"`
	Input        float64 `json:"input"`
	Output       float64 `json:"output"`
	CacheRead    float64 `json:"cache_read"`
	CacheWrite   float64 `json:"cache_write"`
	CacheWrite1h float64 `json:"cache_write_1h,omitempty"`
}

// UnmarshalJSON reads a price as magpie writes it, and as models.dev does,
// whose tiers name their size as {"tier": {"type": "context", "size": N}}
// and may leave a part out, which is then the base price's. A tier of
// another type, or of no size, is left out.
func (p *Price) UnmarshalJSON(b []byte) error {
	type flat Price
	var raw struct {
		flat
		Tiers []struct {
			Above        int      `json:"above"`
			Input        *float64 `json:"input"`
			Output       *float64 `json:"output"`
			CacheRead    *float64 `json:"cache_read"`
			CacheWrite   *float64 `json:"cache_write"`
			CacheWrite1h *float64 `json:"cache_write_1h"`
			Tier         *struct {
				Type string `json:"type"`
				Size int    `json:"size"`
			} `json:"tier"`
		} `json:"tiers"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*p = Price(raw.flat)
	p.Tiers = nil
	or := func(v *float64, base float64) float64 {
		if v != nil {
			return *v
		}
		return base
	}
	for _, t := range raw.Tiers {
		above := t.Above
		if t.Tier != nil {
			if t.Tier.Type != "" && t.Tier.Type != "context" {
				continue
			}
			above = t.Tier.Size
		}
		if above <= 0 {
			continue
		}
		p.Tiers = append(p.Tiers, Tier{Above: above, Input: or(t.Input, p.Input), Output: or(t.Output, p.Output),
			CacheRead: or(t.CacheRead, p.CacheRead), CacheWrite: or(t.CacheWrite, p.CacheWrite), CacheWrite1h: or(t.CacheWrite1h, 0)})
	}
	slices.SortFunc(p.Tiers, func(a, b Tier) int { return a.Above - b.Above })
	return nil
}

// OneHourFor gives a Claude model's price its 1-hour cache write where none
// is given — models.dev lists none, and a price the user gives may leave it
// out: 2× input, as Anthropic bills it for every model, wherever the model
// has a (5-minute) cache write price at all. Any other model's stays
// unset, its writes all at the 5-minute price: only Anthropic has a 1-hour
// one (PAMI on Discord: gpt-6-astra was shown a $20 one that isn't).
func OneHourFor(id string, p *Price) {
	if p == nil || p.CacheWrite <= 0 || p.CacheWrite1h > 0 || !strings.Contains(strings.ToLower(id), "claude") {
		return
	}
	p.CacheWrite1h = 2 * p.Input
	for i := range p.Tiers {
		if p.Tiers[i].CacheWrite1h <= 0 {
			p.Tiers[i].CacheWrite1h = 2 * p.Tiers[i].Input
		}
	}
}

// Times is the price at r times each of its parts.
func (p Price) Times(r float64) Price {
	out := Price{Input: p.Input * r, Output: p.Output * r, CacheRead: p.CacheRead * r, CacheWrite: p.CacheWrite * r, CacheWrite1h: p.CacheWrite1h * r, Peak: p.Peak}
	for _, t := range p.Tiers {
		out.Tiers = append(out.Tiers, Tier{Above: t.Above, Input: t.Input * r, Output: t.Output * r, CacheRead: t.CacheRead * r, CacheWrite: t.CacheWrite * r, CacheWrite1h: t.CacheWrite1h * r})
	}
	return out
}

// Same is whether two prices are the same in every part and tier.
func (p Price) Same(q Price) bool {
	return p.Input == q.Input && p.Output == q.Output && p.CacheRead == q.CacheRead && p.CacheWrite == q.CacheWrite &&
		p.CacheWrite1h == q.CacheWrite1h && slices.Equal(p.Tiers, q.Tiers) && p.Peak == q.Peak
}

// At is the flat price a request whose input, cached and cache-written
// tokens included, comes to prompt tokens is billed at: that of the highest
// tier it is over, else the base price. OpenAI counts a request's input
// with its cached tokens in it, and bills the whole request at the tier.
func (p Price) At(prompt int) Price {
	flat := Price{Input: p.Input, Output: p.Output, CacheRead: p.CacheRead, CacheWrite: p.CacheWrite, CacheWrite1h: p.CacheWrite1h, Peak: p.Peak}
	for _, t := range p.Tiers {
		if prompt > t.Above {
			flat = Price{Input: t.Input, Output: t.Output, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite, CacheWrite1h: t.CacheWrite1h, Peak: p.Peak}
		}
	}
	return flat
}

// OneHour is what a 1-hour cache write costs at this flat price: the price
// given, else the 5-minute one (a Claude model's is given, OneHourFor).
func (p Price) OneHour() float64 {
	if p.CacheWrite1h > 0 {
		return p.CacheWrite1h
	}
	return p.CacheWrite
}

// Cost of a call at this price, every cache write a 5-minute one.
// Reasoning tokens are billed as output by every vendor, and are already
// inside the output count.
func (p Price) Cost(input, output, cacheRead, cacheWrite int) float64 {
	return p.CostSplit(input, output, cacheRead, cacheWrite, 0)
}

// CostSplit is Cost where cacheWrite1h of the cacheWrite tokens were
// written for an hour, billed at that price, and the rest for 5 minutes.
// The whole call is billed at the tier its input reaches.
func (p Price) CostSplit(input, output, cacheRead, cacheWrite, cacheWrite1h int) float64 {
	cacheWrite1h = min(max(cacheWrite1h, 0), max(cacheWrite, 0))
	f := p.At(input + cacheRead + cacheWrite)
	return (float64(input)*f.Input + float64(output)*f.Output +
		float64(cacheRead)*f.CacheRead + float64(cacheWrite-cacheWrite1h)*f.CacheWrite +
		float64(cacheWrite1h)*f.OneHour()) / 1e6
}

// PriceOf is the list price of a models.dev provider's model, if known.
func PriceOf(providerID, modelID string) (Price, bool) {
	if p, ok := load()[providerID]; ok {
		if m, ok := p.Models[modelID]; ok && m.Cost != nil {
			return *m.Cost, true
		}
	}
	return Price{}, false
}

// TierPrice is what a model's maker bills it at a service tier, as
// models.dev lists it under the model's modes, when std is the model's
// standard price there: a price a user, a relay or another vendor set is
// theirs, and isn't moved. The tier is OpenAI's service_tier word
// ("priority", Fast's; "ultrafast"; "flex") or "fast", Claude's speed
// (bodyTier). OpenAI's pricing page has gpt-6.1-sol's Fast (Priority
// processing until 2026-07-30) at $4/$20/$0.20 cached, twice its standard,
// and Ultrafast at six times; Anthropic's has Claude Opus 5.5's fast mode
// at $8/$40, twice too, "across the full context window". A mode lists no
// long-context price or 1-hour cache write, so std's are scaled by the
// mode's own ratio to std, part by part.
//
// A tier OpenAI prices as a multiple of the standard rate that changes on
// a date (tierTimes: GPT-6.2's Ultrafast, which models.dev lists with no
// cost) is std times the multiple in force at at, the call's own time.
func TierPrice(std Price, model, tier string, at time.Time) (Price, bool) {
	tier = strings.ToLower(strings.TrimSpace(tier))
	if tier == "" || tier == "default" || tier == "auto" {
		return Price{}, false
	}
	all := load()
	for _, maker := range []string{"openai", "anthropic"} {
		m, ok := all[maker].Models[model]
		if !ok || m.Cost == nil || !m.Cost.Same(std) {
			continue
		}
		if maker == "openai" {
			if x, _ := TierTimes(model, tier, at); x > 0 {
				return std.Times(x), true
			}
		}
		for _, mode := range m.Experimental.Modes {
			c, body := mode.Cost, mode.Provider.Body
			if c == nil || !(strings.EqualFold(body.ServiceTier, tier) || tier == "fast" && body.Speed == "fast") {
				continue
			}
			ratio := func(mode, base float64) float64 {
				if base <= 0 {
					return 1
				}
				return mode / base
			}
			at := Price{Input: c.Input, Output: c.Output, CacheRead: c.CacheRead, CacheWrite: c.CacheWrite, CacheWrite1h: c.CacheWrite1h, Peak: std.Peak}
			if at.CacheWrite1h == 0 {
				at.CacheWrite1h = std.CacheWrite1h * ratio(c.CacheWrite, std.CacheWrite)
			}
			for _, t := range std.Tiers {
				at.Tiers = append(at.Tiers, Tier{Above: t.Above, Input: t.Input * ratio(c.Input, std.Input), Output: t.Output * ratio(c.Output, std.Output),
					CacheRead: t.CacheRead * ratio(c.CacheRead, std.CacheRead), CacheWrite: t.CacheWrite * ratio(c.CacheWrite, std.CacheWrite),
					CacheWrite1h: t.CacheWrite1h * ratio(c.CacheWrite, std.CacheWrite)})
			}
			return at, true
		}
	}
	return Price{}, false
}

// tierTimes are the service tiers OpenAI's pricing page prices as a
// multiple of a model's standard rate, from a date on: "Ultrafast costs 3
// times the Standard rate through February 28, 2027" and "6 times the
// Standard rate starting March 1, 2027 (Pacific time)", for GPT-6.2 Astra
// and GPT-6.2 Sol (mu33410 on X). models.dev lists their Ultrafast mode
// with no cost, so it was billed at the standard rate, below Fast's.
var tierTimes = func() map[[2]string][]tierRate {
	pt, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		pt = time.FixedZone("PST", -8*3600) // March 1st is before DST
	}
	ultra := []tierRate{{Times: 3}, {From: time.Date(2027, 3, 1, 0, 0, 0, 0, pt), Times: 6}}
	return map[[2]string][]tierRate{{"gpt-6.2-astra", "ultrafast"}: ultra, {"gpt-6.2-sol", "ultrafast"}: ultra}
}()

type tierRate struct {
	From  time.Time // zero: from the start
	Times float64
}

// TierTimes is the multiple of model's standard rate OpenAI bills tier at
// a call made at at (tierTimes), and which of its rates that is, for a
// cache to tell calls on either side of a change apart; 0 when the tier
// isn't priced that way. A zero at is now.
func TierTimes(model, tier string, at time.Time) (float64, int) {
	rates := tierTimes[[2]string{bareID(model), strings.ToLower(strings.TrimSpace(tier))}]
	if at.IsZero() {
		at = time.Now()
	}
	x, n := 0.0, -1
	for i, r := range rates {
		if !at.Before(r.From) {
			x, n = r.Times, i
		}
	}
	return x, n
}

// planTierTimes are the multiples of a model's Standard rate that a ChatGPT
// plan's included usage (Codex's windows) is drawn down at in a service
// tier, from the "Included usage" column of OpenAI's Codex pricing page
// (learn.chatgpt.com/docs/pricing, Speed multipliers). They are not the
// API's or credits' rates: Fast on GPT-6.1 and GPT-6 is 2x in credits but
// 2.5x of the plan, and Ultrafast on GPT-6.2 is 3x in credits through
// 2027-02-28 but 6x of the plan throughout (mu33410 on X: a week of
// GPT-6.2 Ultrafast read as half the allowance of a week without it).
var planTierTimes = map[[2]string]float64{
	{"gpt-6.2-astra", "priority"}: 2, {"gpt-6.2-sol", "priority"}: 2,
	{"gpt-6.1-sol", "priority"}: 2.5, {"gpt-6.1-terra", "priority"}: 2.5,
	{"gpt-6-astra", "priority"}: 2.5, {"gpt-6-sol", "priority"}: 2.5, {"gpt-6-luna", "priority"}: 2.5,
	{"gpt-6.2-astra", "ultrafast"}: 6, {"gpt-6.2-sol", "ultrafast"}: 6,
	{"gpt-6-astra", "ultrafast"}: 8, {"gpt-6.1-sol", "ultrafast"}: 8,
}

// PlanTierTimes is the multiple of model's Standard rate a ChatGPT plan's
// included usage is drawn down at in tier ("priority" for Fast,
// "ultrafast"), and whether OpenAI says one (planTierTimes).
func PlanTierTimes(model, tier string) (float64, bool) {
	tier = strings.ToLower(strings.TrimSpace(tier))
	if tier == "fast" {
		tier = "priority" // Codex's own word for it
	}
	x, ok := planTierTimes[[2]string{bareID(model), tier}]
	return x, ok
}

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// internal is a Copilot model id nobody picks by hand.
var copilotInternal = lazyre.New(`^(copilot-search|exec-agent|trajectory)|-(secondary|tertiary|4th|free-auto)$`)

// A model Copilot offers with terms of its own stays disabled until the
// account accepts them, as VS Code does when one is first picked; magpie
// lists it and accepts them the first time a request asks for it.
var (
	copilotTermsMu sync.Mutex
	copilotTerms   = map[string]map[string]bool{} // by GitHub token: models whose terms wait
	copilotPicks   = map[string][]string{}        // by GitHub token: models it may pick by hand, the likeliest served first
)

// copilotAccept enables model for the account when its terms still wait.
// A failure is left to the request, whose answer then says why.
func copilotAccept(ctx context.Context, app copilotApp, s copilotSession, model string) {
	if model == "" || model == copilot.Auto {
		return
	}
	copilotTermsMu.Lock()
	waiting, known := copilotTerms[app.Token]
	copilotTermsMu.Unlock()
	if !known {
		// not listed since magpie started; the list says which wait
		if _, err := copilotModels(ctx, app); err != nil {
			return
		}
		copilotTermsMu.Lock()
		waiting = copilotTerms[app.Token]
		copilotTermsMu.Unlock()
	}
	if !waiting[model] {
		return
	}
	base := s.apiBase(app.Host)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/models/"+url.PathEscape(model)+"/policy", strings.NewReader(`{"state":"enabled"}`))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range s.headers() {
		req.Header.Set(k, v)
	}
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return
	}
	res.Body.Close()
	if res.StatusCode/100 == 2 {
		copilotTermsMu.Lock()
		delete(copilotTerms[app.Token], model)
		copilotTermsMu.Unlock()
	}
}

// copilotModels asks Copilot which chat models this account may use.
// copilotBaseModel is Copilot's base model, billed to no allowance on any
// plan.
const copilotBaseModel = "gpt-4.1"

func copilotModels(ctx context.Context, app copilotApp) ([]catalog.Model, error) {
	s, err := app.session(ctx)
	if err != nil {
		return nil, err
	}
	base := s.apiBase(app.Host)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	for k, v := range s.headers() {
		req.Header.Set(k, v)
	}
	if !s.direct {
		// the CLI's own version lists the tiers already
		req.Header.Set("X-GitHub-Api-Version", copilotModelsVersion)
	}
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	var v struct {
		Data []struct {
			ID        string   `json:"id"`
			Name      string   `json:"name"`
			Vendor    string   `json:"vendor"`
			Picker    bool     `json:"model_picker_enabled"`
			Category  string   `json:"model_picker_category"`
			Default   bool     `json:"is_chat_default"`
			Fallback  bool     `json:"is_chat_fallback"`
			Endpoints []string `json:"supported_endpoints"`
			Billing   *struct {
				Premium bool               `json:"is_premium"`
				Prices  copilotTokenPrices `json:"token_prices"`
				// the plans the model is for ("pro_plus", "business", …)
				Plans []string `json:"restricted_to"`
			} `json:"billing"`
			Capabilities struct {
				Type     string `json:"type"`
				Supports struct {
					Efforts []string `json:"reasoning_effort"`
				} `json:"supports"`
				Limits struct {
					Prompt int `json:"max_prompt_tokens"`
				} `json:"limits"`
			} `json:"capabilities"`
			Policy *struct {
				State string `json:"state"`
				Terms string `json:"terms"`
			} `json:"policy"`
		} `json:"data"`
	}
	if res.StatusCode != 200 || json.Unmarshal(b, &v) != nil {
		return nil, errors.New("Copilot models: " + APIError(b, res.Status))
	}
	var out []catalog.Model
	var picks []string
	rank := map[string]int{} // how early a pick stands in for Auto
	waiting := map[string]bool{}
	tier := copilotTierOf(app)
	// notFor is a model Copilot's list says is for other plans than the
	// account's: its policy reads "enabled" all the same, and Copilot
	// answers 400 "The requested model is not supported." (plugins#1751:
	// claude-opus-5.5, for pro_plus, business, enterprise and max). An
	// account whose plan magpie hasn't read is left its whole list.
	notFor := func(plans []string) bool {
		return tier != "" && len(plans) > 0 && !slices.Contains(plans, tier)
	}
	copilot.SeenMu.Lock()
	for _, m := range v.Data {
		if m.Capabilities.Type == "chat" {
			copilotSee(m.ID, m.Endpoints)
		}
	}
	copilot.SeenMu.Unlock()
	for _, m := range v.Data {
		if copilotDrawsModel(m.Capabilities.Type, m.ID) && !copilotInternal.MatchString(m.ID) {
			// an image model (GPT Image 2.5 Flare in Copilot CLI): drawn at
			// the account's /images API, never offered to an agent's chat
			if (m.Policy == nil || m.Policy.State == "enabled") && (m.Billing == nil || !notFor(m.Billing.Plans)) {
				out = append(out, catalog.Model{ID: m.ID, Name: m.Name, Draws: true})
			}
			continue
		}
		if m.Capabilities.Type != "chat" || copilotInternal.MatchString(m.ID) {
			continue
		}
		// a model no picker offers is an old snapshot or Copilot's own; an
		// Experimental vendor's is Copilot's own too, unless the picker
		// offers it (#4343: mai-code-2-flash, an Enterprise account's,
		// served on /responses)
		if !m.Picker && (m.Category == "" || m.Vendor == "Experimental") {
			continue
		}
		if m.Billing != nil && notFor(m.Billing.Plans) {
			continue
		}
		switch {
		case m.Policy != nil && m.Policy.State == "enabled", m.Policy == nil && m.Picker:
			picks = append(picks, m.ID)
			// Copilot's base model (VS Code's copilot-base: the list's
			// is_chat_fallback), then its default, then gpt-4.1, which
			// the list no longer flags as either but is the one a
			// Student plan is served picked by hand (#256: it was last
			// of seven picks, the six before it refused), then one billed
			// to no premium allowance: what a plan that may pick little
			// is likeliest to be served
			switch {
			case m.Fallback:
				rank[m.ID] = 0
			case m.Default:
				rank[m.ID] = 1
			case m.ID == copilotBaseModel:
				rank[m.ID] = 2
			case m.Billing != nil && !m.Billing.Premium:
				rank[m.ID] = 3
			default:
				rank[m.ID] = 4
			}
		case m.Policy != nil && m.Policy.Terms != "":
			waiting[m.ID] = true
		default:
			continue // not the account's to enable: it answers 403
		}
		mm := catalog.Model{ID: m.ID, Name: m.Name, Efforts: m.Capabilities.Supports.Efforts, APIs: copilotAPIs(m.Endpoints),
			// the prompt this account's Copilot takes for the model (936K
			// for gemini-4-carbon), not models.dev's window for the id
			// (1048576): over it Copilot answers 400 (codealc on X)
			Context: catalog.Window(m.Capabilities.Limits.Prompt),
			// whether the model takes temperature at all: Copilot's list
			// says nothing of it, and its Responses API refuses the whole
			// request with one ("Unsupported parameter: 'temperature' is
			// not supported with this model"), so models.dev's word for
			// the id decides
			Temperature: copilotTemperature(m.ID)}
		if m.Billing != nil {
			m.Billing.Prices.apply(&mm)
		}
		out = append(out, mm)
	}
	// Auto, which Copilot's clients offer every account beside the models
	// it lists, and the only choice a Student plan has: an account whose
	// list leaves it nothing to pick by hand still has it
	out = append(out, copilot.AutoModel)
	slices.SortStableFunc(picks, func(a, b string) int { return rank[a] - rank[b] })
	copilotTermsMu.Lock()
	copilotTerms[app.Token] = waiting
	copilotPicks[app.Token] = picks
	copilotTermsMu.Unlock()
	return out, nil
}

// copilotTemperature is models.dev's word on whether Copilot's model takes
// temperature and top_p: nil when it says nothing of the id, so a model
// it doesn't know is left as Copilot listed it.
func copilotTemperature(model string) *bool {
	for _, m := range catalog.ProviderShared("github-copilot") {
		if m.ID == model {
			return m.Temperature
		}
	}
	return nil
}

// copilotDrawsModel is whether a /models entry of capabilities.type typ is
// an image model: Copilot types it for images, or it isn't a chat, embedding
// or other known type and its id names images.
func copilotDrawsModel(typ, id string) bool {
	switch strings.ToLower(typ) {
	case "image", "images", "image_generation", "image-generation":
		return true
	case "chat", "embeddings", "embedding", "completion", "completions":
		return false
	}
	return catalog.DrawsID(id)
}

// copilotTier is one tier of a Copilot model's billing.token_prices, from
// API version 2026-06-01 on: prices in AIUs a batch_size of tokens (one
// AIU a hundredth of a dollar), up to the tier's prompt. 2026-06-01 names
// the cache read and the prompt cache_price and context_max, 2026-08-01
// cache_read_price and max_prompt_tokens.
type copilotTier struct {
	Input        float64 `json:"input_price"`
	Output       float64 `json:"output_price"`
	CacheRead    float64 `json:"cache_read_price"`
	Cache        float64 `json:"cache_price"`
	CacheWrite   float64 `json:"cache_write_price"`
	CacheWrite1h float64 `json:"cache_write_1h_price"`
	Prompt       int     `json:"max_prompt_tokens"`
	ContextMax   int     `json:"context_max"`
}

func (t copilotTier) prompt() int {
	if t.Prompt > 0 {
		return t.Prompt
	}
	return t.ContextMax
}

func (t copilotTier) cacheRead() float64 {
	if t.CacheRead > 0 {
		return t.CacheRead
	}
	return t.Cache
}

// samePrice is Copilot Chat's test for a long tier that costs nothing
// more (languageModelAccess.ts drops such a tier).
func (t copilotTier) samePrice(o copilotTier) bool {
	return t.Input == o.Input && t.Output == o.Output && t.cacheRead() == o.cacheRead() &&
		t.CacheWrite == o.CacheWrite && t.CacheWrite1h == o.CacheWrite1h
}

type copilotTokenPrices struct {
	Batch   float64      `json:"batch_size"`
	Default *copilotTier `json:"default"`
	Long    *copilotTier `json:"long_context"`
}

// apply sets m's window and price from its Copilot tiers, the way Copilot
// Chat picks them: a long tier at the default's prices makes the whole
// window the one agents are told (claude-opus-5.5's 1M); a long tier
// that costs more keeps the default tier's prompt as the window and the
// long one as the most it may be raised to (gpt-6-luna's 272K and 872K),
// priced by a Tier above the default's prompt. With no tiers listed (an
// older version's flat prices) m is left as it is.
func (tp copilotTokenPrices) apply(m *catalog.Model) {
	d := tp.Default
	if d == nil {
		return
	}
	long := tp.Long
	// the whole window is the prompt the model's limits say Copilot
	// takes, else the long tier's: grok-4.7's long tier says 500000 while
	// Copilot takes 372000
	full := m.Context
	if full == 0 && long != nil {
		full = catalog.Window(long.prompt())
	}
	if long != nil && long.samePrice(*d) {
		m.Context = full
		long = nil
	}
	if long != nil {
		if w := catalog.Window(d.prompt()); w > 0 && w < full {
			m.Context, m.MaxContext = w, full
		}
	}
	if d.Input == 0 && d.Output == 0 {
		// gpt-4.1's all-zero list, batch_size 0: no price, not a free one
		return
	}
	batch := tp.Batch
	if batch <= 0 {
		batch = 1e6
	}
	usd := func(aiu float64) float64 { return aiu * (1e6 / batch) / 100 }
	p := &catalog.Price{Input: usd(d.Input), Output: usd(d.Output), CacheRead: usd(d.cacheRead()),
		CacheWrite: usd(d.CacheWrite), CacheWrite1h: usd(d.CacheWrite1h)}
	if long != nil && m.MaxContext > 0 {
		p.Tiers = []catalog.Tier{{Above: m.Context, Input: usd(long.Input), Output: usd(long.Output),
			CacheRead: usd(long.cacheRead()), CacheWrite: usd(long.CacheWrite), CacheWrite1h: usd(long.CacheWrite1h)}}
	}
	m.Price = p
}

// copilotListPrice is what Copilot's own /models listed the model at for
// this account (billing.token_prices), with its long-context tier.
func (p Provider) copilotListPrice(model string) (catalog.Price, bool) {
	if p.ID != "copilot" {
		return catalog.Price{}, false
	}
	for _, m := range p.liveByID(model) {
		if m.Price != nil {
			return *m.Price, true
		}
	}
	return catalog.Price{}, false
}

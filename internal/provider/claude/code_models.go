package claude

import (
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// CodeModels is what Claude Code keeps of an account's models.
type CodeModels struct {
	// at is when Anthropic answered (additionalModelOptionsAnsweredAt),
	// in ms: of two files of one account, the later one's word goes
	At float64
	// extra are the models it offers beyond its own, by API id, with the
	// name it gives them
	Extra []Extra
	// entitled is, by API id, whether the account may call the model
	Entitled map[string]bool
	// prices are Anthropic's, by API id, USD per million tokens
	Prices map[string]catalog.Price
	// org and account are the oauthAccount's organizationUuid and
	// accountUuid: whose catalog file goes with this one
	Org, Account string
}

// Extra is a model Claude Code offers; context, output, efforts and
// images are its catalog's runtime, when the catalog has it, for a model
// models.dev doesn't describe.
type Extra struct {
	ID, Name        string
	Context, Output int
	Efforts         []string
	Images          bool
	Credits         bool // the catalog says "Requires usage credits", outside the plan
}

func ParseClaudeCodeModels(b []byte) (CodeModels, error) {
	var raw struct {
		Options []struct {
			Value    *string `json:"value"`
			Label    string  `json:"label"`
			Disabled bool    `json:"disabled"`
		} `json:"additionalModelOptionsCache"`
		At     float64 `json:"additionalModelOptionsAnsweredAt"`
		Access []struct {
			APIName  string `json:"apiName"`
			Entitled *bool  `json:"entitled"`
		} `json:"modelAccessCache"`
		Costs map[string]struct {
			Input     float64  `json:"inputTokens"`
			Output    float64  `json:"outputTokens"`
			Write     float64  `json:"promptCacheWriteTokens"`
			Write1h   *float64 `json:"promptCacheWrite1hTokens"`
			CacheRead float64  `json:"promptCacheReadTokens"`
		} `json:"additionalModelCostsCache"`
		Account struct {
			Org     string `json:"organizationUuid"`
			Account string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return CodeModels{}, err
	}
	out := CodeModels{At: raw.At, Org: strings.TrimSpace(raw.Account.Org), Account: strings.TrimSpace(raw.Account.Account)}
	seen := map[string]bool{}
	for _, o := range raw.Options {
		if o.Value == nil || o.Disabled {
			continue
		}
		id := APIID(*o.Value)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out.Extra = append(out.Extra, Extra{ID: id, Name: strings.TrimSpace(o.Label)})
	}
	for _, a := range raw.Access {
		if id := APIID(a.APIName); id != "" && a.Entitled != nil {
			if out.Entitled == nil {
				out.Entitled = map[string]bool{}
			}
			out.Entitled[id] = *a.Entitled
			if *a.Entitled && !seen[id] {
				seen[id] = true
				out.Extra = append(out.Extra, Extra{ID: id})
			}
		}
	}
	for id, c := range raw.Costs {
		id = APIID(id)
		if id == "" || c.Input <= 0 || c.Output <= 0 {
			continue
		}
		p := catalog.Price{Input: c.Input, Output: c.Output, CacheRead: c.CacheRead, CacheWrite: c.Write}
		if c.Write1h != nil && *c.Write1h > 0 {
			p.CacheWrite1h = *c.Write1h
		}
		catalog.OneHourFor(id, &p)
		if out.Prices == nil {
			out.Prices = map[string]catalog.Price{}
		}
		out.Prices[id] = p
	}
	return out, nil
}

// APIID is a model id as Claude Code names it, without the window
// it takes in the name (claude-mythos-5-1[1m]): the id the API knows. ""
// for one that isn't a Claude model's id (an alias, "default").
func APIID(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if i := strings.IndexByte(v, '['); i > 0 && strings.HasSuffix(v, "]") {
		v = v[:i]
	}
	if !strings.HasPrefix(v, "claude-") || strings.ContainsAny(v, " /") {
		return ""
	}
	return v
}

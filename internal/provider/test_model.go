package provider

import (
	"cmp"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/opencode"
	"github.com/yetone/magpie/internal/settings"
)

// zenPublic is whether p is OpenCode Zen asked with the key OpenCode
// sends signed out (public), which Zen's free models alone answer.
func (p Provider) zenPublic() bool {
	return p.IsOpenCode() && p.Key == opencode.AnonymousKey
}

// zenPublicNone is why Zen's public key has nothing to test.
const zenPublicNone = "no free model of OpenCode Zen is listed for this API: the public key reaches only the free ones (refresh the model list, or add a Zen key for the rest)"

// testModel is the model a probe of proto's endpoint asks for: the
// cheapest exposed one q's key sees (byProbeCost), else the cheapest it
// sees at all — preferring a
// Claude model on the Anthropic endpoint, and one that chats to one that
// draws on an images API. On OpenCode's gateway a model models.dev names
// no API for is served on chat alone, so no other endpoint is tried with
// it; and with Zen's public key only a free model is tried, on an API it
// is served on, or none (z'x on Discord: Test asked public for
// claude-fable-5 on Messages, gemini-3-flash on Gemini and big-pickle on
// Responses, and every one failed, though big-pickle answers on chat).
func (p Provider) testModel(q Provider, proto Protocol, skip ...string) string {
	k := q.first()
	// a model the key's vendor lists it, and the user lets it serve
	// (AccountModels, #474), as routing has it
	sees := func(id string) bool {
		return k.Key == "" || p.Serves(k, id) && p.AccountServes(keyID(k.Key), id)
	}
	public := q.zenPublic()
	off := disabledNow() // a model the user disabled is never asked (#1867)
	// each pool cheapest first (byProbeCost): the list's order put a
	// relay's Claude Opus first, and every endpoint's test asked it
	var pools [][]catalog.Model
	if ms := p.Exposed(); len(ms) > 0 {
		pools = append(pools, p.byProbeCost(ms))
	}
	pools = append(pools, p.byProbeCost(p.Available()))
	for _, want := range []func(string) bool{
		func(id string) bool {
			if p.drawsOnImages(id) {
				return false
			}
			if apis := p.APIs(id); apis != nil {
				return slices.Contains(apis, proto)
			}
			if p.IsOpenCode() {
				// each model on one API, chat for the rest (openCodeEndpoints)
				return proto == Chat || proto == Anthropic && isClaude(id)
			}
			return (proto != Anthropic || isClaude(id)) && !p.NamedOnlyOn(proto)
		},
		func(string) bool { return !public },
	} {
		for _, pool := range pools {
			for _, m := range pool {
				if public && !p.OpenCodeFree(m.ID) || !public && p.ZenFreeOnGo(m.ID) {
					// a Go key is tested on a model Go serves it, never
					// on one of Zen's free models it lists, which is asked
					// again with the public key when Zen turns the key
					// away (opencode_go_zen.go)
					continue
				}
				if !p.DecidesModel(m.ID) && !off(p.ID, m.ID) && !slices.Contains(skip, m.ID) && want(m.ID) && sees(m.ID) {
					return m.ID
				}
			}
		}
	}
	if proto == Chat && q.Account == nil && !public {
		// none to chat with: an embedding or rerank model its list
		// keeps apart (catalog.LiveServing), asked where the gateway
		// sends it (heatonz on Discord: a provider serving only those)
		// or one its preset names (Voyage AI, which lists none)
		for _, m := range append(catalog.LiveServing(p.ID, ""), p.PlanRetrieval("")...) {
			if retrievalOf(m.ID) != "" && !off(p.ID, m.ID) && sees(m.ID) {
				return m.ID
			}
		}
	}
	return ""
}

// probeTokens are about what a probe (tiny) costs: a short prompt with
// the endpoint's wrapping, and max_tokens 16 out.
const probeIn, probeOut = 100, 16

// byProbeCost is ms, a copy, cheapest first for a probe: the models that
// cost nothing (the vendor's word, costsNothing; a name or $0 price that
// says free, ListsFree; the user's CountFree), then those priced, by what
// a probe costs at the user's price, else the list price, then those with
// no price, in the list's order within each. A probe is the user pressing
// Test or Detect, and it must not spend their credit on the costliest
// model a relay lists first (Huarin_Ou on X: OpenKodo's Test asked
// claude-opus-5-5 on every endpoint, beside a free DeepSeek model, and
// the relay billed it). A preference for a kind of model (Claude on the
// Anthropic endpoint) still goes first; this orders each kind's models.
func (p Provider) byProbeCost(ms []catalog.Model) []catalog.Model {
	out := slices.Clone(ms)
	if len(out) < 2 {
		return out
	}
	s := settings.Load()
	r := p.Pricer()
	type rank struct {
		tier int // 0 free, 1 priced, 2 unpriced
		cost float64
	}
	ranks := make(map[string]rank, len(out))
	for _, m := range out {
		if _, ok := ranks[m.ID]; ok {
			continue
		}
		rk := rank{tier: 2}
		switch {
		case p.CountFree || p.costsNothing(m) || r.ListsFree(s, m):
			rk = rank{tier: 0}
		default:
			if up, ok := userPrice(s, p, m.ID); ok {
				rk = rank{1, up.Cost(probeIn, probeOut, 0, 0)}
			} else if pr, ok, _ := r.Prices(s, m.ID); ok {
				rk = rank{1, pr.Cost(probeIn, probeOut, 0, 0)}
			}
		}
		ranks[m.ID] = rk
	}
	slices.SortStableFunc(out, func(a, b catalog.Model) int {
		x, y := ranks[a.ID], ranks[b.ID]
		if x.tier != y.tier {
			return x.tier - y.tier
		}
		return cmp.Compare(x.cost, y.cost)
	})
	return out
}

func isClaude(id string) bool {
	id = strings.ToLower(id)
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	return strings.HasPrefix(id, "claude")
}

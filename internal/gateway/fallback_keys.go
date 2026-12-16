package gateway

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// perKey is a provider once per key it has on, in order — or, for a
// signed-in agent, once per account it has on, its own first. A key made
// for one protocol only serves on that one's endpoint, and the keys that
// suit the request go first: the Anthropic key for a Claude model, the
// OpenAI one for a GPT model, else the key that speaks what the agent
// spoke, so nothing is translated that needn't be.
func perKey(p provider.Provider, model string, from provider.Protocol) []candidate {
	out, aside, _ := perKeyOf(p, model, from)
	return append(out, aside...)
}

// perKeyOf is perKey, split: the keys routing goes over, those made for
// another protocol, and the accounts or keys it left out as not listing
// the model. Keys made for different protocols are not one pool: routing
// weighs, rotates and keeps conversations over those made for the
// protocol that suits the request best, and the others are tried only
// after them, in the order they suit it.
func perKeyOf(p provider.Provider, model string, from provider.Protocol) (out, aside, left []candidate) {
	out, aside, left, _ = perKeyBarred(p, model, from)
	return out, aside, left
}

// perKeyBarred is perKeyOf, and the accounts or keys the user set not to
// serve the model (provider.AccountModels, #474): never tried, whatever
// else there is — none, when every one of them is.
func perKeyBarred(p provider.Provider, model string, from provider.Protocol) (out, aside, left, barred []candidate) {
	out, aside, left, barred = perKeyEvery(p, model, from)
	out, aside = keepAtOnce(p.AtOnce(), out, aside)
	return out, aside, left, barred
}

// keepAtOnce keeps, of a provider's accounts or keys routed over, the
// first n in the user's own order (rank, the order the provider's page
// shows and a drag sets), and holds the rest back as reserves: tried after
// them, the way a key for another protocol is (aside), and marked so
// (candidate.reserve). 01huadalang on Discord: ZCode bans the address
// that three of its accounts are used from at once, while two are let
// be, and In order alone still spread over all three under load (a full
// lane gave way to the next account, laneMate, and every busy refusal
// rested one). The ones kept are those not resting first, so an account
// at the end of its quota hands its seat to the next in the list, and
// gets it back once it is back; those resting fill seats only when fewer
// than n are not. The user's order, not routing's, says who is first, so
// the set stays the same request to request under In turn or By usage.
// n of 0 keeps them all.
func keepAtOnce(n int, out, aside []candidate) ([]candidate, []candidate) {
	if n <= 0 || len(out)+len(aside) <= n {
		return out, aside
	}
	all := append(slices.Clone(out), aside...)
	byRank := make([]int, len(all))
	for i := range byRank {
		byRank[i] = i
	}
	slices.SortStableFunc(byRank, func(a, b int) int { return all[a].rank - all[b].rank })
	resting := make([]bool, len(all))
	for i, c := range all {
		_, resting[i] = restingOf(c)
	}
	keep := make([]bool, len(all))
	kept := 0
	for _, rested := range []bool{false, true} {
		for _, i := range byRank {
			if kept < n && resting[i] == rested && !keep[i] {
				keep[i], kept = true, kept+1
			}
		}
	}
	var reserves []candidate
	for _, i := range byRank {
		if !keep[i] {
			c := all[i]
			c.reserve = n
			reserves = append(reserves, c)
		}
	}
	keptOf := func(cs []candidate, from int) []candidate {
		var o []candidate
		for i, c := range cs {
			if keep[from+i] {
				o = append(o, c)
			}
		}
		return o
	}
	return keptOf(out, 0), append(keptOf(aside, len(out)), reserves...)
}

// accountsOn are the accounts of p (signed in: p.Account) a request may
// take, in the user's order (provider.AccountsOn). A search API that
// signs in as a plugin's provider takes its accounts so too
// (search_signin.go).
func accountsOn(p provider.Provider, model string) []candidate {
	var all []candidate
	for _, a := range p.AccountsOn() {
		all = append(all, accountCandidate(p, a, model, nil))
	}
	return all
}

// accountCandidate is a of p's accounts as a candidate for model.
func accountCandidate(p provider.Provider, a provider.AccountOn, model string, capped *capHold) candidate {
	rest := p.ID
	if !a.Own {
		rest += "@" + a.Account.User
	}
	return candidate{p: a.Provider, model: model, rest: rest, rank: a.Rank, capped: capped}
}

// keyCandidate is k of p's keys as a candidate for model.
func keyCandidate(p provider.Provider, k provider.KeyOn, model string, capped *capHold) candidate {
	rest := p.ID
	if k.Of > 1 {
		rest += "#" + provider.KeyID(k.Key)
	}
	return candidate{p: p.WithKey(k.KeyAccount), model: model, rest: rest, rank: k.Rank, capped: capped}
}

// perKeyEvery is perKeyBarred with every account or key routed over, the
// provider's AtOnce aside. Which accounts or keys take the model, and in
// what order, is provider.AccountsFor and provider.KeysFor, which a
// model's test takes them from too (#4992); the usage and spend caps are
// the gateway's own.
func perKeyEvery(p provider.Provider, model string, from provider.Protocol) (out, aside, left, barred []candidate) {
	if _, off := provider.ModelDisabled(p.ID, model); off || provider.DisabledUnknown() {
		return nil, nil, nil, nil // the user disabled it (#1867): never planned, a fallback no more than the model asked
	}
	if p.Account != nil {
		// an account at its usage cap is used up for routing until the
		// window it filled renews: never tried, so groups, fallbacks and
		// the other accounts take the request (provider/account_caps.go);
		// so is a Codex account at 100% set not to spend its credits
		// (provider/codex_credits.go)
		now := time.Now()
		caps := map[int]*capHold{}
		past := map[int]bool{}
		on, unlisted, off := p.AccountsFor(model, func(a provider.AccountOn) bool {
			h := capHeld(p, a.Provider, model, now)
			if h != nil {
				caps[a.Rank] = h
			} else if p.CapsPassed {
				// what the caps would have held, for the trace
				past[a.Rank] = capHeld(capsSet(p), capsSet(a.Provider), model, now) != nil
			}
			return h != nil
		})
		for _, a := range on {
			c := accountCandidate(p, a, model, nil)
			c.pastCap = past[a.Rank]
			out = append(out, c)
		}
		for _, a := range unlisted {
			c := accountCandidate(p, a, model, nil)
			c.pastCap = past[a.Rank]
			left = append(left, c)
		}
		for _, a := range off {
			barred = append(barred, accountCandidate(p, a, model, caps[a.Rank]))
		}
		return out, nil, left, barred
	}
	// a key at the spend cap set on it is used up for routing until the
	// period renews: never tried, so the other keys and the fallbacks
	// take the request (provider/key_spend.go)
	now := time.Now()
	// a provider at a budget set on it is used up for routing as a whole
	// until that period renews, its keys with it: the group's next member
	// and the fallbacks take the request (provider/budget.go, #1410)
	if h := budgetHeld(p, now); h != nil {
		return nil, nil, nil, []candidate{{p: p, model: model, rest: p.ID, capped: h}}
	}
	spends := map[int]*capHold{}
	past := map[int]bool{}
	on, unlisted, off, noURL := p.KeysFor(model, func(k provider.KeyOn) bool {
		h := spendHeld(p, k.KeyAccount, now)
		if h == nil {
			h = keyCapHeld(p, k.KeyAccount, model, now)
		}
		if h != nil {
			spends[k.Rank] = h
		} else if p.CapsPassed {
			// what the caps would have held, for the trace
			past[k.Rank] = keyCapHeld(capsSet(p), k.KeyAccount, model, now) != nil
		}
		return h != nil
	})
	for _, k := range off {
		barred = append(barred, keyCandidate(p, k, model, spends[k.Rank]))
	}
	if len(on) == 0 && len(barred) > 0 {
		return nil, nil, nil, barred
	}
	if len(on) == 0 {
		// every key is set to a protocol the provider has no URL for (or
		// it has none on): the provider as it is, on the URLs it has,
		// marked so Routing says so rather than sending it there quietly
		return []candidate{{p: p, model: model, rest: p.ID, noURL: noURL}}, nil, nil, nil
	}
	for _, k := range on {
		c := keyCandidate(p, k, model, nil)
		c.pastCap = past[k.Rank]
		out = append(out, c)
	}
	var rest []candidate
	for _, k := range unlisted {
		c := keyCandidate(p, k, model, nil)
		c.pastCap = past[k.Rank]
		rest = append(rest, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return keyFit(out[i].p, model, from) < keyFit(out[j].p, model, from) })
	pool := out[:0:0]
	for _, c := range out {
		if c.p.KeyProtocol == out[0].p.KeyProtocol {
			pool = append(pool, c)
		} else {
			aside = append(aside, c)
		}
	}
	return pool, aside, rest, barred
}

// keyFit ranks how well a key suits a request, best first: 0 fits, 1 needs
// the request translated, 2 is made for another vendor's models.
func keyFit(q provider.Provider, model string, from provider.Protocol) int {
	if q.KeyProtocol == "" {
		return 0
	}
	switch modelFamily(model) {
	case provider.Anthropic:
		if q.KeyProtocol == provider.Anthropic {
			return 0
		}
		return 2
	case provider.Chat:
		if q.KeyProtocol != provider.Anthropic && q.KeyProtocol != provider.Gemini {
			return 0
		}
		return 2
	case provider.Gemini:
		// a key made for the Gemini API before any other (corddis_114
		// on Discord); the others keep their order behind it
		if q.KeyProtocol == provider.Gemini {
			return 0
		}
		if q.Base(from) != "" {
			return 1
		}
		return 2
	}
	if q.Base(from) != "" {
		return 0
	}
	return 1
}

// modelFamily is the protocol a model is at home in, when its name says:
// Anthropic for Claude, Chat (standing for OpenAI's) for GPT and the o-series,
// Gemini for Gemini.
func modelFamily(model string) provider.Protocol {
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	switch {
	case strings.HasPrefix(m, "claude"):
		return provider.Anthropic
	case strings.HasPrefix(m, "gpt-"), strings.Contains(m, "codex"), len(m) > 1 && m[0] == 'o' && m[1] >= '1' && m[1] <= '9':
		return provider.Chat
	case strings.HasPrefix(m, "gemini"):
		return provider.Gemini
	}
	return ""
}

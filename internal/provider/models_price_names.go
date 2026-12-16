package provider

import (
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// effortBase is the model an id is named at a reasoning effort of
// ("grok-4.7-low", Antigravity's gemini-4-argon-high and
// claude-opus-5-5-high, Cursor's gpt-5.3-codex-xhigh): the id without
// its effort, and whether it named one. Only the words an effort is
// spelled in: -max and -none are not read, as -max names models of their
// own at prices of their own (gpt-5.1-codex-max, qwen3.8-max). The model
// left must name a version (a digit in its last part), so a name whose
// size is a word (mistral-medium, vision-medium) is not taken for an
// effort of another. A fast one ("grok-4.7-low-fast") doesn't match: fast
// is a model of its own (cursor/models.go). No regexp, for the same
// reason as below: every model of every provider's list is priced on
// each Providers poll.
func effortBase(l string) (string, bool) {
	i := strings.LastIndexByte(l, '-')
	if i <= 0 {
		return "", false
	}
	base, effort := l[:i], l[i+1:]
	if (effort == "high" || effort == "low") && strings.HasSuffix(base, "-extra") {
		base = base[:len(base)-len("-extra")] // Antigravity's extra-high, extra-low
	} else {
		switch effort {
		case "minimal", "low", "medium", "high", "xhigh":
		default:
			return "", false
		}
	}
	last := base[strings.LastIndexByte(base, '/')+1:]
	if !strings.ContainsAny(last, "0123456789") {
		return "", false
	}
	return base, true
}

// grokWindow is a Grok id offered at a context window of its own
// ("grok-4.7@500k", the grok plugin's windowsOf): the same model, asked for
// at a longer window. A window no multiple of 1000 the id names without the
// k.
var grokWindow = lazyre.New(`^((?:.*/)?grok-[0-9][^/@]*)@[0-9]+k?$`)

// modelWindow is an id a plugin offers a model by at one context window
// of its own, the window in thousands or millions of tokens after an @:
// the Cursor plugin's claude-opus-5-5@300k, claude-opus-5-5@1m,
// gpt-5.5@272k (one entry per size Cursor's picker has), the grok
// plugin's grok-4.7@500k. It is the same model asked for at that window,
// at the same price per token; a long prompt's own rate is the price's
// tier (Price.At), read from the call's tokens, not from the window.
var modelWindow = lazyre.New(`^([^@]+)@[0-9]+[km]$`)

// pricedNames are the ids a model is priced by, in order: its own, then,
// for an id at a window (claude-opus-5-5@300k, grok-4.7@500k), the model
// it is that window of (modelWindow), so a Cursor account's sized ids are
// priced as their model and not left without a cost (RyuJeXu on X); for an
// id named at an effort, the model it is that effort of (effortBase) — the
// same model, at the same price (#224 for Grok's; Antigravity's
// gemini-4-argon-high, stockAAAAA on X). Codex Auto Review uses GPT-5.6 Luna
// according to OpenAI's rate card (2026-09-30):
// https://help.openai.com/en/articles/11481834-chatgpt-rate-card-business-enterpriseedu-credit-based-pricing
// This is a list-price estimate, not evidence of a response's served model.
// Other names without catalog prices stay unpriced here (grok-4.7-build,
// grok-4.7-mini, grok-4.7-fast); a Cursor account's fast ids are priced at
// Cursor's own fast rate (Provider.cursorFastPrice), and a Grok account's
// grok-4.7-build-fast at twice grok-4.7's (Provider.grokFastPrice).
// Antigravity's Orchestrator ids are priced as the Gemini model each one
// is (antigravityRoles).
func pricedNames(model string) []string { return pricedNamesTo(nil, model) }

// pricedNamesTo is pricedNames appended to dst.
func pricedNamesTo(dst []string, model string) []string {
	out := append(dst, model)
	if model == "codex-auto-review" {
		out = append(out, "gpt-5.6-luna")
	}
	l := strings.ToLower(strings.TrimSpace(model))
	// a regexp only for an id with an @: every model of every provider's
	// list is priced on each Providers poll
	if strings.Contains(l, "@") {
		if m := modelWindow.FindStringSubmatch(l); m != nil {
			out = append(out, m[1])
		}
	}
	// a Grok window the id names without a k (grok-4.7@131072): the
	// pattern names grok-, for the same reason
	if strings.Contains(l, "grok-") {
		if m := grokWindow.FindStringSubmatch(l); m != nil && !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	if base, ok := effortBase(l); ok {
		out = append(out, base)
	}
	if base, ok := geminiTrialBase(l); ok {
		out = append(out, base)
		if b, ok := effortBase(base); ok {
			out = append(out, b)
		}
	}
	if m, ok := antigravityRole(l); ok {
		out = append(out, m)
	}
	return out
}

// geminiTrialBase is the Gemini model the lower-cased id l is the trial
// access, or the tiered id, of: the id without its -trial or -tiered, at an
// effort after it too (gemini-4-argon-trial-high, gemini-4-hydrogen-tiered-high).
//
// -trial (ownsh1p on X: Usage showed gemini-4-argon-trial with tokens and
// no cost): Google's Antigravity models page
// (https://antigravity.google/docs/models/, read 2026-11-16) gives Gemini 4
// Argon to "paid Google AI Pro plans or on trial with eligible premium
// devices": the same model, reached on a trial, so its calls are estimated
// at the model's list price as a paid plan's are.
//
// -tiered (kekao on Discord: gemini-4-hydrogen-tiered-high showed no
// price): Antigravity's one id of a model that thinks at the level the
// request asks (collapseAntigravityModels), named "<model> (Tiered)", so
// it is priced as that model.
//
// Only a gemini- id: a -trial or -tiered of another vendor's (ZCode's
// glm-5.3-trial, grok-4.7-trial) is that vendor's own offer and keeps no
// price it doesn't list.
func geminiTrialBase(l string) (string, bool) {
	if !strings.Contains(l, "-tri") && !strings.Contains(l, "-tie") {
		return "", false // every model of every provider's list is priced on each poll
	}
	last := l[strings.LastIndexByte(l, '/')+1:]
	if !strings.HasPrefix(last, "gemini-") {
		return "", false
	}
	for _, word := range []string{"-trial", "-tiered"} {
		if base, ok := strings.CutSuffix(l, word); ok {
			return base, true
		}
		// at an effort after it, Antigravity's extra-high too
		if e, ok := effortBase(l); ok {
			if base, ok := strings.CutSuffix(e, word); ok {
				return base + l[len(e):], true
			}
		}
	}
	return "", false
}

// antigravityRoles are the ids Antigravity's Orchestrator mode records its
// calls under, by the Gemini model each one is. Antigravity's docs
// (https://antigravity.google/docs/models/, read 2026-11-15): "Orchestrator
// (Carbon) always plans with Gemini 4 Carbon, and Orchestrator (Argon)
// always plans with Gemini 4 Argon", and "the fast, lightweight Gemini 4
// Hydrogen does the implementation work". The ids are the app's own
// (guyng35955 on X: Usage showed gemini-pro-orchestrator-argon,
// gemini-pro-orchestrator-carbon and the worker gemini-flash-worker-agy
// with no cost). gemini-pro-orchestrator is Orchestrator (Carbon)'s id
// before Argon's came (MODEL_PLACEHOLDER_M667 in the Antigravity Context
// Window Monitor extension 1.17.1, beside M681 for -argon and the shared
// worker M669). The agy CLI names Orchestrator (Argon)
// gemini-pro-orchestrator-g1-pro (`agy models` on a Google AI Pro account,
// agy 1.5.9, in the agy-cli plugin's test/usage.mjs; mu33410 on X: agy's
// Orchestrator had no cost) and Orchestrator (Carbon)
// gemini-pro-orchestrator, as the app did before Argon. Orchestrator
// (Neon) plans with Gemini 4 Neon (the same docs page, read 2026-11-19);
// its id is gemini-pro-orchestrator-neon, beside -argon and -g1-pro in
// the agy 1.5.10 binary's strings (mu33410 on X: Neon had no cost in agy).
// Only these ids: no other name is read as one of them.
var antigravityRoles = map[string]string{
	"gemini-pro-orchestrator":        "gemini-4-carbon",
	"gemini-pro-orchestrator-carbon": "gemini-4-carbon",
	"gemini-pro-orchestrator-argon":  "gemini-4-argon",
	"gemini-pro-orchestrator-g1-pro": "gemini-4-argon",
	"gemini-pro-orchestrator-neon":   "gemini-4-neon",
	"gemini-flash-worker-agy":        "gemini-4-hydrogen",
}

// antigravityRole is the Gemini model the lower-cased id l is the
// Orchestrator mode role of (antigravityRoles), under a google/ or other
// route's prefix too, and at an effort (-high).
func antigravityRole(l string) (string, bool) {
	if !strings.Contains(l, "orchestrator") && !strings.Contains(l, "worker-agy") {
		return "", false // every model of every provider's list is priced on each poll
	}
	l = l[strings.LastIndexByte(l, '/')+1:]
	if m, ok := antigravityRoles[l]; ok {
		return m, true
	}
	if i := strings.LastIndexByte(l, '-'); i > 0 {
		switch l[i+1:] {
		case "minimal", "low", "medium", "high", "xhigh":
			base := strings.TrimSuffix(l[:i], "-extra")
			if m, ok := antigravityRoles[base]; ok {
				return m, true
			}
		}
	}
	return "", false
}

// mythosFable is the Fable of a Mythos id's version (claude-mythos-5.2 ->
// claude-fable-5.2), the price of a Mythos nothing prices
// (shangyuan0818 on X): Anthropic gives Mythos 5.1 Fable 5.1's per-token
// pricing and Mythos 5 Fable 5's, and models.dev's azure lists
// claude-mythos-5 at claude-fable-5's. It is the last place looked, so a
// price for the Mythos itself (a catalog's, what Anthropic told Claude
// Code, a plugin's) always comes first.
func mythosFable(model string) (string, bool) {
	l := strings.ToLower(strings.TrimSpace(model))
	i := strings.Index(l, "claude-mythos-")
	if i < 0 {
		return "", false
	}
	return l[:i] + "claude-fable-" + l[i+len("claude-mythos-"):], true
}

// PricedName is the catalog ID used for a list-price estimate. Prefer a
// directly listed model before falling back to a documented alias.
func PricedName(model string) string {
	n := pricedNames(model)
	for _, name := range n {
		if _, ok := makerListPrice(name); ok {
			return name
		}
	}
	for _, name := range n {
		if _, ok := claudeCodePrice(name); ok {
			return name
		}
	}
	if f, ok := mythosFable(model); ok {
		if _, ok := MakerPrice(f); ok {
			return PricedName(f)
		}
	}
	return n[len(n)-1]
}

// PricedNameFor is PricedName for a call to that provider: a Kimi Code
// membership's k3 is priced as the API's kimi-k3 (kimiCodeAPI).
func PricedNameFor(providerID, model string) string {
	p, ok := byIDOrWas(providerID)
	if !ok {
		p = Provider{ID: providerID}
	}
	if p.codexReviewFree(model) {
		return model // free, not priced as another model (codexReviewFree)
	}
	if ok && p.kimiCodeMember() {
		if id, ok := kimiCodeAPI[strings.ToLower(strings.TrimSpace(model))]; ok {
			return id
		}
	}
	return PricedName(model)
}

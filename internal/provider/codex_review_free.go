package provider

import "github.com/yetone/magpie/internal/provider/codex"

// codexReviewFree says whether a call on model through p costs nothing:
// p is the Codex subscription, which only ever holds ChatGPT sign-ins (an
// API key's auth.json is no account of it, codexAccount), and the call is
// one ChatGPTReviewFree. The plan is the one Codex is signed in to now; a
// Codex magpie can't read the plan of, or one signed out since the call,
// is taken as a paid plan, as the gateway's caps take it (capHeld). The
// ChatGPT API subscription (chatgpt-api) is not covered: OpenAI said it of
// Codex's own sign-in, not of its API.
func (p Provider) codexReviewFree(model string) bool {
	if p.ID != "codex" || p.Account != nil && p.Account.Agent != "codex" {
		return false
	}
	plan := ""
	if p.Account != nil {
		plan = p.Account.Plan
	}
	return codex.ChatGPTReviewFree(model, plan)
}

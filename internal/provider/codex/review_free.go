package codex

import "strings"

// CodexAutoReview is the reviewer model of OpenAI's that Codex asks its
// auto-review of an approval (the guardian) on.
const CodexAutoReview = "codex-auto-review"

// ChatGPTReviewFree says whether a call on model by a ChatGPT account on
// plan is free, counted in none of its usage windows and charged nothing:
// Codex's reviewer model, codex-auto-review, since OpenAI made Auto-review
// free for every user signed in through a ChatGPT account (2026-10-06,
// #1593, hywang1230; thsottiaux's "Day 2.1"), but not on a Free plan,
// where cybercaius on Discord measured it spending the allowance. A
// review run on another model (one that follows the session, or a stand-in
// magpie routes it to), or through an API key, is a call like any other.
func ChatGPTReviewFree(model, plan string) bool {
	return strings.EqualFold(strings.TrimSpace(model), CodexAutoReview) && !strings.EqualFold(strings.TrimSpace(plan), "free")
}

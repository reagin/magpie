package codex

import (
	"net/http"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/usage"
)

// IsMemoryKind: a call Codex makes to write or consolidate its memories,
// however it names one (usage.PurposeOf's memory_consolidation).
func IsMemoryKind(kind string) bool {
	return usage.PurposeOf(kind) == "kind:memory_consolidation"
}

// TurnKey is whose turns codexTurns holds: the agent recorded and the
// gateway key it came with, so a Codex on another computer (its own key,
// #742's Codex-BWG and Codex-R4S) is told apart from this one's.
func TurnKey(r *http.Request, who string) string {
	return who + "\x00" + access.Caller(r.Context()).KeyID
}

// IsReviewCall: Codex's auto-review of an approval (the guardian), which
// it asks for on codex-auto-review, the reviewer model of OpenAI's, when
// its list has that or names it as a model's auto_review_model_override.
func IsReviewCall(kind, asked string) bool {
	return kind == "guardian" || asked == "codex-auto-review"
}

// FreeOnChatGPT says whether a call on model by a ChatGPT account on plan
// is free (provider.ChatGPTReviewFree, which the Usage page's prices
// follow too).
func FreeOnChatGPT(model, plan string) bool { return codex.ChatGPTReviewFree(model, plan) }

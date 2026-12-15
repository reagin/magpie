package codex

import (
	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// SignInToken is Codex's ChatGPT sign-in as Codex keeps it, which
// tests set.
var SignInToken = provider.CodexSignInAsKept

// OwnModel: model is one of Codex's own, as the ChatGPT backend last
// listed it to Codex (models_cache.json, magpie's entries left out) or as
// the catalog has it for OpenAI.
func OwnModel(model string) bool {
	if _, ok := codexcat.CacheListings()[model]; ok {
		return true
	}
	for _, m := range catalog.Provider("openai") {
		if m.ID == model {
			return true
		}
	}
	return false
}

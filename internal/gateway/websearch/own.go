package websearch

import (
	"context"

	"github.com/yetone/magpie/internal/provider"
)

// KimiAgent is the User-Agent kimi-cli sends (constant.py,
// get_user_agent: KimiCLI/<version>).
const KimiAgent = "KimiCLI/1.52.0"

// OnKey holds the provider serving the conversation a search is
// made for.
type OnKey struct{}

// CallKey holds the id of the model's call a search answers, which
// kimi-cli sends as X-Msh-Tool-Call-Id.
type CallKey struct{}

// SearchingOn is ctx for the searches made for a model of p.
func SearchingOn(ctx context.Context, p provider.Provider) context.Context {
	return context.WithValue(ctx, OnKey{}, p)
}

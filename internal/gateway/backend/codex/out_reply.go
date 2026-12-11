package codex

import (
	"net/http"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// OutTypes are the ChatGPT backend's error types for an account
// that has nothing left for Codex.
var OutTypes = []string{"usage_limit_reached", "usage_not_included"}

// OutRefusal is whether b, a refusal of a turn on p, is the ChatGPT
// backend saying p's account has nothing left for Codex, answered on the
// Responses API it came on.
func OutRefusal(p provider.Provider, proto provider.Protocol, status int, b []byte) bool {
	if proto != provider.Responses || p.Account == nil || p.Account.Agent != "codex" || status != http.StatusTooManyRequests && status != http.StatusForbidden {
		return false
	}
	t := fastjson.TopGet(b, "error").Get("type").String()
	for _, o := range OutTypes {
		if t == o {
			return true
		}
	}
	return false
}

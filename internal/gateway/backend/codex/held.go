package codex

import (
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// Hold is a refusal given again without asking until it ends.
type Hold struct {
	Until  time.Time
	Status int
	Why    string // failRate, failQuota, failCredit or "overloaded"
	Body   []byte // as ChatGPT said it, for Codex to show as it would
	Ctype  string
	Codex  http.Header // its x-codex-* windows, which Codex reads beside it
}

// HoldKey is who a turn relayed to base on on goes to, for its hold;
// "" for one not held: Codex's API key, which OpenAI's platform limits
// by its own headers Codex reads, or a sign-in magpie can't name.
func HoldKey(base string, on *provider.Provider) string {
	if base != provider.CodexBase {
		return ""
	}
	if on != nil {
		if on.Account == nil || on.LimitRestOff {
			return ""
		}
		return strings.ToLower(on.Account.User)
	}
	who, ok := provider.CodexSignedIn()
	if !ok {
		return ""
	}
	return strings.ToLower(who)
}

// OverKey is the hold of who's model, held for an overload; "" for
// one not held.
func OverKey(who, model string) string {
	if who == "" || model == "" {
		return ""
	}
	return who + "/" + model
}

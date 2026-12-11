package copilot

import (
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// RefusedFor is how long a refused model stays left out: a plan
// changed (a Student account upgraded) is seen again within it.
const RefusedFor = 6 * time.Hour

var (
	RefusedMu sync.Mutex
	RefusedAt = map[string]map[string]time.Time{} // by GitHub token: model → when refused
)

// NotServed is how Copilot says the account may not call the model —
// not that it is asked on the wrong endpoint ("not accessible via the
// /chat/completions endpoint", unsupported_api_for_model), which the
// gateway takes to another of the model's endpoints.
var NotServed = lazyre.New(`(?i)"model_not_supported"|requested model is not supported`)

// SessionGone is Copilot saying the request's Copilot-Session-Token
// doesn't hold its model ("Requested model not available for session"),
// which it says once the session is read (copilotAPIHeaders).
var SessionGone = lazyre.New(`(?i)not available for session`)

// Refuses reports whether the account was refused model lately.
func Refuses(token, model string) bool {
	RefusedMu.Lock()
	defer RefusedMu.Unlock()
	at, ok := RefusedAt[token][model]
	return ok && time.Since(at) < RefusedFor
}

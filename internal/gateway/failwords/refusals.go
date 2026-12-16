package failwords

import (
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// Quota are how vendors say "out of quota" or "slow down" when their
// status code doesn't: some answer 400 or 403 with it. AStudio's spent
// points (failwords.PointsSpent) too.
var Quota = lazyre.New(`(?i)quota|insufficient|balance|credit|billing|` + PointsSpent + `|out of budget|budget (exceeded|exhausted)|exceeded|rate.?limit|usage.?limit|limit.?reached|(?:hit|reached) your .*limit|limit.{0,24}resets|too many requests|overloaded|余额|额度|欠费|限流|频率|频繁|速率|套餐|用量|上限`)

// QuotaSaid is whether an error's words, with no status to go by, say
// out of quota or slow down: Quota, unless they say the conversation
// is too long for the model, whose "context_length_exceeded" or "exceeds
// the maximum" holds Quota' "exceeded" (#1944).
func QuotaSaid(msg string) bool {
	return Quota.MatchString(msg) && !TooLong(http.StatusBadRequest, msg) && !strings.Contains(msg, claude.TUIErrLead)
}

// Unserved are how a vendor says the model isn't one it serves this
// key, or this way — words another provider, or key, may not answer with.
// provider.ModelUnserved owns them: a plugin's 401 that says them doesn't
// mark the account's sign-in either.
var Unserved = provider.ModelUnserved

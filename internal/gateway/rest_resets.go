package gateway

import (
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
)

// clineModelLimited says c, a provider whose requests reach Cline's API,
// was refused for one free model's own daily limit
// (failwords.ClineFreeLimit).
func clineModelLimited(c candidate, body []byte) bool {
	return c.p.ClinePinnable() && failwords.ClineFreeLimit.Match(failwords.Of(body))
}

// clineBackIn is how long Cline's free-model refusal says until the model
// is back (failwords.TryAgainIn), held to longestWritten. Zero for
// another refusal, or one that doesn't say.
func clineBackIn(c candidate, body []byte) time.Duration {
	if !clineModelLimited(c, body) {
		return 0
	}
	return failwords.SpanWritten(failwords.TryAgainIn.FindSubmatch(failwords.Of(body)))
}

package agy

import (
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// StepLongest is how long after an agy step began its gateway call may
// have ended, as usage's matcher pairs them (agyStepLongest there): a
// transcript's created_at is when the step began, to the second.
const StepLongest = 30 * time.Minute

// CallStep says a transcript's step is a call, as readAgyCalls reads
// one (agyCall): a model's, with its counts.
func CallStep(l Line) bool {
	if l.Source != "MODEL" || l.Input == nil || l.Output == nil {
		return false
	}
	return *l.Input != 0 || *l.Output != 0 || l.CacheRead != nil && *l.CacheRead != 0
}

// TokensMatch says a step's counts are a gateway record's, as usage's
// matchTokens and localMatchTokens pair them.
func TokensMatch(local, gateway store.Tokens) bool {
	if local.Output != gateway.Output || local.CacheRead != gateway.CacheRead {
		return false
	}
	in, want := local.Input+local.CacheWrite, gateway.Input+gateway.CacheWrite
	return in == want || local.CacheRead > 0 && local.Input >= local.CacheRead && in-local.CacheRead == want
}

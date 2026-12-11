package codex

import (
	"sync"
	"time"
)

// WeekCreditsTimeout bounds the reading and the spend a fall starts.
var WeekCreditsTimeout = 30 * time.Second

var WeekCredits = struct {
	sync.Mutex
	M map[string]WeekCreditsSeen // by account, lowercased
}{M: map[string]WeekCreditsSeen{}}

type WeekCreditsSeen struct {
	Week     time.Time // when the used-up week ends
	Left     float64   // the credits the last reading in it said
	Spending bool      // a spend it started still runs
}

// SameWeek says whether two readings' ends of the used-up week are of one
// week: a few seconds apart as the backend rounds them, not days.
func SameWeek(a, b time.Time) bool {
	d := a.Sub(b)
	return d > -time.Hour && d < time.Hour
}

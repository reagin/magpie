package copilot

import (
	"sync"
	"time"
)

// SavedListAge is how old another account's list is before it is
// asked for again, and SavedAtOnce how many such lists one fetch of
// the first account's asks. An account with no list yet is asked at once.
// A plan's models change seldom, and N /models calls from one address for
// accounts no editor uses is a pattern GitHub's own clients never make.
const (
	SavedListAge = 24 * time.Hour
	SavedAtOnce  = 1
	SavedRetry   = time.Hour
)

// SavedAsked is when each other account's list was last asked for
// and not saved, so one that keeps failing waits SavedRetry; an ask
// in flight is held here too, so two fetches don't both make it.
var SavedAsked = struct {
	sync.Mutex
	M map[string]time.Time
}{M: map[string]time.Time{}}

// SavedNow is copilotFetchSaved's clock; a var so tests can move it.
var SavedNow = time.Now

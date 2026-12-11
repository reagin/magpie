package codex

import (
	"sync"
	"sync/atomic"
	"time"
)

// LiveChecks counts the running loops that keep Codex on an account
// with room (KeepOnAnAccountWithRoom) past their first reading: while one
// does, a reply that says Codex's account is out has it read again at
// once (CodexMayBeUsedUp). A test's gateway, gone within the minute
// before that first reading, never turns it on, so tests never ask the
// vendor.
var LiveChecks atomic.Int32

// RecheckEvery is the least time between two such readings.
var RecheckEvery = 20 * time.Second

var Recheck struct {
	sync.Mutex
	At time.Time
}

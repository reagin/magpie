package sessions

import (
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// The records a listing and the calls are made of live in store, with
// the parses they are read into; this package's callers know them by
// these names.
type (
	Tokens        = store.Tokens
	ModelEffort   = store.ModelEffort
	CodexIdentity = store.CodexIdentity
	Session       = store.Session
	Call          = store.Call
	Part          = store.Part
	TraceSpan     = store.TraceSpan
)

// Local is the zone the sessions date their days in.
func Local() *time.Location { return store.Local() }

// CachePath is store.CachePath, kept here for usage's files that keep their
// shards beside it, some of them among usage's rowSource.
func CachePath() string { return store.CachePath() }

// GeminiDeployment is agy.GeminiDeployment, kept here for usage's
// served.go: that file is one of those the call cache is keyed by
// (usage's rowSource), so a change to it reads every user's call shards
// again on upgrade.
func GeminiDeployment(m string) (string, bool) { return agy.GeminiDeployment(m) }

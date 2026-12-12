package sessions

import (
	"time"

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

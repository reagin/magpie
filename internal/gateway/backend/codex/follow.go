package codex

import "time"

// LeadsCap bounds how many conversations codexLeads keeps.
const LeadsCap = 512

type Lead struct {
	Model string
	At    time.Time
}

// SideFresh is how recent the key's last turn must be for a side
// call tied to no conversation magpie has seen to take its model at once;
// SideWait bounds how long such a call waits for the turn it was
// started beside.
var (
	SideFresh = 3 * time.Second
	SideWait  = 5 * time.Second
)

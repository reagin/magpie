package store

import "time"

// KimiCarry is what a read of a Kimi Code wire file carries on with:
// where it read to, what of state.json its records were counted under,
// and the time before which a fork's records are its source's.
type KimiCarry struct {
	Tail    *Tail     `json:"tail,omitempty"`
	Created time.Time `json:"created,omitzero"`
	Forked  bool      `json:"forked,omitempty"`
	Since   time.Time `json:"since,omitzero"`
}

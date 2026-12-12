package store

import "time"

// ClineCarry is what a read of a session's messages.json keeps, to know
// whether it can stand for the next: the file as it was read, and what of
// the manifest its counts were made under. Prompt is the first prompt in
// it that names the session, for when the manifest's doesn't.
type ClineCarry struct {
	Size   int64     `json:"size"`
	Mod    int64     `json:"mod"`
	Since  time.Time `json:"since,omitzero"`
	Start  time.Time `json:"start,omitzero"`
	Prompt string    `json:"prompt,omitempty"`
}

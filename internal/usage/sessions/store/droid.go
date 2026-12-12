package store

// DroidCarry is what a read of a Droid transcript carries on with: where
// it read to, whether it has passed the session_start line and a fork's
// copied lines, and what its settings' total was counted as, to be taken
// back when the total moves on.
type DroidCarry struct {
	Tail    *Tail  `json:"tail,omitempty"`
	Started bool   `json:"started,omitempty"`
	Upto    string `json:"upto,omitempty"`
	Copied  bool   `json:"copied,omitempty"`
	// the settings' total, as counted
	Date   string `json:"date,omitempty"`
	Model  string `json:"model,omitempty"`
	Tokens Tokens `json:"tokens,omitzero"`
}

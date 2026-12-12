package store

// DshHead is a session file's first line.
type DshHead struct {
	Type            string `json:"type"`
	Version         int    `json:"version"`
	ID              string `json:"id"`
	Cwd             string `json:"cwd"`
	CreatedAt       int64  `json:"createdAt"`
	ParentSession   string `json:"parentSession"`
	DelegationDepth int    `json:"delegationDepth"`
	SeedLength      int64  `json:"seedLength"`
	IsSeeded        bool   `json:"isSeeded"`
}

// DshCarry is what a read of a dsh session file carries on with: where it
// read to and the header it read first.
type DshCarry struct {
	Tail *Tail   `json:"tail,omitempty"`
	Head DshHead `json:"head"`
}

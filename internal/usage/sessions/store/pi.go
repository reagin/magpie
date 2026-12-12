package store

import "time"

// PiGateways is which of a models.json's providers, and of its models
// that have a base URL of their own (by provider and model), are at the
// gateway's address.
type PiGateways struct{ Providers, Models map[string]bool }

// PiCarry is what a Pi or omp session file's lines have said so far that a
// later line's call is read with: the header's cwd and, for a fork, when it
// began (what was written before is its parent's), and the provider and
// model in use. Pi and omp only append to the file, a line an entry, so a
// file that grew is read on from where the last read left off with it
// (lineCallReaders).
type PiCarry struct {
	Header          bool
	Cwd             string
	Since           time.Time
	Provider, Model string
	// StepTimes: a Step Code file read since its calls take their time
	// from step.usage_provenance (stepcodeTimed)
	StepTimes bool
	// gateway: the base URLs one read of the file takes from models.json
	// (piGatewayCall). Not kept on disk, and a clone starts without it.
	Gateway *PiGateways
}

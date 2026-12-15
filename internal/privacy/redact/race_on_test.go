//go:build race

package redact

// raceOn: the tests run under the race detector, which allocates beside
// the code it watches, so allocation bounds are not held.
const raceOn = true

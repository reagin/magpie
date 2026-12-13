package api

import "testing"

// Every route registers once: two of one pattern panic at start, which
// only building the whole API shows.
func TestHandlerRegistersEachRouteOnce(t *testing.T) {
	prev := served.Load()
	t.Cleanup(func() { served.Store(prev) })
	Handler(nil)
}

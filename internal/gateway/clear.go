package gateway

import (
	"errors"

	"github.com/yetone/magpie/internal/usage"
	"github.com/yetone/magpie/internal/usage/budget"
	sessionsgateway "github.com/yetone/magpie/internal/usage/sessions/gateway"
)

// ClearRequests forgets every request magpie has recorded, for the Usage
// page's Clear all: the calls the usage pages count (usage.ClearAll) and
// the spending a key's limit counts (budget), the routing history and the
// groups' weeks kept beside it, the requests s's trace keeps that are done
// and its totals, the conversations recorded and the requests archived on
// this computer. A request still going stays in the trace and is kept once
// it is done. Who answered each conversation stays: a Codex conversation
// still goes to the account that can read it. s is nil when no gateway is
// served here.
func ClearRequests(s *Server) error {
	errs := []error{usage.ClearAll()}
	budget.Forget()
	errs = append(errs, clearHistory())
	for _, w := range []interface{ clear() error }{deciding, moves, corrections} {
		errs = append(errs, w.clear())
	}
	if s != nil {
		s.trace.clear()
	}
	errs = append(errs, sessionsgateway.ClearConversations(), LocalArchive().Clear())
	return errors.Join(errs...)
}

// clearHistory removes the routing history's days and what was read of
// them, under its lock.
func clearHistory() error {
	history.Lock()
	defer history.Unlock()
	history.counts = nil
	history.talliedDay, history.talliedOff, history.tallies = "", nil, nil
	return history.ClearLocked()
}

// clear drops the done routes, the bodies kept for their prompts' text,
// the route events and the totals, and wakes the pages waiting: each is
// told the routes left (TraceState.IDs) and drops the others.
func (t *trace) clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	live := map[int64]bool{}
	routes := t.routes[:0:0]
	for _, r := range t.routes {
		if !r.Done {
			routes = append(routes, r)
			live[r.ID] = true
		}
	}
	t.routes = routes
	bodies := t.bodies[:0:0]
	for _, b := range t.bodies {
		if live[b.id] {
			bodies = append(bodies, b)
		}
	}
	t.bodies = bodies
	t.activity = routeActivityLog{}
	t.totals = Totals{}
	t.changed()
}

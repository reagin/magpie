package gateway

import (
	"slices"
	"time"

	"github.com/yetone/magpie/internal/usage"
)

// fillUsage puts each route's tokens and cost back from the usage log, the
// one place they are kept: saveRoute writes none, and a request's tries
// are rows of the log by its id (Record.RouteID). The rows the ledger
// counts go in Usage in the order the live route has them (routeUsage):
// an advisor's calls before the try they were made in, the try after,
// which the prompt's cache is read from (promptCounted, cacheOf). Its
// last try's tokens are the route's. A route kept before, with its own,
// keeps them.
func fillUsage(routes []Route) {
	at := map[int64][]int{}
	var since time.Time
	for i := range routes {
		r := &routes[i]
		if len(r.Usage) > 0 || r.Tokens > 0 {
			continue
		}
		at[r.ID] = append(at[r.ID], i)
		if since.IsZero() || r.Time.Before(since) {
			since = r.Time
		}
	}
	if len(at) == 0 {
		return
	}
	ids := make(map[int64]bool, len(at))
	for id := range at {
		ids[id] = true
	}
	own := map[int64]int{} // where in Usage each route's latest try of its own is
	// a try's row is timed from the request's start, before its route
	// began when it was held first
	usage.VisitRoutes(since.Add(-time.Hour), ids, func(rec usage.Record) {
		r := &routes[at[rec.RouteID][0]]
		advisor := rec.Kind == usage.KindAdvisor
		if !advisor {
			r.Tokens, r.Output, r.Reasoning = rec.Input+rec.Output, rec.Output, rec.Reasoning
		}
		if !rec.Billable() {
			return
		}
		u := RouteUsage{Provider: rec.Provider, ProviderKeyID: rec.ProviderKeyID, Model: rec.Model, Input: rec.Input, Output: rec.Output,
			CacheRead: rec.CacheRead, CacheWrite: rec.CacheWrite, CacheWrite1h: rec.CacheWrite1h, Operation: rec.Operation,
			Reasoning: rec.Reasoning, CacheUnknown: rec.CacheUnknown, Credits: rec.Credits, OwnCost: rec.OwnCost,
			Endpoint: rec.Endpoint, Tier: rec.TierSent, TierServed: rec.TierServed}
		if k, ok := own[rec.RouteID]; advisor && ok {
			// written after its try (appendAdvised), counted before it
			r.Usage = slices.Insert(r.Usage, k, u)
			own[rec.RouteID] = k + 1
			return
		}
		r.Usage = append(r.Usage, u)
		if !advisor {
			own[rec.RouteID] = len(r.Usage) - 1
		}
	})
	// a route read twice (its line written again past midnight) has the
	// first's
	for _, is := range at {
		for _, i := range is[1:] {
			first := routes[is[0]]
			routes[i].Usage, routes[i].Tokens, routes[i].Output, routes[i].Reasoning = first.Usage, first.Tokens, first.Output, first.Reasoning
		}
	}
}

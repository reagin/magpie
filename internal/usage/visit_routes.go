package usage

import "time"

// VisitRoutes calls fn with each record from since on whose RouteID is one
// of ids, in the order they were written. The gateway's routing history
// keeps no tokens or cost of a request: it reads them from here, the one
// place they are kept (gateway.fillUsage). A row of another route is
// passed over by its id, never made a Record. The probes' rows are read
// too: a request an MCP tool or a search made is routed as any other.
func VisitRoutes(since time.Time, ids map[int64]bool, fn func(Record)) {
	if len(ids) == 0 {
		return
	}
	s := readLogSnapshot()
	visitRouteBlocks(s.blocks, since, ids, fn)
	visitRouteBlocks(s.probes, since, ids, fn)
}

func visitRouteBlocks(blocks []*rowChunk, since time.Time, ids map[int64]bool, fn func(Record)) {
	rows := chunkRows{}
	defer rows.release()
	for _, packed := range blocks {
		if !since.IsZero() && packed.Latest.Before(since) {
			continue
		}
		c := rows.of(packed)
		for i := range c.Rows {
			if p := &c.Rows[i]; ids[p.RouteID] && !p.Time().Before(since) {
				fn(c.row(i).Record)
			}
		}
	}
}

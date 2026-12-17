package usage

import (
	"strconv"
	"strings"
	"sync/atomic"
)

// lastRoutes is the route list a filter last kept (Filter.Routes), read
// into a set once: a page's query reads it for every row.
var lastRoutes atomic.Pointer[routeList]

type routeList struct {
	s   string
	ids map[int64]bool
}

// routesOf is the set of route ids s lists, comma separated; nil for none.
func routesOf(s string) map[int64]bool {
	if s == "" {
		return nil
	}
	if l := lastRoutes.Load(); l != nil && l.s == s {
		return l.ids
	}
	ids := map[int64]bool{}
	for f := range strings.SplitSeq(s, ",") {
		if id, err := strconv.ParseInt(f, 10, 64); err == nil && id > 0 {
			ids[id] = true
		}
	}
	lastRoutes.Store(&routeList{s: s, ids: ids})
	return ids
}

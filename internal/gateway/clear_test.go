package gateway

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/magpie/internal/gateway/daylog"
)

// The Usage page's Clear all forgets the routing history, the groups'
// weeks and the trace's done requests with its totals: a request still
// going stays, and a route kept after the clear starts the history again.
func TestClearRequestsForgetsTheRouting(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := historyNoon(t)
	day := now.Format(daylog.Form)
	saveRoute(Route{ID: 1, Time: now, Model: "a", Done: true})
	if _, rs, _ := History(day); len(rs) != 1 {
		t.Fatalf("kept %d routes", len(rs))
	}
	deciding.add("g", decidingSample{At: now.Unix(), Ms: 40}, now)
	t.Cleanup(deciding.forget)
	s := &Server{}
	s.trace.routes = []*Route{{ID: 1, Done: true}, {ID: 2}}
	s.trace.totals = Totals{Requests: 1, Errors: 1}

	if err := ClearRequests(s); err != nil {
		t.Fatal(err)
	}
	if days, rs, _ := History(day); len(days) != 0 || len(rs) != 0 {
		t.Fatalf("days %+v routes %+v", days, rs)
	}
	if w := deciding.week("g", now); len(w) != 0 {
		t.Fatalf("the group's week: %+v", w)
	}
	if _, err := os.Stat(filepath.Join(HistoryDir(), decidingFile)); !os.IsNotExist(err) {
		t.Fatalf("the week's file is still there: %v", err)
	}
	if len(s.trace.routes) != 1 || s.trace.routes[0].ID != 2 || s.trace.totals != (Totals{}) {
		t.Fatalf("trace %+v totals %+v", s.trace.routes, s.trace.totals)
	}

	saveRoute(Route{ID: 3, Time: now, Model: "b", Done: true})
	if days, rs, _ := History(day); len(days) != 1 || days[0].Requests != 1 || len(rs) != 1 || rs[0].Model != "b" {
		t.Fatalf("after: days %+v routes %+v", days, rs)
	}
}

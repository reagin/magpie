package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/daylog"
)

// A day that outgrows a file goes on in a numbered one, and is read whole.
func TestDayGoesOnInANumberedFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := history.FileBytes
	history.FileBytes = 2000
	defer func() { history.FileBytes = old }()
	now := time.Now()
	for i := 1; i <= 30; i++ {
		saveRoute(Route{ID: int64(i), Time: now, Model: strings.Repeat("m", 300), Done: true})
	}
	day := now.Local().Format(daylog.Form)
	if _, err := os.Stat(filepath.Join(HistoryDir(), day+".1.jsonl")); err != nil {
		t.Fatalf("no numbered file: %v", err)
	}
	if fi, _ := os.Stat(filepath.Join(HistoryDir(), day+".jsonl")); fi.Size() > 2000+400 {
		t.Fatalf("first file is %d bytes", fi.Size())
	}
	_, routes, _ := History(day)
	if len(routes) != 30 {
		t.Fatalf("%d routes read", len(routes))
	}
	if r, ok := HistoryRoute(17, now); !ok || r.ID != 17 {
		t.Fatalf("route 17 in a numbered file: %+v %v", r, ok)
	}
}

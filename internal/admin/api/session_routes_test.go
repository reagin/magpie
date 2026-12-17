package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway"
)

// The Requests page's session filter keeps a conversation's requests that
// named no session by their routes: those the gateway found it in, as the
// Context tab puts them under it, today's and the history's days' alike.
// The requests that named it are the ledger's to find, so none of theirs
// is listed, nor any of another conversation.
func TestSessionRoutesOfAConversation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	keptMux(t) // no gateway served: the history alone
	ctxKept.Lock()
	ctxKept.days, ctxKept.key = map[string]ctxDay{}, ""
	ctxKept.Unlock()

	dir := gateway.HistoryDir()
	os.MkdirAll(dir, 0o700)
	files := map[string]*bytes.Buffer{}
	add := func(id int64, back int, session, conv string) {
		r := ctxRoute(id, "curl", session, 1000, 100, 200000, 0)
		d := time.Now().AddDate(0, 0, -back)
		r.Time = time.Date(d.Year(), d.Month(), d.Day(), 9, 0, int(id), 0, time.Local)
		r.Conv = conv
		day := r.Time.Format("2006-01-02")
		if files[day] == nil {
			files[day] = &bytes.Buffer{}
		}
		j, _ := json.Marshal(r)
		files[day].Write(append(j, '\n'))
	}
	add(11, 2, "", "magpie-a")
	add(12, 2, "named", "")
	add(13, 0, "", "magpie-b")
	add(14, 0, "", "magpie-a")
	for day, b := range files {
		os.WriteFile(filepath.Join(dir, day+".jsonl"), b.Bytes(), 0o600)
	}
	req := httptest.NewRequest("GET", "/", nil)
	if got := sessionRoutes(req, "magpie-a"); got != "11,14" {
		t.Errorf("magpie-a: %q, want 11,14", got)
	}
	if got := sessionRoutes(req, "named"); got != "" {
		t.Errorf("a named session's routes: %q, want none", got)
	}
	if got := sessionRoutes(req, "nobody"); got != "" {
		t.Errorf("a session never seen: %q", got)
	}
}

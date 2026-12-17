package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// The Usage page's arrangement saves only what it sends, and a card is
// shown inside another's one level deep.
func TestUsageArrange(t *testing.T) {
	sandboxHome(t)
	mux := http.NewServeMux()
	quotaSettingRoutes(mux)
	post := func(body string) int {
		t.Helper()
		r := httptest.NewRecorder()
		mux.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/usage/arrange", strings.NewReader(body)))
		return r.Code
	}
	for _, body := range []string{
		`{"order":["claude","codex"]}`,
		`{"cardsHidden":["codex|a@b.c|plan"],"windowsHidden":["codex|7 days"]}`,
		`{"bound":{"from":"kimi","to":"codex"}}`,
	} {
		if code := post(body); code != http.StatusOK {
			t.Fatalf("arrange %s: %d", body, code)
		}
	}
	s := settings.Load()
	if !slices.Equal(s.UsageOrder, []string{"claude", "codex"}) || !slices.Equal(s.UsageCardsHidden, []string{"codex|a@b.c|plan"}) || !slices.Equal(s.UsageWindowsHidden, []string{"codex|7 days"}) || s.UsageBound["kimi"] != "codex" {
		t.Fatalf("arranged: order %v, cards %v, rows %v, bound %v", s.UsageOrder, s.UsageCardsHidden, s.UsageWindowsHidden, s.UsageBound)
	}
	// into one shown inside another, or a card into itself: refused
	for _, body := range []string{`{"bound":{"from":"zai","to":"kimi"}}`, `{"bound":{"from":"codex","to":"codex"}}`, `{"bound":{"from":"codex","to":"claude"}}`} {
		if code := post(body); code == http.StatusOK {
			t.Errorf("arrange %s: saved, want refused", body)
		}
	}
	if code := post(`{"bound":{"from":"kimi","to":""}}`); code != http.StatusOK {
		t.Fatalf("unbind: %d", code)
	}
	if s := settings.Load(); len(s.UsageBound) != 0 || len(s.UsageOrder) != 2 {
		t.Fatalf("after unbind: bound %v, order %v", s.UsageBound, s.UsageOrder)
	}
}

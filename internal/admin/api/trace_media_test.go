package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway"
)

func TestRoutingHistoryPricesMeasuredMediaWithoutTokens(t *testing.T) {
	sandboxHome(t)
	day := time.Now().In(gateway.HistoryZone()).Format("2006-01-02")
	dir := gateway.HistoryDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const history = `{"id":1,"model":"voice/tts","done":true,"usage":[{"provider":"voice","model":"tts","in":0,"out":0,"cost":0.04}]}
{"id":2,"model":"voice/tts","done":true,"usage":[{"provider":"voice","model":"tts","in":0,"out":0,"cost":0}]}
{"id":3,"model":"voice/tts","done":true}
`
	if err := os.WriteFile(filepath.Join(dir, day+".jsonl"), []byte(history), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	traceRoutes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/gateway/history?day="+day, nil))
	var page struct{ Routes []routeJSON }
	if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil || len(page.Routes) != 3 {
		t.Fatalf("history: %d %s (%v)", w.Code, w.Body, err)
	}
	for i, want := range []float64{0.04, 0, 0} {
		route := page.Routes[i]
		if route.Cost != want || route.Priced != (i < 2) || route.Unpriced != 0 {
			t.Errorf("route %d: cost %g, priced %v, unpriced %d", route.ID, route.Cost, route.Priced, route.Unpriced)
		}
	}
}

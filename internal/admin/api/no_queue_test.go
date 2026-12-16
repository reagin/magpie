package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/platform/testenv"
	"github.com/yetone/magpie/internal/settings"
)

func TestGatewayKeyNoQueueRoundTrip(t *testing.T) {
	t.Setenv(testenv.Marker, sandboxHome(t))
	mux := http.NewServeMux()
	callerKeyRoutes(mux)
	type keyPolicy struct {
		ID             string
		MaxConcurrency int
		NoQueue        bool
	}
	read := func(method, path, body string) []keyPolicy {
		t.Helper()
		var out struct{ Keys []keyPolicy }
		queueRequest(t, mux, method, path, body, &out)
		return out.Keys
	}
	const keys = "/api/caller-keys"
	rows := read(http.MethodPost, keys+"/add-key", `{"name":"Team","maxConcurrency":1,"noQueue":true}`)
	if len(rows) != 1 || rows[0].ID == "" || rows[0].MaxConcurrency != 1 || !rows[0].NoQueue {
		t.Fatalf("created key: %+v, want limit 1 and noQueue", rows)
	}
	id := rows[0].ID
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`"maxConcurrency":2`, true},
		{`"maxConcurrency":2,"noQueue":false`, false},
	} {
		saved := read(http.MethodPost, keys+"/concurrency-key", `{"key":"`+id+`",`+tc.body+`}`)
		for _, rows := range [][]keyPolicy{saved, read(http.MethodGet, keys, "")} {
			if len(rows) != 1 || rows[0].ID != id || rows[0].MaxConcurrency != 2 || rows[0].NoQueue != tc.want {
				t.Fatalf("key after %s: %+v, want limit 2 and noQueue=%v", tc.body, rows, tc.want)
			}
		}
	}
}

func TestProviderNoQueueRoundTrip(t *testing.T) {
	t.Setenv(testenv.Marker, sandboxHome(t))
	st := settings.Load()
	st.NoAccountDiscovery = true
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	providerRoutes(mux)
	type providerPolicy struct {
		ID         string
		QueueLimit int
		QueueWait  int
		NoQueue    bool
	}
	type providerRows struct{ Providers []providerPolicy }
	const input = `{"id":"test-relay","name":"Relay","chat":"http://127.0.0.1:1/v1","key":"test-key","models":["m"],"noBalanceProbe":true`
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`,"new":true,"maxConcurrency":1,"queueLimit":4,"queueWait":30,"noQueue":true}`, true},
		{`}`, true},
		{`,"noQueue":false}`, false},
	} {
		var saved, read providerRows
		queueRequest(t, mux, http.MethodPost, "/api/provider/save", input+tc.body, &saved)
		queueRequest(t, mux, http.MethodGet, "/api/providers", "", &read)
		for _, response := range []providerRows{saved, read} {
			i := slices.IndexFunc(response.Providers, func(p providerPolicy) bool { return p.ID == "test-relay" })
			if i < 0 {
				t.Fatal("response omitted the saved provider")
			}
			if p := response.Providers[i]; p.QueueLimit != 4 || p.QueueWait != 30 || p.NoQueue != tc.want {
				t.Errorf("provider after %s: %+v, want queueLimit=4, queueWait=30, noQueue=%v", tc.body, p, tc.want)
			}
		}
	}
}

func queueRequest(t *testing.T, h http.Handler, method, path, body string, out any) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s returned status %d", method, path, w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
}

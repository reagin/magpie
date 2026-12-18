package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// The gateway's info says its router has a server of the Library's to
// give ("mcp_hub") while the hub is on with one, for another magpie that
// has this one as a provider to give it a server.
func TestInfoSaysMCPHub(t *testing.T) {
	fresh(t)
	f := &fakeHub{on: true, servers: map[string][]mcpserver.HubServer{"": nil}}
	withHub(t, f)
	h := lanGuard(serverOf(t).Handler())
	says := func() bool {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1", nil)
		r.RemoteAddr, r.Host = here, "127.0.0.1:3425"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var info struct {
			Name   string `json:"name"`
			MCPHub bool   `json:"mcp_hub"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || info.Name != "magpie" {
			t.Fatalf("info %d: %s", w.Code, w.Body.String())
		}
		return info.MCPHub
	}
	if says() {
		t.Error("mcp_hub with no server behind it")
	}
	f.mu.Lock()
	f.servers[""] = append(f.servers[""], mcpserver.HubServer{Name: "fs"})
	f.mu.Unlock()
	if !says() {
		t.Error("no mcp_hub with fs behind the hub")
	}
	f.mu.Lock()
	f.on = false
	f.mu.Unlock()
	if says() {
		t.Error("mcp_hub with the hub off")
	}
}

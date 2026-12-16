package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
)

// Every route Handler registers is either a client route `magpie web`'s
// port hands to the gateway (ClientPath), or one named here that stays on
// the gateway's port alone: its info page at /, the /api/* routes (the
// page's own namespace there), the Claude helper's callbacks under
// /_magpie/, and the artifacts' assets under /_blob/ and each page's
// _api, which are this computer's alone (artifactBlob, the runtime)
// while the page's port is the one put behind a proxy. An artifact's page
// itself is handed over: another computer reads it there as a shared
// copy (artifactPageAsked). A route added to Handler and to neither fails
// this, so the one-port page doesn't miss it, or take it, by accident.
func TestClientPathCoversHandler(t *testing.T) {
	// the patterns as routes() registers them, not as its source reads
	n := 0
	for _, pat := range serverOf(t).routes().patterns {
		if i := strings.IndexByte(pat, ' '); i >= 0 {
			pat = pat[i+1:]
		}
		p := strings.NewReplacer("{$}", "", "{id...}", "x", "{call...}", "x", "{id}", "x", "{token}", "x", "{name}", "x", "{agent}", "x", "{ref}", "x", "{path...}", "x").Replace(pat)
		n++
		stays := p == "/" || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/_magpie/")
		if ClientPath(p) == stays {
			t.Errorf("%s (%s): ClientPath %v", pat, p, ClientPath(p))
		}
	}
	if n < 60 {
		t.Fatalf("found %d routes in Handler", n)
	}
}

// A path that isn't clean stays behind the page's key: the gateway's mux
// would redirect it elsewhere, and "/v1/../api/state" is the page's API.
func TestClientPathOnlyClean(t *testing.T) {
	for _, p := range []string{"", "/", "/api/state", "/api/v1/models", "/v1/../api/state", "/v1//models", "/v1/./models", "/v1x", "/v1betax/models", "/boot.js", "/_magpie/sign-in", "/mcpx", "/v1/models/../../api/settings", "/a/x/_api/db", "/a/x/_api/live", "/ax", "/_blob/x"} {
		if ClientPath(p) {
			t.Errorf("%q is a client path", p)
		}
	}
	for _, p := range []string{"/v1", "/v1/", "/v1/models", "/v1/chat/completions", "/v1beta/models/gemini:generateContent", "/mcp/magpie/tools", "/backend-api/codex/responses", "/messages"} {
		if !ClientPath(p) {
			t.Errorf("%q is not a client path", p)
		}
	}
}

// A request the page's port marked (FromPagePort, or the header toGateway
// passes on) is never local, and lanGuard takes the header off before any
// handler, so nothing passes it on upstream. One without the mark, from
// loopback, is an agent here as before.
func TestPagePortMarkIsNeverLocal(t *testing.T) {
	fresh(t)
	t.Setenv("MAGPIE_TRUST_PROXY", "1")
	var sawLocal, reached, sawHeader bool
	h := lanGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawLocal, reached, sawHeader = local(r), true, r.Header.Get(PagePortHeader) != ""
	}))
	r := httptest.NewRequest("GET", "/v1/models", nil)
	r.RemoteAddr = "127.0.0.1:50001"
	h.ServeHTTP(httptest.NewRecorder(), r)
	if !sawLocal {
		t.Fatal("an agent here, unmarked: not local")
	}
	if local(FromPagePort(r)) {
		t.Fatal("marked by the page's port: local")
	}
	for _, m := range []*http.Request{FromPagePort(r), takePagePort(FromPagePort(r))} {
		if !viaPagePort(m) {
			t.Fatal("the mark was lost")
		}
	}
	if takePagePort(FromPagePort(r)).Header.Get(PagePortHeader) != "" {
		t.Fatal("takePagePort left the header on")
	}
	reached = false
	w := httptest.NewRecorder()
	h.ServeHTTP(w, FromPagePort(r))
	if w.Code != http.StatusForbidden || reached {
		t.Fatalf("marked, not shared: %d, handler reached %v", w.Code, reached)
	}
	// shared, with a key: answered, the mark kept in the context alone
	t.Setenv("MAGPIE_ADDR", "0.0.0.0:3499")
	secret, err := access.Update("add-key", access.Change{Name: "Laptop"})
	if err != nil {
		t.Fatal(err)
	}
	k := FromPagePort(r)
	k.Header.Set("Authorization", "Bearer "+secret)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, k)
	if !reached || sawLocal || sawHeader {
		t.Fatalf("marked, with a key: %d, handler reached %v, saw local %v, the header %v", w.Code, reached, sawLocal, sawHeader)
	}
}

// A mounted page answers its prefix on the gateway's port with its own
// sign-in, no gateway key asked; the allow list still holds it, and every
// other path is the gateway's, behind its keys.
func TestMountedPage(t *testing.T) {
	fresh(t)
	t.Setenv("MAGPIE_ADDR", "0.0.0.0:3425")
	s := serverOf(t)
	s.Mount("/admin/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	h := s.Front()
	get := func(path, from string) int {
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = from
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := get("/admin/", "203.0.113.7:4000"); c != http.StatusNoContent {
		t.Fatalf("the page from another computer: %d", c)
	}
	if c := get("/admin", "203.0.113.7:4000"); c != http.StatusNoContent {
		t.Fatalf("the page without its slash: %d", c)
	}
	if c := get("/v1/models", "203.0.113.7:4000"); c != http.StatusUnauthorized {
		t.Fatalf("the gateway with no key: %d", c)
	}
	// a browser opening the address goes to the page; the gateway's info
	// stays where agents and the health check read it
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:4000"
	r.Header.Set("Accept", "text/html,application/xhtml+xml")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/admin/" {
		t.Fatalf("a browser at /: %d %q", w.Code, w.Header().Get("Location"))
	}
	r = httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:4000"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"magpie"`) {
		t.Fatalf("an API client at /: %d %s", w.Code, w.Body)
	}
	t.Setenv(AllowIPsEnv, "10.0.0.0/8")
	if c := get("/admin/", "203.0.113.7:4000"); c != http.StatusForbidden {
		t.Fatalf("the page from an address left out: %d", c)
	}
}

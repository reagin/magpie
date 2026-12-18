package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/mcp/mcpauth/mcpauthtest"
	"github.com/yetone/magpie/internal/provider"
)

// keyHeldToMCP is a gateway key (and its secret) held to the MCP servers
// and tools in mcp.
func keyHeldToMCP(t *testing.T, name string, mcp ...string) string {
	t.Helper()
	keys, secrets := newCaller(t, name)
	if _, err := access.Update("mcp-key", access.Change{Key: keys[0].ID, MCP: mcp}); err != nil {
		t.Fatal(err)
	}
	return secrets[0]
}

// A key held to some MCP servers and tools (wakaka on Discord) is held on
// magpie's own servers: a server it isn't given answers 403, a server it
// is given some tools of lists those alone and refuses a call of another
// before it runs, and OwnMCPPath leaves the others out. A key held to
// nothing, and a request with no key, see every tool as before.
func TestKeyMCPOwnServer(t *testing.T) {
	fresh(t)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	apis := newSearchAPIs(t)
	if err := provider.SetSearchAPI(apis.api("tavily", "tvly-k")); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	h := lanGuard(s.Handler())
	fetchOnly := keyHeldToMCP(t, "Fetch", "magpie-web-search/web_fetch")
	other := keyHeldToMCP(t, "Other", "github")
	free := keyHeldToMCP(t, "Free")
	auth := func(secret string) []string { return []string{"Authorization", "Bearer " + secret} }

	if got := listedNames(t, readMCP(t, mcpPost(h, here, toolsList, auth(fetchOnly)...))); !slices.Equal(got, []string{fetchMCPTool}) {
		t.Fatalf("a key given web_fetch alone lists %v", got)
	}
	// a tool the key may not use is the call's result, an error the model
	// reads (SEP-1303), not a JSON-RPC error
	m := readMCP(t, mcpPost(h, here, mcpSearchCall, auth(fetchOnly)...))
	if m.Error != nil || !m.Result.IsError || len(m.Result.Content) == 0 || !strings.Contains(m.Result.Content[0].Text, `"Fetch" may not use the tool web_search`) {
		t.Fatalf("a call of web_search: %+v", m)
	}
	// in a batch, the refused call is refused alone
	w := mcpPost(h, here, `[`+toolsList+`,`+mcpSearchCall+`]`, auth(fetchOnly)...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"web_fetch"`) || strings.Contains(w.Body.String(), `"name":"web_search"`) || !strings.Contains(w.Body.String(), "may not use the tool web_search") {
		t.Fatalf("a batch: %d %s", w.Code, w.Body)
	}
	if w := mcpPost(h, here, mcpSearchCall, auth(other)...); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "may not use the MCP server magpie-web-search") {
		t.Fatalf("a key not given the server: %d %s", w.Code, w.Body)
	}
	if len(apis.asked) != 0 {
		t.Fatalf("searched for a refused call: %q", apis.asked)
	}
	for _, hdr := range [][]string{auth(free), nil} {
		if got := listedNames(t, readMCP(t, mcpPost(h, here, toolsList, hdr...))); !slices.Equal(got, []string{mcpserver.SearchTool, fetchMCPTool}) {
			t.Fatalf("%v lists %v", hdr, got)
		}
	}
	if m := readMCP(t, mcpPost(h, here, mcpSearchCall, auth(free)...)); m.Error != nil || m.Result.IsError {
		t.Fatalf("a key held to nothing: %+v", m)
	}

	own := func(hdr ...string) []string {
		r := httptest.NewRequest("GET", mcpserver.OwnPath, nil)
		r.RemoteAddr = here
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var got struct{ Servers []mcpserver.OwnMCP }
		json.Unmarshal(w.Body.Bytes(), &got)
		var names []string
		for _, o := range got.Servers {
			names = append(names, o.Name)
		}
		return names
	}
	if got := own(auth(other)...); slices.Contains(got, "magpie-web-search") {
		t.Errorf("a key not given web search is told of it: %v", got)
	}
	if got := own(auth(fetchOnly)...); !slices.Contains(got, "magpie-web-search") {
		t.Errorf("a key given web_fetch isn't told of its server: %v", got)
	}
	if got := own(); !slices.Contains(got, "magpie-web-search") {
		t.Errorf("no key: %v", got)
	}

	r := httptest.NewRequest("GET", "/v1/magpie/limit", nil)
	r.RemoteAddr = here
	r.Header.Set("Authorization", "Bearer "+fetchOnly)
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, r)
	if !strings.Contains(lw.Body.String(), `"mcp":["magpie-web-search/web_fetch"]`) {
		t.Errorf("the key isn't told its MCP list: %s", lw.Body)
	}
}

// Through the hub, a key is given the tools of the Library's servers it
// may use alone: listed, named in the instructions, found and run on
// demand, and by a name the hub asks the server for (hubToolNamed's
// fallback); any other is unknown and never runs.
func TestKeyMCPHub(t *testing.T) {
	fresh(t)
	tools := []mcpserver.HubTool{
		{Server: "github", Tool: "create_issue", Spec: hubSpec("create_issue")},
		{Server: "github", Tool: "delete_repo", Spec: hubSpec("delete_repo")},
		{Server: "fs", Tool: "read", Spec: hubSpec("read")},
		{Server: "linear", Tool: "list_issues", Spec: hubSpec("list_issues")},
	}
	servers := []mcpserver.HubServer{
		{Name: "github", Known: true, Tools: []mcpserver.HubToolNote{{Name: "create_issue", About: "Opens an issue"}, {Name: "delete_repo", About: "Deletes a repository"}}},
		{Name: "fs", Known: true, Tools: []mcpserver.HubToolNote{{Name: "read", About: "Reads a file"}}},
		{Name: "linear", Known: true, About: "Linear's issues", Tools: []mcpserver.HubToolNote{{Name: "list_issues", About: "Lists issues"}}},
	}
	f := &fakeHub{on: true, tools: map[string][]mcpserver.HubTool{"claude": tools}, servers: map[string][]mcpserver.HubServer{"claude": servers}}
	withHub(t, f)
	h := lanGuard(serverOf(t).Handler())
	held := keyHeldToMCP(t, "Held", "github/create_issue", "fs")
	key := []string{"Authorization", "Bearer " + held}

	if got := listedNames(t, readMCP(t, hubPost(h, "claude", here, toolsList, key...))); !slices.Equal(got, []string{"github__create_issue", "fs__read", mcpserver.HubCodeTool}) {
		t.Fatalf("listed %v", got)
	}
	say := initInstructions(t, hubPost(h, "claude", here, hubInit, key...).Body.String())
	if !strings.Contains(say, "create_issue") || strings.Contains(say, "delete_repo") || strings.Contains(say, "linear") {
		t.Fatalf("instructions: %s", say)
	}
	for _, name := range []string{"github__delete_repo", "linear__list_issues", "linear__other", "github__other"} {
		m := readMCP(t, hubPost(h, "claude", here, toolsCall(name, `{}`), key...))
		if m.Error == nil || !strings.Contains(m.Error.Message, "unknown tool "+name) {
			t.Errorf("%s: %+v", name, m)
		}
	}
	// a server given whole: a tool it no longer lists is still asked for
	if m := readMCP(t, hubPost(h, "claude", here, toolsCall("fs__write", `{}`), key...)); m.Error != nil || m.Result.Content[0].Text != "ran fs write" {
		t.Fatalf("fs__write: %+v", m)
	}
	if m := readMCP(t, hubPost(h, "claude", here, toolsCall("github__create_issue", `{}`), key...)); m.Error != nil || m.Result.IsError {
		t.Fatalf("github__create_issue: %+v", m)
	}

	// on demand: find_tools and call_tool are held the same way
	srv := serverOf(t)
	r := httptest.NewRequest("POST", mcpserver.HubPath+"claude", nil)
	who, _ := access.Authenticate(held)
	r = r.WithContext(access.WithIdentity(t.Context(), who))
	ts := hubTools(r.Context(), "claude")
	if res, _ := json.Marshal(srv.hubCallByName(r, "claude", ts, json.RawMessage(`{"name":"delete_repo"}`))); !strings.Contains(string(res), `"isError":true`) {
		t.Fatalf("call_tool delete_repo: %s", res)
	}
	if found := mcpserver.HubMatches(ts, "issue"); slices.ContainsFunc(found, func(t mcpserver.NamedTool) bool { return t.Server == "linear" || t.Tool == "delete_repo" }) {
		t.Fatalf("find_tools found %v", found)
	}
	// every hub call is held where it runs, however it was found
	res, _ := json.Marshal(srv.hubCall(r, "claude", mcpserver.NamedTool{HubTool: mcpserver.HubTool{Server: "github", Tool: "delete_repo"}, Name: "github__delete_repo"}, nil))
	if !strings.Contains(string(res), "may not use the tool delete_repo") {
		t.Fatalf("hubMCPRun: %s", res)
	}
	want := []string{"claude fs write {}", "claude github create_issue {}"}
	if got := f.ran(); !slices.Equal(got, want) {
		t.Fatalf("ran %q, want %q", got, want)
	}
	// a request with no key sees every tool
	if got := listedNames(t, readMCP(t, hubPost(h, "claude", here, toolsList))); len(got) != 4+1 { // and run_code
		t.Fatalf("no key: %v", got)
	}
}

// /mcp/<server>, a server magpie signed in to: a key not given it is
// refused before the server is asked, a key given some of its tools has
// a call of another answered with an error and never sent, and a batch
// holding one refused whole.
func TestKeyMCPProxy(t *testing.T) {
	fresh(t)
	f := mcpauthtest.New(t)
	f.SignIn(t, "neon")
	h := lanGuard(serverOf(t).Handler())
	call := func(secret, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/mcp/neon", strings.NewReader(body))
		r.RemoteAddr, r.Host = here, "127.0.0.1:3425"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	other := keyHeldToMCP(t, "Other", "github")
	some := keyHeldToMCP(t, "Some", "neon/run_sql")
	if w := call(other, toolsList); w.Code != http.StatusForbidden || len(f.Calls) != 0 {
		t.Fatalf("a key not given neon: %d %s, calls %v", w.Code, w.Body, f.Calls)
	}
	m := readMCP(t, call(some, toolsCall("delete_branch", `{}`)))
	if m.Error != nil || !m.Result.IsError || len(m.Result.Content) == 0 || !strings.Contains(m.Result.Content[0].Text, "may not use the tool delete_branch") || len(f.Calls) != 0 {
		t.Fatalf("a call of another tool: %+v, calls %v", m, f.Calls)
	}
	if w := call(some, `[`+toolsCall("run_sql", `{}`)+`,`+toolsCall("delete_branch", `{}`)+`]`); w.Code != http.StatusForbidden || len(f.Calls) != 0 {
		t.Fatalf("a batch: %d %s, calls %v", w.Code, w.Body, f.Calls)
	}
	if w := call(some, `{"jsonrpc":`); w.Code != http.StatusBadRequest || len(f.Calls) != 0 {
		t.Fatalf("a body that isn't one: %d %s, calls %v", w.Code, w.Body, f.Calls)
	}
	// its own tool goes through, its event stream with it
	w := call(some, toolsCall("run_sql", `{}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "notifications/progress") || !strings.Contains(w.Body.String(), `"id":3,"result"`) {
		t.Fatalf("run_sql: %d %s", w.Code, w.Body)
	}
	if !slices.Equal(f.Calls, []string{"POST tools/call "}) {
		t.Fatalf("calls %q", f.Calls)
	}
}

// The relay serves the Library's server as it is now: refused while
// turned off or moved to a URL magpie isn't signed in to, its turned-off
// tools left out of its list and refused, anything but POST, GET and
// DELETE refused, and each tools/call written in the request log.
func TestMCPProxyFollowsTheLibrary(t *testing.T) {
	fresh(t)
	f := mcpauthtest.New(t)
	f.SignIn(t, "neon")
	f.Tools = []string{"run_sql", "delete_branch"}
	h := lanGuard(serverOf(t).Handler())
	call := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/mcp/neon", strings.NewReader(body))
		r.RemoteAddr, r.Host = here, "127.0.0.1:3425"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	libraryHas(t, "neon", mcpserver.RelayedServer{URL: f.URL, HTTP: true, Off: true})
	if w := call("POST", toolsList); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "turned off") {
		t.Fatalf("turned off: %d %s", w.Code, w.Body)
	}
	libraryHas(t, "neon", mcpserver.RelayedServer{URL: f.URL + "/elsewhere", HTTP: true})
	if w := call("POST", toolsList); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "at the URL") {
		t.Fatalf("moved: %d %s", w.Code, w.Body)
	}
	libraryHas(t, "neon", mcpserver.RelayedServer{URL: f.URL, HTTP: true, Disabled: []string{"delete_branch"}})
	if w := call("PUT", toolsList); w.Code != http.StatusMethodNotAllowed || len(f.Calls) != 0 {
		t.Fatalf("a PUT: %d %s, calls %v", w.Code, w.Body, f.Calls)
	}
	if got := listedNames(t, readMCP(t, call("POST", toolsList))); !slices.Equal(got, []string{"run_sql"}) {
		t.Fatalf("listed %v", got)
	}
	m := readMCP(t, call("POST", toolsCall("delete_branch", `{}`)))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "turned off in magpie's Library") || slices.Contains(f.Calls, "POST tools/call ") {
		t.Fatalf("a turned-off tool: %+v, calls %v", m, f.Calls)
	}
	if w := call("POST", toolsCall("run_sql", `{}`)); w.Code != 200 || !strings.Contains(w.Body.String(), `"text":"ok"`) {
		t.Fatalf("run_sql: %d %s", w.Code, w.Body)
	}
	rows := mcpRows(t)
	if len(rows) != 2 || rows[0].Requested != "delete_branch" || !rows[0].Rejected || rows[1].Requested != "run_sql" || rows[1].Host != "neon" || rows[1].Error != "" || rows[1].Endpoint != "/mcp/neon" {
		t.Fatalf("rows %+v", rows)
	}
}

// An answer magpie can't read (an encoding it didn't ask for) isn't passed
// to a key held to some tools: the tools it lists couldn't be cut.
func TestKeyMCPFilterRefusesUnreadable(t *testing.T) {
	rec := httptest.NewRecorder()
	f := &mcpserver.ToolsFilter{W: rec, Keep: func(string) bool { return false }}
	f.Header().Set("Content-Type", "application/json")
	f.Header().Set("Content-Encoding", "zstd")
	f.WriteHeader(200)
	f.Write([]byte(`{"result":{"tools":[{"name":"x"}]}}`))
	f.Finish()
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), `"x"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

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
)

// programsHub is a hub with a program run here (shell) and a server that
// isn't one (docs), each with one tool, do.
func programsHub(t *testing.T, more ...mcpserver.HubServer) *fakeHub {
	t.Helper()
	servers := append([]mcpserver.HubServer{{Name: "shell", Program: true}, {Name: "docs"}}, more...)
	var tools []mcpserver.HubTool
	for _, s := range servers {
		tools = append(tools, mcpserver.HubTool{Server: s.Name, Tool: "do", Spec: hubSpec("do")})
	}
	f := &fakeHub{on: true, tools: map[string][]mcpserver.HubTool{"": tools}, servers: map[string][]mcpserver.HubServer{"": servers}}
	withHub(t, f)
	return f
}

// hubListed are the servers whose tools a tools/list of the router gives.
func hubListed(t *testing.T, h http.Handler, addr string, hdr ...string) []string {
	t.Helper()
	w := hubPostAt(h, mcpserver.HubAll, addr, toolsList, hdr...)
	if w.Code != http.StatusOK {
		return nil
	}
	var out []string
	for _, x := range readMCP(t, w).Result.Tools {
		if x.Name != mcpserver.HubCodeTool { // the servers given; run_code is the router's own
			out = append(out, strings.TrimSuffix(x.Name, mcpserver.HubSep+"do"))
		}
	}
	slices.Sort(out)
	return out
}

// A program run on this computer (a Library server that is a command) is
// given to a caller here, and to one on another computer whose gateway key
// has no model, account or spend limit; a held key from there isn't given
// it: neither listed, nor run when called by name.
func TestHubKeepsProgramsFromHeldKeys(t *testing.T) {
	fresh(t)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	t.Setenv("MAGPIE_TRUST_PROXY", "")
	f := programsHub(t)
	h := lanGuard(serverOf(t).Handler())
	keys, secrets := newCaller(t, "Full", "Narrow")
	if _, err := access.Update("models-key", access.Change{Key: keys[1].ID, Models: []string{"some/model"}}); err != nil {
		t.Fatal(err)
	}
	const there = "192.0.2.7:4000"
	full := []string{"Authorization", "Bearer " + secrets[0]}
	narrow := []string{"Authorization", "Bearer " + secrets[1]}
	both := []string{"docs", "shell"}
	if got := hubListed(t, h, here); !slices.Equal(got, both) {
		t.Errorf("this computer is given %v, want %v", got, both)
	}
	if got := hubListed(t, h, there, full...); !slices.Equal(got, both) {
		t.Errorf("a full key from there is given %v, want %v", got, both)
	}
	if got := hubListed(t, h, there, narrow...); !slices.Equal(got, []string{"docs"}) {
		t.Errorf("a held key from there is given %v, want docs alone", got)
	}
	if got := hubListed(t, h, here, append([]string{"X-Forwarded-For", "203.0.113.9"}, narrow...)...); !slices.Equal(got, []string{"docs"}) {
		t.Errorf("through a proxy here, a held key is given %v, want docs alone", got)
	}
	m := readMCP(t, hubPostAt(h, mcpserver.HubAll, there, toolsCall("shell"+mcpserver.HubSep+"do", `{}`), narrow...))
	if m.Error == nil && !m.Result.IsError {
		t.Errorf("shell ran for the held key: %+v", m)
	}
	if got := f.ran(); len(got) != 0 {
		t.Fatalf("ran for a caller not given it: %q", got)
	}
	for _, auth := range [][]string{narrow, full} {
		name := "docs"
		if len(auth) > 0 && auth[1] == full[1] {
			name = "shell"
		}
		if m := readMCP(t, hubPostAt(h, mcpserver.HubAll, there, toolsCall(name+mcpserver.HubSep+"do", `{}`), auth...)); m.Error != nil || m.Result.IsError {
			t.Fatalf("%s for %s: %+v", name, auth[1][:12], m)
		}
	}
}

// Alma's MCP client is Node's fetch: Sec-Fetch-Mode: cors, no Origin, no
// Sec-Fetch-Site, no browser agent. It is this computer's own agent and is
// given every server (the Alma report, chang_lochuan on X). A web page,
// whatever a browser sends with it, is never given a program run here.
func TestHubGivesAPageNoProgram(t *testing.T) {
	fresh(t)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	t.Setenv("MAGPIE_TRUST_PROXY", "")
	f := programsHub(t)
	h := lanGuard(serverOf(t).Handler())
	if got := hubListed(t, h, here, "Sec-Fetch-Mode", "cors", "User-Agent", "node"); !slices.Equal(got, []string{"docs", "shell"}) {
		t.Errorf("Alma's fetch is given %v", got)
	}
	for _, hdr := range [][]string{
		{"Origin", "null"},
		{"Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "cors"},
		{"Origin", "http://localhost:5173", "Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "cors"},
		{"Origin", "app://obsidian.md", "Sec-Fetch-Mode", "cors"},
		{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "no-cors"},
		{"Sec-Fetch-Site", "none", "Sec-Fetch-Mode", "navigate"},
		{"User-Agent", "Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Safari/605.1.15"},
	} {
		r := httptest.NewRequest(http.MethodPost, mcpserver.HubAll, nil)
		r.RemoteAddr, r.Host = here, "127.0.0.1:3425"
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		if !hubFromPage(r) {
			t.Errorf("hubFromPage(%v) = false", hdr)
		}
		if got := hubListed(t, h, here, hdr...); slices.Contains(got, "shell") {
			t.Errorf("a page %v is given %v", hdr, got)
		}
		w := hubPostAt(h, mcpserver.HubAll, here, toolsCall("shell"+mcpserver.HubSep+"do", `{}`), hdr...)
		if w.Code == http.StatusOK {
			if m := readMCP(t, w); m.Error == nil && !m.Result.IsError {
				t.Errorf("a page %v ran shell", hdr)
			}
		}
	}
	if got := f.ran(); len(got) != 0 {
		t.Fatalf("ran for a page: %q", got)
	}
}

// A caller not given some of the servers is told in initialize which, why,
// and what lets them through (Passings_z on X: a held key from the host
// of a Docker magpie was given 54 of 157 tools and told nothing); a call
// of one by name says the same. A server the key may not use at all
// (access.Key.MCP) is only counted, never named. A caller given every
// server is told nothing.
func TestHubSaysWhatItHoldsBack(t *testing.T) {
	fresh(t)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	t.Setenv("MAGPIE_TRUST_PROXY", "")
	f := programsHub(t, mcpserver.HubServer{Name: "fs", Program: true})
	h := lanGuard(serverOf(t).Handler())
	keys, secrets := newCaller(t, "Full", "Narrow", "Docs")
	if _, err := access.Update("models-key", access.Change{Key: keys[1].ID, Models: []string{"some/model"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := access.Update("mcp-key", access.Change{Key: keys[2].ID, MCP: []string{"docs"}}); err != nil {
		t.Fatal(err)
	}
	const there = "192.0.2.7:4000"
	const init = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	say := func(addr string, hdr ...string) string {
		t.Helper()
		var m struct{ Result struct{ Instructions string } }
		if err := json.Unmarshal(hubPostAt(h, mcpserver.HubAll, addr, init, hdr...).Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m.Result.Instructions
	}
	auth := func(i int) []string { return []string{"Authorization", "Bearer " + secrets[i]} }
	if s := say(here); strings.Contains(s, "Not given") || strings.Contains(s, "left out") {
		t.Errorf("this computer is told of servers held back: %q", s)
	}
	if s, want := say(there, auth(1)...), "Not given to this caller: shell, fs. They run as programs on the computer magpie runs on"; !strings.Contains(s, want) {
		t.Errorf("the held key isn't told %q:\n%s", want, s)
	}
	if s := say(there, auth(0)...); strings.Contains(s, "Not given") {
		t.Errorf("a full key from there is told:\n%s", s)
	}
	docs := say(there, auth(2)...)
	if !strings.Contains(docs, "may use only some MCP servers here; 2 more are left out.") {
		t.Errorf("the docs key isn't told how many are left out:\n%s", docs)
	}
	for _, name := range []string{"shell", "fs"} {
		if strings.Contains(docs, name) {
			t.Errorf("the docs key is told the name of %s, which it may not use:\n%s", name, docs)
		}
	}
	m := readMCP(t, hubPostAt(h, mcpserver.HubAll, there, toolsCall("shell"+mcpserver.HubSep+"do", `{}`), auth(1)...))
	if m.Error == nil || !strings.Contains(m.Error.Message, "the MCP server shell isn't given to this caller. It runs as a program on the computer magpie runs on") {
		t.Errorf("a call of shell by the held key: %+v", m.Error)
	}
	if got := f.ran(); len(got) != 0 {
		t.Fatalf("ran for a caller not given them: %q", got)
	}
}

// magpie's own servers are given to every caller of the router at the
// gateway's own routes, in process (in Docker every caller is from
// elsewhere, ZeroRay_1995 on X): each listed as its route lists it to the
// caller's key, a key held to some models held to them there too, and a
// tool the list leaves out, called by its name, answered by its route,
// never sent to the Library.
func TestHubGivesMagpiesOwnServersAtTheirRoutes(t *testing.T) {
	s, e := easeled(t)
	t.Cleanup(s.mediaStore.Running.Wait)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	t.Setenv("MAGPIE_TRUST_PROXY", "")
	f := programsHub(t)
	h := lanGuard(s.Handler())
	keys, secrets := newCaller(t, "Full", "Narrow")
	if _, err := access.Update("models-key", access.Change{Key: keys[1].ID, Models: []string{Drawer()}}); err != nil {
		t.Fatal(err)
	}
	const there = "192.0.2.7:4000"
	full := []string{"Authorization", "Bearer " + secrets[0]}
	narrow := []string{"Authorization", "Bearer " + secrets[1]}
	type listedTool struct {
		Name        string
		InputSchema struct {
			Properties map[string]struct{ Enum []string }
		}
	}
	list := func(addr string, hdr ...string) (names []string, byName map[string]listedTool) {
		t.Helper()
		w := hubPostAt(h, mcpserver.HubAll, addr, toolsList, hdr...)
		var m struct{ Result struct{ Tools []listedTool } }
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("%v: %s", err, w.Body.String())
		}
		byName = map[string]listedTool{}
		for _, x := range m.Result.Tools {
			if x.Name != mcpserver.HubCodeTool {
				names = append(names, x.Name)
				byName[x.Name] = x
			}
		}
		slices.Sort(names)
		return names, byName
	}
	image := []string{"magpie-image__" + mcpserver.GenerateImageTool, "magpie-image__" + mcpserver.GenerationResultTool}
	sorted := func(ns ...string) []string { slices.Sort(ns); return ns }
	// from another computer, upload_file for generate_image's images
	if got, want := func() []string { g, _ := list(there, full...); return g }(), sorted(append([]string{"docs__do", "shell__do", mcpserver.UploadTool}, image...)...); !slices.Equal(got, want) {
		t.Errorf("a full key from there is given %v, want %v", got, want)
	}
	got, byName := list(there, narrow...)
	if want := sorted(append([]string{"docs__do", mcpserver.UploadTool}, image...)...); !slices.Equal(got, want) {
		t.Errorf("a held key from there is given %v, want %v", got, want)
	}
	if enum := byName["magpie-image__"+mcpserver.GenerateImageTool].InputSchema.Properties["model"].Enum; len(enum) != 1 || enum[0] != Drawer() {
		t.Errorf("the held key's image models through the router: %v", enum)
	}
	if got, want := func() []string { g, _ := list(here); return g }(), sorted(append([]string{"docs__do", "shell__do"}, image...)...); !slices.Equal(got, want) {
		t.Errorf("this computer is given %v, want %v", got, want)
	}

	// drawn at the route, held to the key
	m := readImageReply(t, hubPostAt(h, mcpserver.HubAll, there, toolsCall("magpie-image__"+mcpserver.GenerateImageTool, `{"prompt":"a magpie"}`), narrow...))
	if m.Result.IsError || len(e.got("/v1/images/generations")) != 1 {
		t.Fatalf("drawn for the held key: %+v %v", m, e.got("/v1/images/generations"))
	}
	m = readImageReply(t, hubPostAt(h, mcpserver.HubAll, there, toolsCall("magpie-image__"+mcpserver.GenerateImageTool, `{"prompt":"a magpie","model":"art/painter-image-preview"}`), narrow...))
	if !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "may not use") || len(e.got("/v1/images/generations")) != 1 {
		t.Fatalf("a model the held key may not use: %+v", m)
	}
	// a tool the list leaves out (no video model), called by its name
	// here, is answered by its route, not sent to the Library
	r := readMCP(t, hubPostAt(h, mcpserver.HubAll, here, toolsCall("magpie-image__"+mcpserver.GenerateVideoTool, `{"prompt":"a magpie"}`)))
	if r.Error == nil && !r.Result.IsError {
		t.Errorf("generate_video ran with no video model: %+v", r)
	}
	if r.Error == nil && len(r.Result.Content) > 0 && strings.Contains(r.Result.Content[0].Text, "isn't one of") {
		t.Errorf("generate_video was sent to the Library: %+v", r)
	}
	if got := f.ran(); len(got) != 0 {
		t.Fatalf("the Library ran magpie's own tools: %q", got)
	}
}

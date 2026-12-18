package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/mcp/mcpauth"
	"github.com/yetone/magpie/internal/mcp/mcpauth/mcpauthtest"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// ownMCPNames asks the gateway for magpie's own MCP servers, as the chat
// page plugin does, and gives each one's name and path.
func ownMCPNames(t *testing.T, s *Server) map[string]string {
	t.Helper()
	r := httptest.NewRequest("GET", mcpserver.OwnPath, nil)
	r.RemoteAddr = "127.0.0.1:50000"
	w := httptest.NewRecorder()
	lanGuard(s.Handler()).ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", mcpserver.OwnPath, w.Code, w.Body)
	}
	var got struct {
		Servers []mcpserver.OwnMCP `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Servers == nil {
		t.Fatalf("%s: %v %s", mcpserver.OwnPath, err, w.Body)
	}
	out := map[string]string{}
	for _, m := range got.Servers {
		out[m.Name] = m.Path
	}
	return out
}

func toolsAre(t *testing.T, n int) {
	t.Helper()
	was := mcpserver.ToolsOn
	mcpserver.ToolsOn = func() (int, error) { return n, nil }
	t.Cleanup(func() { mcpserver.ToolsOn = was })
}

// With nothing set up, none is listed: each needs a model.
func TestOwnMCPNoneWhenNothingIsOn(t *testing.T) {
	fresh(t)
	toolsAre(t, 0)
	if got := ownMCPNames(t, serverOf(t)); len(got) != 0 {
		t.Fatalf("listed %v", got)
	}
}

// Image recognition is listed while a model sees, and not with it Off in
// Settings (ferock on Discord: the chat page gave a model the Library's
// servers only).
func TestOwnMCPListsVisionWhileOn(t *testing.T) {
	s, _ := eyed(t)
	toolsAre(t, 0)
	if got := ownMCPNames(t, s); got["magpie-vision"] != mcpserver.VisionPath {
		t.Fatalf("vision on: %v", got)
	}
	noVision(t)
	if got := ownMCPNames(t, s); got["magpie-vision"] != "" {
		t.Fatalf("vision off: %v", got)
	}
}

// Image generation is listed while a model draws, and not with it Off.
func TestOwnMCPListsImageWhileOn(t *testing.T) {
	s, _ := easeled(t)
	toolsAre(t, 0)
	if got := ownMCPNames(t, s); got[mcpserver.ImageServerName] != mcpserver.ImagePath {
		t.Fatalf("image on: %v", got)
	}
	st := settings.Load()
	st.ImageGen = "off"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	if got := ownMCPNames(t, s); got[mcpserver.ImageServerName] != "" {
		t.Fatalf("image off: %v", got)
	}
}

// Web search is listed while something searches and plugins/search
// serves, and not with the plugin off.
func TestOwnMCPListsSearchWhileOn(t *testing.T) {
	fresh(t)
	toolsAre(t, 0)
	apis := newSearchAPIs(t)
	if err := provider.SetSearchAPI(apis.api("tavily", "tvly-k")); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	if got := ownMCPNames(t, s); got["magpie-web-search"] != mcpserver.SearchPath {
		t.Fatalf("search on: %v", got)
	}
}

// The plugin tools server is listed while plugins/tools serves and a
// plugin that is on gives a tool.
func TestOwnMCPListsPluginToolsWhileOn(t *testing.T) {
	fresh(t)
	s := serverOf(t)
	toolsAre(t, 2)
	if got := ownMCPNames(t, s); got["magpie-tools"] != mcpserver.ToolsPath {
		t.Fatalf("tools on: %v", got)
	}
	toolsAre(t, 0)
	if got := ownMCPNames(t, s); got["magpie-tools"] != "" {
		t.Fatalf("no plugin gives a tool: %v", got)
	}
	toolsAre(t, 2)
	if got := ownMCPNames(t, s); got["magpie-tools"] != mcpserver.ToolsPath {
		t.Fatalf("tools on again: %v", got)
	}
}

// Each of magpie's own servers the Library's Discover lists says why it
// can't answer yet exactly while ownMCP leaves it out, and tells nothing
// set up from turned off in Settings (matrix0487 on Discord: all three in
// Discover, never a dead tool).
func TestOwnUnreadyWhileNotListed(t *testing.T) {
	fresh(t)
	toolsAre(t, 0)
	for _, n := range []string{"magpie-web-search", "magpie-vision", mcpserver.ImageServerName} {
		if why := OwnUnready(n); !strings.Contains(why, "yet") {
			t.Errorf("%s with nothing set up: %q", n, why)
		}
	}
	if why := OwnUnready("magpie-browser"); why != "" {
		t.Errorf("magpie-browser: %q", why)
	}
	s, _ := eyed(t)
	if got := ownMCPNames(t, s); got["magpie-vision"] == "" || OwnUnready("magpie-vision") != "" {
		t.Fatalf("a model sees: listed %v, unready %q", got, OwnUnready("magpie-vision"))
	}
	noVision(t)
	if why := OwnUnready("magpie-vision"); !strings.Contains(why, "off in Extensions") {
		t.Fatalf("vision off: %q", why)
	}
	st := settings.Load()
	st.ImageGen = "off"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	if why := OwnUnready(mcpserver.ImageServerName); !strings.Contains(why, "off in Extensions") {
		t.Fatalf("image generation off: %q", why)
	}
}

// plugins#873 (duhu2000): the chat page reads the Library's servers from
// library.json and called a server magpie is signed in to with no
// sign-in. OwnMCPPath tells it, with no credential, each server magpie is
// signed in to: its name and URL, to match the Library's entry by both,
// and the path on this gateway that carries magpie's sign-in, which
// answers. A key held to other servers is told of none of them.
func TestOwnMCPListsSignedInServers(t *testing.T) {
	fresh(t)
	toolsAre(t, 0)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	f := mcpauthtest.New(t)
	f.SignIn(t, "neon")
	token, _ := mcpauth.Token(t.Context(), "neon")
	h := lanGuard(serverOf(t).Handler())
	list := func(hdr ...string) (string, []mcpserver.SignedInMCP) {
		t.Helper()
		r := httptest.NewRequest("GET", mcpserver.OwnPath, nil)
		r.RemoteAddr = "127.0.0.1:50000"
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var got struct {
			SignedIn []mcpserver.SignedInMCP `json:"signedIn"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: %d %s", mcpserver.OwnPath, w.Code, w.Body)
		}
		return w.Body.String(), got.SignedIn
	}
	body, got := list()
	if len(got) != 1 || got[0] != (mcpserver.SignedInMCP{Name: "neon", URL: f.URL, Path: "/mcp/neon"}) {
		t.Fatalf("signed in: %+v", got)
	}
	if token == "" || strings.Contains(body, token) {
		t.Fatalf("the list carries the token (%q): %s", token, body)
	}

	// the path it names answers, with magpie's sign-in
	r := httptest.NewRequest("POST", got[0].Path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	r.RemoteAddr = "127.0.0.1:50000"
	r.Host = "127.0.0.1:3425"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || f.Seen.Get("Authorization") != "Bearer "+token {
		t.Fatalf("%s: %d %s, the server got %q", got[0].Path, w.Code, w.Body, f.Seen.Get("Authorization"))
	}

	other := keyHeldToMCP(t, "Other", "github")
	if _, got := list("Authorization", "Bearer "+other); len(got) != 0 {
		t.Fatalf("a key held to github is told of %+v", got)
	}
	neon := keyHeldToMCP(t, "Neon", "neon")
	if _, got := list("Authorization", "Bearer "+neon); len(got) != 1 || got[0].Name != "neon" {
		t.Fatalf("a key given neon: %+v", got)
	}
}

// A tool that needs a model is listed only while one can do it, so an
// agent is never shown a tool it can't use: with nothing set up, web
// search lists web_fetch alone and image generation and image recognition
// list nothing; with a model that draws but none that makes videos,
// generate_video is left out.
func TestOwnToolsListedOnlyWhileAModelCan(t *testing.T) {
	fresh(t)
	toolsAre(t, 0)
	names := func(h http.Handler, post func(http.Handler, string, string, ...string) *httptest.ResponseRecorder) string {
		t.Helper()
		var m struct {
			Result struct{ Tools []struct{ Name string } }
		}
		w := post(h, "127.0.0.1:5000", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
		var out []string
		for _, x := range m.Result.Tools {
			out = append(out, x.Name)
		}
		return strings.Join(out, ",")
	}
	h := lanGuard(serverOf(t).Handler())
	if got := names(h, mcpPost); got != fetchMCPTool {
		t.Fatalf("web search with nothing that searches lists %q", got)
	}
	if got := names(h, imagePost); got != "" {
		t.Fatalf("image generation with no model lists %q", got)
	}
	if got := names(h, visionPost); got != "" {
		t.Fatalf("image recognition with no model lists %q", got)
	}
	s, _ := easeled(t)
	if got := names(lanGuard(s.Handler()), imagePost); got != mcpserver.GenerateImageTool+","+mcpserver.GenerationResultTool {
		t.Fatalf("a model that draws and none that makes videos lists %q", got)
	}
}

// The hub gives magpie's own tools beside the user's servers, those a
// model can do now, so one address gives an agent all of them: with a
// model that draws and none that makes videos or searches, the image
// tools alone, and with a server of the user's on, its tools too. Its
// Version changes when one of them comes or goes, so its clients list
// them again.
func TestHubGivesMagpiesOwnTools(t *testing.T) {
	s, _ := easeled(t)
	t.Cleanup(s.mediaStore.Running.Wait)
	toolsAre(t, 0)
	h := lanGuard(s.Handler())
	names := func() string {
		t.Helper()
		var m struct {
			Result struct{ Tools []struct{ Name string } }
		}
		w := hubPostAt(h, mcpserver.HubAll, "127.0.0.1:5000", toolsList)
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
		var out []string
		for _, x := range m.Result.Tools {
			if x.Name != mcpserver.HubCodeTool {
				out = append(out, x.Name)
			}
		}
		return strings.Join(out, ",")
	}
	withHub(t, nil)
	image := "magpie-image__" + mcpserver.GenerateImageTool + ",magpie-image__" + mcpserver.GenerationResultTool
	if got := names(); got != image {
		t.Fatalf("with no server of the user's: %q", got)
	}
	withHub(t, &fakeHub{on: true, tools: map[string][]mcpserver.HubTool{"": {{Server: "docs", Tool: "do", Spec: hubSpec("do")}}}, servers: map[string][]mcpserver.HubServer{"": {{Name: "docs"}}}})
	if got := names(); got != "docs__do,"+image {
		t.Fatalf("beside a server of the user's: %q", got)
	}
	was := ownState()
	st := settings.Load()
	st.ImageGen = "off"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	if got := names(); got != "docs__do" {
		t.Fatalf("image generation off: %q", got)
	}
	if ownState() == was {
		t.Fatalf("the hub's own state stayed %q", was)
	}
}

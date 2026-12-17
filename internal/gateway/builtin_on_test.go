package gateway

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// builtinsOn turns on the rows of the MCP page's built-in tools headed by
// tools, and turns the rest off, the rest of settings.json as it is.
func builtinsOn(t *testing.T, tools ...string) {
	t.Helper()
	s := settings.Load()
	s.BuiltinOn = tools
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
}

// A built-in tool is off until its row is turned on, though a model can
// do its work: not listed, and a call to it all the same is refused with
// where to turn it on. Turned on, it is listed, its row's partner not.
func TestBuiltinToolOffUntilTurnedOn(t *testing.T) {
	s, _ := eyed(t)
	toolsAre(t, 0)
	builtinsOn(t)
	if got := ownMCPNames(t, s); got["magpie-vision"] != "" {
		t.Fatalf("listed before it is turned on: %v", got)
	}
	if why := OwnUnready("magpie-vision"); !strings.Contains(why, "off in Extensions") {
		t.Fatalf("unready while off: %q", why)
	}
	call := mcpserver.Message{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "tools/call", Params: json.RawMessage(`{"name":"analyze_image","arguments":{}}`)}
	res, rpcErr := builtinGated(s.visionMCPCall)(httptest.NewRequest("POST", mcpserver.VisionPath, nil), call)
	b, _ := json.Marshal(res)
	if rpcErr != nil || !strings.Contains(string(b), `"isError":true`) || !strings.Contains(string(b), "Image recognition is off") {
		t.Fatalf("a call while off: %s %v", b, rpcErr)
	}

	builtinsOn(t, mcpserver.VisionTool)
	if got := ownMCPNames(t, s); got["magpie-vision"] != mcpserver.VisionPath {
		t.Fatalf("turned on: %v", got)
	}
	if on := OwnToolsOn(); !on[mcpserver.VisionTool] || on[mcpserver.VideoVisionTool] {
		t.Fatalf("image recognition alone turned on: %v", on)
	}
}

// web_fetch goes with web_search's row: neither is listed while it is
// off, though a search API searches.
func TestBuiltinFetchFollowsSearch(t *testing.T) {
	fresh(t)
	toolsAre(t, 0)
	apis := newSearchAPIs(t)
	if err := provider.SetSearchAPI(apis.api("tavily", "tvly-k")); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	list := func() string {
		t.Helper()
		res, rpcErr := s.searchMCPCall(httptest.NewRequest("POST", mcpserver.SearchPath, nil), mcpserver.Message{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "tools/list"})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		b, _ := json.Marshal(res)
		return string(b)
	}
	builtinsOn(t)
	if got := ownMCPNames(t, s); got["magpie-web-search"] != "" {
		t.Fatalf("search listed while off: %v", got)
	}
	if l := list(); strings.Contains(l, fetchMCPTool) || strings.Contains(l, mcpserver.SearchTool) {
		t.Fatalf("tools while off: %s", l)
	}
	builtinsOn(t, mcpserver.SearchTool)
	if l := list(); !strings.Contains(l, fetchMCPTool) || !strings.Contains(l, mcpserver.SearchTool) {
		t.Fatalf("tools turned on: %s", l)
	}
}

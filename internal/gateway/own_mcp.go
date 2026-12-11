package gateway

import (
	"context"
	"net/http"
	"slices"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// ownMCP are magpie's own MCP servers that are on now.
func ownMCP() []mcpserver.OwnMCP {
	out := []mcpserver.OwnMCP{}
	if canSearch() {
		out = append(out, mcpserver.OwnMCP{Name: "magpie-web-search", Title: "Magpie Web Search", Path: mcpserver.SearchMCPPath})
	}
	if _, ok := seer(); ok {
		out = append(out, mcpserver.OwnMCP{Name: "magpie-vision", Title: "Magpie Image Recognition", Path: mcpserver.VisionMCPPath})
	}
	if _, ok := drawer(); ok {
		out = append(out, mcpserver.OwnMCP{Name: mcpserver.ImageServerName, Title: "Magpie Image", Path: mcpserver.ImageMCPPath})
	}
	// a note that can't be read says nothing: the server is listed, and its
	// tools/list tells
	if n, err := mcpserver.ToolsOn(); err != nil || n > 0 {
		out = append(out, mcpserver.OwnMCP{Name: "magpie-tools", Title: "Magpie Plugin Tools", Path: mcpserver.ToolsMCPPath})
	}
	return out
}

func (s *Server) ownMCPList(w http.ResponseWriter, r *http.Request) {
	// a gateway key held to some MCP servers is told of those alone
	who := access.Caller(r.Context())
	ss := slices.DeleteFunc(ownMCP(), func(o mcpserver.OwnMCP) bool { ok, _ := who.MCPServer(o.Name); return !ok })
	out := map[string]any{"servers": ss}
	// told only to whom mcpProxy lends the sign-ins
	if local(r) || sharedWith(r) {
		out["signedIn"] = mcpserver.SignedInServers(who)
	}
	writeJSON(w, 200, out)
}

// OwnMCPTools are magpie's own MCP servers that are on now, Magpie
// Browser beside them, each with the names of its tools, for the picker
// of the servers and tools a gateway key may use (wakaka on Discord). The
// plugin tools' server is listed with no tools when they can't be read:
// it can still be given whole.
func OwnMCPTools(ctx context.Context) []mcpserver.OwnMCPServer {
	out := []mcpserver.OwnMCPServer{}
	for _, o := range ownMCP() {
		s := mcpserver.OwnMCPServer{Name: o.Name, Title: o.Title}
		switch o.Name {
		case "magpie-web-search":
			s.Tools = []string{mcpserver.SearchMCPTool, fetchMCPTool}
		case "magpie-vision":
			s.Tools = []string{mcpserver.VisionMCPTool}
		case mcpserver.ImageServerName:
			s.Tools = []string{mcpserver.GenerateImageTool, mcpserver.GenerateVideoTool, mcpserver.GenerationResultTool}
		case "magpie-tools":
			ts, _ := mcpserver.ServedTools(ctx)
			for _, t := range ts {
				s.Tools = append(s.Tools, t.Name)
			}
		}
		out = append(out, s)
	}
	return append(out, mcpserver.OwnMCPServer{Name: "magpie-browser", Title: "Magpie Browser", Tools: []string{"browser"}})
}

// OwnToolDead is whether tool, at magpie's own route (SearchMCPPath,
// VisionMCPPath, ImageMCPPath), can only answer now with how to set it
// up: web_search while nothing here searches, analyze_image while no
// model sees, generate_image while none draws. One the user turned off
// (Plugins › Built-in, Settings › Models › Images) is not: it says it
// is off, as they chose. The other tools of the same servers (web_fetch,
// the video tools) answer either way. The hub gives a Remote magpie's
// copy of a dead one in its place (library/bridge_mcp.go): Norcleeh's
// agents took the local web_search over the copy of the magpie in their
// container that searches.
func OwnToolDead(route, tool string) bool {
	switch {
	case route == mcpserver.SearchMCPPath && tool == mcpserver.SearchMCPTool:
		return !canSearch()
	case route == mcpserver.VisionMCPPath && tool == mcpserver.VisionMCPTool:
		_, ok := seer()
		return !ok && provider.HeldSettings().Vision != "off"
	case route == mcpserver.ImageMCPPath && tool == mcpserver.GenerateImageTool:
		_, ok := drawer()
		return !ok && settings.Shared().ImageGen != "off"
	}
	return false
}

// OwnDeadState is which of OwnToolDead's tools are dead now, for the
// hub's Version: a change gives its clients the list again.
func OwnDeadState() string {
	b := []byte("000")
	for i, rt := range [][2]string{{mcpserver.SearchMCPPath, mcpserver.SearchMCPTool}, {mcpserver.VisionMCPPath, mcpserver.VisionMCPTool}, {mcpserver.ImageMCPPath, mcpserver.GenerateImageTool}} {
		if OwnToolDead(rt[0], rt[1]) {
			b[i] = '1'
		}
	}
	return string(b)
}

// OwnUnready is why magpie's own server name (Magpie Web Search, Magpie
// Image Recognition, Magpie Image) can't answer yet, in English for the
// Library's Discover to say on its row: "" while ownMCP lists it, and for
// any other name. Its tools answer all the same, with how to set it up
// (matrix0487 on Discord: all three in Discover, never a dead tool).
func OwnUnready(name string) string {
	switch name {
	case "magpie-web-search":
		switch {
		case canSearch():
			return ""
		}
		return "Nothing searches yet: add a search API in Settings › Models › Web search, or a provider that can search. Until then its tools say so"
	case "magpie-vision":
		if _, ok := seer(); ok {
			return ""
		}
		if provider.HeldSettings().Vision == "off" {
			return "Image recognition is off in Settings › Models › Images: its tool says so until a model is picked there"
		}
		return "No model that sees images is set up yet: it reads images once a provider with one is added, and says so until then"
	case mcpserver.ImageServerName:
		if _, ok := drawer(); ok {
			return ""
		}
		if settings.Shared().ImageGen == "off" {
			return "Image generation is off in Settings › Models › Images: its tools say so until a model is picked there"
		}
		return "No model that draws images is set up yet: it draws once a provider with an image model is added, and says so until then"
	}
	return ""
}

package mcpserver

import (
	"net/url"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/mcp/mcpauth"
	"github.com/yetone/magpie/internal/plugin"
)

// OwnMCPPath lists the MCP servers magpie serves itself (web search,
// image recognition, image generation, memory, the plugins' tools) that are on
// now, for an app that gives a model the Library's servers and wants
// magpie's own beside them: the community chat page (ferock on Discord),
// which read only library.json. A server is listed while an agent that
// mounts it would get its tools to work: the search while plugins/search
// serves and something searches (canSearch), image recognition while a
// model sees (seer: not Off in Settings), image generation while a model
// draws (drawer: not Off), the plugin tools while plugins/tools serves
// and a plugin that is on gives a tool. Each is named as its own
// initialize names it, with its path on this gateway; nothing in it is a
// secret.
const OwnMCPPath = "/v1/magpie/mcp"

// OwnMCP is one of magpie's own MCP servers, as OwnMCPPath lists it.
type OwnMCP struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Path  string `json:"path"` // on this gateway, Streamable HTTP
}

// ToolsOn is how many plugins that are on give a tool, from the note the
// host keeps (never starting it); a variable for tests.
var ToolsOn = plugin.ToolsOn

// SignedInMCP is a server magpie is signed in to, as OwnMCPPath lists it
// for an app that reads the Library's servers from library.json itself
// (the community chat page, plugins#873): it showed Signed in in the
// Library and failed to connect from the chat, which sent the server no
// sign-in. The app matches a Library entry by its name and its URL both
// (a sign-in to another URL under the same name is not that entry's) and,
// for a streamable HTTP entry, calls Path on this gateway, which carries
// magpie's sign-in to the server (mcpProxy), as an agent is given it
// (library's through). Nothing in it is a credential: the token stays in
// magpie, which renews it.
type SignedInMCP struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Path string `json:"path"`
}

// SignedInServers are the servers magpie is signed in to that the caller's key
// may use.
func SignedInServers(who access.Identity) []SignedInMCP {
	out := []SignedInMCP{}
	for _, m := range mcpauth.Servers() {
		if ok, _ := who.MCPServer(m.Name); !ok {
			continue
		}
		if u, err := url.Parse(m.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" {
			continue
		}
		out = append(out, SignedInMCP{Name: m.Name, URL: m.URL, Path: "/mcp/" + url.PathEscape(m.Name)})
	}
	return out
}

// OwnMCPServer is one of magpie's own MCP servers with its tools' names.
type OwnMCPServer struct {
	Name  string   `json:"name"`
	Title string   `json:"title"`
	Tools []string `json:"tools"`
}

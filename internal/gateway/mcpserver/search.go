package mcpserver

// SearchMCPPath is where the web search MCP server is served. It has two
// segments under /mcp/, so it can't hide a signed-in server's /mcp/{name}.
const SearchMCPPath = "/mcp/magpie/web-search"

// OwnMCPServers are the MCP servers the gateway serves itself, by the
// names `magpie tools` lists their tools under, in the order a tool name
// two of them have is looked for.
var OwnMCPServers = []struct{ Name, Path string }{
	{"image", ImageMCPPath},
	{"vision", VisionMCPPath},
	{"web-search", SearchMCPPath},
	{"tools", ToolsMCPPath},
}

const SearchMCPTool = "web_search"

type SearchMCPError string

func (e SearchMCPError) Error() string { return string(e) }

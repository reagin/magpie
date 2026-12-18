package mcpserver

// SearchPath is where the web search MCP server is served. It has two
// segments under /mcp/, so it can't hide a signed-in server's /mcp/{name}.
const SearchPath = "/mcp/magpie/web-search"

// OwnServers are the MCP servers the gateway serves itself, by the
// names `magpie tools` lists their tools under, in the order a tool name
// two of them have is looked for.
var OwnServers = []struct{ Name, Path string }{
	{"image", ImagePath},
	{"vision", VisionPath},
	{"speech", SpeechPath},
	{"web-search", SearchPath},
	{"tools", ToolsPath},
}

const SearchTool = "web_search"

// SearchError is a tool's failure, in words for the agent: named for
// web search, the first tool that had one, and any tool's since. Input
// the tool turns away is Rejected instead.
type SearchError string

func (e SearchError) Error() string { return string(e) }

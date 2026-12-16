// Package mcpserver is the gateway's MCP servers apart from the server
// that routes them: MCP's JSON-RPC as magpie speaks it (message.go) and
// asking a client back over its event stream (ask.go); the hub that
// serves the user's Library servers as one server's tools, with its
// on-demand loading, code mode, notes, waits and change events (hub*.go);
// magpie's own servers' tools — image and video generation (image*.go),
// vision (vision.go), speech to text (speech.go), web search
// (search.go), plugin tools (tools.go) and the list of them (own.go); and
// the keys that limit what a caller's MCP may reach (key.go), with the log
// of each call (calls.go). The HTTP
// handlers that reach providers, routes and accounts stay with the
// gateway, in the files of the same names (mcp_*.go, hub_*.go,
// *_mcp.go).
package mcpserver

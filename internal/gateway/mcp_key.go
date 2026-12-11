package gateway

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// A gateway key held to some MCP servers and tools (access.Key.MCP,
// wakaka on Discord) is held to them on every route that reaches one:
//
//   - magpie's own servers (web search, image recognition, image
//     generation, Magpie Browser, the plugin tools) and the hub all answer
//     through serveMCP, which refuses a server the key may not use, leaves
//     the tools it may not use out of tools/list and refuses a tools/call
//     of one (mcpserver.KeyServe);
//   - the hub's tools are of the Library's servers, so it holds each to
//     the key by the server behind it: hubServersOf and hubTools leave out
//     what the key may not use, and hubMCPRun, which every hub call goes
//     through, refuses it;
//   - the relays, /mcp/<name> (a remote server magpie signed in to) and
//     /mcp/run/<name> (a command magpie runs), pass the server's own
//     messages on, so mcpKeyGuard reads the request for a tools/call and
//     the answer for a tools/list (mcpserver.ToolsFilter);
//   - OwnMCPPath lists only the servers the key may use.

// mcpKeyGuard holds a request to a relayed server (/mcp/<name>,
// /mcp/run/<name>) to its key's MCP list: refused when the key may not
// use the server; when it may use only some of its tools, a tools/call of
// another is answered with a JSON-RPC error and never sent, and the
// answers are passed through mcpserver.ToolsFilter. It is the writer to answer
// through, the request (its body read again), and done, to call once the
// answer is written; ok false when it answered r itself.
func mcpKeyGuard(w http.ResponseWriter, r *http.Request, server string) (_ http.ResponseWriter, _ *http.Request, done func(), ok bool) {
	who := access.Caller(r.Context())
	if !who.MCPHeld() {
		return w, r, func() {}, true
	}
	allowed, every := who.MCPServer(server)
	if !allowed {
		log.Printf("refused %s %s: gateway key %q may not use the MCP server %s", r.Method, r.URL.Path, who.KeyName, server)
		http.Error(w, mcpserver.KeyServerRefused(who, server), http.StatusForbidden)
		return nil, nil, nil, false
	}
	if every {
		return w, r, func() {}, true
	}
	if r.Method == http.MethodPost {
		body, ok := mcpserver.ReadBody(w, r, 32<<20)
		if !ok {
			return nil, nil, nil, false
		}
		// the server is sent the body as checked: one read the server could
		// read another way (a key in another case, which Go's decoder
		// matches, or a key twice) is refused
		body, msgs, err := mcpserver.StrictMCPBody(body)
		// a message that can't be read can't be told a tool it may use
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error: the body isn't a JSON-RPC message magpie can read one way: " + err.Error()}})
			return nil, nil, nil, false
		}
		for _, m := range msgs {
			if !strings.EqualFold(m.Method, "tools/call") {
				continue
			}
			if tool := mcpserver.CallName(m.Params); !who.MCPAllows(server, tool) {
				log.Printf("refused %s %s: gateway key %q may not use the tool %s of the MCP server %s", r.Method, r.URL.Path, who.KeyName, tool, server)
				if len(msgs) > 1 {
					http.Error(w, mcpserver.KeyToolRefused(who, server, tool), http.StatusForbidden)
					return nil, nil, nil, false
				}
				writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32602, "message": mcpserver.KeyToolRefused(who, server, tool)}})
				return nil, nil, nil, false
			}
		}
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	f := &mcpserver.ToolsFilter{W: w, Keep: func(tool string) bool { return who.MCPAllows(server, tool) }}
	return f, r, f.Finish, true
}

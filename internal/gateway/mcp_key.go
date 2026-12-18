package gateway

import (
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// A gateway key held to some MCP servers and tools (access.Key.MCP,
// wakaka on Discord) is held to them on every route that reaches one:
//
//   - magpie's own servers (web search, vision, speech, image generation,
//     the plugin tools) and the router all answer
//     through serveMCP, which refuses a server the key may not use, leaves
//     the tools it may not use out of tools/list and refuses a tools/call
//     of one (mcpserver.KeyServe);
//   - the hub's tools are of the Library's servers, so it holds each to
//     the key by the server behind it: hubServersOf and hubTools leave out
//     what the key may not use, and hubCall, which every hub call goes
//     through, refuses it;
//   - the relay, /mcp/<name> (a remote server magpie signed in to), passes
//     the server's own messages on, so mcpRelayGuard reads the request for
//     a tools/call and the answer for a tools/list (mcpserver.ToolsFilter),
//     holding them to the Library's turned-off tools as well;
//   - OwnMCPPath lists only the servers the key may use.

// mcpRelayGuard holds a request to a relayed server (/mcp/<name>) to the
// Library's word on the server and to its key's MCP list: refused when the
// key may not use the server; a tools/call of a tool the user turned off
// in the Library, or the key may not use, answered with a rejected result
// (mcpserver.Reject) and never sent; the tools/list answers left without
// those tools (mcpserver.ToolsFilter). A POST's body is always read, and
// the server is sent it as checked. It is the writer to answer through,
// the body to send, the tools/call messages it carries (written in the
// request log once answered, relayCalls), and done, to call once the
// answer is written; ok false when it answered r itself.
func mcpRelayGuard(w http.ResponseWriter, r *http.Request, server string, lib mcpserver.RelayedServer) (_ http.ResponseWriter, body []byte, calls []mcpserver.Message, done func(), ok bool) {
	who := access.Caller(r.Context())
	allowed, every := who.MCPServer(server)
	if !allowed {
		log.Printf("refused %s %s: gateway key %q may not use the MCP server %s", r.Method, r.URL.Path, who.KeyName, server)
		http.Error(w, mcpserver.KeyServerRefused(who, server), http.StatusForbidden)
		return nil, nil, nil, nil, false
	}
	keep := func(tool string) bool {
		return !slices.Contains(lib.Disabled, tool) && (every || who.MCPAllows(server, tool))
	}
	refused := func(tool string) string {
		if slices.Contains(lib.Disabled, tool) {
			return "the tool " + tool + " of the MCP server " + server + " is turned off in magpie's Library"
		}
		return mcpserver.KeyToolRefused(who, server, tool)
	}
	if r.Method == http.MethodPost {
		raw, ok := mcpserver.ReadBody(w, r, 32<<20)
		if !ok {
			return nil, nil, nil, nil, false
		}
		// the server is sent the body as checked: one read the server could
		// read another way (a key in another case, which Go's decoder
		// matches, or a key twice) is refused
		checked, msgs, err := mcpserver.StrictBody(raw)
		// a message that can't be read can't be told a tool it may use
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error: the body isn't a JSON-RPC message magpie can read one way: " + err.Error()}})
			return nil, nil, nil, nil, false
		}
		for _, m := range msgs {
			if !strings.EqualFold(m.Method, "tools/call") {
				continue
			}
			tool := mcpserver.CallName(m.Params)
			if keep(tool) {
				calls = append(calls, m)
				continue
			}
			why := refused(tool)
			log.Printf("refused %s %s: %s", r.Method, r.URL.Path, why)
			logMCPCall(r, "", server, r.URL.Path, tool, "", "", time.Now(), 0, why, true)
			if len(msgs) > 1 {
				http.Error(w, why, http.StatusForbidden)
				return nil, nil, nil, nil, false
			}
			writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": mcpserver.Reject(why)})
			return nil, nil, nil, nil, false
		}
		body = checked
	}
	if every && len(lib.Disabled) == 0 {
		return w, body, calls, func() {}, true
	}
	f := &mcpserver.ToolsFilter{W: w, Keep: keep}
	return f, body, calls, f.Finish, true
}

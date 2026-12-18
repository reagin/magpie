package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// What magpie's own MCP servers share: the JSON-RPC message, the
// versions they speak, reading a request and serving its calls.

// mcpServes is whether one of magpie's own MCP servers may answer r at
// all, and r is refused when not: another machine's request without a
// gateway key, a web page's, a key held to other MCP servers.
func mcpServes(w http.ResponseWriter, r *http.Request, what, server string) bool {
	if !local(r) && !sharedWith(r) {
		http.Error(w, what+" is served to another machine only when magpie is shared on the local network and the request carries a gateway key (Authorization: Bearer <key>)", http.StatusForbidden)
		return false
	}
	// a page on this computer (localhost) gets past corsGuard; only one the
	// user listed in Settings, which corsGuard held to a gateway key, may
	// call this
	if o := r.Header.Get("Origin"); o != "" && !corsAllowed(o) {
		http.Error(w, what+" MCP server answers agents, not web pages", http.StatusForbidden)
		return false
	}
	// a gateway key held to some MCP servers (access.Key.MCP)
	return mcpserver.KeyServe(w, r, server)
}

// serveMCP answers the JSON-RPC messages POSTed to one of magpie's own MCP
// servers (what names it in a refusal, server in the request log) with
// call, a body up to limit bytes long: guarded as a gateway route, and a
// web page turned away. Each tools/call is a row of the request log
// (callMCPTool). A request of a version with no initialize is served at
// it (serveModern), any other as the versions with initialize have it.
func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request, what, server string, limit int64, call func(*http.Request, mcpserver.Message) (any, map[string]any)) {
	if !mcpServes(w, r, what, server) {
		return
	}
	if r.Method != http.MethodPost {
		// no stream of the server's own (GET) and no session to end (DELETE)
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST JSON-RPC messages here (MCP Streamable HTTP)", http.StatusMethodNotAllowed)
		return
	}
	body, ok := mcpserver.ReadBody(w, r, limit)
	if !ok {
		return
	}
	body = bytes.TrimSpace(body)
	batch := len(body) > 0 && body[0] == '['
	var msgs []mcpserver.Message
	var err error
	if batch {
		err = json.Unmarshal(body, &msgs)
	} else {
		var m mcpserver.Message
		err = json.Unmarshal(body, &m)
		msgs = []mcpserver.Message{m}
	}
	if err != nil || len(msgs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error: the body isn't a JSON-RPC message"}})
		return
	}
	if slices.ContainsFunc(msgs, func(m mcpserver.Message) bool { return mcpserver.IsModern(r, m) }) {
		if batch {
			writeJSON(w, http.StatusBadRequest, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32600, "message": "invalid request: a message of a version with no initialize is POSTed alone, not in a batch"}})
			return
		}
		s.serveModern(w, r, server, msgs[0], call)
		return
	}
	// one request, by a client that takes an event stream back, may be
	// answered by one, for the server to ask the client something first
	// a client that initializes is given a session id, which it sends on
	// every request after (Streamable HTTP's Mcp-Session-Id): magpie keeps
	// nothing by it and never refuses a request for it, but tells two
	// clients of the router apart by it, for the log level and questions
	// each set (hub_ask.go, hub_notes.go)
	if r.Header.Get("Mcp-Session-Id") == "" && slices.ContainsFunc(msgs, func(m mcpserver.Message) bool { return m.Method == "initialize" }) {
		w.Header().Set("Mcp-Session-Id", mcpserver.NewSession())
	}
	x := &mcpserver.Exchange{W: w, CanStream: !batch && strings.Contains(r.Header.Get("Accept"), "text/event-stream")}
	r = r.WithContext(context.WithValue(r.Context(), mcpserver.ExchangeKey{}, x))
	var out []any
	session := r.Header.Get("Mcp-Session-Id")
	for _, m := range msgs {
		// a notification (no id) or a response to the server is answered
		// with nothing; a response is handed to the request it answers
		if m.Method == "" && len(m.ID) > 0 {
			mcpserver.ClientAnswered(m)
		}
		if m.Method == "notifications/cancelled" {
			mcpCancelled(server, session, m.Params)
		}
		if len(m.ID) == 0 || bytes.Equal(m.ID, []byte("null")) || m.Method == "" {
			continue
		}
		var result any
		var rpcErr map[string]any
		switch {
		case m.Method == "tools/call":
			// a call the client cancels (notifications/cancelled) ends
			r, done := mcpCancellable(r, server, session, m.ID)
			defer done()
			// an agent that asked for its call's progress is told it on
			// the call's stream while a job of magpie's own goes on
			// (mediaAwait); the router relays its servers' itself
			end := func() {}
			if server != mcpserver.HubLogName {
				var p struct {
					Meta mcpserver.HubCallMeta `json:"_meta"`
				}
				json.Unmarshal(m.Params, &p)
				r, end = withHubRelay(r, "", p.Meta.ProgressToken, true)
			}
			// a tool the key may not use is a call turned away, written
			// in the request log as the tool's own refusals are
			result, rpcErr = callMCPTool(r, server, m, func(r *http.Request, m mcpserver.Message) (any, map[string]any) {
				if why := mcpserver.KeyCall(r, server, m); why != "" {
					return mcpserver.Reject(why), nil
				}
				return call(r, m)
			})
			end()
		case m.Method == "tools/list":
			if result, rpcErr = call(r, m); rpcErr == nil {
				result = mcpserver.KeyList(r, server, result)
			}
		default:
			result, rpcErr = call(r, m)
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
		if rpcErr != nil {
			reply["error"] = rpcErr
		} else {
			reply["result"] = result
		}
		out = append(out, reply)
	}
	if x.Streamed {
		x.Send(out[0])
		return
	}
	if len(out) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if batch {
		writeJSON(w, http.StatusOK, out)
		return
	}
	writeJSON(w, http.StatusOK, out[0])
}

// mcpCalls are the tool calls running now that their client can cancel,
// by server, session and request id: a client of a version with initialize
// cancels one with notifications/cancelled, on another request of its
// session (basic/utilities/cancellation.mdx). One of a version with none
// cancels it by closing its stream, which ends the request's context.
var mcpCalls = struct {
	sync.Mutex
	m map[string]context.CancelFunc
}{m: map[string]context.CancelFunc{}}

func mcpCallKey(server, session string, id []byte) string {
	return server + "\x00" + session + "\x00" + string(bytes.TrimSpace(id))
}

// mcpCancellable is r with a context the client's notifications/cancelled
// of request id ends, and done, to call once the call is answered. A
// client with no session can't be told apart from another, and is r as it
// is.
func mcpCancellable(r *http.Request, server, session string, id []byte) (*http.Request, func()) {
	if session == "" {
		return r, func() {}
	}
	ctx, cancel := context.WithCancel(r.Context())
	k := mcpCallKey(server, session, id)
	mcpCalls.Lock()
	mcpCalls.m[k] = cancel
	mcpCalls.Unlock()
	return r.WithContext(ctx), func() {
		mcpCalls.Lock()
		delete(mcpCalls.m, k)
		mcpCalls.Unlock()
		cancel()
	}
}

// mcpCancelled ends the call a client's notifications/cancelled names, if
// it is still running.
func mcpCancelled(server, session string, params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if session == "" || json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	mcpCalls.Lock()
	cancel := mcpCalls.m[mcpCallKey(server, session, p.RequestID)]
	mcpCalls.Unlock()
	if cancel != nil {
		cancel()
	}
}

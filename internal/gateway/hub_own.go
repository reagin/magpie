package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// magpie's own servers (image, vision, speech, web search) are given to
// every caller of the router in process, at their own routes: their tools
// as the route lists them to the caller's key, and each call answered as
// the route answers it at its own address (in Docker every caller is from
// elsewhere, ZeroRay_1995 on X).

// ownHub are magpie's own servers the hub gives beside the user's: web
// search, image generation, vision and speech, each at its own route,
// so one address gives an agent all its tools. Each is given while ownMCP
// lists it, a tool of it that needs a model having one, and lists its
// tools as its route lists them to the hub's caller (ownToolOn), held to
// its gateway key. One a server of the user's is named as is left to it.
func ownHub(users []mcpserver.HubServer) []mcpserver.HubServer {
	out := []mcpserver.HubServer{}
	for _, o := range ownMCP() {
		if o.Path != mcpserver.SearchPath && o.Path != mcpserver.ImagePath && o.Path != mcpserver.VisionPath && o.Path != mcpserver.SpeechPath {
			continue
		}
		if !slices.ContainsFunc(users, func(u mcpserver.HubServer) bool { return u.Name == o.Name }) {
			out = append(out, mcpserver.HubServer{Name: o.Name, Title: o.Title, Own: o.Path, Known: true})
		}
	}
	return out
}

// hubUsers are the user's servers the hub gives agent, and whether it has
// one on: with none, it gives magpie's own alone.
func hubUsers(agent string) ([]mcpserver.HubServer, bool) {
	if mcpserver.MCPHub == nil || !mcpserver.MCPHub.On() {
		return nil, false
	}
	return mcpserver.MCPHub.Servers(agent), true
}

// hubOn is whether the hub gives agent anything: a server of the user's
// that is on, or one of magpie's own.
func hubOn(agent string) bool {
	users, on := hubUsers(agent)
	return on || len(ownHub(users)) > 0
}

// hubOwnAt is what a hub request reaches the gateway's own routes with:
// the gateway, and the request as it came.
type hubOwnAt struct {
	s *Server
	r *http.Request
}

// withHubOwn is ctx with r's own routes reachable (hubOwnTools).
func (s *Server) withHubOwn(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, mcpserver.HubOwnKey{}, hubOwnAt{s, r})
}

// ownRoute is the handler of the gateway's own route at path, nil for one
// a hub caller isn't given this way.
func (s *Server) ownRoute(path string) func(*http.Request, mcpserver.Message) (any, map[string]any) {
	switch path {
	case mcpserver.ImagePath:
		return builtinGated(s.imageMCPCall)
	case mcpserver.VisionPath:
		return builtinGated(s.visionMCPCall)
	case mcpserver.SpeechPath:
		return builtinGated(s.speechMCPCall)
	case mcpserver.SearchPath:
		return builtinGated(s.searchMCPCall)
	}
	return nil
}

// hubOwnTools are sv's tools as its own route lists them to the request
// of ctx, but those turned off in the Library; none when ctx isn't a hub
// request's.
func hubOwnTools(ctx context.Context, sv mcpserver.HubServer) []mcpserver.HubTool {
	at, ok := ctx.Value(mcpserver.HubOwnKey{}).(hubOwnAt)
	if !ok {
		return nil
	}
	call := at.s.ownRoute(sv.Own)
	if call == nil {
		return nil
	}
	res, rpcErr := call(at.r.WithContext(ctx), mcpserver.Message{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "tools/list"})
	if rpcErr != nil {
		return nil
	}
	b, err := json.Marshal(res)
	if err != nil {
		return nil
	}
	var list struct {
		Tools []map[string]json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	var out []mcpserver.HubTool
	for _, spec := range list.Tools {
		var name string
		// the router gives one upload_file of its own (hubUploads)
		if json.Unmarshal(spec["name"], &name) != nil || name == "" || name == mcpserver.UploadTool || slices.Contains(sv.Off, name) {
			continue
		}
		out = append(out, mcpserver.HubTool{Server: sv.Name, Tool: name, Spec: spec, Wait: sv.Wait, Own: sv.Own})
	}
	return out
}

// hubOwnRun runs t at its own route for r, as the route runs a call made
// at its own address: held to r's gateway key, and with its model on this
// call's row.
func (s *Server) hubOwnRun(r *http.Request, t mcpserver.NamedTool, args json.RawMessage) any {
	call := s.ownRoute(t.Own)
	if call == nil {
		return mcpserver.ToolResult("The MCP server "+t.Server+" couldn't run "+t.Tool+": magpie has no route for it", true)
	}
	params, err := json.Marshal(map[string]any{"name": t.Tool, "arguments": args})
	if err != nil {
		return mcpserver.ErrorResult(err)
	}
	// an answer that names another tool of the route names it as the
	// router lists it
	r = r.WithContext(mcpserver.WithListedAs(r.Context(), mcpserver.UnsafeToolChars.ReplaceAllString(t.Server, "-")+mcpserver.HubSep))
	res, rpcErr := call(r, mcpserver.Message{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "tools/call", Params: params})
	if rpcErr != nil {
		msg, _ := rpcErr["message"].(string)
		msg = "The MCP server " + t.Server + " couldn't run " + t.Tool + ": " + msg
		if mcpserver.RejectsInput(rpcErr) {
			return mcpserver.Reject(msg)
		}
		return mcpserver.ToolResult(msg, true)
	}
	return res
}

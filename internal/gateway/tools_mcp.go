package gateway

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// The tools the user's plugins give (OpenCode's tool hook: {tool: {name:
// tool({description, args, execute})}}) are an MCP server of magpie's
// own, so every agent that takes an MCP server can call them, not only
// OpenCode: Streamable HTTP at ToolsMCPPath, guarded as the search MCP
// server is (serveMCP), each call held to the calling gateway key's limit
// (reserveFor) and run in the plugin host.
//
// A tool's answer goes back to the agent that called it on this computer
// (or a shared one with a key), never to a vendor, so masking has nothing
// to do with it; what the agent then sends a model is masked as any
// request is.

func (s *Server) toolsMCP(w http.ResponseWriter, r *http.Request) {
	serveMCP(w, r, "magpie's plugin tools", "magpie-tools", mcpserver.ToolsMCPBody, s.toolsMCPCall)
}

func (s *Server) toolsMCPCall(r *http.Request, m mcpserver.Message) (any, map[string]any) {
	return s.toolsMCPServe(r, m, "", mcpserver.ServedTools)
}

func (s *Server) toolsMCPOne(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("plugin")
	serveMCP(w, r, "magpie's plugin tools", "magpie-tools", mcpserver.ToolsMCPBody, func(r *http.Request, m mcpserver.Message) (any, map[string]any) {
		return s.toolsMCPServe(r, m, name, func(ctx context.Context) ([]mcpserver.Tool, error) {
			spec, ts, err := mcpserver.PluginToolsBy(ctx, func(spec string) bool { return mcpserver.ToolPrefix(spec) == name })
			out := make([]mcpserver.Tool, 0, len(ts))
			for _, t := range ts {
				out = append(out, mcpserver.Tool{Spec: spec, Tool: t, Served: t.Name})
			}
			return out, err
		})
	})
}

// toolsMCPServe answers m for the tools list gives: every plugin's (one
// "") or one plugin's.
func (s *Server) toolsMCPServe(r *http.Request, m mcpserver.Message, one string, servedTools func(context.Context) ([]mcpserver.Tool, error)) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		say := "The tools the plugins added to magpie give, each named <plugin>_<tool>. Add or switch plugins on magpie's Plugins page."
		if one != "" {
			say = "The tools magpie's plugin " + one + " gives. Add or switch plugins on magpie's Plugins page."
		}
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "magpie-tools", "title": "Magpie Plugin Tools", "version": Version},
			"instructions":    say,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		ts, err := servedTools(r.Context())
		if err != nil {
			return nil, map[string]any{"code": -32603, "message": "magpie couldn't load its plugins: " + err.Error()}
		}
		list := make([]any, 0, len(ts))
		for _, t := range ts {
			schema := t.Schema
			if len(schema) == 0 || !json.Valid(schema) {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			list = append(list, map[string]any{
				"name":        t.Served,
				"description": t.Description,
				"inputSchema": schema,
			})
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()}
		}
		ts, err := servedTools(r.Context())
		if err != nil {
			return mcpserver.ToolResult("magpie couldn't load its plugins: "+err.Error(), true), nil
		}
		for _, t := range ts {
			if t.Served == p.Name {
				said, err := s.toolsMCPRun(r, t, p.Arguments)
				if err != nil {
					return mcpserver.ToolResult(err.Error(), true), nil
				}
				return mcpserver.ToolResult(said, false), nil
			}
		}
		if one != "" {
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": the plugin " + one + " isn't on in magpie, or gives no such tool"}
		}
		return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": no plugin that is on gives it"}
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// toolsMCPRun runs one plugin tool, held to the calling gateway key's
// limit.
func (s *Server) toolsMCPRun(r *http.Request, t mcpserver.Tool, args json.RawMessage) (string, error) {
	release, err := reserveFor(access.Caller(r.Context()), int64(len(args)), "", limitClock())
	if err != nil {
		return "", err
	}
	defer release()
	return mcpserver.RunPluginTool(r.Context(), t.Spec, t.Name, args, callerOf(r).agent)
}

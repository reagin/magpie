package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/usage"
)

// An agent's call to a tool of one of magpie's own MCP servers is a row of
// the request log (usage.SourceMCP), apart from the model requests (ferock
// on Discord): which tool, when, the provider and model it used, how long
// it took and whether it worked. serveMCP writes one for every tools/call
// the gateway's servers answer (image, vision, web search, plugin tools,
// the hub), and the Magpie Image server an agent runs reports its own
// (MCPCalledMethod), as its calls never pass here. A call's arguments are
// never kept: the row has the tool's name and, when it failed, what it
// said, clipped as a vendor's error is (keepMsg).

// callMCPTool answers a tools/call to server with call, and writes its row.
func callMCPTool(r *http.Request, server string, m mcpserver.Message, call func(*http.Request, mcpserver.Message) (any, map[string]any)) (any, map[string]any) {
	use := &mcpserver.Use{Server: server}
	start := time.Now()
	result, rpcErr := call(r.WithContext(context.WithValue(r.Context(), mcpserver.UseKey{}, use)), m)
	var p struct {
		Name string `json:"name"`
	}
	json.Unmarshal(m.Params, &p)
	agent, server, prov, model := use.Get()
	use.Mu.Lock()
	if use.Tool != "" {
		p.Name = use.Tool
	}
	use.Mu.Unlock()
	logMCPCall(r, agent, server, r.URL.Path, p.Name, prov, model, start, time.Since(start), mcpserver.Failure(result, rpcErr))
	return result, rpcErr
}

// logMCPCall writes a tool call's row; agent "" is the request's caller.
// endpoint is the server's path, "stdio" for one an agent runs.
func logMCPCall(r *http.Request, agent, server, endpoint, tool, prov, model string, start time.Time, took time.Duration, failure string) {
	who := callerOf(r)
	rec := usage.Record{Operation: "execute_tool", Time: start, Agent: who.agent, Via: who.via,
		Provider: prov, Model: model, Requested: keepMsg(tool), Host: server, Millis: took.Milliseconds(),
		Error: keepMsg(failure), Endpoint: endpoint, Kind: usage.KindMCP, Source: usage.SourceMCP}
	if agent != "" {
		rec.Agent = agent
	}
	appendUsage(r, rec)
}

// imageMCPCalled writes the row of a call the Magpie Image server an
// agent runs answered (MCPCalledMethod).
func imageMCPCalled(r *http.Request, raw json.RawMessage) (any, map[string]any) {
	var c mcpserver.MCPCalled
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()}
	}
	switch c.Tool {
	case mcpserver.GenerateImageTool, mcpserver.GenerateVideoTool, mcpserver.GenerationResultTool:
	default:
		return nil, map[string]any{"code": -32602, "message": "no tool " + c.Tool + " is Magpie Image's"}
	}
	took := time.Duration(max(c.Millis, 0)) * time.Millisecond
	prov, model, _ := strings.Cut(c.Model, "/")
	if model == "" {
		prov = ""
	}
	logMCPCall(r, "", mcpserver.ImageServerName, "stdio", c.Tool, prov, model, time.Now().Add(-took), took, c.Error)
	return map[string]any{}, nil
}

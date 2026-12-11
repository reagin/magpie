package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// The router's tools on demand (ArvinCharl on X, 11-04: MCP tools fill
// the context). An agent that searches its MCP tools itself, loading one
// only when its model asks for it, is given every tool: Claude Code
// (ENABLE_TOOL_SEARCH, agent/claude.go), Claude Desktop, whose Code tab is
// Claude Code, Codex (supports_search_tool, codexcat.go), Pi, whose MCP
// extension lists a server's tools only when they are searched for, Droid,
// which defers every MCP tool to its ToolSearch, and omp, which mounts
// them as xd:// devices named in a catalog, fx, and Antigravity and agy, which
// list an MCP tool by name only and read its schema file when it is called
// for. Any other agent sends every
// tool it is given, with its whole inputSchema, on every request, and so
// does one of those whose search the user turned off (HubSearchOff), so past
// mcpserver.HubOnDemandOver tools it is given two in their place: find_tools, which
// gives the tools that match what the model looks for with their
// parameters, and call_tool, which runs one by name. find_tools' own
// description names every server and its tools (hubFindSay), since a model
// picks a tool by what tools/list says and not every agent shows the
// instructions (Droid shows none); the instructions name them too
// (hubDetails). settings' RouterAllTools turns it off.

// hubCallNamed is the tool call_tool and run_code name: as tools/call
// finds it (hubToolNamed), else the one tool of that name on its server,
// in any case, else the one tool the agent's own name for it ends with.
func hubCallNamed(ctx context.Context, ts []mcpserver.NamedTool, agent, name string) (mcpserver.NamedTool, bool) {
	if t, ok := hubToolNamed(ctx, ts, agent, name); ok {
		return t, true
	}
	var found []mcpserver.NamedTool
	for _, t := range ts {
		if strings.EqualFold(t.Name, name) || strings.EqualFold(t.Tool, name) {
			found = append(found, t)
		}
	}
	if len(found) == 0 {
		found = mcpserver.HubAgentNamed(ts, name)
	}
	if len(found) != 1 {
		return mcpserver.NamedTool{}, false
	}
	return found[0], true
}

// hubCallByName answers call_tool: the tool it names run as tools/call runs
// it, or, for a name no server gives, the tools close to it.
func (s *Server) hubCallByName(r *http.Request, agent string, ts []mcpserver.NamedTool, args json.RawMessage, meta mcpserver.HubCallMeta) any {
	name, inner, err := mcpserver.HubCallArgs(args)
	if err != nil {
		return mcpserver.ToolResult(mcpserver.HubCallTool+" takes {\"name\": \"<server>__<tool>\", \"arguments\": {…}}: "+err.Error(), true)
	}
	if name == "" {
		return mcpserver.ToolResult(mcpserver.HubCallTool+" needs the name of the tool to run; "+mcpserver.HubFindTool+" gives the tools' names.", true)
	}
	t, ok := hubCallNamed(r.Context(), ts, agent, name)
	if !ok {
		why := "No tool is called " + name + "."
		if ms := mcpserver.HubNear(ts, name); len(ms) > 0 {
			why += " Close to it:\n" + mcpserver.HubNameLines(ms[:min(len(ms), mcpserver.HubFindFull)])
		} else {
			why += " " + mcpserver.HubFindTool + " gives the tools' names."
		}
		return mcpserver.ToolResult(why, true)
	}
	return s.hubCall(r, agent, t, inner, meta)
}

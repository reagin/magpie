package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/settings"
)

// magpie's web search, the one a model that can't search is given
// (webSearch: the searcher's model, a Kimi Code plan's service, the
// search APIs), is also an MCP server of its own (Kayphoon on Discord),
// so Cursor, Claude Desktop and any other agent can mount it as a
// web_search tool: Streamable HTTP at SearchMCPPath, JSON answered to each
// POST. It is a gateway route like the others: this computer calls it with
// any key, another one only while magpie is shared and with an enabled
// gateway key (lanGuard), a gateway key's limit holds each search
// (reserveFor), and a web page is turned away, as the MCP spec has a
// server check Origin.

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

const searchMCPTool = "web_search"

// searchMCPSchema is web_search's input: the query, and how many results,
// held to 1 through searchHitsMost; when not given, n, the count the user
// set (settings.SearchPages).
func searchMCPSchema(n int) string {
	return fmt.Sprintf(`{"type":"object","properties":{"query":{"type":"string","description":"What to search for"},`+
		`"count":{"type":"integer","minimum":1,"maximum":%d,"default":%d,"description":"How many results to return, 1 to %d (%d when not given)"},`+
		websearch.ScopeSchema+`},"required":["query"]}`,
		searchHitsMost, n, searchHitsMost, n)
}

func (s *Server) searchMCP(w http.ResponseWriter, r *http.Request) {
	serveMCP(w, r, "magpie's web search", "magpie-web-search", 1<<20, s.searchMCPCall)
}

// searchMCPCall answers one request: its result, or its JSON-RPC error.
func (s *Server) searchMCPCall(r *http.Request, m mcpMessage) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpVersion(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "magpie-web-search", "title": "Magpie Web Search", "version": Version},
			"instructions":    "web_search searches the web with the search magpie gives its models: a provider that can search, or the search APIs set up in magpie (Settings → Models → Web search). web_fetch reads a page it found, by its URL.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		t := searchTool(nil)
		return map[string]any{"tools": []any{map[string]any{
			"name":        searchMCPTool,
			"title":       "Web search",
			"description": t.Description,
			"inputSchema": json.RawMessage(searchMCPSchema(settings.Shared().SearchPages())),
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": true},
		}, fetchTool()}}, nil
	case "tools/call":
		var p struct {
			Name      string `json:"name"`
			Arguments struct {
				Query string          `json:"query"`
				Count json.RawMessage `json:"count"`
				websearch.Args
				fetchArgs
			} `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()}
		}
		var said string
		var err error
		switch p.Name {
		case searchMCPTool:
			said, err = s.searchMCPRun(r, strings.TrimSpace(p.Arguments.Query), websearch.CountArg(p.Arguments.Count), p.Arguments.Args.Scope())
		case fetchMCPTool:
			said, err = s.fetchMCPRun(r, p.Arguments.fetchArgs)
		default:
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": this server has " + searchMCPTool + " and " + fetchMCPTool}
		}
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(said, false), nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

type searchMCPError string

func (e searchMCPError) Error() string { return string(e) }

// searchMCPRun searches for the query as a model's web_search would be:
// held to the calling gateway key's limit, and named in the Routing view
// as the agent's MCP call; for count results when it is given (held to 1
// through searchHitsMost), else the count the user set (searchCount).
func (s *Server) searchMCPRun(r *http.Request, query string, count *int, scope *websearch.Scope) (string, error) {
	if query == "" {
		return "", searchMCPError("web_search needs a query")
	}
	release, err := reserveFor(access.Caller(r.Context()), int64(len(query)), "", limitClock())
	if err != nil {
		return "", err
	}
	defer release()
	ctx := context.WithValue(r.Context(), searchForKey{}, &CallFor{Agent: callerOf(r).agent, MCP: true})
	ctx = withAdviseFor(ctx, r.Header)
	if count != nil {
		ctx = withSearchCount(ctx, *count)
	}
	ctx = websearch.WithScope(ctx, scope)
	said, _, err := s.webSearch(ctx, query)
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("web search MCP: %v", err)
		}
		msg := "magpie couldn't search the web: " + err.Error()
		if errors.Is(err, errNoSearcher) {
			msg += ": add a search API in magpie's Settings → Models → Web search (or magpie search add <api> <key>), or a provider that can search"
		}
		return "", searchMCPError(msg)
	}
	// what was masked on the way out (maskedQuery, or the searcher's
	// request) is the agent's own: it gets it back
	return restored(said, false), nil
}

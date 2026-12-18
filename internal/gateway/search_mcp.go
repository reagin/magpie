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
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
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
	s.serveMCP(w, r, "magpie's web search", "magpie-web-search", 1<<20, builtinGated(s.searchMCPCall))
}

// searchMCPCall answers one request: its result, or its JSON-RPC error.
func (s *Server) searchMCPCall(r *http.Request, m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "magpie-web-search", "title": "Magpie Web Search", "version": Version},
			"instructions":    "web_search searches the web with the search magpie gives its models: a provider that can search, or the search APIs set up in magpie (Extensions → MCP → Built-in tools → Web search). web_fetch reads a page it found, by its URL.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		// web_search while something searches (ownToolOn); web_fetch needs
		// nothing but its row turned on
		tools := []any{}
		if ownToolOn(mcpserver.SearchTool) {
			t := searchTool(nil)
			tools = append(tools, map[string]any{
				"name":         mcpserver.SearchTool,
				"title":        "Web search",
				"description":  t.Description,
				"inputSchema":  json.RawMessage(searchMCPSchema(settings.Shared().SearchPages())),
				"outputSchema": searchMCPOutput,
				"annotations":  map[string]any{"readOnlyHint": true, "openWorldHint": true},
			})
		}
		if ownToolOn(fetchMCPTool) {
			tools = append(tools, fetchTool())
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		name, args, rpcErr := mcpserver.CallParams(m.Params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if name != mcpserver.SearchTool && name != fetchMCPTool {
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + name + ": this server has " + mcpserver.SearchTool + " and " + fetchMCPTool}
		}
		var a struct {
			Query string          `json:"query"`
			Count json.RawMessage `json:"count"`
			websearch.Args
			fetchArgs
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return mcpserver.BadArgs(err), nil
		}
		if name == mcpserver.SearchTool {
			said, hits, err := s.searchMCPRun(r, strings.TrimSpace(a.Query), websearch.CountArg(a.Count), a.Args.Scope())
			if err != nil {
				return mcpserver.ErrorResult(err), nil
			}
			res := mcpserver.ToolResult(said, false)
			res["structuredContent"] = searchStructured(said, hits)
			return res, nil
		}
		said, err := s.fetchMCPRun(r, a.fetchArgs)
		if err != nil {
			return mcpserver.ErrorResult(err), nil
		}
		return mcpserver.ToolResult(said, false), nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// searchMCPOutput is web_search's outputSchema: its structuredContent
// (searchStructured).
var searchMCPOutput = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"text": map[string]any{"type": "string", "description": "The answer as text, as the tool's text content gives it"},
		"results": map[string]any{"type": "array", "description": "The pages found, best first; none when the search answered in text alone", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title":   map[string]any{"type": "string"},
				"url":     map[string]any{"type": "string"},
				"snippet": map[string]any{"type": "string", "description": "What the search said of the page"},
				"age":     map[string]any{"type": "string", "description": "How old the search said the page is"},
			},
			"required": []string{"url"},
		}},
	},
	"required": []string{"text", "results"},
}

// searchStructured is web_search's structuredContent: its text, and each
// page found, what was masked on the way out given back as it was.
func searchStructured(said string, hits []ir.Hit) map[string]any {
	results := make([]any, 0, len(hits))
	for _, h := range hits {
		if h.URL == "" {
			continue
		}
		p := map[string]any{"title": restored(h.Title, false), "url": h.URL}
		if h.Cited != "" {
			p["snippet"] = restored(h.Cited, false)
		}
		if h.PageAge != "" {
			p["age"] = h.PageAge
		}
		results = append(results, p)
	}
	return map[string]any{"text": said, "results": results}
}

// searchMCPRun searches for the query as a model's web_search would be:
// held to the calling gateway key's limit, and named in the Routing view
// as the agent's MCP call; for count results when it is given (held to 1
// through searchHitsMost), else the count the user set (searchCount).
func (s *Server) searchMCPRun(r *http.Request, query string, count *int, scope *websearch.Scope) (string, []ir.Hit, error) {
	if query == "" {
		return "", nil, mcpserver.Rejected("web_search needs a query")
	}
	release, err := reserveFor(access.Caller(r.Context()), int64(len(query)), "", limitClock())
	if err != nil {
		return "", nil, err
	}
	defer release()
	ctx := context.WithValue(r.Context(), searchForKey{}, &CallFor{Agent: callerOf(r).agent, MCP: true})
	ctx = withAdviseFor(ctx, r.Header)
	if count != nil {
		ctx = withSearchCount(ctx, *count)
	}
	ctx = websearch.WithScope(ctx, scope)
	said, hits, err := s.webSearch(ctx, query)
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("web search MCP: %v", err)
		}
		msg := "magpie couldn't search the web: " + err.Error()
		if errors.Is(err, errNoSearcher) {
			msg += ": add a search API in magpie's Extensions → MCP → Built-in tools → Web search (or magpie search add <api> <key>), or a provider that can search"
		}
		return "", nil, mcpserver.SearchError(msg)
	}
	// what was masked on the way out (maskedQuery, or the searcher's
	// request) is the agent's own: it gets it back
	return restored(said, false), hits, nil
}

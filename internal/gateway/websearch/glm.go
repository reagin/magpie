package websearch

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// GLMTool is the plan's search tool, and GLMProtocol the MCP
// version magpie asks for. Zhipu renamed the tool from camel-case to the
// snake_case it already used in the endpoint path; only the snake-case name
// resolves in tools/call.
const (
	GLMTool     = "web_search_prime"
	GLMProtocol = "2025-03-26"
)

// GLMSearches is whether p is a GLM Coding Plan that searches for its own
// models first: one with a plan's key, while Settings names no searcher.
func GLMSearches(p provider.Provider) bool {
	return provider.ZhipuSearches(p) && strings.TrimSpace(settings.Shared().Searcher) == ""
}

// ReadGLM reads the pages out of the search tool's text (see the
// top of this file); text that is no such JSON gives none.
func ReadGLM(text string) []Page {
	var v any = text
	// a JSON string holding the JSON, as the tool may give it
	for range 3 {
		s, ok := v.(string)
		if !ok {
			break
		}
		if json.Unmarshal([]byte(s), &v) != nil {
			return nil
		}
	}
	if o, ok := v.(map[string]any); ok {
		v = nil
		for _, k := range []string{"search_result", "results", "items", "data"} {
			if a, ok := o[k].([]any); ok {
				v = a
				break
			}
		}
	}
	list, _ := v.([]any)
	str := func(o map[string]any, keys ...string) string {
		for _, k := range keys {
			if s, ok := o[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
		return ""
	}
	var pages []Page
	for _, x := range list {
		o, ok := x.(map[string]any)
		if !ok {
			continue
		}
		u := str(o, "link", "url", "href")
		if u == "" {
			continue
		}
		title := cmp.Or(Plain(str(o, "title", "name")), Plain(str(o, "media", "website", "site_name")), u)
		text := str(o, "content", "summary", "snippet", "description")
		pages = append(pages, Page{Title: title, URL: u, Text: Clip(Plain(text), PageText), Age: str(o, "publish_date", "date")})
	}
	return pages
}

// GLMError is an MCP server's refusal: its HTTP status, or the
// JSON-RPC error it answered.
type GLMError struct {
	Status int
	Msg    string
}

func (e GLMError) Error() string { return e.Msg }

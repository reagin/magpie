package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/plugin"
)

// ToolsMCPPath is where the plugin tools MCP server is served.
const ToolsMCPPath = "/mcp/magpie/tools"

// ToolsMCPBody is the longest body the server takes: a tool's arguments
// may carry a file's text.
const ToolsMCPBody = 4 << 20

// PluginTools and RunPluginTool are the plugin host's, a test's fakes in
// their place.
var (
	PluginTools   = plugin.Tools
	RunPluginTool = plugin.RunTool
)

// Tool is one plugin tool as the server names it.
type Tool struct {
	Spec string
	plugin.Tool
	Served string // <plugin>_<tool>
}

var UnsafeToolChars = lazyre.New(`[^A-Za-z0-9_-]+`)

// ToolPrefix is the plugin's part of its tools' names: its short name
// (opencode-weather-tools → weather-tools), in the characters MCP clients
// take.
func ToolPrefix(spec string) string {
	p := strings.Trim(UnsafeToolChars.ReplaceAllString(plugin.ShortName(plugin.Name(spec)), "-"), "-_")
	if p == "" {
		p = "plugin"
	}
	if len(p) > 24 {
		p = p[:24]
	}
	return p
}

// ServedTools are the tools of the plugins that are on (namedTools). With
// no plugin on, the plugin host isn't started for it.
func ServedTools(ctx context.Context) ([]Tool, error) {
	if !AnyPluginOn() {
		return nil, nil
	}
	pts, err := PluginTools(ctx)
	if err != nil {
		return nil, err
	}
	return namedTools(pts), nil
}

// cutName is s cut to n bytes at most, where a character begins: a
// plugin's or tool's name may not be ASCII (#2416).
func cutName(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// namedTools are pts' tools, each named <plugin>_<tool> (64 characters at
// most, the limit of some clients), a name two would share told apart by
// a number.
func namedTools(pts []plugin.PluginTools) []Tool {
	var out []Tool
	seen := map[string]bool{}
	for _, pt := range pts {
		pre := ToolPrefix(pt.Spec)
		for _, t := range pt.Tools {
			base := pre + "_" + t.Name
			name := cutName(base, 64)
			for i := 2; seen[name]; i++ {
				suf := "_" + strconv.Itoa(i)
				name = cutName(base, 64-len(suf)) + suf
			}
			seen[name] = true
			out = append(out, Tool{Spec: pt.Spec, Tool: t, Served: name})
		}
	}
	return out
}

// ToolNames are the names the plugin tools MCP server gives pts' tools,
// by spec and the tool's own name, as the Plugins page shows them.
func ToolNames(pts []plugin.PluginTools) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, t := range namedTools(pts) {
		if out[t.Spec] == nil {
			out[t.Spec] = map[string]string{}
		}
		out[t.Spec][t.Name] = t.Served
	}
	return out
}

// AnyPluginOn is whether plugins.json has a plugin that is on: none, and
// there is no tool to list without starting Bun.
var AnyPluginOn = func() bool {
	for _, e := range plugin.Load().Plugins {
		if !e.Off {
			return true
		}
	}
	return false
}

// ToolsMCPOne is where one plugin's tools are served, each by its own
// name, the plugin's short name (ToolPrefix) after it: the address of the
// Library server magpie gives each plugin with tools
// (library/plugin_tools.go), so it can be switched on per agent and put
// behind the MCP hub like any other.
const ToolsMCPOne = ToolsMCPPath + "/"

// PluginToolsBy are the tools of the first plugin that is on that is
// picks, and its spec; none while Plugin tools is off, or no plugin that
// is on is it. With no plugin on, the plugin host isn't started for it.
func PluginToolsBy(ctx context.Context, is func(spec string) bool) (string, []plugin.Tool, error) {
	if !AnyPluginOn() {
		return "", nil, nil
	}
	pts, err := PluginTools(ctx)
	if err != nil {
		return "", nil, err
	}
	for _, pt := range pts {
		if is(pt.Spec) {
			return pt.Spec, pt.Tools, nil
		}
	}
	return "", nil, nil
}

// PluginToolsOf are the tools of the plugin called name (plugin.Name of
// its spec) while it is on and Plugin tools is served: what the MCP hub
// lists for its Library server.
func PluginToolsOf(ctx context.Context, name string) ([]plugin.Tool, error) {
	_, ts, err := PluginToolsBy(ctx, func(spec string) bool { return plugin.Name(spec) == name })
	return ts, err
}

// RunPluginToolOf runs tool of the plugin called name for agent, as the
// MCP hub calls it: the text it answered, or why it couldn't run. The hub
// has held the call to the caller's key limit already.
func RunPluginToolOf(ctx context.Context, name, tool string, args json.RawMessage, agent string) (string, error) {
	spec, ts, err := PluginToolsBy(ctx, func(spec string) bool { return plugin.Name(spec) == name })
	if err != nil {
		return "", fmt.Errorf("magpie couldn't load its plugins: %w", err)
	}
	if !slices.ContainsFunc(ts, func(t plugin.Tool) bool { return t.Name == tool }) {
		return "", fmt.Errorf("the plugin %s isn't on in magpie, or gives no tool %s", name, tool)
	}
	return RunPluginTool(ctx, spec, tool, args, agent)
}

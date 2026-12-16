package claude

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// WaitTool collects a tool result that took longer than an agent's patience.
const WaitTool = "magpie_wait"

type MCPToolResult struct {
	Content []map[string]any `json:"content"`
	IsError bool             `json:"is_error,omitempty"`
	// Tools, when set, is the run's tools from now on: the MCP helper tells
	// Claude Code its list changed, and answers the call once Claude Code
	// has listed them again
	Tools []backend.Tool `json:"tools,omitempty"`
}

// MCPPath is where the Claude subscription bridge's MCP helper hands
// a tool call back: the path, then the run's callback token.
const MCPPath = "/_magpie/claude-mcp/"

// BridgeName is the name the run's Claude Code has a tool of the caller's
// under: the MCP helper's (bridgeTools). Its built-ins are off (--tools
// ""), so a call of the bare name is answered by Claude Code itself with
// "Bash is disabled for this session, in subagents as well as here.",
// which the model takes for a fact and gives up (#958).
func BridgeName(name string) string {
	return "mcp__magpie__" + BridgeToolName(name)
}

// BridgeToolName is the name the MCP helper offers a tool of the caller's
// under. Claude Code takes an MCP tool's name as [A-Za-z0-9_-] only, with
// mcp__magpie__ before it in at most 64: it made "spawn.agent" its
// spawn_agent, which the client never offered (#2649). A name it would
// change, or one ending as a changed name ends, is told apart by a hash of
// it, the same in every run, so a resumed session and a conversation's
// history name the tool as before; DeclaredName maps it back.
//
// A tool of magpie's own MCP server, which the client (Claude Code with
// magpie's Library) already names mcp__magpie__<server>__<tool>, is
// offered under the rest of its name: with the helper's mcp__magpie__
// before it again, the run's model was shown
// mcp__magpie__mcp__magpie__magpie-browser__browser_click, while a
// deferred tool the client named in its text kept the single prefix
// (packinggoods on Discord, 11-01). The model now sees the client's own
// name. A client offering both "mcp__magpie__x" and a bare "x" would
// have the two offered alike, which this doesn't tell apart.
func BridgeToolName(name string) string {
	if rest, ok := strings.CutPrefix(name, "mcp__magpie__"); ok && bridgeToolNameOK.MatchString(rest) && !bridgeToolNameHashed.MatchString(rest) {
		return rest
	}
	if bridgeToolNameOK.MatchString(name) && !bridgeToolNameHashed.MatchString(name) {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	short := bridgeToolNameBad.ReplaceAllString(name, "_")
	if len(short) > 38 {
		short = short[:38]
	}
	return short + "_" + hex.EncodeToString(sum[:6])
}

var (
	bridgeToolNameOK     = lazyre.New(`^[A-Za-z0-9_-]{1,51}$`)
	bridgeToolNameBad    = lazyre.New(`[^A-Za-z0-9_-]`)
	bridgeToolNameHashed = lazyre.New(`_[0-9a-f]{12}$`)
)

// BridgeNames is the caller's name of each of tools by the name the MCP
// helper offers it under, for those that differ (BridgeToolName).
func BridgeNames(tools []ir.Tool) map[string]string {
	names := map[string]string{}
	for _, t := range tools {
		if b := BridgeToolName(t.Name); b != t.Name {
			names[b] = t.Name
		}
	}
	return names
}

// DeclaredName is the caller's name of the tool the run's agent called
// name, by the names it was offered under (BridgeNames).
func DeclaredName(names map[string]string, name string) string {
	if n, ok := names[name]; ok {
		return n
	}
	return name
}

// MagpieServerTool says whether rest, a name the run's agent called with
// mcp__magpie__ cut off, is a tool of magpie's MCP server as the client
// names it after that prefix: <server>__<tool> (the router's names,
// hub_mcp.go). Claude Code's built-ins (WebFetch, WebSearch, CronCreate,
// NotebookEdit…) have no __ in their names, and another MCP server's tool
// is mcp__<server>__<tool> whole.
func MagpieServerTool(rest string) bool {
	return strings.Contains(rest, "__") && !strings.HasPrefix(rest, "mcp__")
}

// OfferedTools is the names of the caller's tools, whose past calls a run
// is told under BridgeName: a conversation told in text with hundreds of
// calls of the bare names had the model call those, not the run's.
func OfferedTools(tools []ir.Tool) map[string]bool {
	offered := make(map[string]bool, len(tools))
	for _, t := range tools {
		offered[t.Name] = true
	}
	return offered
}

// MCPResult is a tool result as an MCP tools/call answers: its text, then
// the images the tool returned as MCP image content, which Claude Code hands
// its model as image blocks. MCP carries an image's bytes only, so one known
// by its URL alone is named in text.
func MCPResult(p ir.Part) MCPToolResult {
	text, failed := p.Text, p.IsError
	if failed && len(p.Images) > 0 {
		// Claude Code drops images from MCP errors. Keep the failure in the
		// result text so Claude Code passes the images through to the model.
		text, failed = "[the tool call ended in an error]\n"+text, false
	}
	content := []map[string]any{{"type": "text", "text": text}}
	for _, im := range p.Images {
		switch {
		case im.Data != "":
			mimeType, data := picture.ClaudeImage(imageMediaType(im), im.Data)
			content = append(content, map[string]any{"type": "image", "data": data, "mimeType": mimeType})
		case im.URL != "":
			content = append(content, map[string]any{"type": "text", "text": "[image: " + im.URL + "]"})
		}
	}
	return MCPToolResult{Content: content, IsError: failed}
}

// imageMediaType is an inline image's type, read from its bytes when the
// client did not say.
func imageMediaType(p ir.Part) string {
	if p.MediaType != "" {
		return p.MediaType
	}
	head := p.Data[:min(len(p.Data), 64)]
	b, _ := base64.StdEncoding.DecodeString(head[:len(head)/4*4])
	return http.DetectContentType(b)
}

// BridgeAdvisorTimeout is how long an advisor model's provider has to
// answer a bridge run's advisor call from when each try goes out, and
// BridgeAdvisorWaitMost how long the whole consultation may take, waits
// for a slot, a rest or an interactive Claude Code start included
// (sideDeadline). Claude Code's MCP client has no 60s default cutoff
// (ToolWaitVars, cleanEnvTTL), and reasoning or interactive
// advisor models routinely take past a minute. The whole stays within
// the ~10 minutes Claude Code waits on a stream that carries only
// keepBridgeHeard's pings.
var BridgeAdvisorTimeout, BridgeAdvisorWaitMost = 5 * time.Minute, 10 * time.Minute

func StillRunning(id, name string) MCPToolResult {
	what := "The tool call"
	if name != "" {
		what = "The " + name + " call"
	}
	return MCPToolResult{Content: []map[string]any{{"type": "text", "text": fmt.Sprintf(
		"%s is still running in the user's environment. Call %s with {\"call\": %q} to wait for its result. Do not make the call again.", what, WaitTool, id)}}}
}

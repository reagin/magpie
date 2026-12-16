package gateway

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// ownToolOn is whether a tool of magpie's own servers can do its work
// now, and so is listed: web_search while something searches,
// analyze_image while a model sees, analyze_video while one watches
// videos, speech_to_text while one turns speech into text,
// text_to_speech while one reads text aloud, generate_image while one
// draws,
// generate_video while one makes videos and generation_result while
// either does. One turned off in Settings is not on either. web_fetch
// and the plugin tools need no model. A client that calls a tool left
// out all the same is told how to set it up.
func ownToolOn(tool string) bool {
	switch tool {
	case mcpserver.SearchTool:
		return canSearch()
	case mcpserver.VisionTool:
		_, ok := seer()
		return ok
	case mcpserver.VideoVisionTool:
		_, ok := videoSeer()
		return ok
	case mcpserver.SpeechToTextTool:
		return AudioModel(catalog.ServesTranscription) != ""
	case mcpserver.TextToSpeechTool:
		return AudioModel(catalog.ServesSpeech) != ""
	case mcpserver.GenerateImageTool:
		_, ok := drawer()
		return ok
	case mcpserver.GenerateVideoTool:
		_, ok := videomaker()
		return ok
	case mcpserver.GenerationResultTool:
		return ownToolOn(mcpserver.GenerateImageTool) || ownToolOn(mcpserver.GenerateVideoTool)
	}
	return true
}

// ownMCP are magpie's own MCP servers that are on now, each while one of
// its tools is, by what they work on: the web, speech, images (and videos),
// then the plugins' tools.
func ownMCP() []mcpserver.OwnMCP {
	out := []mcpserver.OwnMCP{}
	if canSearch() {
		out = append(out, mcpserver.OwnMCP{Name: "magpie-web-search", Title: "Magpie Web Search", Path: mcpserver.SearchPath})
	}
	if ownToolOn(mcpserver.SpeechToTextTool) || ownToolOn(mcpserver.TextToSpeechTool) {
		out = append(out, mcpserver.OwnMCP{Name: mcpserver.SpeechServerName, Title: speechTitle, Path: mcpserver.SpeechPath})
	}
	if ownToolOn(mcpserver.VisionTool) || ownToolOn(mcpserver.VideoVisionTool) {
		out = append(out, mcpserver.OwnMCP{Name: "magpie-vision", Title: visionTitle, Path: mcpserver.VisionPath})
	}
	if ownToolOn(mcpserver.GenerationResultTool) {
		out = append(out, mcpserver.OwnMCP{Name: mcpserver.ImageServerName, Title: "Magpie Image", Path: mcpserver.ImagePath})
	}
	// a note that can't be read says nothing: the server is listed, and its
	// tools/list tells
	if n, err := mcpserver.ToolsOn(); err != nil || n > 0 {
		out = append(out, mcpserver.OwnMCP{Name: "magpie-tools", Title: "Magpie Plugin Tools", Path: mcpserver.ToolsPath})
	}
	return out
}

func (s *Server) ownMCPList(w http.ResponseWriter, r *http.Request) {
	// a gateway key held to some MCP servers is told of those alone
	who := access.Caller(r.Context())
	ss := slices.DeleteFunc(ownMCP(), func(o mcpserver.OwnMCP) bool { ok, _ := who.MCPServer(o.Name); return !ok })
	out := map[string]any{"servers": ss}
	// told only to whom mcpProxy lends the sign-ins
	if local(r) || sharedWith(r) {
		out["signedIn"] = mcpserver.SignedInServers(who)
	}
	writeJSON(w, 200, out)
}

// OwnMCPTools are magpie's own MCP servers that are on now, Magpie
// Browser beside them, each with the names of the tools it lists, for the
// picker of the servers and tools a gateway key may use (wakaka on
// Discord). The plugin tools' server is listed with no tools when they
// can't be read: it can still be given whole.
func OwnMCPTools(ctx context.Context) []mcpserver.OwnServer {
	out := []mcpserver.OwnServer{}
	for _, o := range ownMCP() {
		s := mcpserver.OwnServer{Name: o.Name, Title: o.Title}
		switch o.Name {
		case "magpie-web-search":
			s.Tools = []string{mcpserver.SearchTool, fetchMCPTool}
		case "magpie-vision":
			s.Tools = []string{mcpserver.VisionTool, mcpserver.VideoVisionTool}
		case mcpserver.SpeechServerName:
			s.Tools = []string{mcpserver.SpeechToTextTool, mcpserver.TextToSpeechTool}
		case mcpserver.ImageServerName:
			s.Tools = []string{mcpserver.GenerateImageTool, mcpserver.GenerateVideoTool, mcpserver.GenerationResultTool}
		case "magpie-tools":
			ts, _ := mcpserver.ServedTools(ctx)
			for _, t := range ts {
				s.Tools = append(s.Tools, t.Name)
			}
		}
		s.Tools = slices.DeleteFunc(s.Tools, func(t string) bool { return !ownToolOn(t) })
		out = append(out, s)
	}
	return append(out, mcpserver.OwnServer{Name: "magpie-browser", Title: "Magpie Browser", Tools: []string{"browser"}})
}

// ownTools are the tools of magpie's own servers that need a model, in a
// fixed order for ownState.
var ownTools = []string{mcpserver.SearchTool, mcpserver.VisionTool, mcpserver.GenerateImageTool, mcpserver.GenerateVideoTool, mcpserver.SpeechToTextTool, mcpserver.TextToSpeechTool, mcpserver.VideoVisionTool}

// ownState is which of ownTools are on now, for the hub's Version.
func ownState() string {
	b := make([]byte, len(ownTools))
	for i, t := range ownTools {
		b[i] = '0'
		if ownToolOn(t) {
			b[i] = '1'
		}
	}
	return string(b)
}

func init() { mcpserver.OwnState = ownState }

// OwnToolsOn is whether each of ownTools is listed now, by name, for the
// MCP page's built-in tools.
func OwnToolsOn() map[string]bool {
	out := map[string]bool{}
	for _, t := range ownTools {
		out[t] = ownToolOn(t)
	}
	return out
}

// OwnUnready is why magpie's own server name (Magpie Web Search, Magpie
// Vision, Magpie Speech, Magpie Image) can't answer yet, in English for the
// Library's Discover to say on its row: "" while ownMCP lists it, and for
// any other name. Until then it lists none of the tools that need a model
// (ownToolOn); one called all the same says how to set it up.
func OwnUnready(name string) string {
	switch name {
	case "magpie-web-search":
		switch {
		case canSearch():
			return ""
		}
		return "Nothing searches yet: add a search API in Extensions → MCP → Built-in tools → Web search, or a provider that can search. Until then web_search is not listed"
	case "magpie-vision":
		if ownToolOn(mcpserver.VisionTool) || ownToolOn(mcpserver.VideoVisionTool) {
			return ""
		}
		return unreadyOf(provider.HeldSettings().Vision == "off", settings.Shared().VideoVision == "off", "Image recognition", "Video recognition", "sees images", "watches videos")
	case mcpserver.SpeechServerName:
		if ownToolOn(mcpserver.SpeechToTextTool) || ownToolOn(mcpserver.TextToSpeechTool) {
			return ""
		}
		return unreadyOf(AudioOff(catalog.ServesTranscription), AudioOff(catalog.ServesSpeech), "Speech to text", "Text to speech", "turns speech into text", "reads text aloud")
	case mcpserver.ImageServerName:
		if _, ok := drawer(); ok {
			return ""
		}
		if settings.Shared().ImageGen == "off" {
			return "Image generation is off in Extensions → MCP → Built-in tools: its tools are not listed until a model is picked there"
		}
		return "No model that draws images or makes videos is set up yet: it does once a provider with such a model is added, and lists no tool until then"
	}
	return ""
}

// unreadyOf is why a server of two tools, a and b, lists neither: each
// turned off in Settings (aOff, bOff) or with no model that does what it
// does (aDoes, bDoes).
func unreadyOf(aOff, bOff bool, a, b, aDoes, bDoes string) string {
	const where = "Extensions → MCP → Built-in tools"
	switch {
	case aOff && bOff:
		return a + " and " + strings.ToLower(b) + " are off in " + where + ": their tools are not listed until a model is picked there"
	case aOff:
		return a + " is off in " + where + ", and no model that " + bDoes + " is set up yet: no tool is listed until a model is picked there or a provider with one is added"
	case bOff:
		return b + " is off in " + where + ", and no model that " + aDoes + " is set up yet: no tool is listed until a model is picked there or a provider with one is added"
	}
	return "No model that " + aDoes + " or " + bDoes + " is set up yet: it does once a provider with one is added, and lists no tool until then"
}

package wire

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// The output items a Responses upstream can answer with, and what a
// translated reply does with each. A call left out of a translated reply
// was a turn Codex read as done: the upstream's apply_patch, a
// custom_tool_call, never reached it, response.completed did, and Codex
// stopped with the patch unwritten (Axel Burks on Discord, 0.1.6012: a
// vendor's model through a plugin, translated for Codex's web_search).
// Every kind is given, or left out on purpose; a call the client would
// run that magpie can't give it ends the reply with an error, never as a
// reply with nothing more to do.
type itemFate int

const (
	// ItemGiven: the client is given it (text, reasoning, a call, a search)
	ItemGiven itemFate = iota + 1
	// ItemServer: a tool the upstream ran itself; what it found is in
	// what the model says after it
	ItemServer
	// ItemClientOnly: a call of a tool the client runs that magpie
	// translates for no client (OpenAI's own local shell and computer
	// tools, an MCP approval): left out, the turn would end unrun
	ItemClientOnly
)

// ResponsesItemFate is the fate of every output item kind the decoder
// knows. One not here is an upstream's own, assumed to have run there;
// a reply of nothing else ends with an error rather than as an empty one.
var ResponsesItemFate = map[string]itemFate{
	"message":               ItemGiven,
	"reasoning":             ItemGiven,
	"function_call":         ItemGiven,
	"custom_tool_call":      ItemGiven, // as a function_call taking {"input"} (asFunctionCall)
	"tool_search_call":      ItemGiven, // Codex's own search, run by Codex; a server's is ItemServer
	"web_search_call":       ItemGiven, // as the search it ran (KSearch)
	"tool_search_output":    ItemServer,
	"file_search_call":      ItemServer,
	"code_interpreter_call": ItemServer,
	"image_generation_call": ItemServer,
	"mcp_call":              ItemServer,
	"mcp_list_tools":        ItemServer,
	"x_search_call":         ItemServer, // xAI's
	"compaction":            ItemServer,
	"local_shell_call":      ItemClientOnly,
	"shell_call":            ItemClientOnly,
	"apply_patch_call":      ItemClientOnly,
	"computer_call":         ItemClientOnly,
	"mcp_approval_request":  ItemClientOnly,
}

// CustomCall is a custom_tool_call the upstream is streaming, given on as
// a function_call: its input so far, and whether the head of its
// arguments ({"input":") went out.
type CustomCall struct {
	ItemID string
	Index  *int
	Input  strings.Builder
	Begun  bool
}

// CustomArgsHead is how a custom call's arguments begin, as the request
// offered the tool (customSchema): its input, as a JSON string, is what
// follows.
const CustomArgsHead = `{"input":"`

// CustomArgs is a custom call's whole input as the arguments of the
// function it was offered as.
func CustomArgs(input string) string {
	return CustomArgsHead + fastjson.Inner(input) + `"}`
}

// ResponsesArgsOf is a call's arguments as a function_call's string: a string
// as it is, an object (a tool_search_call's) as its JSON.
func ResponsesArgsOf(raw json.RawMessage) rArgs {
	var a rArgs
	if len(raw) > 0 {
		a.UnmarshalJSON(raw)
	}
	return a
}

func KindsSaid(kinds []string) string {
	seen := map[string]int{}
	var order []string
	for _, k := range kinds {
		if seen[k] == 0 {
			order = append(order, k)
		}
		seen[k]++
	}
	var parts []string
	for _, k := range order {
		if seen[k] > 1 {
			parts = append(parts, k+" ×"+strconv.Itoa(seen[k]))
		} else {
			parts = append(parts, k)
		}
	}
	return strings.Join(parts, ", ")
}

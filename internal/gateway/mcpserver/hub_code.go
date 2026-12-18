package mcpserver

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// HubCodeTool is code mode's tool; a tool of the hub's is <server>__<tool>,
// so it is never one of its tools' names.
const HubCodeTool = "run_code"

// HubCodeWait is how long a script runs in all, its calls included: under
// the 60s an MCP client gives a call, as HubCallWait is. A script with a
// tool of a server given longer (HubTool.Wait) runs as long as that
// server's call may (HubCodeBudget).
var HubCodeWait = HubCallWait

// HubCodeBudget is how long a script against ts runs in all: HubCodeWait,
// or the longest call timeout among their servers, so a script is never
// ended before a call of its own tools may be; HubCodeBudgetMax at most (a
// server given a day held every script's process a day).
func HubCodeBudget(ts []NamedTool) time.Duration {
	d := HubCodeWait
	for _, t := range ts {
		d = max(d, t.Wait)
	}
	return min(d, HubCodeBudgetMax)
}

// HubCodeBudgetMax is the longest a script runs.
var HubCodeBudgetMax = time.Hour

// HubCodeRunning is how many scripts run at once, each in a process of
// its own, whoever runs them; one more waits HubCodeQueue for a turn.
var (
	HubCodeRunning = 4
	HubCodeQueue   = 30 * time.Second
)

// HubCodeCalls is how many tool calls one script makes at most, and
// HubCodeAtOnce how many run at the same time.
const (
	HubCodeCalls  = 100
	HubCodeAtOnce = 8
)

// HubCodeMax is how many characters of what a script returns and logs go
// back to the model.
const HubCodeMax = 40000

// HubCodeHeap is how far the heap of a script's process may grow before
// it is ended, and the interpreter's own memory limit: a builtin that
// allocates past its count still ends with the process.
var HubCodeHeap uint64 = 512 << 20

// HubCodeHelper is the program a script runs in, started as
// coderun.Command: magpie itself when empty (coderun.Run).
var HubCodeHelper string

// HubCodeOn is whether the router gives agent run_code beside its tools.
func HubCodeOn(n int) bool {
	return n > 0 && !settings.Shared().RouterNoCode
}

// HubCodeSay is what the instructions add when the router gives run_code.
const HubCodeSay = " " + HubCodeTool + " runs JavaScript that calls these tools and gives back only what it returns: several calls, or the part of an answer you need, in one step."

// HubCodeSpec is run_code as tools/list gives it, its description after
// where; onDemand says the tools' parameters come from find_tools.
func HubCodeSpec(where string, onDemand bool, wait time.Duration) map[string]any {
	pre := ""
	if where != "" {
		pre = "[" + where + "] "
	}
	params := "Each tool's parameters are its inputSchema."
	if onDemand {
		params = HubFindTool + " gives each tool's name and parameters."
	}
	return map[string]any{
		"name":  HubCodeTool,
		"title": "Run code with the tools",
		"description": pre + "Runs JavaScript that calls this server's tools, and gives back only what the code returns and console.logs. " +
			"Use it for several tool calls in one step (one after another, in a loop, or at once with Promise.all), or to keep only the part of a tool's answer you need. " +
			"Each tool is an async function on `tools`, by its name: `const r = await tools[\"github__search_issues\"]({q: \"bug\"})` (also tools.github__search_issues, with - as _). " + params + " " +
			"A tool gives back its structured result, else its text (parsed when it is JSON); a tool's error is thrown. " +
			"The code is the body of an async function: `return` the result. Plain JavaScript only: no require, import, fetch, files or timers. " +
			fmt.Sprintf("At most %d tool calls and %s in all.", HubCodeCalls, hubSecs(wait)),
		"inputSchema": json.RawMessage(`{"type":"object","properties":{` +
			`"code":{"type":"string","description":"JavaScript, the body of an async function; return what you need"},` +
			`"args":{"type":"object","description":"Inputs the code reads as the object args"}` +
			`},"required":["code"]}`),
	}
}

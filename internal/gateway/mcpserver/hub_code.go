package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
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
// ended before a call of its own tools may be.
func HubCodeBudget(ts []NamedTool) time.Duration {
	d := HubCodeWait
	for _, t := range ts {
		d = max(d, t.Wait)
	}
	return d
}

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

// HubSkill is a skill of the Library's with code, given to an agent: a
// code.js beside its SKILL.md whose default export is an async function.
// run_code runs it as skills.<name>(args), calling the same tools.
type HubSkill struct {
	Name, About string
	Code        string
}

// HubSkills is a Hub that also gives an agent's skills with code and
// saves a script that ran as a new one (library/mcp_hub.go).
type HubSkills interface {
	// Skills are agent's skills with code: those it is given, every one
	// for agent "" (HubMCPAll's)
	Skills(agent string) []HubSkill
	// SaveSkill makes a skill of the user's called name in the Library,
	// given to agent, with about as its description and code as its
	// code.js. It never writes over a skill or a folder that is there.
	SaveSkill(agent, name, about, code string) error
}

// HubSkillsOf are agent's skills with code: none when the hub keeps no
// skills.
func HubSkillsOf(agent string) []HubSkill {
	if h, ok := MCPHub.(HubSkills); ok {
		return h.Skills(agent)
	}
	return nil
}

// hubSkillKey is skill name n as a script calls it: - as _.
func hubSkillKey(n string) string { return strings.ReplaceAll(n, "-", "_") }

// hubSkillsSay is how many skills run_code's description names, and
// hubSkillsAbout how much of each one's description it gives.
const (
	hubSkillsSay   = 30
	hubSkillsAbout = 200
)

// hubSkillFile is the code.js of a script saved as a skill (save_as): an
// async function of args whose body is the script.
func hubSkillFile(code string) string {
	return "// Saved from magpie's run_code. It runs there as skills.<name>(args),\n" +
		"// calling the MCP router's tools as tools.<server>__<tool>(args).\n" +
		"export default async (args) => {\n" + strings.TrimRight(code, "\n") + "\n}\n"
}

// HubCodeSpec is run_code as tools/list gives it, its description after
// where; onDemand says the tools' parameters come from find_tools, and
// skills are the agent's skills with code.
func HubCodeSpec(where string, onDemand bool, skills []HubSkill, wait time.Duration) map[string]any {
	pre := ""
	if where != "" {
		pre = "[" + where + "] "
	}
	params := "Each tool's parameters are its inputSchema."
	if onDemand {
		params = HubFindTool + " gives each tool's name and parameters."
	}
	return map[string]any{
		"name": HubCodeTool,
		"description": pre + "Runs JavaScript that calls this server's tools, and gives back only what the code returns and console.logs. " +
			"Use it for several tool calls in one step (one after another, in a loop, or at once with Promise.all), or to keep only the part of a tool's answer you need. " +
			"Each tool is an async function on `tools`, by its name: `const r = await tools[\"github__search_issues\"]({q: \"bug\"})` (also tools.github__search_issues, with - as _). " + params + " " +
			"A tool gives back its structured result, else its text (parsed when it is JSON); a tool's error is thrown. " +
			"The code is the body of an async function: `return` the result. Plain JavaScript only: no require, import, fetch, files or timers. " +
			fmt.Sprintf("At most %d tool calls and %s in all.", HubCodeCalls, hubSecs(wait)) +
			hubSkillsLine(skills) +
			" To keep code that worked for next time, run it with save_as: it is saved as a skill of the user's, skills.<name>(args), that reads its inputs from `args`.",
		"inputSchema": json.RawMessage(`{"type":"object","properties":{` +
			`"code":{"type":"string","description":"JavaScript, the body of an async function; return what you need"},` +
			`"args":{"type":"object","description":"Inputs the code reads as the object args"},` +
			`"save_as":{"type":"object","description":"Also save the code, when it runs without an error, as a skill of the user's for skills.<name>(args) later","properties":{"name":{"type":"string","description":"lowercase words joined by -"},"description":{"type":"string","description":"what it does and when to use it, and the args it takes"}},"required":["name","description"]}` +
			`},"required":["code"]}`),
	}
}

// hubSkillsLine is what run_code's description says of skills, the
// agent's skills with code.
func hubSkillsLine(skills []HubSkill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(" The user's skills with code are async functions on `skills`, each given one object of args, calling the same tools:")
	for i, k := range skills {
		if i == hubSkillsSay {
			fmt.Fprintf(&b, " and %d more", len(skills)-i)
			break
		}
		if i > 0 {
			b.WriteString(";")
		}
		fmt.Fprintf(&b, " skills.%s", hubSkillKey(k.Name))
		about := strings.Join(strings.Fields(k.About), " ")
		if r := []rune(about); len(r) > hubSkillsAbout {
			about = string(r[:hubSkillsAbout]) + "…"
		}
		if about != "" {
			b.WriteString(" (" + about + ")")
		}
	}
	b.WriteString(".")
	return b.String()
}

// HubCodeSave is res, what a script gave back, with what became of its
// save_as: the script saved as the skill name when it ran without an
// error.
func HubCodeSave(res any, agent, name, about, code string) any {
	m, _ := res.(map[string]any)
	if m == nil {
		return res
	}
	var say string
	h, ok := MCPHub.(HubSkills)
	if failed, _ := m["isError"].(bool); failed {
		say = "Not saved as a skill: the code didn't run without an error."
	} else if !ok {
		say = "Not saved as a skill: this router keeps no skills."
	} else if err := h.SaveSkill(HubAgentOf(agent), name, about, hubSkillFile(code)); err != nil {
		say = "Not saved as a skill: " + err.Error()
	} else {
		say = fmt.Sprintf("Saved as the skill %s: skills.%s(args) runs it from now on.", name, hubSkillKey(name))
	}
	content, _ := m["content"].([]any)
	m["content"] = append(content, map[string]any{"type": "text", "text": say})
	return m
}

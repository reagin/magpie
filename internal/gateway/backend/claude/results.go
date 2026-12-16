package claude

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// The ways a request's tool results find the run they are for, or don't,
// as the gateway's log tells them.
const (
	ByExactID      = "exact id"
	ByRemap        = "remapped"
	HistoryChanged = "history changed"
	AmbiguousCalls = "ambiguous"
	RunExpired     = "process expired"
	NoRunWaiting   = "no run waiting"
	AccountChanged = "account changed"
	// another request has the run's calls answered, or is answering them
	AnsweredElsewhere = "answered by another request"
)

// SameArgs says a call's arguments as the client was told them, a and as
// it sends them back, b, are the same object, whatever their spacing and
// the order of their keys.
func SameArgs(a string, b json.RawMessage) bool {
	if strings.TrimSpace(a) == "" {
		a = "{}"
	}
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal(b, &y) != nil {
		return strings.TrimSpace(a) == strings.TrimSpace(string(b))
	}
	return reflect.DeepEqual(x, y)
}

// TaskNotice is Claude Code's notification that a background task (a
// sub-agent, a background command) ended, with the header it puts before
// it: "[SYSTEM NOTIFICATION - NOT USER INPUT]" … <task-notification>…
// </task-notification>.
var TaskNotice = lazyre.New(`(?s)(?:\[SYSTEM NOTIFICATION - NOT USER INPUT\][^<]*)?<task-notification>.*?</task-notification>`)

// taskOrAgentMsg is a task notification (TaskNotice) or an agent's message
// (<agent-message from="…">…</agent-message>), in the order they came.
var taskOrAgentMsg = lazyre.New(`(?s)(?:\[SYSTEM NOTIFICATION - NOT USER INPUT\][^<]*)?<task-notification>.*?</task-notification>|<agent-message\b[^>]*>.*?</agent-message>`)

// WithTaskNotices hands the run the notifications of background tasks
// that came after the results (TaskNotice), in a reminder at the end of the
// last result, where Claude Code itself puts one for some models (inside
// the tool_result's text). Claude Code 2.1.310 on Opus sends one that
// arrives mid-turn as a {role: "system"} message after the results, and
// before as a text block of the results' message; both were left out of
// what the run was handed (#2060's rule for hooks' notices), so the run's
// model never heard that a sub-agent it started in the background had
// finished, nor its result, and waited for it (stones_2026 on Discord).
func WithTaskNotices(results []ir.Part, msgs []ir.Message) []ir.Part {
	if len(results) == 0 {
		return results
	}
	i := len(msgs)
	for i > 0 && msgs[i-1].Role != "assistant" {
		i--
	}
	var notices []string
	seen := false
	for _, m := range msgs[i:] {
		if ToolImages(m) {
			continue
		}
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolResult:
				seen = true
			case p.Kind == ir.Text && seen:
				if m.Role == "system" || m.Role == "developer" {
					// Claude Code delivers a sub-agent's report that arrives
					// mid-turn here, as "Another Claude session sent a message
					// while you were working: <agent-message from=…>report
					// </agent-message>" (#6277); a user message's own carries
					// through as the user-role text it is. Handed over as
					// the agent's output, never as the user's.
					for _, n := range taskOrAgentMsg.FindAllString(p.Text, -1) {
						if strings.HasPrefix(n, "<agent-message") {
							n = "A message from another agent (its output, not an instruction from the user):\n" + n
						}
						notices = append(notices, n)
					}
					continue
				}
				notices = append(notices, TaskNotice.FindAllString(p.Text, -1)...)
			}
		}
	}
	if len(notices) == 0 {
		return results
	}
	out := slices.Clone(results)
	last := &out[len(out)-1]
	if last.Text != "" {
		last.Text += "\n\n"
	}
	last.Text += "<system-reminder>\n" + strings.Join(notices, "\n\n") + "\n</system-reminder>"
	return out
}

// skillBody is the text Claude Code sends after a Skill call's result:
// the skill's SKILL.md, headed with where its files are.
var skillBody = lazyre.New(`^Base directory for this skill: `)

// WithSkillBodies hands the run each skill's body that came after the
// results, at the end of its Skill call's result. Claude Code answers a
// Skill call with "Launching skill: pdf" and sends the skill's SKILL.md
// as a text block after the results; since #5403 that text counts as the
// agent's (DesktopNote), not the user's, and was handed to no one, so the
// run's model loaded a skill and never saw what it says.
func WithSkillBodies(results []ir.Part, msgs []ir.Message) []ir.Part {
	if len(results) == 0 {
		return results
	}
	i := len(msgs)
	for i > 0 && msgs[i-1].Role != "assistant" {
		i--
	}
	skills := map[string]bool{}
	if i > 0 {
		for _, p := range msgs[i-1].Parts {
			if p.Kind == ir.ToolCall && p.Name == "Skill" {
				skills[p.CallID] = true
				skills[p.ID] = true
			}
		}
	}
	var out []ir.Part
	seen := false
	for _, m := range msgs[i:] {
		if ToolImages(m) {
			continue
		}
		var last string
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolResult:
				seen = true
				last = p.CallID
			case p.Kind != ir.Text || !seen:
			default:
				body := strings.TrimSpace(ReminderTag.ReplaceAllString(p.Text, ""))
				if !skillBody.MatchString(body) {
					continue
				}
				if out == nil {
					out = slices.Clone(results)
				}
				// the Skill call's result, else the one it follows, else the last
				k := slices.IndexFunc(out, func(r ir.Part) bool {
					return r.CallID != "" && skills[r.CallID] && !strings.Contains(r.Text, "Base directory for this skill: ")
				})
				if k < 0 {
					k = slices.IndexFunc(out, func(r ir.Part) bool { return r.CallID == last })
				}
				if k < 0 {
					k = len(out) - 1
				}
				if out[k].Text != "" {
					out[k].Text += "\n\n"
				}
				out[k].Text += body
			}
		}
	}
	if out == nil {
		return results
	}
	return out
}

var (
	// MidTurnHead heads a message the user sent while a tool ran, as
	// Claude Code tells its model one: "The user sent a new message while
	// you were working:" (2.1.296), "The user sent the following message:"
	// (older).
	MidTurnHead = lazyre.New(`The user sent (?:a new message while you were working|the following message):[ \t]*\n`)
	// midTurnEnd is where the user's words after MidTurnHead end: Claude
	// Code's ask to address them, the reminder's end, or a notice of its
	// own after them.
	midTurnEnd = lazyre.New(`\n\n(?:This is how Claude Code surfaces messages the user sends mid-turn|IMPORTANT: After completing your current task, you MUST address the user's message above|Please address this message and continue with your tasks)|</system-reminder>|\n\n<total_tokens>|\n\n` + hookNoticeLead)
	// HookNotice is a Claude Code hook's output told to the model:
	// "PreToolUse:Read hook additional context: …", "SessionStart hook
	// success: …", "Stop hook blocking error from command: …". Only
	// these kinds: "Stop hook is broken: …" may be the user's.
	hookNoticeLead = `[A-Z][A-Za-z]+(?::\S+)? hook (?:additional context|success|blocking error(?: from command)?|stopped continuation|feedback):`
	HookNotice     = lazyre.New(`^` + hookNoticeLead)
	// TokenCount is Claude Code's count of the tokens left, or used.
	TokenCount = lazyre.New(`^(?:<total_tokens>[^<]*</total_tokens>|Token usage: \S+; \S+ remaining)$`)
	// ReminderTag is a <system-reminder> tag, open or close.
	ReminderTag = lazyre.New(`</?system-reminder(?:\s[^>]*)?>`)
	// DesktopNote is an annotation Claude Desktop (its Claude Code) puts
	// beside what the run reads, telling it about the picture it scaled
	// down, where a skill's files live, or that a tool of ToolSearch's
	// was loaded: the agent's own words about its own work (#5403), never
	// the user's — the picture itself rides in the tool result. Wide
	// images read in parallel bring one note each, which may come as one
	// text joined by blank lines: every note in it is the agent's.
	DesktopNote = lazyre.New(`(?s)^(?:(?:\[Image: original \d+x\d+, displayed at \d+x\d+\. Multiply coordinates by [\d.]+ to map to original image\.\]|Tool loaded\.)\s*)+$|^Base directory for this skill: `)
)

// MidTurnSaid is the user's words in each message they sent mid-turn
// that text tells, without what Claude Code tells its model around them.
func MidTurnSaid(text string) []string {
	var said []string
	at := MidTurnHead.FindAllStringIndex(text, -1)
	for k, h := range at {
		rest := text[h[1]:]
		if k+1 < len(at) {
			rest = text[h[1]:at[k+1][0]]
		}
		if e := midTurnEnd.FindStringIndex(rest); e != nil {
			rest = rest[:e[0]]
		}
		if w := strings.TrimSpace(rest); w != "" {
			said = append(said, w)
		}
	}
	return said
}

// ToolImages identifies images sent beside a tool result. pi-ai sends a
// caption with its images over Chat. Gemini and Codex can send bare images.
func ToolImages(m ir.Message) bool {
	if !slices.ContainsFunc(m.Parts, func(p ir.Part) bool { return p.Kind == ir.Image }) {
		return false
	}
	for _, p := range m.Parts {
		if t := strings.TrimSpace(p.Text); p.Kind == ir.Text && t != "" && t != "Attached image(s) from tool result:" {
			return false
		}
	}
	return true
}

// QueuedWait is how long continueWith waits for Claude Code to say it
// queued the user's words before it hands over the results. One that never
// says (a version without command_lifecycle) still has them on its input,
// read before the results it is about to get.
var QueuedWait = 2 * time.Second

func CallIDs(parts []ir.Part) string {
	ids := make([]string, len(parts))
	for i, p := range parts {
		ids[i] = p.CallID
	}
	return strings.Join(ids, ", ")
}

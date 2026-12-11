package gateway

import (
	"bytes"
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// What a reply says of the tools it called, and which turn and folder a
// request is of: read as a reply streams, for the trace and Codex.

// toolScan sees whether a reply going to the agent asks it to run a tool,
// in any of the wire formats: an Anthropic tool_use block or stop_reason,
// a Chat finish_reason of tool_calls (function_call before it), a
// Responses output item a client runs, a Gemini functionCall part. Only a
// JSON value is looked at ("type":"tool_use"), never a key, as a Chat
// delta may hold "tool_calls":[] with none; a string's escaped quotes
// (\"tool_use\") never match.
//
// It sees too whether the reply ended unfinished (#4866, emo172): an error
// event under a 200 (Anthropic's and Responses' "type":"error", Chat's and
// Gemini's "error":{…}), a Responses reply failed or incomplete, a reply
// cut at its length (max_tokens, length, MAX_TOKENS); and whether the
// agent went away before the reply's last event, Esc or a closed window.
// None of these is the task done, whatever status the request ends with.
type toolScan struct {
	tail  []byte
	saw   bool
	cut   bool            // the reply said it ended unfinished
	ended bool            // the reply's last event, or a stop reason, went by
	ctx   context.Context // the agent's request: done when it went away
}

var toolValues = [][]byte{
	[]byte(`"tool_use"`), []byte(`"tool_calls"`), []byte(`"function_call"`),
	[]byte(`"custom_tool_call"`), []byte(`"local_shell_call"`), []byte(`"shell_call"`),
	[]byte(`"apply_patch_call"`), []byte(`"computer_call"`), []byte(`"mcp_approval_request"`),
}

var geminiCall = []byte(`"functionCall"`)

// replyMark is a member of a reply's JSON: a key and how its value starts.
// The key is matched with its quotes, so a key a string holds, escaped
// (\"type\"), never matches.
type replyMark struct{ key, value []byte }

func mark(key, value string) replyMark { return replyMark{[]byte(key), []byte(value)} }

// cutMarks say a reply ended unfinished, in each wire format.
var cutMarks = []replyMark{
	mark(`"type"`, `"error"`), // Anthropic's and Responses' error event
	mark(`"type"`, `"response.failed"`), mark(`"type"`, `"response.incomplete"`), mark(`"type"`, `"response.cancelled"`),
	mark(`"error"`, `{`), // Chat's and Gemini's error, a failed response's; a success has "error":null
	mark(`"stop_reason"`, `"max_tokens"`), mark(`"stop_reason"`, `"model_context_window_exceeded"`),
	mark(`"finish_reason"`, `"length"`), mark(`"finishReason"`, `"MAX_TOKENS"`),
}

// endMarks say a reply got to its end; a cut one ends it too.
var endMarks = []replyMark{
	mark(`"type"`, `"response.completed"`), mark(`"type"`, `"message_stop"`),
	mark(`"stop_reason"`, `"`), mark(`"finish_reason"`, `"`), mark(`"finishReason"`, `"`),
}

// clientTool is a Responses item Codex runs itself that isn't one of
// toolValues: a tool_search_call it runs ("execution":"client"), which a
// search the backend ran itself doesn't say.
var clientTool = mark(`"execution"`, `"client"`)

func (s *toolScan) add(p []byte) {
	if s == nil || len(p) == 0 || s.saw && s.cut {
		return
	}
	b := append(s.tail, p...)
	s.saw = s.saw || toolIn(b) || marked(b, clientTool)
	if !s.cut {
		for _, m := range cutMarks {
			if marked(b, m) {
				s.cut, s.ended = true, true
				break
			}
		}
	}
	if !s.ended {
		for _, m := range endMarks {
			if marked(b, m) {
				s.ended = true
				break
			}
		}
		s.ended = s.ended || fastjson.BodyHas(b, "data: [DONE]") || fastjson.BodyHas(b, "data:[DONE]") ||
			fastjson.BodyHas(b, "event: message_stop") || fastjson.BodyHas(b, "event:message_stop")
	}
	keep := min(len(b), 64) // longer than any value with its colon and spaces
	s.tail = append(s.tail[:0:0], b[len(b)-keep:]...)
}

// marked reports whether b holds m's key, a colon and a value starting as
// m's does, with any spaces between.
func marked(b []byte, m replyMark) bool {
	for i := 0; ; {
		j := fastjson.BodyIndexBytes(b[i:], m.key)
		if j < 0 {
			return false
		}
		i += j + len(m.key)
		rest := bytes.TrimLeft(b[i:], " \t\r\n")
		if len(rest) == 0 || rest[0] != ':' {
			continue
		}
		if bytes.HasPrefix(bytes.TrimLeft(rest[1:], " \t\r\n"), m.value) {
			return true
		}
	}
}

func toolIn(b []byte) bool {
	for _, v := range toolValues {
		for i := 0; ; {
			j := fastjson.BodyIndexBytes(b[i:], v)
			if j < 0 {
				break
			}
			at := i + j
			if k := bytes.TrimRight(b[:at], " \t\r\n"); len(k) > 0 && k[len(k)-1] == ':' {
				return true
			}
			i = at + 1
		}
	}
	for i := 0; ; {
		j := fastjson.BodyIndexBytes(b[i:], geminiCall)
		if j < 0 {
			return false
		}
		at := i + j + len(geminiCall)
		if k := bytes.TrimLeft(b[at:], " \t\r\n"); len(k) > 0 && k[0] == ':' {
			return true
		}
		i = at
	}
}

// called reports whether the reply called a tool; false for a nil scan.
func (s *toolScan) called() bool { return s != nil && s.saw }

// unfinished reports whether the reply ended without the task done: it said
// it failed or was cut, or the agent went away before its end; false for a
// nil scan.
func (s *toolScan) unfinished() bool {
	return s != nil && (s.cut || s.ctx != nil && s.ctx.Err() != nil && !s.ended)
}

// TurnFolder is the last part of a folder, for a notification.
func TurnFolder(dir string) string {
	dir = strings.TrimRight(strings.ReplaceAll(dir, `\`, "/"), "/")
	if dir == "" {
		return ""
	}
	return filepath.Base(filepath.FromSlash(dir))
}

// agentTurnOf says whether a request is of its agent's turn, with the scan its
// reply goes through when it is: not one the agent makes on the side
// (kind) or a Claude Code subagent's.
func agentTurnOf(r *http.Request, kind string) (bool, *toolScan) {
	if sub, _ := subagentOf(r.Header); kind != "" || sub != "" {
		return false, nil
	}
	return true, &toolScan{ctx: r.Context()}
}

// dirOf reads the folder body says its agent works in, when asked.
func dirOf(proto provider.Protocol, body []byte) func() string {
	return func() string {
		return factsOf(proto, body).dir
	}
}

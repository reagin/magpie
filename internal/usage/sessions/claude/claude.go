package claude

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

var (
	Assistant = []byte(`"type":"assistant"`)
	User      = []byte(`"type":"user"`)
	Title     = []byte(`"type":"ai-title"`)
	Custom    = []byte(`"type":"custom-title"`)
	Summary   = []byte(`"type":"summary"`)
	Cwd       = []byte(`"cwd":"`)
	Entry     = []byte(`"entrypoint":"`)
	Fork      = []byte(`"fork-context-ref"`)
)

var (
	Message = []byte(`"message":{`)
	Attach  = []byte(`"attachment":{`)
	Role    = []byte(`"role":"`)
	Model   = []byte(`"model":"`)
	ID      = []byte(`"id":"`)
	Usage   = []byte(`"usage":{`)
	Session = []byte(`"sessionId":"`)
	Top     = []byte(`{"type":"`)
)

var Sidechain = []byte(`"isSidechain":true`)

// Link notes a message of the file's own conversation by its uuid, the
// first as Root and the last as Leaf. Claude Code copies a conversation
// into a new file under the same uuids when it forks one (--fork-session,
// /branch) or moves it to a background session, so a file whose Leaf
// another file holds is a copy of that one's conversation (ccCopies). The
// uuid is the line's own: a tool's input or result can hold one too.
func Link(s *store.State, h, b []byte, main bool) {
	if !main || bytes.Contains(h, Sidechain) {
		return
	}
	if u := gjson.GetBytes(b, "uuid"); u.Type == gjson.String {
		s.Link(u.String())
	}
}

var RelocatedCwd = []byte(`"relocatedCwd":"`)

// InProject reports whether dir is the name Claude Code gives cwd's
// project folder: cwd with each UTF-16 unit not a letter or digit as "-",
// past 200 of them cut and a hash added.
func InProject(dir, cwd string) bool {
	n := Slug(cwd)
	if len(n) <= 200 {
		return dir == n
	}
	return strings.HasPrefix(dir, n[:200]+"-")
}

var (
	ccContent = []byte(`"content":`)
	ccResult1 = []byte(`[{"tool_use_id"`)
	ccResult2 = []byte(`[{"type":"tool_result"`)
	ToolUse   = []byte(`{"type":"tool_use"`)
)

// ToolResult tells a user message that is a tool's result from its head.
func ToolResult(msg []byte) bool {
	i := bytes.Index(msg, ccContent)
	if i < 0 {
		return false
	}
	c := msg[i+len(ccContent):]
	return bytes.HasPrefix(c, ccResult1) || bytes.HasPrefix(c, ccResult2)
}

// ObjectEnd is the length of the JSON object b starts with, or -1 when
// it doesn't close. It only matches brackets outside strings; the object
// is checked when it is decoded. A json.Decoder over the rest of the line
// copied all of it, for each tool block and each usage: the most a cold
// start allocated (1.6 GB of 11.6 GB in its first 2 minutes).
func ObjectEnd(b []byte) int {
	if len(b) == 0 || b[0] != '{' {
		return -1
	}
	depth, in := 0, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case in:
			if c == '\\' {
				i++
			} else if c == '"' {
				in = false
			}
		case c == '"':
			in = true
		case c == '{' || c == '[':
			depth++
		case c == '}' || c == ']':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// ccReply counts a reply's usage: its model and id lead the message, its
// usage follows the content.
type ccOuter struct {
	Ts        time.Time
	HasTS     bool
	Cwd       string
	Entry     string
	SessionID string
	UUID      string
	ReqID     string
}

func decodeCCString(raw []byte) string {
	if len(raw) <= 2 {
		return ""
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return string(inner)
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// ScanOuter reads a Claude Code JSONL entry's top-level timestamp,
// cwd/entrypoint/sessionId, uuid and requestId in a single SIMD string-skipping
// pass so large message payloads are not rescanned for each absent key.
func ScanOuter(b []byte, wantCwd, wantID, wantUUID, wantReqID bool) (ccOuter, bool) {
	var o ccOuter
	i := store.SkipJSONSpace(b, 0)
	if i >= len(b) || b[i] != '{' {
		return o, false
	}
	i = store.SkipJSONSpace(b, i+1)
	if i < len(b) && b[i] == '}' {
		return o, true
	}
	var tsRaw, cwdRaw, entryRaw, idRaw, uuidRaw, reqRaw []byte
	sawUUID, sawReq := false, false
	for {
		if i >= len(b) || b[i] != '"' {
			return o, false
		}
		kEnd, ok := store.SkipJSONString(b, i)
		if !ok {
			return o, false
		}
		key := b[i+1 : kEnd-1]
		if bytes.IndexByte(key, '\\') >= 0 {
			return o, false
		}
		i = store.SkipJSONSpace(b, kEnd)
		if i >= len(b) || b[i] != ':' {
			return o, false
		}
		vStart := store.SkipJSONSpace(b, i+1)
		vEnd, ok := store.SkipJSONValue(b, vStart)
		if !ok {
			return o, false
		}
		isStr := b[vStart] == '"'
		switch string(key) {
		case "timestamp":
			if isStr {
				tsRaw = b[vStart:vEnd]
			}
		case "cwd":
			if wantCwd && isStr {
				cwdRaw = b[vStart:vEnd]
			}
		case "entrypoint":
			if wantCwd && isStr {
				entryRaw = b[vStart:vEnd]
			}
		case "sessionId":
			if wantID && isStr {
				idRaw = b[vStart:vEnd]
			}
		case "uuid":
			if wantUUID && !sawUUID {
				sawUUID = true
				if isStr {
					uuidRaw = b[vStart:vEnd]
				}
			}
		case "requestId":
			if wantReqID && !sawReq {
				sawReq = true
				if isStr {
					reqRaw = b[vStart:vEnd]
				}
			}
		}
		i = store.SkipJSONSpace(b, vEnd)
		if i < len(b) && b[i] == ',' {
			i = store.SkipJSONSpace(b, i+1)
			continue
		}
		if i < len(b) && b[i] == '}' {
			if store.SkipJSONSpace(b, i+1) != len(b) {
				return o, false
			}
			break
		}
		return o, false
	}
	if len(tsRaw) > 2 && len(tsRaw)-2 <= 40 && bytes.IndexByte(tsRaw[1:len(tsRaw)-1], '\\') < 0 {
		o.HasTS = true
		o.Ts, _ = time.Parse(time.RFC3339Nano, string(tsRaw[1:len(tsRaw)-1]))
	}
	if len(cwdRaw) > 2 {
		o.Cwd = decodeCCString(cwdRaw)
		if o.Cwd != "" && len(entryRaw) > 2 {
			o.Entry = decodeCCString(entryRaw)
		}
	}
	if len(idRaw) > 2 {
		o.SessionID = decodeCCString(idRaw)
	}
	if len(uuidRaw) == 38 && uuidRaw[15] == '4' && bytes.IndexByte(uuidRaw[1:37], '\\') < 0 {
		if store.CCRandomUUID(string(uuidRaw[1:37])) {
			o.UUID = string(uuidRaw[1:37])
		}
	} else if len(uuidRaw) > 2 && bytes.IndexByte(uuidRaw[1:len(uuidRaw)-1], '\\') >= 0 {
		o.UUID = decodeCCString(uuidRaw)
	}
	if len(reqRaw) > 2 {
		o.ReqID = decodeCCString(reqRaw)
	}
	return o, true
}

// Text is the text of a user message, "" for a tool's result.
func Text(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) != nil {
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(content, &blocks) != nil {
			return ""
		}
		var parts []string
		for _, b := range blocks {
			if b.Type == "tool_result" {
				return ""
			}
			if b.Type == "text" && b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		text = strings.Join(parts, " ")
	}
	return strings.TrimSpace(text)
}

var (
	ccCommand = lazyre.New(`<command-name>\s*([^<]*?)\s*</command-name>`)
	ccArgs    = lazyre.New(`<command-args>\s*([^<]*?)\s*</command-args>`)
)

// Prompt is the words of a prompt someone typed, or "" for what Claude
// Code put in the conversation itself (tool results, command output).
func Prompt(content json.RawMessage) string {
	text := Text(content)
	if m := ccCommand.FindStringSubmatch(text); m != nil {
		// a slash command: its name and what was typed after it
		cmd := m[1]
		if a := ccArgs.FindStringSubmatch(text); a != nil && a[1] != "" {
			cmd += " " + a[1]
		}
		return store.Title(cmd)
	}
	if text == "" || strings.HasPrefix(text, "<") || strings.HasPrefix(text, "[Request interrupted") || strings.HasPrefix(text, "Caveat:") {
		return ""
	}
	return store.Title(text)
}

// Where takes the session's folder and id from the end of a line, while
// they are not known, and the entrypoint from the line the folder was
// found in: each line names both, and a file of an older Claude Code that
// names no entrypoint isn't searched for one on every line.
func Where(s *store.State, b []byte) {
	if s.Cwd == "" {
		s.Cwd = strAt(b, Cwd)
		if s.Cwd != "" {
			s.Entry = strAt(b, Entry)
		}
	}
	if s.ID == "" {
		s.ID = strAt(b, Session)
	}
}

// Relocated reads the line Claude Code's /cd adds when it moves a session
// to another folder: it moves the file into that folder's project and
// writes {"type":"relocated","relocatedCwd":…}, while the lines before keep
// the old cwd. The session is then the new folder's, the last move's.
func Relocated(s *store.State, b []byte, main bool) {
	s.Saw(store.TSAt(b, true), main)
	if !main {
		return
	}
	if c := strAt(b, RelocatedCwd); c != "" {
		s.Cwd = c
	}
}

// strAt is the string after the last key in b.
func strAt(b, key []byte) string {
	i := store.LastIndex(b, key)
	if i < 0 {
		return ""
	}
	rest := b[i+len(key)-1:]
	for j := 1; j < len(rest); j++ {
		switch rest[j] {
		case '\\':
			j++
		case '"':
			var v string
			if json.Unmarshal(rest[:j+1], &v) != nil {
				return ""
			}
			return v
		}
	}
	return ""
}

// Tools finds Claude Code's tool blocks (type first) and decodes their
// identity without retaining their arguments. Advancing over the whole block
// also prevents a nested tool-shaped object in its input from being counted.
func Tools(s *store.State, m *store.ClaudeContribution, at time.Time, b []byte) {
	for rest := b; ; {
		i := bytes.Index(rest, ToolUse)
		if i < 0 {
			return
		}
		var tool struct {
			ID, Name string
			Input    struct {
				Skill    any
				FilePath string `json:"file_path"`
			}
		}
		end := ObjectEnd(rest[i:])
		if end < 0 || json.Unmarshal(rest[i:i+end], &tool) != nil {
			return
		}
		rest = rest[i+end:]
		skill, _ := tool.Input.Skill.(string)
		if tool.Name != "Skill" {
			skill = ""
		}
		if tool.Name == "Read" {
			skill = store.RoutedSkill(tool.Input.FilePath)
		}
		Tool(s, m, at, tool.ID, tool.Name, skill)
	}
}

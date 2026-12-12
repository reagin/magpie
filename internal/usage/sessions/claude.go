package sessions

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"time"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Claude Code writes one line per event: the prompts as "user" lines, each
// block of a reply as an "assistant" line carrying the whole message's
// usage (so a message's later blocks repeat it), and titles of its own.

type ccLine struct {
	Type        string `json:"type"`
	IsMeta      bool   `json:"isMeta"`
	IsSidechain bool   `json:"isSidechain"`
	Cwd         string `json:"cwd"`
	SessionID   string `json:"sessionId"`
	UUID        string `json:"uuid"`
	RequestID   ccStr  `json:"requestId"`
	AITitle     string `json:"aiTitle"`
	CustomTitle string `json:"customTitle"`
	Summary     string `json:"summary"`
	Entrypoint  string `json:"entrypoint"`
	Message     struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			Input      int                    `json:"input_tokens"`
			Output     int                    `json:"output_tokens"`
			CacheRead  int                    `json:"cache_read_input_tokens"`
			CacheWrite int                    `json:"cache_creation_input_tokens"`
			Creation   *store.CCCacheCreation `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
	// a compaction's summary, the first message of what follows it
	IsCompactSummary bool `json:"isCompactSummary"`
}

// claudeLine reads a line, telling from its first bytes what it is: most of
// a long session is tool results and attachments, read for their time
// alone, and a reply's usage is decoded without its content.
func claudeLine(s *store.State, b []byte, main bool) {
	h := b[:min(len(b), 1024)]
	if bytes.HasPrefix(h, claude.Top) {
		// a line of Claude Code's own: a title, a summary, a mode…
		switch string(store.TypeAfterBytes(h, claude.Top)) {
		case "user", "assistant":
			// a message laid out type first
		case "ai-title", "custom-title", "summary":
			claudeFull(s, b, main)
			return
		case "relocated":
			ccRelocated(s, b, main)
			return
		case "fork-context-ref":
			// a fork subagent's file: the reply before its first prompt
			// is its parent's, copied
			s.Own().ForkHead = true
			s.Saw(store.TSAt(b, true), main)
			return
		default:
			s.Saw(store.TSAt(b, true), main)
			return
		}
	}
	m, a := bytes.Index(h, claude.Message), bytes.Index(h, claude.Attach)
	if a >= 0 && (m < 0 || a < m) {
		s.Saw(store.TSAt(b, true), main)
		ccWhere(s, b)
		return
	}
	if m < 0 {
		claudeFull(s, b, main)
		return
	}
	// Claude Code's own order: a reply opens with its model and id, a
	// prompt with its role; a message written another way is read whole
	msg := h[m+len(claude.Message):]
	switch {
	case bytes.HasPrefix(msg, claude.Model) && string(store.TypeAfterBytes(msg, claude.Role)) == "assistant":
		wantLink := main && !bytes.Contains(h, claude.Sidechain)
		if o, ok := claude.ScanOuter(b, s.Cwd == "", s.ID == "", wantLink, !s.More().ForkHead); ok {
			at := o.Ts
			if !o.HasTS {
				at = store.TSAt(b, true)
			}
			s.Saw(at, main)
			if s.Cwd == "" && o.Cwd != "" {
				s.Cwd = o.Cwd
				s.Entry = o.Entry
			}
			if s.ID == "" && o.SessionID != "" {
				s.ID = o.SessionID
			}
			if wantLink && o.UUID != "" {
				s.Link(o.UUID)
			}
			if !s.More().ForkHead {
				ccReplyReq(s, at, msg, b, o.ReqID, main)
			}
		} else {
			at := store.TSAt(b, true)
			s.Saw(at, main)
			ccWhere(s, b)
			claude.Link(s, h, b, main)
			if !s.More().ForkHead {
				ccReply(s, at, msg, b, main)
			}
		}
	case bytes.HasPrefix(msg, claude.Role) && string(store.TypeAfterBytes(msg, claude.Role)) == "user":
		if s.More().ForkHead {
			s.Own().ForkHead = false
		}
		if (main || !s.More().TaskRead) && !claude.ToolResult(msg) {
			// a prompt, or something Claude Code put in: read whole
			claudeFull(s, b, main)
			return
		}
		wantLink := main && !bytes.Contains(h, claude.Sidechain)
		if o, ok := claude.ScanOuter(b, s.Cwd == "", s.ID == "", wantLink, false); ok {
			at := o.Ts
			if !o.HasTS {
				at = store.TSAt(b, true)
			}
			s.Saw(at, main)
			if s.Cwd == "" && o.Cwd != "" {
				s.Cwd = o.Cwd
				s.Entry = o.Entry
			}
			if s.ID == "" && o.SessionID != "" {
				s.ID = o.SessionID
			}
			if wantLink && o.UUID != "" {
				s.Link(o.UUID)
			}
		} else {
			s.Saw(store.TSAt(b, true), main)
			ccWhere(s, b)
			claude.Link(s, h, b, main)
		}
	default:
		claudeFull(s, b, main)
	}
}

// ccWhere takes the session's folder and id from the end of a line, while
// they are not known, and the entrypoint from the line the folder was
// found in: each line names both, and a file of an older Claude Code that
// names no entrypoint isn't searched for one on every line.
func ccWhere(s *store.State, b []byte) {
	if s.Cwd == "" {
		s.Cwd = strAt(b, claude.Cwd)
		if s.Cwd != "" {
			s.Entry = strAt(b, claude.Entry)
		}
	}
	if s.ID == "" {
		s.ID = strAt(b, claude.Session)
	}
}

// ccRelocated reads the line Claude Code's /cd adds when it moves a session
// to another folder: it moves the file into that folder's project and
// writes {"type":"relocated","relocatedCwd":…}, while the lines before keep
// the old cwd. The session is then the new folder's, the last move's.
func ccRelocated(s *store.State, b []byte, main bool) {
	s.Saw(store.TSAt(b, true), main)
	if !main {
		return
	}
	if c := strAt(b, claude.RelocatedCwd); c != "" {
		s.Cwd = c
	}
}

// ccStale reports whether a Claude Code session's kept parse was made by a
// magpie that didn't read /cd's relocated lines, and the folder it names is
// not the project the file is in: the session was moved with /cd, and its
// parse names the folder it left. Read again once, the parse is current.
// The same for a subagent's parse made before its task was kept.
func ccStale(f store.File, s *store.State) bool {
	if f.Agent == "claude" && !f.Main && s != nil && !s.More().TaskRead && SubagentOf(f.Path) != "" {
		// a subagent's parse from before its task and meta were kept with
		// it: read again once, so a start no longer opens each of them
		return true
	}
	if f.Agent != "claude" || !f.Main || s == nil || s.CdRead || s.Cwd == "" {
		return false
	}
	return !claude.InProject(filepath.Base(filepath.Dir(f.Path)), s.Cwd)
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

// ccTools finds Claude Code's tool blocks (type first) and decodes their
// identity without retaining their arguments. Advancing over the whole block
// also prevents a nested tool-shaped object in its input from being counted.
func ccTools(s *store.State, m *store.ClaudeContribution, at time.Time, b []byte) {
	for rest := b; ; {
		i := bytes.Index(rest, claude.ToolUse)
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
		end := claude.ObjectEnd(rest[i:])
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
		claude.Tool(s, m, at, tool.ID, tool.Name, skill)
	}
}

func ccReply(s *store.State, at time.Time, msg, b []byte, main bool) {
	// Decode just the outer identity: a tool's input may itself contain a
	// requestId, which must never become the identity of this response.
	identity := gjson.GetBytes(b, "requestId")
	request := ""
	if identity.Type == gjson.String {
		request = identity.String()
	}
	ccReplyReq(s, at, msg, b, request, main)
}

func ccReplyReq(s *store.State, at time.Time, msg, b []byte, request string, main bool) {
	model, id := store.TypeAfter(msg, claude.Model), store.TypeAfter(msg, claude.ID)
	m := claude.UsageState(&s.Claude).Message(id, request)
	defer s.Claude.Finish(m)

	i := store.LastIndex(b, claude.Usage)
	if i < 0 {
		i = len(b)
	}
	ccTools(s, m, at, b[:i])
	if i == len(b) || model == "<synthetic>" {
		return
	}
	var u ccUsageFields
	usage := b[i+len(claude.Usage)-1:]
	if end := claude.ObjectEnd(usage); end < 0 || ccDecodeUsage(usage[:end], &u) != nil {
		return
	}
	claude.Count(s, m, at, model, ccTokens(u.Input, u.Output, u.CacheRead, u.CacheWrite, u.Creation), main)
}

// claudeFull reads a line whole.
func claudeFull(s *store.State, b []byte, main bool) {
	at := store.TSAt(b, true)
	s.Saw(at, main)
	want := s.More().ForkHead || bytes.Contains(b, claude.Assistant) ||
		main && bytes.Contains(b, claude.User) ||
		!main && !s.More().TaskRead && bytes.Contains(b, claude.User) ||
		main && (bytes.Contains(b, claude.Title) || bytes.Contains(b, claude.Custom) || bytes.Contains(b, claude.Summary)) ||
		s.Cwd == "" && bytes.Contains(b, claude.Cwd) || bytes.Contains(b, claude.Fork)
	if !want {
		return
	}
	// its content, a prompt's pasted text and images, is read where the
	// line holds it, not copied for each line (#2278)
	var l ccLine
	content, err := ccDecodeLess(b, &l)
	if err != nil {
		return
	}
	if content != nil {
		l.Message.Content = content
	}
	if s.Cwd == "" && l.Cwd != "" {
		s.Cwd, s.Entry = l.Cwd, l.Entrypoint
	}
	if s.ID == "" && l.SessionID != "" {
		s.ID = l.SessionID
	}
	if main && !l.IsSidechain && (l.Type == "user" || l.Type == "assistant") {
		s.Link(l.UUID)
		if l.IsCompactSummary && l.Type == "user" && store.CCRandomUUID(l.UUID) && !slices.Contains(s.More().Compacts, l.UUID) {
			s.Own().Compacts = append(s.More().Compacts, l.UUID)
		}
	}
	switch l.Type {
	case "fork-context-ref":
		s.Own().ForkHead = true
	case "ai-title":
		if l.AITitle != "" {
			s.Own().Named = store.Title(l.AITitle)
		}
	case "custom-title":
		// named by the user (/rename): before the one Claude Code made
		if main && l.CustomTitle != "" {
			s.Own().Custom = store.Title(l.CustomTitle)
		}
	case "summary":
		if l.Summary != "" && s.More().Named == "" {
			s.Own().Named = store.Title(l.Summary)
		}
	case "user":
		if s.More().ForkHead {
			s.Own().ForkHead = false
		}
		if !main && !l.IsMeta && !s.More().TaskRead {
			// the subagent's task, as ccTask reads it
			s.Own().Task, s.Own().TaskRead = store.Untagged(claude.Text(l.Message.Content)), true
		}
		if main && !l.IsMeta && !l.IsSidechain {
			p := claude.Prompt(l.Message.Content)
			if p != "" {
				s.Day(store.DateOf(at)).Prompts++
			}
			if s.Title == "" {
				s.Title = p
				if s.Title == "" && s.More().First == "" {
					s.Own().First = store.Untagged(claude.Text(l.Message.Content))
				}
			}
		}
	case "assistant":
		if s.More().ForkHead {
			return
		}
		m := claude.UsageState(&s.Claude).Message(l.Message.ID, string(l.RequestID))
		defer s.Claude.Finish(m)
		var blocks []struct {
			Type, ID, Name string
			Input          struct {
				Skill    any
				FilePath string `json:"file_path"`
			}
		}
		if json.Unmarshal(l.Message.Content, &blocks) == nil {
			for _, c := range blocks {
				if c.Type == "tool_use" {
					skill, _ := c.Input.Skill.(string)
					if c.Name != "Skill" {
						skill = ""
					}
					if c.Name == "Read" {
						skill = store.RoutedSkill(c.Input.FilePath)
					}
					claude.Tool(s, m, at, c.ID, c.Name, skill)
				}
			}
		}
		u := l.Message.Usage
		if u == nil || l.Message.Model == "<synthetic>" {
			return
		}
		claude.Count(s, m, at, l.Message.Model, ccTokens(u.Input, u.Output, u.CacheRead, u.CacheWrite, u.Creation), main)
	}
}

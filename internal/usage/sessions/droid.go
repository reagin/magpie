package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/droid"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Factory's Droid keeps a session under its sessions folder
// (~/.factory/sessions, or $FACTORY_HOME_OVERRIDE/.factory/sessions), in a
// folder per working directory (older ones right in it): <id>.jsonl, the
// transcript, and <id>.settings.json beside it. The transcript's first line
// is a session_start event — the id, droid's title for it, the cwd, the
// session it was forked from (parent, with forkedAtMessageId the last
// message it copied) and, for a subagent's or a /btw side question's, the
// session that called it (callingSessionId). Each line after is an event,
// a "message" one carrying its time (ISO) and the message, role and content
// blocks as Anthropic's. What the session spent is in its settings, one
// running total of its own (tokenUsage: input without the cache, output
// with the thinking in it) for the model it is on (model); a fork starts at
// none, and a subagent's counts in the session that called it. The total
// isn't split by turn, so it counts on the day of the last message.
// `droid --resume <id>` picks one up again.

// readDroidStart is a transcript's session_start line.
func readDroidStart(path string) (droid.Start, bool) {
	var s droid.Start
	ok := false
	store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		ok = json.Unmarshal(b, &s) == nil && s.Type == "session_start"
		return false
	})
	return s, ok
}

// droidCallers is whose subagent each transcript is, as its session_start
// line said when the listing last read it: a listing runs on every poll, and
// opening every session's transcript for its first line each time cost more
// than the rest of the listing together.
var droidCallers listMemo[string]

func droidFiles() []store.File {
	if !store.Reads("droid") {
		return nil
	}
	root := filepath.Join(droid.FactoryDir(), "sessions")
	a, _ := filepath.Glob(filepath.Join(root, "*.jsonl"))
	b, _ := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
	callers := droidCallers.round()
	defer callers.done()
	var out []store.File
	for _, p := range append(a, b...) {
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if !store.SafeID.MatchString(id) {
			continue
		}
		f := store.File{Agent: "droid", Key: "droid:" + id, Path: p, Main: true}
		if !store.Stat(&f) {
			continue
		}
		calling, _ := callers.get(p, f.Size, f.Mod.Time(), func() (string, bool) {
			s, ok := readDroidStart(p)
			return s.Calling, ok
		})
		// what it spent and on which model are in its settings
		m := store.File{Path: strings.TrimSuffix(p, ".jsonl") + ".settings.json"}
		if store.Stat(&m) {
			f.W().Manifest = m.Path
			f.Size += m.Size
			if m.Mod.After(f.Mod) {
				f.Mod = m.Mod
			}
		}
		if calling != "" && calling != id && store.SafeID.MatchString(calling) {
			f.Key, f.Main = "droid:"+calling, false
		}
		out = append(out, f)
	}
	return out
}

// droidTools are a message's tool calls: each tool's name, and the skill
// a call of Droid's Skill tool calls up ({"skill":"<name>"}).
func droidTools(raw json.RawMessage) [][2]string {
	var blocks []struct {
		Type  string `json:"type"`
		Name  string `json:"name"`
		Input struct {
			Skill    any    `json:"skill"`
			FilePath string `json:"file_path"`
			Path     string `json:"path"`
		} `json:"input"`
	}
	json.Unmarshal(raw, &blocks)
	var out [][2]string
	for _, b := range blocks {
		if b.Type == "tool_use" && b.Name != "" {
			skill, _ := b.Input.Skill.(string)
			if b.Name != "Skill" {
				skill = ""
			}
			if strings.EqualFold(b.Name, "Read") {
				skill = store.RoutedSkill(b.Input.FilePath + b.Input.Path)
			}
			out = append(out, [2]string{b.Name, strings.TrimSpace(skill)})
		}
	}
	return out
}

// parseDroid reads a session's transcript, with its settings. Droid only
// appends to a transcript, so one read before is read on from where that
// read left off, and its settings' running total, counted on the day of
// the last message, is taken back and counted again as it is now. A
// transcript cut short or replaced is read whole again.
func parseDroid(f store.File, old *store.State) *store.State {
	var s *store.State
	var c store.DroidCarry
	var off int64
	if old != nil && old.More().Droid != nil && old.More().Droid.Tail.Holds(f.Path) {
		s, c, off = old.Clone(), *old.More().Droid, old.More().Droid.Tail.Off
		s.DropUse(c.Date, c.Model, c.Tokens)
	} else {
		s = &store.State{}
	}
	s.Size, s.Mod = f.Size, f.Mod.UnixNano()
	end, err := store.ScanAt(f.Path, off, nil, func(b []byte, _, _ int64) bool {
		droidLineOf(s, &c, b, f.Main)
		return true
	})
	c.Tail = nil
	if err == nil {
		c.Tail = store.MarkTail(f.Path, end, 0, end)
	}
	c.Date, c.Model, c.Tokens = "", "", store.Tokens{}
	if f.M().Manifest != "" {
		var st droid.Settings
		if b, err := os.ReadFile(f.M().Manifest); err == nil && json.Unmarshal(b, &st) == nil && st.Usage != nil {
			when := s.Last
			if when.IsZero() {
				when = time.Unix(0, s.Mod)
			}
			u := st.Usage
			c.Date, c.Model = store.DateOf(when), droid.ModelName(st.Model)
			c.Tokens = store.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
			s.Use(c.Date, c.Model, c.Tokens)
		}
	}
	s.Own().Droid = &c
	return s
}

// droidLineOf counts one line of a transcript.
func droidLineOf(s *store.State, c *store.DroidCarry, b []byte, main bool) {
	var l droid.Line
	if json.Unmarshal(b, &l) != nil {
		return
	}
	if !c.Started {
		c.Started = true
		var st droid.Start
		if l.Type == "session_start" && json.Unmarshal(b, &st) == nil {
			s.ID, s.Cwd, s.Own().Named = st.ID, st.Cwd, store.Title(st.Title)
			if s.More().Named == "New Session" {
				s.Own().Named = "" // Droid's until it names one
			}
			if st.LastCwd != "" {
				s.Cwd = st.LastCwd
			}
			// a fork's lines up to Upto are copies of its source's
			c.Upto, c.Copied = st.Forked, st.Forked != ""
		}
		return
	}
	if l.Type != "message" {
		return
	}
	if c.Copied {
		if l.ID == c.Upto {
			c.Copied = false
		}
		return
	}
	at := store.TSAt(b, false)
	s.Saw(at, main)
	switch l.Message.Role {
	case "user":
		text := droid.Text(l.Message.Content)
		for _, k := range droid.SlashSkills(text) {
			s.Tool(at, "", k)
		}
		if strings.TrimSpace(text) == "" || !main {
			return
		}
		if strings.HasPrefix(strings.TrimSpace(text), "<") {
			if s.More().First == "" {
				s.Own().First = store.Untagged(text)
			}
			return
		}
		s.Day(store.DateOf(at)).Prompts++
		if s.Title == "" {
			s.Title = store.Title(text)
		}
	case "assistant":
		if main {
			s.Day(store.DateOf(at)).Replies++
		}
		for _, c := range droidTools(l.Message.Content) {
			s.Tool(at, c[0], c[1])
		}
	}
}

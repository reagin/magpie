package grok

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/usage/sessions/codex"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

type Summary struct {
	Info struct {
		ID  string `json:"id"`
		Cwd string `json:"cwd"`
	} `json:"info"`
	CreatedAt      string `json:"created_at"`
	GeneratedTitle string `json:"generated_title"`
	SessionSummary string `json:"session_summary"`
	CurrentModel   string `json:"current_model_id"`
	Parent         string `json:"parent_session_id"`
	Kind           string `json:"session_kind"`
}

// SummaryHook, when a test sets it, is told each time a summary.json
// is read.
var SummaryHook func(path string)

func ReadSummary(path string) (Summary, bool) {
	if SummaryHook != nil {
		SummaryHook(path)
	}
	var s Summary
	b, err := os.ReadFile(path)
	return s, err == nil && json.Unmarshal(b, &s) == nil
}

// Kind is what a listing needs of a session's summary.json: whether it
// is a subagent's, and whose.
type Kind struct{ Kind, Parent string }

type Usage struct {
	Input      int `json:"inputTokens"`
	Output     int `json:"outputTokens"`
	CacheRead  int `json:"cachedReadTokens"`
	CacheWrite int `json:"cacheCreationTokens"`
}

// Tokens are Grok's counts as magpie keeps them: input without the cache.
func (u Usage) Tokens() store.Tokens {
	return store.Tokens{Input: max(0, u.Input-u.CacheRead-u.CacheWrite), Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
}

type Line struct {
	Params struct {
		Update struct {
			SessionUpdate string `json:"sessionUpdate"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Meta struct {
				HostTurn bool `json:"hostTurn"`
			} `json:"_meta"`
			Usage *struct {
				Usage
				ModelUsage map[string]Usage `json:"modelUsage"`
			} `json:"usage"`
		} `json:"update"`
	} `json:"params"`
}

var (
	Turn = []byte(`"turn_completed"`)
	User = []byte(`"user_message_chunk"`)
	Call = []byte(`"sessionUpdate":"tool_call"`)
	Hook = []byte(`"sessionUpdate":"hook_execution"`)
)

// SkillName is a name a /<name> prompt can call a skill up by.
var SkillName = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

var TsKey = []byte(`"timestamp":`)

// Dir is Grok Build's folder: $GROK_HOME, else ~/.grok.
func Dir() string {
	if d := strings.TrimSpace(appdir.Getenv("GROK_HOME")); d != "" {
		return store.ExpandHome(d)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".grok")
}

// Parse reads a session's updates, with its summary. Grok Build only
// appends to updates.jsonl, so a session read before is read on from where
// that read left off; its summary, rewritten as it goes on, is read again
// each time. When the file was cut short or replaced, or the summary now
// says another time or model the updates are counted under, it is read
// whole again.
func Parse(f store.File, old *store.State) *store.State {
	var c store.GrokCarry
	var m Summary
	hasM := false
	if f.M().Manifest != "" {
		if m, hasM = ReadSummary(f.M().Manifest); hasM {
			c.Model = m.CurrentModel
			c.Created, _ = time.Parse(time.RFC3339Nano, m.CreatedAt)
			if m.Parent != "" {
				// what it copied from its source is older than it
				c.Since = c.Created.Truncate(time.Second)
			}
		} else {
			m = Summary{}
		}
	}
	var s *store.State
	var off int64
	if o := old; o != nil && o.More().Grok != nil && o.More().Grok.Model == c.Model && o.More().Grok.Created.Equal(c.Created) && o.More().Grok.Since.Equal(c.Since) && o.More().Grok.Tail.Holds(f.Path) {
		s, c, off = o.Clone(), *o.More().Grok, o.More().Grok.Tail.Off
	} else {
		s = &store.State{}
		if hasM {
			s.Saw(c.Created, f.Main)
		}
	}
	s.Size, s.Mod = f.Size, f.Mod.UnixNano()
	s.ID, s.Cwd, s.Own().Named = m.Info.ID, m.Info.Cwd, store.Title(m.GeneratedTitle)
	if s.More().Named == "" {
		s.Own().Named = store.Title(m.SessionSummary)
	}
	end, err := store.ScanAt(f.Path, off, nil, func(b []byte, _, _ int64) bool {
		grokUpdate(s, &c, b, f.Main)
		return true
	})
	c.Tail = nil
	if err == nil {
		c.Tail = store.MarkTail(f.Path, end, 0, end)
	}
	t := c.Title
	if c.InPrompt {
		t = store.Title(c.Prompt)
	}
	s.Title, s.Own().First = t, ""
	if strings.HasPrefix(t, "<") {
		s.Title, s.Own().First = "", store.Untagged(t)
	}
	s.Own().Grok = &c
	return s
}

// grokUpdate counts one line of a session's updates.
func grokUpdate(s *store.State, c *store.GrokCarry, b []byte, main bool) {
	at := NumTS(b)
	if !c.Since.IsZero() && at.Before(c.Since) {
		return
	}
	if bytes.Contains(b, Hook) {
		// its hooks run as it starts and ends too: a session left open
		// overnight isn't at work till it is closed
		return
	}
	s.Saw(at, main)
	prompt := main && bytes.Contains(b, User)
	user := prompt && c.Title == ""
	if !user && c.InPrompt {
		// the first prompt's chunks are over
		c.Title, c.Prompt, c.InPrompt = store.Title(c.Prompt), "", false
	}
	if bytes.Contains(b, Call) {
		grokTool(s, at, b)
		return
	}
	if !prompt && !bytes.Contains(b, Turn) {
		return
	}
	var l Line
	if json.Unmarshal(b, &l) != nil {
		return
	}
	u := l.Params.Update
	switch u.SessionUpdate {
	case "user_message_chunk":
		if u.Content.Type != "text" {
			return
		}
		if user {
			c.Prompt += u.Content.Text
			c.InPrompt = true
		}
		if !u.Meta.HostTurn {
			s.Tool(at, "", SlashSkill(s.Cwd, u.Content.Text))
		}
	case "turn_completed":
		if u.Usage == nil {
			return
		}
		if len(u.Usage.ModelUsage) == 0 {
			s.UseAt(at, cmp.Or(c.Model, "grok"), u.Usage.Tokens())
			return
		}
		for name, mu := range u.Usage.ModelUsage {
			s.UseAt(at, name, mu.Tokens())
		}
	}
}

// grokTool counts a "tool_call" update: the tool, and each skill it calls
// up by reading its SKILL.md.
func grokTool(s *store.State, at time.Time, b []byte) {
	u := gjson.GetBytes(b, "params.update")
	if u.Get("sessionUpdate").String() != "tool_call" {
		return
	}
	name := cmp.Or(u.Get(`_meta.x\.ai/tool.name`).String(), u.Get("title").String())
	if name == "" {
		return
	}
	var text string
	switch name {
	case "read_file":
		text = cmp.Or(u.Get("rawInput.target_file").String(), u.Get("rawInput.path").String())
	case "run_terminal_command":
		text = u.Get("rawInput.command").String()
	}
	s.Tool(at, name, "")
	if strings.Contains(text, "SKILL.md") {
		for _, k := range codex.SkillReadsIn(text) {
			s.Tool(at, "", k)
		}
	}
}

// SlashSkill is the skill a prompt typed as /<name> calls up, "" when
// it calls up none: no skill or command of that name is in a folder Grok
// Build finds them in, from the session's folder up and in the user's.
func SlashSkill(cwd, text string) string {
	rest, ok := strings.CutPrefix(text, "/")
	if !ok {
		return ""
	}
	name := rest
	if i := strings.IndexFunc(rest, unicode.IsSpace); i >= 0 {
		name = rest[:i]
	}
	if !SkillName.MatchString(name) || strings.Contains(name, "..") {
		return ""
	}
	var bases []string
	home, _ := os.UserHomeDir()
	roots := []string{home}
	for d := filepath.Clean(cwd); cwd != "" && filepath.IsAbs(d); {
		roots = append(roots, d)
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	for _, r := range roots {
		if r == "" {
			continue
		}
		for _, v := range []string{".grok", ".agents", ".claude", ".cursor"} {
			bases = append(bases, filepath.Join(r, v))
		}
	}
	bases = append(bases, Dir(), filepath.Join(Dir(), "bundled"))
	for _, b := range bases {
		if store.FileExists(filepath.Join(b, "skills", name, "SKILL.md")) || store.FileExists(filepath.Join(b, "commands", name+".md")) {
			return name
		}
	}
	return ""
}

// NumTS reads the time of a line from its first "timestamp" key when it is
// a number: seconds, or milliseconds when it is that large.
func NumTS(b []byte) time.Time {
	i := bytes.Index(b, TsKey)
	if i < 0 {
		return time.Time{}
	}
	rest := bytes.TrimLeft(b[i+len(TsKey):], " ")
	j := 0
	for j < len(rest) && j < 20 && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	n, err := strconv.ParseInt(string(rest[:j]), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	if n > 1e11 {
		return store.UnixMilli(n)
	}
	return time.Unix(n, 0)
}

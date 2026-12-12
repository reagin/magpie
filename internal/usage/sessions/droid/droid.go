package droid

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// FactoryDir is Droid's folder: $FACTORY_HOME_OVERRIDE/.factory, else
// ~/.factory.
func FactoryDir() string {
	home := strings.TrimSpace(appdir.Getenv("FACTORY_HOME_OVERRIDE"))
	if home == "" {
		home, _ = os.UserHomeDir()
	} else {
		home = store.ExpandHome(home)
	}
	return filepath.Join(home, ".factory")
}

type Start struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Cwd     string `json:"cwd"`
	LastCwd string `json:"lastCwd"`
	Parent  string `json:"parent"`
	Calling string `json:"callingSessionId"`
	Forked  string `json:"forkedAtMessageId"`
}

type droidUsage struct {
	Input      int `json:"inputTokens"`
	Output     int `json:"outputTokens"`
	CacheWrite int `json:"cacheCreationTokens"`
	CacheRead  int `json:"cacheReadTokens"`
}

type Settings struct {
	Model string      `json:"model"`
	Usage *droidUsage `json:"tokenUsage"`
}

type Line struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// Text is a message's text: its content as a string, or its text
// blocks.
func Text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// droidPicked is what droid says, in the <system-notification> it puts
// after a prompt, of each skill the user called up by typing /<name> (or
// a builtin one droid ran for them); <skill filePath="…"> and
// <name>…</name> follow it, the name HTML-escaped.
const droidPicked = "selected the following skill for immediate execution"

// SlashSkills are the skills a prompt calls up by /<name>: one for
// each notification droid added. A /<name> no skill has gets none, and
// is sent as typed.
func SlashSkills(text string) []string {
	var out []string
	for rest := text; ; {
		i := strings.Index(rest, droidPicked)
		if i < 0 {
			return out
		}
		rest = rest[i+len(droidPicked):]
		j := strings.Index(rest, "<skill filePath=\"")
		if j < 0 {
			return out
		}
		rest = rest[j:]
		k := strings.Index(rest, "\">\n<name>")
		if k < 0 || strings.ContainsRune(rest[:k], '\n') {
			continue
		}
		rest = rest[k+len("\">\n<name>"):]
		name, after, ok := strings.Cut(rest, "</name>")
		if !ok || strings.ContainsRune(name, '\n') {
			continue
		}
		rest = after
		if name = strings.TrimSpace(html.UnescapeString(name)); name != "" {
			out = append(out, name)
		}
	}
}

// droidSlot is the tail droid gives a custom model's id made of its name
// ("custom:Kimi-K2-[Groq]-0").
var droidSlot = lazyre.New(`(-\[[^\]]*\])?-\d+$`)

// ModelName is a session's model as it is priced: a custom one
// ("custom:<id>") is the model its entry in droid's settings asks for —
// magpie's own are "<provider>/<model>" — else its id without droid's
// additions; Factory's own are as they are.
func ModelName(m string) string {
	if m == "" {
		return "droid"
	}
	if !strings.HasPrefix(m, "custom:") {
		return m
	}
	if raw, err := os.ReadFile(filepath.Join(FactoryDir(), "settings.json")); err == nil {
		of := ""
		gjson.GetBytes(jsonc.ToJSONInPlace(raw), "customModels").ForEach(func(_, v gjson.Result) bool {
			if v.Get("id").String() == m {
				of = v.Get("model").String()
				return false
			}
			return true
		})
		if of != "" {
			return of
		}
	}
	return droidSlot.ReplaceAllString(strings.TrimPrefix(m, "custom:"), "")
}

// ReadStart is a transcript's session_start line.
func ReadStart(path string) (Start, bool) {
	var s Start
	ok := false
	store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		ok = json.Unmarshal(b, &s) == nil && s.Type == "session_start"
		return false
	})
	return s, ok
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

// Parse reads a session's transcript, with its settings. Droid only
// appends to a transcript, so one read before is read on from where that
// read left off, and its settings' running total, counted on the day of
// the last message, is taken back and counted again as it is now. A
// transcript cut short or replaced is read whole again.
func Parse(f store.File, old *store.State) *store.State {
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
		lineOf(s, &c, b, f.Main)
		return true
	})
	c.Tail = nil
	if err == nil {
		c.Tail = store.MarkTail(f.Path, end, 0, end)
	}
	c.Date, c.Model, c.Tokens = "", "", store.Tokens{}
	if f.M().Manifest != "" {
		var st Settings
		if b, err := os.ReadFile(f.M().Manifest); err == nil && json.Unmarshal(b, &st) == nil && st.Usage != nil {
			when := s.Last
			if when.IsZero() {
				when = time.Unix(0, s.Mod)
			}
			u := st.Usage
			c.Date, c.Model = store.DateOf(when), ModelName(st.Model)
			c.Tokens = store.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
			s.Use(c.Date, c.Model, c.Tokens)
		}
	}
	s.Own().Droid = &c
	return s
}

// lineOf counts one line of a transcript.
func lineOf(s *store.State, c *store.DroidCarry, b []byte, main bool) {
	var l Line
	if json.Unmarshal(b, &l) != nil {
		return
	}
	if !c.Started {
		c.Started = true
		var st Start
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
		text := Text(l.Message.Content)
		for _, k := range SlashSkills(text) {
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

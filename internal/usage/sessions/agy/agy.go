package agy

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Start, when set (package agent sets it), is the command that starts
// agy on magpie's gateway, "" when agy isn't set to use magpie.
var Start func() string

// Summaries is each conversation_summaries.db's rows by its path (agy's
// and the Antigravity app's), read again only when the database (or its
// write-ahead log) changed. A read that fails keeps the rows read before.
var Summaries struct {
	sync.Mutex
	Read map[string]SummaryRead
}

type SummaryRead struct {
	Rev  string
	Rows map[string]store.AgySummary
}

// Rows reads the rows; a database made before preview, or before
// parent_conversation_id and agent_name, were columns is read without them.
func Rows(db *sql.DB) (map[string]store.AgySummary, bool) { return RowsOn(db, runtime.GOOS) }

// RowsOn is Rows with the folders read as goos names them.
func RowsOn(db *sql.DB, goos string) (map[string]store.AgySummary, bool) {
	var rows *sql.Rows
	var err error
	for _, cols := range []string{
		"title, preview, workspace_uris, last_modified_time, parent_conversation_id, agent_name",
		"title, preview, workspace_uris, last_modified_time, '', ''",
		"title, '', workspace_uris, last_modified_time, '', ''",
	} {
		if rows, err = db.Query("SELECT conversation_id, " + cols + " FROM conversation_summaries"); err == nil {
			break
		}
	}
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	out := map[string]store.AgySummary{}
	for rows.Next() {
		var id string
		var t, p, ws, parent, kind sql.NullString
		var last any
		if rows.Scan(&id, &t, &p, &ws, &last, &parent, &kind) != nil || id == "" {
			continue
		}
		var uris []string
		json.Unmarshal([]byte(ws.String), &uris)
		s := store.AgySummary{Title: t.String, Preview: p.String, Last: agyTime(last), Parent: parent.String, Kind: kind.String}
		for _, u := range uris {
			if s.Cwd = Folder(u, goos); s.Cwd != "" {
				break
			}
		}
		out[id] = s
	}
	return out, rows.Err() == nil
}

// agyTime is a last_modified_time as the driver gives it: a time, or the
// text agy writes ("2026-10-25 09:48:56.074501+00:00").
func agyTime(v any) time.Time {
	switch v := v.(type) {
	case time.Time:
		return v
	case string:
		for _, layout := range []string{"2006-01-02 15:04:05.999999999-07:00", time.RFC3339Nano, "2006-01-02 15:04:05.999999999"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t
			}
		}
	case []byte:
		return agyTime(string(v))
	}
	return time.Time{}
}

// Folder is the folder a workspace URI names on goos: file:///C:/p (or
// VS Code's file:///c%3A/p) is C:\p on Windows, file://server/share/p
// \\server\share\p. "" for a URI that names no local folder.
func Folder(uri, goos string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return ""
	}
	p := u.Path
	if goos != "windows" {
		if u.Host != "" && u.Host != "localhost" {
			return ""
		}
		return p
	}
	if u.Host != "" && u.Host != "localhost" {
		return `\\` + u.Host + strings.ReplaceAll(p, "/", `\`)
	}
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = strings.ToUpper(p[1:2]) + p[2:]
	}
	return strings.ReplaceAll(p, "/", `\`)
}

// ScopeCindyFile gives one isolated account's conversation and its
// parent a prefix, while the id in agy's summaries stays bare.
func ScopeCindyFile(f *store.File, prefix string) {
	f.Key = "agy:" + prefix + strings.TrimPrefix(f.Key, "agy:")
	m := f.W()
	if m.SID != "" {
		m.SID = prefix + m.SID
	}
	if m.Parent != "" {
		m.Parent = prefix + m.Parent
	}
}

func Rev(r store.AgySummary) string {
	return r.Title + "\x00" + r.Preview + "\x00" + r.Cwd + "\x00" + r.Last.UTC().Format(time.RFC3339Nano)
}

// RowOnly says the file is a conversation's own database, listed from
// its row: not a transcript to read.
func RowOnly(path string) bool { return strings.HasSuffix(path, ".db") }

// Line is a step of a transcript.
type Line struct {
	Step      *int   `json:"step_index"`
	Source    string `json:"source"`
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
	Thinking  string `json:"thinking"`
	Input     *int   `json:"input_tokens"`
	CacheRead *int   `json:"cache_read_tokens"`
	Output    *int   `json:"output_tokens"`
	ToolCalls []struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"tool_calls"`
}

// agyModel is the name a step's tokens are counted under when its
// conversation's database names no model for it.
const agyModel = "agy"

// ModelOr is the name a step of model m is counted under.
func ModelOr(m string) string {
	if m == "" {
		return agyModel
	}
	return m
}

// Count counts one step of a transcript, under the model model names
// for its index.
func Count(s *store.State, c *store.AgyCarry, b []byte, model func(int) string) {
	var l Line
	if json.Unmarshal(b, &l) != nil || l.Step == nil {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, l.CreatedAt)
	if err != nil {
		return
	}
	i := *l.Step
	if l.Source == "MODEL" && l.Type == "PLANNER_RESPONSE" && l.Input != nil && l.Output != nil {
		t := store.Tokens{Input: *l.Input, Output: *l.Output}
		if l.CacheRead != nil {
			t.CacheRead = *l.CacheRead
		}
		if was, ok := c.Steps[i]; ok {
			s.DropUse(was.Date, ModelOr(was.Model), was.Tokens)
		}
		if !t.Zero() {
			if c.Steps == nil {
				c.Steps = map[int]store.AgyCounted{}
			}
			m := model(i)
			c.Steps[i] = store.AgyCounted{Date: store.DateOf(at), Tokens: t, Model: m}
			s.Use(store.DateOf(at), ModelOr(m), t)
		} else {
			delete(c.Steps, i)
		}
	}
	if i <= c.Last {
		return // written again: counted when it was first
	}
	c.Last = i
	s.Saw(at, !c.Sub)
	switch {
	case l.Source == "USER_EXPLICIT" && l.Type == "USER_INPUT":
		if !c.Sub {
			s.Day(store.DateOf(at)).Prompts++
		}
		if s.Title == "" {
			s.Title = store.Title(agyRequest(l.Content))
		}
		for _, k := range AskedSkills(l.Content) {
			s.Tool(at, "", k)
		}
	case l.Source == "MODEL" && l.Type == "PLANNER_RESPONSE":
		Tools(s, at, l)
		if len(l.ToolCalls) == 0 && l.Content != "" && !c.Sub {
			s.Day(store.DateOf(at)).Replies++
		}
	}
}

// Tools counts a model step's tool calls: each tool, and each skill a
// call calls up by reading its SKILL.md. agy (1.5.13, and the app's
// language server) has no tool for skills: its system prompt lists each
// skill's SKILL.md by its path and tells the model to read it, which it
// does with read_file ({"Path":…}) or run_command ({"CommandLine":…}). A
// skill is named by its SKILL.md's folder, as Codex's and Grok Build's
// are (codex.SkillReadsIn); a write_file or edit_file of a SKILL.md calls none
// up.
func Tools(s *store.State, at time.Time, l Line) {
	for _, tc := range l.ToolCalls {
		s.Tool(at, tc.Name, "")
		var text string
		switch tc.Name {
		case "read_file":
			text = gjson.GetBytes(tc.Args, "Path").String()
		case "run_command":
			text = gjson.GetBytes(tc.Args, "CommandLine").String()
		}
		if strings.Contains(text, "SKILL.md") {
			for _, k := range codex.SkillReadsIn(text) {
				s.Tool(at, "", k)
			}
		}
	}
}

// skillCalls are the notes agy adds after a prompt for a skill it puts
// in the prompt whole, each "<SKILL>" then the skill's name in brackets:
// typed as /<name> at the start of the prompt (in print mode and the
// TUI alike), or mentioned. A third note, "The user requested you read
// and use the "<name>" skill", gives the path only; the model's read of
// it is what counts then, so it isn't counted twice.
var skillCalls = []string{
	"<SKILL>The user has explicitly invoked the (",
	"<SKILL>The user mentioned the (",
}

// AskedSkills are the skills a prompt calls up by itself: those agy
// added a note for after what the user typed (skillCalls), once each.
// The user's own words, in <USER_REQUEST>, can't call one up.
func AskedSkills(content string) []string {
	if _, after, ok := strings.Cut(content, "</USER_REQUEST>"); ok {
		content = after
	}
	if !strings.Contains(content, "<SKILL>") {
		return nil
	}
	var out []string
	for _, note := range skillCalls {
		for rest := content; ; {
			_, after, ok := strings.Cut(rest, note)
			if !ok {
				break
			}
			name, tail, ok := strings.Cut(after, ") skill.")
			rest = tail
			if name = strings.TrimSpace(name); ok && name != "" && !strings.Contains(name, "\n") && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// agyRequest is what the user typed, out of the <USER_REQUEST> agy wraps
// it in with its own metadata; the whole content when it has none.
func agyRequest(content string) string {
	_, rest, ok := strings.Cut(content, "<USER_REQUEST>")
	if !ok {
		return strings.TrimSpace(content)
	}
	req, _, _ := strings.Cut(rest, "</USER_REQUEST>")
	return strings.TrimSpace(req)
}

// Said are the steps a transcript shows.
var Said = [][]byte{[]byte(`"USER_INPUT"`), []byte(`"MODEL"`)}

func Parts(l Line) []store.Part {
	var out []store.Part
	switch {
	case l.Source == "USER_EXPLICIT" && l.Type == "USER_INPUT":
		if t := agyRequest(l.Content); t != "" {
			out = append(out, store.Part{Role: "user", Kind: "text", Text: t})
		}
	case l.Source == "MODEL" && l.Type == "PLANNER_RESPONSE":
		if l.Thinking != "" {
			out = append(out, store.Part{Role: "assistant", Kind: "thinking", Text: l.Thinking})
		}
		if l.Content != "" {
			out = append(out, store.Part{Role: "assistant", Kind: "text", Text: l.Content})
		}
		for _, tc := range l.ToolCalls {
			out = append(out, store.Part{Role: "assistant", Kind: "tool_use", Name: tc.Name, Text: string(tc.Args)})
		}
	case l.Source == "MODEL" && l.Content != "":
		// a tool's result, after the times agy heads it with
		text := l.Content
		for _, h := range []string{"Created At:", "Completed At:"} {
			if strings.HasPrefix(text, h) {
				_, text, _ = strings.Cut(text, "\n")
			}
		}
		if text = strings.TrimSpace(text); text != "" {
			out = append(out, store.Part{Role: "tool", Kind: "tool_result", Text: text})
		}
	}
	return out
}

// ForgetSummaries forgets the rows read of conversation_summaries.db.
func ForgetSummaries() {
	Summaries.Lock()
	Summaries.Read = nil
	Summaries.Unlock()
}

// Transcripts are each conversation's transcript_full.jsonl in an agy
// data folder, keyed agy:<conversation id>.
func Transcripts(dir string) []store.File {
	if !store.Reads("agy") {
		return nil
	}
	brain := filepath.Join(dir, "brain")
	dirs, _ := os.ReadDir(brain)
	var out []store.File
	for _, d := range dirs {
		if !dirent.IsFolder(brain, d) {
			continue
		}
		p := filepath.Join(brain, d.Name(), ".system_generated", "logs", "transcript_full.jsonl")
		f := store.File{Agent: "agy", Key: "agy:" + d.Name(), Path: p, Main: true}
		if store.Stat(&f) {
			out = append(out, f)
		}
	}
	return out
}

// Fold files each subagent's conversation under the conversation at
// the top of it (JohnRee97129809 on X: every subagent agy ran was listed
// as a conversation of its own, and the user's own were lost among
// them). agy keeps a subagent's conversation as it keeps any other, its
// own brain/<id>/ and conversations/<id>.db, and its row of
// conversation_summaries.db names the conversation that started it,
// parent_conversation_id (its nesting_depth how deep); agy's own list
// leaves it out. It goes under the key of the one at the top (a
// subagent's subagent too), as a subagent's file (main false), its own
// id in sid and the one that started it in parent: the session's
// subagents (subagentsOf). One whose parent isn't listed stays a
// conversation of its own. Its rev is marked, so a conversation read
// as one of its own is read again as a subagent's, which counts no
// prompts (parseAgy). Each WSL distro's are its own. The call sources
// keep each conversation's own id (agyCallFiles).
func Fold(fs []store.File) []store.File {
	parents := map[string]map[string]string{} // distro → listed id → its parent
	for _, f := range fs {
		if f.Agent != "agy" {
			continue
		}
		in := parents[f.M().Wsl]
		if in == nil {
			in = map[string]string{}
			parents[f.M().Wsl] = in
		}
		p := ""
		if a := f.M().Agy; a != nil && store.SafeID.MatchString(a.Parent) {
			p = a.Parent
		}
		in[strings.TrimPrefix(f.Key, "agy:")] = p
	}
	for i := range fs {
		f := &fs[i]
		if f.Agent != "agy" {
			continue
		}
		in := parents[f.M().Wsl]
		id := strings.TrimPrefix(f.Key, "agy:")
		// up to the first whose parent isn't listed; a chain that comes
		// round (or runs past any agy nests) folds nothing
		root, n := id, 0
		for ; n < 64; n++ {
			up := in[root]
			if _, listed := in[up]; up == "" || !listed {
				break
			}
			if up == id {
				n = 64
				break
			}
			root = up
		}
		if root == id || n == 64 {
			continue
		}
		f.Key, f.Main = "agy:"+root, false
		m := f.W()
		m.SID, m.Parent, m.Rev = id, in[id], m.Rev+"\x00sub"
	}
	return fs
}

// Transcript reads a conversation as it was said: what the user typed,
// the model's thinking, text and tool calls, and the tools' results. A step
// written again is said as it was written last, where it was first.
func Transcript(path string, keep func([]byte) bool, add func(bool, store.Part) bool) error {
	if RowOnly(path) {
		return nil
	}
	order, steps, err := StepsIn(path, keep)
	if err != nil {
		return err
	}
	for _, i := range order {
		for _, p := range Parts(steps[i]) {
			if !add(p.Role != "assistant", p) {
				return nil
			}
		}
	}
	return nil
}

// StepsIn are the steps of a transcript a transcript shows (agy.Said),
// by their index, in the order each was first written; a step written
// again is kept as it was written last.
func StepsIn(path string, keep func([]byte) bool) (order []int, steps map[int]Line, err error) {
	steps = map[int]Line{}
	_, err = store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		said := false
		for _, k := range Said {
			if bytes.Contains(b, k) {
				said = true
				break
			}
		}
		if !said || (keep != nil && !keep(b)) {
			return true
		}
		var l Line
		if json.Unmarshal(b, &l) != nil || l.Step == nil {
			return true
		}
		if _, ok := steps[*l.Step]; !ok {
			order = append(order, *l.Step)
		}
		steps[*l.Step] = l
		return true
	})
	return order, steps, err
}

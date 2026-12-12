package pi

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Dir is Pi's agent folder: $PI_CODING_AGENT_DIR, else ~/.pi/agent.
func Dir() string {
	if d := appdir.Getenv("PI_CODING_AGENT_DIR"); d != "" {
		return store.ExpandHome(d)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".pi", "agent")
}

// SessionDir is the one folder the user told Pi to keep its sessions in,
// $PI_CODING_AGENT_SESSION_DIR or the sessionDir setting, "" for none.
func SessionDir() string {
	if d := appdir.Getenv("PI_CODING_AGENT_SESSION_DIR"); d != "" {
		return store.ExpandHome(d)
	}
	b, err := os.ReadFile(filepath.Join(Dir(), "settings.json"))
	if err != nil {
		return ""
	}
	var s struct {
		SessionDir string `json:"sessionDir"`
	}
	if json.Unmarshal(jsonc.ToJSON(b), &s) != nil || s.SessionDir == "" {
		return ""
	}
	return store.ExpandHome(s.SessionDir)
}

// Named are the Pi session files among paths, <time>_<id>.jsonl, each
// once, as agent's, with their subagents'. pi-subagents (npm pi-subagents
// 0.88.1) runs a subagent as a Pi of its own, told to keep its session in
// the folder named for its parent's file, beside it:
// <time>_<id>/<run id>/run-<n>/session.jsonl (async-<id>/ and parallel
// levels between for those runs), a header naming the parent
// (parentSession) and then the entries as Pi writes them, its model's
// calls on whichever provider the subagent was given; and a subagent's own
// subagents deeper in the same way. They count in the session they ran
// for, as omp's do (nzvzbmz78932 on X: a Pi subagent's DeepSeek calls on
// Pi's own provider were on no page).
func Named(agent string, paths []string) []store.File {
	var out []store.File
	seen := map[string]bool{}
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		id := FileID(p)
		if id == "" {
			continue
		}
		key := agent + ":" + id
		f := store.File{Agent: agent, Key: key, Path: p, Main: true}
		if !store.Stat(&f) {
			continue
		}
		out = append(out, f)
		for _, q := range sessionsUnder(strings.TrimSuffix(p, ".jsonl")) {
			if seen[q] {
				continue
			}
			seen[q] = true
			sub := store.File{Agent: agent, Key: key, Path: q}
			if store.Stat(&sub) {
				out = append(out, sub)
			}
		}
	}
	return out
}

// FileID is a Pi session file's id, from its name, <time>_<id>.jsonl; ""
// for another file.
func FileID(p string) string {
	name, ok := strings.CutSuffix(filepath.Base(p), ".jsonl")
	if !ok {
		return ""
	}
	_, id, _ := strings.Cut(name, "_")
	return id
}

// sessionsUnder are the session files at any depth under dir: Pi's own,
// <time>_<id>.jsonl, and pi-subagents' session.jsonl. Its other files
// there (status, events) are none.
func sessionsUnder(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() == "session.jsonl" || FileID(p) != "" {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// SubagentSessionDir is the folder pi-subagents was told to keep every
// subagent's session in instead, its config's defaultSessionDir
// (<agent folder>/extensions/subagent/config.json), "" for none.
func SubagentSessionDir(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "extensions", "subagent", "config.json"))
	if err != nil {
		return ""
	}
	var c struct {
		DefaultSessionDir string `json:"defaultSessionDir"`
	}
	if json.Unmarshal(jsonc.ToJSON(b), &c) != nil || c.DefaultSessionDir == "" {
		return ""
	}
	if d := store.ExpandHome(c.DefaultSessionDir); filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	return ""
}

// SubagentFiles adds the sessions under pi-subagents' defaultSessionDir
// not among out yet (<run id>/run-<n>/session.jsonl there): each in the
// session its header's parentSession names (that one's, for a subagent's
// subagent), else a session of its own.
func SubagentFiles(out []store.File, dir string) []store.File {
	seen := map[string]bool{}
	for _, f := range out {
		seen[f.Path] = true
	}
	for _, p := range sessionsUnder(dir) {
		if seen[p] {
			continue
		}
		f := store.File{Agent: "pi", Path: p}
		if !store.Stat(&f) {
			continue
		}
		parent, id := headOf(p)
		for i := 0; i < 8 && parent != "" && FileID(parent) == ""; i++ {
			parent, _ = headOf(parent)
		}
		switch {
		case FileID(parent) != "":
			f.Key = "pi:" + FileID(parent)
		case id != "":
			f.Key, f.Main = "pi:"+id, true
		default:
			continue
		}
		out = append(out, f)
	}
	return out
}

var piHeads sync.Map

// headOf is a session file's parent (its header's parentSession) and id,
// read once: Pi writes the header first and never again.
func headOf(p string) (parent, id string) {
	if v, ok := piHeads.Load(p); ok {
		h := v.([2]string)
		return h[0], h[1]
	}
	fh, err := os.Open(p)
	if err != nil {
		return "", ""
	}
	defer fh.Close()
	b := make([]byte, 16<<10)
	n, _ := io.ReadFull(fh, b)
	line, _, done := bytes.Cut(b[:n], []byte("\n"))
	if !done && n == len(b) {
		return "", ""
	}
	var l Line
	if json.Unmarshal(line, &l) != nil || l.Type != "session" {
		return "", ""
	}
	piHeads.Store(p, [2]string{l.ParentSession, l.ID})
	return l.ParentSession, l.ID
}

// subResults is a pi-subagents tool result's details: the session file
// each subagent it ran wrote.
type subResults struct {
	Results []struct {
		SessionFile string `json:"sessionFile"`
	} `json:"results"`
}

// LeadID is the id of the Pi session a file at p is read in: its own
// for Pi's <time>_<id>.jsonl, else the one whose folder holds it (a
// subagent's session.jsonl, nested as deep as pi-subagents nests runs), else
// "" (a subagent's in defaultSessionDir).
func LeadID(p string) string {
	if id := FileID(p); id != "" {
		return id
	}
	for i, d := 0, filepath.Dir(p); i < 8 && d != filepath.Dir(d); i, d = i+1, filepath.Dir(d) {
		if id := FileID(d + ".jsonl"); len(id) == 36 {
			return id
		}
	}
	return ""
}

// SubagentsRead is whether a tool result's model work is pi-subagents'
// subagents', each with a session file read on its own (Named,
// SubagentFiles) in the session keyed id: their calls are counted there,
// on the model and provider each ran, and not again on the result. Pi
// writes the result with their usage summed, and it was counted on the
// lead's model: a lead on magpie's entry took a DeepSeek subagent's calls
// for the gateway's, which left them out (nzvzbmz78932 on X).
func SubagentsRead(agent, id string, d *subResults) bool {
	if agent == "omp" || d == nil || len(d.Results) == 0 {
		return false
	}
	own, read := "", false
	for _, r := range d.Results {
		p := strings.ReplaceAll(r.SessionFile, `\`, "/")
		if p == "" {
			return false
		}
		// beside the lead's file, in the folder named for it
		if id != "" && strings.Contains(p, "_"+id+"/") {
			continue
		}
		// in pi-subagents' defaultSessionDir, which only Pi's own is read in
		if !read && agent == "pi" {
			if d := SubagentSessionDir(Dir()); d != "" {
				own = strings.TrimSuffix(strings.ReplaceAll(d, `\`, "/"), "/") + "/"
			}
		}
		read = true
		if own == "" || !strings.HasPrefix(p, own) {
			return false
		}
	}
	return true
}

type Usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
}

func (u *Usage) Tokens() store.Tokens {
	if u == nil {
		return store.Tokens{}
	}
	return store.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
}

type Line struct {
	Type          string `json:"type"`
	ID            string `json:"id"`
	Cwd           string `json:"cwd"`
	ParentSession string `json:"parentSession"`
	Name          string `json:"name"`    // session_info
	Title         string `json:"title"`   // omp's header, title_change
	ModelID       string `json:"modelId"` // model_change
	Model         string `json:"model"`   // usage; omp's model_change, as provider/model
	Usage         *Usage `json:"usage"`   // usage, compaction, branch_summary
	Message       *struct {
		Role        string          `json:"role"`
		Model       string          `json:"model"`
		Content     json.RawMessage `json:"content"`
		Usage       *Usage          `json:"usage"`
		NestedCalls *struct {
			Calls []struct {
				Name string `json:"name"`
			} `json:"calls"`
		} `json:"nestedCalls"` // toolResult
		Details *subResults `json:"details"` // toolResult
	} `json:"message"`
}

// Part is an assistant message's content part: a toolCall's name and
// arguments (as Pi's ai package writes ToolCall).
type Part struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	Arguments struct {
		Path string `json:"path"`
	} `json:"arguments"`
}

var (
	Header  = []byte(`"type":"session"`)
	Info    = []byte(`"type":"session_info"`)
	Model   = []byte(`"type":"model_change"`)
	Retitle = []byte(`"type":"title_change"`)
	Used    = []byte(`"usage":{`)
	UserMsg = []byte(`"role":"user"`)
	Asst    = []byte(`"role":"assistant"`)
	Nested  = []byte(`"nestedCalls":{`)
)

// SkillBlock is the skill a prompt calls up with /skill:name, which Pi
// sends as <skill name="…" location="…">, "" for none.
func SkillBlock(text string) string {
	rest, ok := strings.CutPrefix(text, `<skill name="`)
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, `"`)
	if !ok {
		return ""
	}
	return name
}

// SkillRead is the skill a read calls up: Pi's of a SKILL.md, named by
// its folder, or omp's of a skill:// URL; "" for any other call.
func SkillRead(p Part) string {
	if p.Name != "read" {
		return ""
	}
	path := strings.ReplaceAll(p.Arguments.Path, `\`, "/")
	if rest, ok := strings.CutPrefix(path, "skill://"); ok {
		// the skill itself, not a file it refers to
		name, file, _ := strings.Cut(strings.TrimSuffix(rest, "/"), "/")
		if file != "" && file != "SKILL.md" {
			return ""
		}
		return name
	}
	dir, file := pathpkg.Split(path)
	if file != "SKILL.md" || strings.Trim(dir, "/.") == "" {
		return ""
	}
	return pathpkg.Base(dir)
}

// Prompt is the words of a prompt, or "" for what an extension or a
// template put in wrapped in tags.
func Prompt(text string) string {
	t := strings.TrimSpace(text)
	if t == "" || strings.HasPrefix(t, "<") {
		return ""
	}
	return store.Title(t)
}

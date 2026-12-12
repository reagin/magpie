package sessions

import (
	"bytes"
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/kimi"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// subagentsOf are the subagents among a session's files, oldest first.
func subagentsOf(s store.Session, fs []store.File) []store.Subagent {
	var out []store.Subagent
	var spawned map[string]kimiSpawn
	for _, f := range fs {
		if f.Main {
			continue
		}
		st := store.Cache[f.Path]
		if st == nil {
			continue
		}
		sa := store.Subagent{Start: st.Start, Last: st.Last, Path: f.Path}
		switch s.Agent {
		case "claude", "qoder", "qoder-cn":
			sa.ID = SubagentOf(f.Path)
			// a compaction's own run (agent-acompact-<id>.jsonl) is no
			// subagent anyone started
			if sa.ID == "" || strings.HasPrefix(sa.ID, "acompact-") {
				continue
			}
			var m store.CCSubMeta
			if st.More().SubMeta != nil {
				m = *st.More().SubMeta
			} else {
				m = ccMeta(f.Path)
			}
			sa.Kind, sa.Parent = m.AgentType, m.ParentAgentID
			// the file only when the meta names no task: cmp.Or read
			// every Claude Code subagent's file for a title it threw away
			if sa.Title = m.Description; sa.Title == "" {
				if sa.Title = st.More().Task; sa.Title == "" {
					sa.Title = ccTask(f.Path)
				}
			}
		case "opencode":
			sa.ID = f.M().SID
			if f.M().Parent != s.ID {
				sa.Parent = f.M().Parent
			}
			sa.Title, sa.Kind = ocSubagentTitle(st.More().Named)
			sa.Title = cmp.Or(sa.Title, st.Title, st.More().First)
			// OpenCode 2 names the agent in the session's row, and its
			// titles no longer do (#2290)
			if v2, ok := f.M().Oc.(ocV2DB); ok {
				sa.Kind = cmp.Or(v2.agent(f.Path, f.M().SID), sa.Kind)
			}
		case "kimi":
			sa.ID = filepath.Base(filepath.Dir(f.Path))
			if spawned == nil {
				spawned = map[string]kimiSpawn{}
				for _, g := range fs {
					w := kimiWireOf(g.Path)
					for id, sp := range w.Spawned {
						spawned[id] = sp
					}
				}
			}
			sp := spawned[sa.ID]
			if sp.ParentAgentID != "main" {
				sa.Parent = sp.ParentAgentID
			}
			sa.Kind = sp.SubagentName
			if sa.Title = store.Title(sp.Description); sa.Title == "" {
				sa.Title = kimiWireOf(f.Path).Prompt
			}
		case "agy":
			// a conversation agy started as a subagent (agyFold)
			sa.ID = f.M().SID
			if f.M().Parent != s.ID {
				sa.Parent = f.M().Parent
			}
			if a := f.M().Agy; a != nil {
				sa.Kind = a.Kind
			}
			sa.Title = cmp.Or(st.More().Named, st.Title)
		default:
			continue
		}
		out = append(out, sa)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ccMeta reads the meta file of the Claude Code subagent whose file p is.
// One read is kept: Claude Code writes it as it starts the subagent. One
// not there yet is read again.
func ccMeta(p string) store.CCSubMeta {
	// kept by p, the subagent file's own path, which the session listing
	// holds already: the meta file's name, made again for every look-up,
	// was one more ~200-byte string kept for each of ~5k subagents
	if v, ok := ccMetas.Load(p); ok {
		return v.(store.CCSubMeta)
	}
	m, ok := readCCMeta(p)
	if !ok {
		return store.CCSubMeta{}
	}
	ccMetas.Store(p, m)
	return m
}

// readCCMeta reads the meta file beside the subagent file p; false when
// it isn't there or isn't JSON.
func readCCMeta(p string) (store.CCSubMeta, bool) {
	b, err := os.ReadFile(strings.TrimSuffix(p, ".jsonl") + ".meta.json")
	if err != nil {
		return store.CCSubMeta{}, false
	}
	var m store.CCSubMeta
	if json.Unmarshal(b, &m) != nil {
		return store.CCSubMeta{}, false
	}
	m.AgentType = m.AgentType[:min(len(m.AgentType), 128)]
	m.ParentAgentID = m.ParentAgentID[:min(len(m.ParentAgentID), 128)]
	m.Description = store.Title(m.Description)
	return m, true
}

var ccMetas sync.Map // subagent file path → store.CCSubMeta

// ccTask is what a Claude Code subagent was asked: its file's first user
// line, which Claude Code writes as it starts it, among its first 16. What
// was read, a task or none, is kept until the file's size or time changes,
// and only its first lines are read again then: every Sessions list asks
// for each subagent's task, and a file naming none was read on every ask.
func ccTask(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	if v, ok := ccTasks.Load(p); ok {
		if t := v.(ccTaskRead); fi.Size() == t.size && fi.ModTime().Equal(t.mod) {
			return t.task
		}
	}
	task, n := "", 0
	_, err = store.ScanAt(p, 0, nil, func(b []byte, _, _ int64) bool {
		if n++; n > 16 {
			return false
		}
		if !bytes.Contains(b, ccUserLine) {
			return true
		}
		var l struct {
			Type    string `json:"type"`
			IsMeta  bool   `json:"isMeta"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(b, &l) == nil && l.Type == "user" && !l.IsMeta {
			task = store.Untagged(claude.Text(l.Message.Content))
		}
		return task == ""
	})
	if err != nil {
		// not readable now: what was read before, if anything
		if v, ok := ccTasks.Load(p); ok {
			return v.(ccTaskRead).task
		}
		return ""
	}
	// the size and time from before the read: a line written while it was
	// read changes them, and the file is read again on the next ask
	ccTasks.Store(p, ccTaskRead{task: task, size: fi.Size(), mod: fi.ModTime()})
	return task
}

// ccTaskRead is what ccTask read of a file, as of its size and time.
type ccTaskRead struct {
	task string
	size int64
	mod  time.Time
}

var ccTasks sync.Map

// ocSubagentTitle splits the title OpenCode gives a session its task tool
// starts, "<description> (@<agent> subagent)", into the two. A title it
// made up itself ("Child session - <time>") is none.
func ocSubagentTitle(named string) (string, string) {
	if named == "" || opencode.DefaultTitle(named) {
		return "", ""
	}
	if rest, ok := strings.CutSuffix(named, " subagent)"); ok {
		if i := strings.LastIndex(rest, " (@"); i > 0 {
			return strings.TrimSpace(rest[:i]), rest[i+3:]
		}
	}
	return named, ""
}

// agent is the agent OpenCode 2 ran a session as, session_v2.agent
// ("general", "explore"), "" when it names none or the column isn't there.
// One found is kept: a session's agent is set as it starts.
func (s ocV2DB) agent(path, sid string) string {
	if v, ok := ocAgents.Load(path); ok {
		return v.(string)
	}
	var a sql.NullString
	if s.db.QueryRow(`SELECT agent FROM session_v2 WHERE id = ?`, sid).Scan(&a) != nil || a.String == "" {
		return ""
	}
	k := a.String[:min(len(a.String), 128)]
	ocAgents.Store(path, k)
	return k
}

var ocAgents sync.Map

// kimiSpawn is Kimi Code's subagent.spawned record, which the agent that
// started a subagent writes in its own wire.jsonl.
type kimiSpawn struct {
	SubagentID    string `json:"subagentId"`
	SubagentName  string `json:"subagentName"`
	ParentAgentID string `json:"parentAgentId"`
	Description   string `json:"description"`
}

// kimiWireSubs is what a Kimi wire file says of subagents: those its agent
// started, and, of a subagent's own, the task it was given.
type kimiWireSubs struct {
	size    int64
	mod     time.Time
	Spawned map[string]kimiSpawn
	Prompt  string
}

var (
	kimiWires     sync.Map
	kimiSpawned   = []byte(`"subagent.spawned"`)
	kimiPromptRec = []byte(`"turn.prompt"`)
)

// kimiWireOf reads a wire file for its subagents, again only once it
// changes.
func kimiWireOf(p string) kimiWireSubs {
	fi, err := os.Stat(p)
	if err != nil {
		return kimiWireSubs{}
	}
	if v, ok := kimiWires.Load(p); ok {
		if w := v.(kimiWireSubs); w.size == fi.Size() && w.mod.Equal(fi.ModTime()) {
			return w
		}
	}
	w := kimiWireSubs{size: fi.Size(), mod: fi.ModTime()}
	main := filepath.Base(filepath.Dir(p)) == "main"
	scan(p, 0, func(b []byte) {
		switch {
		case bytes.Contains(b, kimiSpawned):
			var r struct {
				Type string `json:"type"`
				kimiSpawn
			}
			if json.Unmarshal(b, &r) == nil && r.Type == "subagent.spawned" && r.SubagentID != "" {
				if w.Spawned == nil {
					w.Spawned = map[string]kimiSpawn{}
				}
				r.SubagentName = r.SubagentName[:min(len(r.SubagentName), 128)]
				w.Spawned[r.SubagentID] = r.kimiSpawn
			}
		case !main && w.Prompt == "" && bytes.Contains(b, kimiPromptRec):
			var r kimi.Wire
			if json.Unmarshal(b, &r) == nil && r.Type == "turn.prompt" {
				var text []string
				for _, p := range r.Input {
					if p.Type == "text" {
						text = append(text, p.Text)
					}
				}
				w.Prompt = store.Title(strings.Join(text, " "))
			}
		}
	})
	kimiWires.Store(p, w)
	return w
}

// ErrNoSubagent is a subagent the session doesn't have.
var ErrNoSubagent = errors.New("no such subagent in this session")

// SubagentTranscript is the conversation of the session's subagent sub.
func SubagentTranscript(s store.Session, sub string) (Transcript, error) {
	return SubagentTranscriptAfter(s, sub, 0)
}

// SubagentTranscriptAfter is SubagentTranscript from the part after the
// first n (TranscriptAfter).
func SubagentTranscriptAfter(s store.Session, sub string, n int) (Transcript, error) {
	if !store.Reads(s.Agent) {
		return Transcript{Parts: []store.Part{}}, ErrNotRead
	}
	c, ok := subagentSession(s, sub)
	if !ok {
		return Transcript{Parts: []store.Part{}}, ErrNoSubagent
	}
	return TranscriptAfter(c, n)
}

// SubagentCounted is Counted for the session's subagent sub.
func SubagentCounted(s store.Session, sub string, t Transcript) (Transcript, error) {
	c, ok := subagentSession(s, sub)
	if !ok {
		return t, ErrNoSubagent
	}
	return Counted(c, t)
}

// subagentSession is the session's subagent sub, read as a session of its
// own.
func subagentSession(s store.Session, sub string) (store.Session, bool) {
	for _, sa := range s.Subagents {
		if sa.ID == sub {
			return store.Session{Agent: s.Agent, ID: sa.ID, Path: sa.Path}, true
		}
	}
	return store.Session{}, false
}

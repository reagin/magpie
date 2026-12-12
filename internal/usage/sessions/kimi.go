package sessions

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/kimi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Kimi Code's sessions (#1913, infinitr0us; the reader follows ggbdpq's
// notes on the issue). A session is the folder sessions/<workdir slug>/
// <session id>/ of Kimi's home (KimiCodeDir), the same one its calls are
// read from (calls_kimi.go): each of its agents writes
// agents/<agent>/wire.jsonl, and state.json beside agents/ holds what the
// session is called. As Kimi Code's own normalizeSessionMeta
// (packages/agent-core-v2/src/session/sessionMetadata) reads it:
//
//   - title, a name the user gave when isCustomTitle is true (or titleKind
//     is "custom", or an old customTitle is set), else Kimi's own;
//   - cwd, or workDir before protocol 1.5; a state.json with neither (an
//     early 1.4 session, one migrated from the Python kimi-cli) has its
//     folder in session_index.jsonl at the root of Kimi's home (#2103);
//   - createdAt and updatedAt, epoch milliseconds from 1.5 on, RFC 3339
//     strings before;
//   - forkedFrom, the session a fork was made from.
//
// The session's id is its folder's name: 1.4's state.json has no id. A
// session archived in Kimi is listed all the same, as Codex's archived
// rollouts are.
//
// The wire records counted: usage.record (one a model response, the same
// tokens Usage counts, a subagent's in its own file), turn.prompt whose
// origin is the user (a prompt typed; a subagent's are its parent's
// system_trigger), a loop step.end that ends the turn (a reply) and a loop
// tool.call. Every record from 1.4 on carries its time in ms; 1.0's (a
// session migrated from the Python kimi-cli) carry none, and its state.json
// dates it.
//
// A fork copies its source's wire records into its own files unchanged,
// times included, then appends {"type":"forked","agentId":…,"time":…}
// (copyAgentWire / appendForkedMarker in Kimi's sessionLifecycleService):
// only the records after the last such marker are the fork's own. A fork
// written without one (forkedFrom set, no marker) counts from its createdAt,
// which Kimi sets after the copy.
//
// Unlike the call reader, a call made through magpie's own entry (a model
// keyed magpie/<provider>/<model>) counts here, as the session's own spend,
// under <provider>/<model>.
//
// `kimi --session <id>` picks one up again (apps/kimi-code/src/cli).

// kimiFilesIn are the wire files of every session under a Kimi Code home's
// sessions folder, one file an agent; the session's own is its main. A
// session migrated from the Python kimi-cli (a ses_* folder) is read too.
// state.json is part of the main file, so a title changed there reads the
// session again.
func kimiFilesIn(sessions string) []store.File {
	if !store.Reads("kimi") {
		return nil
	}
	paths, _ := SessionGlob(filepath.Join(sessions, "*", "*", "agents", "*", "wire.jsonl"))
	var out []store.File
	for _, p := range paths {
		agentDir := filepath.Dir(p)
		dir := filepath.Dir(filepath.Dir(agentDir))
		f := store.File{Agent: "kimi", Key: "kimi:" + filepath.Base(dir), Path: p, Main: filepath.Base(agentDir) == "main"}
		if !store.Stat(&f) {
			continue
		}
		if f.Main {
			m := store.File{Path: filepath.Join(dir, "state.json")}
			if store.Stat(&m) {
				f.Size += m.Size
				if m.Mod.After(f.Mod) {
					f.Mod = m.Mod
				}
			}
		}
		out = append(out, f)
	}
	return out
}

// kimiFiles are Kimi Code's sessions on this computer.
func kimiFiles() []store.File { return kimiFilesIn(kimi.Sessions()) }

// kimiIndexedWorkDir is the folder session_index.jsonl gives the session a
// main wire file is in, for a state.json that names none (#2103,
// infinitr0us). "" when the index has no line for it.
func kimiIndexedWorkDir(wire string) string {
	dir := filepath.Dir(filepath.Dir(filepath.Dir(wire)))
	path := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(dir))), "session_index.jsonl")
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	kimi.Index.Lock()
	defer kimi.Index.Unlock()
	if kimi.Index.Path != path || kimi.Index.Size != fi.Size() || !kimi.Index.Modified.Equal(fi.ModTime()) {
		workDirs := map[string]string{}
		scan(path, 0, func(b []byte) {
			var l struct {
				SessionID string `json:"sessionId"`
				WorkDir   string `json:"workDir"`
			}
			if json.Unmarshal(b, &l) == nil && l.SessionID != "" && l.WorkDir != "" {
				workDirs[l.SessionID] = l.WorkDir
			}
		})
		kimi.Index.Path, kimi.Index.Size, kimi.Index.Modified, kimi.Index.WorkDirs = path, fi.Size(), fi.ModTime(), workDirs
	}
	return kimi.Index.WorkDirs[filepath.Base(dir)]
}

// parseKimi reads one agent's wire file of a session, with the session's
// state.json for its own. Kimi only appends to a wire file, so one read
// before is read on from where that read left off; state.json, rewritten
// as the session goes on, is read again each time. A file cut short or
// replaced, or a state.json that now says another creation or fork, is
// read whole again.
func parseKimi(f store.File, old *store.State) *store.State {
	var c store.KimiCarry
	var st kimi.State
	hasSt := false
	if st, hasSt = kimi.StateOf(f.Path); hasSt {
		c.Created = kimi.Time(st.CreatedAt)
		c.Forked = st.ForkedFrom != ""
		if c.Forked {
			c.Since = c.Created
		}
	}
	fresh := func() *store.State {
		s := &store.State{}
		if hasSt && f.Main {
			s.Saw(c.Created, true)
		}
		return s
	}
	var s *store.State
	var off int64
	if o := old; o != nil && o.More().Kimi != nil && o.More().Kimi.Created.Equal(c.Created) && o.More().Kimi.Forked == c.Forked && o.More().Kimi.Tail.Holds(f.Path) {
		s, c, off = o.Clone(), *o.More().Kimi, o.More().Kimi.Tail.Off
	} else {
		s = fresh()
	}
	end, err := store.ScanAt(f.Path, off, nil, func(b []byte, _, _ int64) bool {
		if c.Forked && bytes.Contains(b, kimi.Forked) {
			var r kimi.Wire
			if json.Unmarshal(b, &r) == nil && r.Type == "forked" {
				// a fork's copy of its source ends at its last marker:
				// what was counted before it is its source's
				s, c.Since = fresh(), time.Time{}
				return true
			}
		}
		kimi.Count(s, b, c.Since, f.Main)
		return true
	})
	c.Tail = nil
	if err == nil {
		c.Tail = store.MarkTail(f.Path, end, 0, end)
	}
	s.Size, s.Mod = f.Size, f.Mod.UnixNano()
	if hasSt && f.Main {
		s.Cwd = cmp.Or(st.Cwd, st.WorkDir, kimiIndexedWorkDir(f.Path))
		s.Own().Custom, s.Own().Named = st.Names()
		s.Own().Custom, s.Own().Named = store.Title(s.More().Custom), store.Title(s.More().Named)
	}
	s.Own().Kimi = &c
	return s
}

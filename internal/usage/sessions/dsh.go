package sessions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/dsh"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// DeepSeek Harness (dsh) keeps a session in a folder of its own, under
// $DSH_HOME/sessions/ (~/.dsh), in a folder per working directory: its
// events a line each, in session.jsonl, zstd frames appended a batch at a
// time (session.jsonl.zstd) unless compression is off. A newer format is
// session.v<N>.jsonl[.zstd]; the file of an older one stays behind when
// the session is carried over, so only the latest is read. The first line
// is the header — the session's id, cwd and time made, and for a
// subagent's its parent's id (parentSession, delegationDepth 1 and more) —
// then an event per line: {type, seq, time, data}. A "user/message" is a
// prompt typed when its source's kind is "user" (else instructions, a
// plugin's, a subagent's report…), a "session/title" names the session,
// an "assistant/message" carries its model and its usage — input
// without the cache, output with the reasoning — and a "tool/call" is a
// tool called, {name, arguments}; a skill is a call of the skill tool,
// or, typed as /<skill>, a "user/message" whose source is
// {kind: "skill-invocation", name: <skill>}. A session forked from
// another starts with that one's events: before format 2 the first
// seedLength of them, after it those up to a "session/end-seed" said to be
// inherited. They count where they were first written. dsh has no command
// that picks up a session by its id.

func dshFiles() []store.File {
	if !store.Reads("dsh") {
		return nil
	}
	dirs, _ := filepath.Glob(filepath.Join(dsh.Dir(), "sessions", "*", "*"))
	var out []store.File
	parent := map[string]string{}
	seen := map[string]bool{}
	dsh.Mu.Lock()
	defer dsh.Mu.Unlock()
	for _, d := range dirs {
		es, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		// the latest format's file, the one written last of its two kinds
		var f store.File
		gen := -1
		for _, e := range es {
			m := dsh.Name.FindStringSubmatch(e.Name())
			if m == nil {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			c := store.File{Agent: "dsh", Path: filepath.Join(d, e.Name()), Main: true}
			if !store.Stat(&c) || n < gen || n == gen && !c.Mod.After(f.Mod) {
				continue
			}
			f, gen = c, n
		}
		if gen < 0 {
			continue
		}
		h, ok := dsh.Heads[f.Path]
		if !ok {
			if h, ok = dsh.ReadHead(f.Path); !ok {
				continue
			}
			dsh.Heads[f.Path] = h
		}
		seen[f.Path] = true
		f.W().SID = h.ID
		if h.DelegationDepth > 0 {
			parent[h.ID] = h.ParentSession
		}
		out = append(out, f)
	}
	for p := range dsh.Heads {
		if !seen[p] {
			delete(dsh.Heads, p)
		}
	}
	for i := range out {
		root := out[i].M().SID
		for n := 0; parent[root] != "" && n < 64; n++ {
			root = parent[root]
		}
		out[i].Key = "dsh:" + root
		out[i].Main = parent[out[i].M().SID] == ""
	}
	return out
}

// dshCacheRecord is the row dsh's session listing caches of a session
// (dsh-session-projection-cache, on dsh-storage-json's per-record layout):
// <dsh>/storages/session_projcache/sessions/<id>.json. "" for an id that
// layout can't hold.
func dshCacheRecord(id string) string {
	if !store.SafeID.MatchString(id) {
		return ""
	}
	return filepath.Join(dsh.Dir(), "storages", "session_projcache", "sessions", id+".json")
}

// parseDsh reads a session file. dsh only appends to one, a line at a time
// or, packed, a frame of lines at a time, so a file read before is read on
// from where that read left off: a packed one from the frame it left off
// in. A file cut short or replaced is read whole again, and a line or frame
// not yet written whole waits for the next read.
func parseDsh(f store.File, old *store.State) *store.State {
	var s *store.State
	var c store.DshCarry
	var off, skip int64
	if old != nil && old.More().Dsh != nil && old.More().Dsh.Tail.Holds(f.Path) {
		s, c = old.Clone(), *old.More().Dsh
		off, skip = c.Tail.Off, c.Tail.Skip
	} else {
		s = &store.State{}
	}
	s.Size, s.Mod = f.Size, f.Mod.UnixNano()
	headed := c.Tail != nil
	ok := true
	each := func(b []byte) bool {
		b = bytes.TrimSpace(b)
		if len(b) == 0 || len(b) > store.MaxLine {
			return true
		}
		if !headed {
			headed = true
			if json.Unmarshal(b, &c.Head) != nil || c.Head.Type != "session" {
				ok = false
				return false
			}
			s.ID, s.Cwd = c.Head.ID, c.Head.Cwd
			s.Saw(store.UnixMilli(c.Head.CreatedAt), f.Main)
			return true
		}
		dshCount(s, &c.Head, b, f.Main)
		return true
	}
	var next, nextSkip, end int64
	var err error
	if store.Packed(f.Path) {
		next, nextSkip, end, err = scanFrames(f.Path, off, skip, each)
	} else {
		next, err = store.ScanAt(f.Path, off, nil, func(b []byte, _, _ int64) bool { return each(b) })
		end = next
	}
	if !ok {
		// not a session's file: only its size and time
		return &store.State{Size: f.Size, Mod: f.Mod.UnixNano()}
	}
	c.Tail = nil
	if err == nil {
		c.Tail = store.MarkTail(f.Path, next, nextSkip, end)
	}
	s.Own().Dsh = &c
	return s
}

// dshCount counts one event of a session file after its header.
func dshCount(s *store.State, h *store.DshHead, b []byte, main bool) {
	var e dsh.Event
	if dsh.Want(b) {
		if json.Unmarshal(b, &e) != nil || e.Type == "" {
			return
		}
	} else if t := dsh.Num(b, "time"); t > 0 {
		// only its time and place looked at
		e.Time = t
		if n := dsh.Num(b, "seq"); n >= 0 {
			e.Seq = &n
		}
	} else {
		return
	}
	switch e.Type {
	case "user/message":
		if main && s.Title == "" && s.More().First == "" && e.Data.Source.Kind == "user" {
			s.Own().Convs = append(s.More().Convs, dsh.Convs(e.Data.Content)...)
			if t := claude.Text(e.Data.Content); strings.HasPrefix(t, "<") {
				s.Own().First = store.Untagged(t)
			} else {
				s.Title = store.Title(t)
			}
		}
		if main {
			// the messages of the turn under way, as its file has them
			// before the request goes out: the newest of them are what a
			// request still answering carried (TurnConvs, ownerLast). One
			// spelling is enough, the gateway writes the request's that
			// way (dshLastConvs); a file with no turn/start keeps its
			// newest few
			if c := dsh.Convs(e.Data.Content); len(c) > 0 {
				s.Own().TurnConvs = append(s.More().TurnConvs, c[0])
				if n := len(s.More().TurnConvs); n > dsh.TurnKept {
					s.Own().TurnConvs = slices.Clone(s.More().TurnConvs[n-dsh.TurnKept:])
				}
			}
		}
	case "turn/start":
		if main {
			s.Own().TurnConvs = nil
		}
	case "session/title":
		if t := store.Title(e.Data.Title); t != "" {
			s.Own().Named = t
		}
	case "session/title-llm-request":
		if main {
			for _, m := range e.Data.Messages {
				if m.Role == "user" {
					s.Own().Convs = append(s.More().Convs, dsh.Convs(m.Content)...)
					break
				}
			}
		}
	case "session/end-seed":
		if h.Version >= 2 && h.IsSeeded && e.Data.Inherited {
			// the events a fork was seeded with end here: what was
			// counted of them is its source's. What they opened is
			// kept: dsh writes no parentSession for a fork, so the
			// openings its seed carried are all that says the fork
			// came from them (SeedConvs)
			n := &store.State{ID: s.ID, Cwd: s.Cwd, Title: s.Title, Size: s.Size, Mod: s.Mod,
				StateMore: store.MoreOf(store.StateMore{First: s.More().First, Named: s.More().Named,
					SeedConvs: append(append([]string(nil), s.More().SeedConvs...), s.More().Convs...)})}
			n.Saw(store.UnixMilli(h.CreatedAt), main)
			*s = *n
			return
		}
	}
	if h.Version < 2 && e.Seq != nil && *e.Seq < h.SeedLength {
		return
	}
	if e.Type == "assistant/message" && main {
		if src := e.Data.Message.Source; dsh.GatewayProvider(src) {
			if id := src.ReplayState.Response.ResponseID; id != "" {
				s.Own().ResponseIDs = append(s.More().ResponseIDs, id)
			}
		}
	}
	at := store.UnixMilli(e.Time)
	s.Saw(at, main)
	switch {
	case e.Type == "tool/call":
		s.Tool(at, e.Data.Name, dsh.Skill(e.Data.Name, e.Data.Arguments))
	case e.Type == "user/message" && e.Data.Source.Kind == "skill-invocation":
		// a /<skill> typed: dsh puts the skill's text in after the prompt
		s.Tool(at, "", e.Data.Source.Name)
	}
	if u := e.Data.Usage; e.Type == "assistant/message" && u != nil && e.Data.Message.Source.Model != "" {
		s.UseAt(at, e.Data.Message.Source.Model, store.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite})
	}
}

package sessions

import (
	"bytes"
	"encoding/json"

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
		dsh.Count(s, &c.Head, b, f.Main)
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

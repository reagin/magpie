package sessions

import (
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/devin"
	"github.com/yetone/magpie/internal/usage/sessions/droid"
	"github.com/yetone/magpie/internal/usage/sessions/grok"
	"github.com/yetone/magpie/internal/usage/sessions/hermes"
	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/workbuddy"
)

// parserFor is the source of truth for both parsing and window admission.
// A default line reader is Claude-compatible, including both Qoder variants.
type sessionParser struct {
	whole func(store.File) *store.State
	// grow reads a file on from where the kept parse of it left off, when
	// the file has only grown since (tail.go), else whole
	grow   func(store.File, *store.State) *store.State
	line   func(*store.State, []byte, bool)
	claude bool
}

func parserFor(agent string) sessionParser {
	switch agent {
	case "hermes":
		return sessionParser{whole: hermes.Parse}
	case "alma":
		return sessionParser{whole: parseAlma}
	case "openmausbot":
		return sessionParser{whole: parseOpenMausBot}
	case "catpaw":
		return sessionParser{whole: parseCatPaw}
	case "dim":
		return sessionParser{grow: parseDim}
	case "liveagent":
		return sessionParser{whole: parseLiveAgent}
	case "devin":
		return sessionParser{whole: devin.Parse}
	case "opencode", "zcode":
		return sessionParser{whole: parseOpenCode}
	case "dsh":
		return sessionParser{grow: parseDsh}
	case "cline":
		return sessionParser{grow: parseCline}
	case "grok":
		return sessionParser{grow: grok.Parse}
	case "kimi":
		return sessionParser{grow: parseKimi}
	case "droid":
		return sessionParser{grow: droid.Parse}
	case "agy":
		return sessionParser{grow: parseAgy}
	case "antigravity":
		return sessionParser{whole: parseAntigravity} // #2190
	case "cursor":
		return sessionParser{whole: parseCursor}
	case "codex":
		return sessionParser{line: codexBody}
	case "pi", "raft", "cindy", "stepcode", "omp":
		return sessionParser{line: pi.Parse}
	case "workbuddy", "workbuddy-ai", "codebuddy":
		return sessionParser{line: workbuddyLine}
	default:
		return sessionParser{line: claudeLine, claude: true}
	}
}

// parse reads a file on from where old left it, or from the start.
func parse(f store.File, old *store.State) *store.State { return parseWith(f, old, nil) }

// parseWith is parse with calls, when not nil, reading the file's calls on
// the same pass.
func parseWith(f store.File, old *store.State, calls *callsRide) *store.State {
	s := parseRead(f, old, calls)
	if s != nil && s.StateMore.Zero() {
		s.StateMore = nil // only empty values were written through own()
	}
	return s
}

func parseRead(f store.File, old *store.State, calls *callsRide) *store.State {
	defer func() {
		if calls != nil {
			calls.release()
		}
	}()
	// sessions.json keeps aggregates only, and a rollout's window beside it
	// (codex_window.go). A changed rollout with no window of its read kept
	// rebuilds it from the source.
	old = codexWindowed(f, old)
	if f.Agent == "codex" && old != nil && old.Codex == nil {
		old = nil
	}
	parser := parserFor(f.Agent)
	if parser.whole != nil {
		return parser.whole(f)
	}
	if parser.grow != nil {
		return parser.grow(f, old)
	}
	// Every source using claudeLine must rebuild a missing transient window.
	if parser.claude && old != nil && old.Claude == nil {
		old = nil
	}
	if ccStale(f, old) {
		old = nil
	}

	headBytes := store.HeadOf(f.Path)
	var s *store.State
	if old != nil && !store.Packed(f.Path) && f.Size >= old.Size && old.Off <= f.Size && store.SameHead(headBytes, old.Head, int(old.HeadSize)) && old.ContentHash != (store.Digest{}) && store.PrefixHash(f.Path, old.Size) == old.ContentHash {
		s = old.Clone()
	} else {
		s = &store.State{}
	}
	s.Size, s.Mod = f.Size, f.Mod.UnixNano()
	s.Head, s.HeadSize = store.HeadDigest(headBytes), int32(len(headBytes))
	s.CdRead = parser.claude
	s.ContentHash = store.PrefixHash(f.Path, f.Size)
	var head func([]byte) bool
	s.Agent, s.ParsePath = f.Agent, f.Path
	if f.Agent == "codex" {
		head = func(b []byte) bool { return codex.Head(s, b, f.Main) }
	}
	line := func(b []byte, _, _ int64) bool {
		parser.line(s, b, f.Main)
		return true
	}
	if calls != nil && (s.Off != 0 || calls.st.Off != 0) {
		calls.release() // a read goes on from where it was
		calls = nil
	}
	if calls != nil {
		head, line = calls.ride(head, line)
	}
	var thin func([]byte) (store.Thinner, bool)
	switch {
	case parser.claude:
		thin = thinClaude
	case f.Agent == "codex":
		thin = thinCodex
	}
	off, err := store.ScanThin(f.Path, s.Off, head, thin, line)
	if err == nil {
		s.Off = off
	}
	if calls != nil {
		calls.finish(off, err)
	}
	if parser.claude && !f.Main && err == nil && SubagentOf(f.Path) != "" {
		// read: found or not, so the parse is not read again for it
		s.Own().TaskRead = true
		if s.More().SubMeta == nil {
			if m, ok := readCCMeta(f.Path); ok {
				s.Own().SubMeta = &m
			}
		}
	}
	if workbuddy.IsBuddy(f.Agent) && s.Cwd == "" {
		workbuddy.Meta(s, f.Path)
	}
	return s
}

// scan calls fn on each whole line of the file from off, and returns the
// offset after the last one. A line still being written is left for later.
func scan(path string, off int64, fn func([]byte)) (int64, error) {
	return scanHead(path, off, nil, fn)
}

func scanHead(path string, off int64, head func([]byte) bool, fn func([]byte)) (int64, error) {
	return store.ScanAt(path, off, head, func(b []byte, _, _ int64) bool { fn(b); return true })
}

// ---- pricing ----------------------------------------------------------------

var dated = lazyre.New(`-\d{8}$`)

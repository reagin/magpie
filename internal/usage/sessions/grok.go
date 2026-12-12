package sessions

import (
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/grok"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Grok Build keeps a session in a folder of its own under its sessions
// folder (~/.grok/sessions), in a folder per working directory, its path
// URL-encoded: <cwd>/<session id>/. summary.json there names the id, the
// cwd, the time it was made, its model-generated title (generated_title,
// else session_summary), the session it was forked from or restored from
// (parent_session_id) and, for a subagent's, a session_kind that starts
// with "subagent". updates.jsonl is the session's events, one a line, each
// with its time (timestamp, in seconds); a "turn_completed" one carries
// what the turn spent, by model (usage.modelUsage): input with what was
// read from the cache in it (cachedReadTokens), output with the reasoning.
// A subagent's session is a folder of its own beside the others, its turns
// only its own — its parent's are the coordinator's — so it counts in the
// session it ran in, once. A fork starts with a copy of its source's
// updates, counted where they were first written: only those from the time
// it was made on count in it. `grok --resume <id>` picks one up again.
//
// A "tool_call" update is a call of a tool, written once a call (the
// "tool_call_update"s after it are its progress), its name in
// _meta["x.ai/tool"].name. Grok Build has no tool for skills: its prompt
// lists each skill's SKILL.md by its path, and the model calls one up by
// reading that file (read_file, or a command run_terminal_command runs),
// as Codex's does. The user calls one up by typing /<name>: the prompt goes
// in the updates as typed, and the skill's text is put in it only in
// chat_history.jsonl, so a /<name> prompt counts as that skill when a
// skill or command of that name is in one of the folders Grok Build finds
// them in. Its own commands (/compact) are marked hostTurn.

// grokKinds keeps each summary's kind as the listing last read it: a
// listing runs on every poll, and reading and decoding every session's
// summary each time cost more than the rest of the listing together.
var grokKinds listMemo[grok.Kind]

func grokFiles() []store.File {
	if !store.Reads("grok") {
		return nil
	}
	kinds := grokKinds.round()
	defer kinds.done()
	root := filepath.Join(grok.Dir(), "sessions")
	paths, _ := filepath.Glob(filepath.Join(root, "*", "*", "updates.jsonl"))
	// a session's subagents are named in its subagents/ folder too
	parentOf := map[string]string{}
	subs, _ := filepath.Glob(filepath.Join(root, "*", "*", "subagents", "*"))
	for _, p := range subs {
		child := strings.TrimSuffix(filepath.Base(p), ".json")
		parentOf[child] = filepath.Base(filepath.Dir(filepath.Dir(p)))
	}
	var out []store.File
	for _, p := range paths {
		dir := filepath.Dir(p)
		id := filepath.Base(dir)
		f := store.File{Agent: "grok", Key: "grok:" + id, Path: p, Main: true}
		if !store.Stat(&f) {
			continue
		}
		// its title, its cwd and whose subagent it is are in its summary
		m := store.File{Path: filepath.Join(dir, "summary.json")}
		if store.Stat(&m) {
			f.W().Manifest = m.Path
			f.Size += m.Size
			if m.Mod.After(f.Mod) {
				f.Mod = m.Mod
			}
			s, ok := kinds.get(m.Path, m.Size, m.Mod.Time(), func() (grok.Kind, bool) {
				s, ok := grok.ReadSummary(m.Path)
				return grok.Kind{Kind: s.Kind, Parent: s.Parent}, ok
			})
			if ok && strings.HasPrefix(s.Kind, "subagent") {
				parent := s.Parent
				if parent == "" {
					parent = parentOf[id]
				}
				if parent != "" && parent != id && store.SafeID.MatchString(parent) {
					f.Key, f.Main = "grok:"+parent, false
				}
			}
		}
		out = append(out, f)
	}
	return out
}

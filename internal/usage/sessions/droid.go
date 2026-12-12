package sessions

import (
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/droid"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Factory's Droid keeps a session under its sessions folder
// (~/.factory/sessions, or $FACTORY_HOME_OVERRIDE/.factory/sessions), in a
// folder per working directory (older ones right in it): <id>.jsonl, the
// transcript, and <id>.settings.json beside it. The transcript's first line
// is a session_start event — the id, droid's title for it, the cwd, the
// session it was forked from (parent, with forkedAtMessageId the last
// message it copied) and, for a subagent's or a /btw side question's, the
// session that called it (callingSessionId). Each line after is an event,
// a "message" one carrying its time (ISO) and the message, role and content
// blocks as Anthropic's. What the session spent is in its settings, one
// running total of its own (tokenUsage: input without the cache, output
// with the thinking in it) for the model it is on (model); a fork starts at
// none, and a subagent's counts in the session that called it. The total
// isn't split by turn, so it counts on the day of the last message.
// `droid --resume <id>` picks one up again.

// droidCallers is whose subagent each transcript is, as its session_start
// line said when the listing last read it: a listing runs on every poll, and
// opening every session's transcript for its first line each time cost more
// than the rest of the listing together.
var droidCallers listMemo[string]

func droidFiles() []store.File {
	if !store.Reads("droid") {
		return nil
	}
	root := filepath.Join(droid.FactoryDir(), "sessions")
	a, _ := filepath.Glob(filepath.Join(root, "*.jsonl"))
	b, _ := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
	callers := droidCallers.round()
	defer callers.done()
	var out []store.File
	for _, p := range append(a, b...) {
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if !store.SafeID.MatchString(id) {
			continue
		}
		f := store.File{Agent: "droid", Key: "droid:" + id, Path: p, Main: true}
		if !store.Stat(&f) {
			continue
		}
		calling, _ := callers.get(p, f.Size, f.Mod.Time(), func() (string, bool) {
			s, ok := droid.ReadStart(p)
			return s.Calling, ok
		})
		// what it spent and on which model are in its settings
		m := store.File{Path: strings.TrimSuffix(p, ".jsonl") + ".settings.json"}
		if store.Stat(&m) {
			f.W().Manifest = m.Path
			f.Size += m.Size
			if m.Mod.After(f.Mod) {
				f.Mod = m.Mod
			}
		}
		if calling != "" && calling != id && store.SafeID.MatchString(calling) {
			f.Key, f.Main = "droid:"+calling, false
		}
		out = append(out, f)
	}
	return out
}

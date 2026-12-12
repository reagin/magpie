package sessions

// Carrying a conversation over from and to Pi and oh-my-pi (@Crayon_CN on
// X: every agent, both ways).
//
// Read: the branch the session is on, as Pi builds what it sends its model
// (buildContextEntries in Pi 1.7's session-manager.js, which omp 19's
// session-context.ts follows): from the last entry written back through
// each entry's parent; after a compaction, its summary in Pi's own words
// (COMPACTION_SUMMARY_PREFIX), then the entries it kept and what came after;
// a branch_summary in Pi's words too; a context_edit's replacement for the
// entry it edits. A user's words and images, the assistant's text and each
// toolCall with its toolResult; Pi's and omp's "bash" carried as a shell
// command. A `!command` the user ran (bashExecution) is what Pi tells the
// model of it. Reasoning, system and extension (custom_message) messages
// aren't carried.
//
// Written: a new session file where the agent keeps the folder's:
//   - Pi: <Pi dir>/sessions/--<cwd, / \ : as ->--/ (or the one folder the
//     user keeps them in), <time>_<uuid v7>.jsonl: the version-3 header,
//     then a message entry per line, each naming the one before it. The
//     assistant's lines say "<synthetic>" with no usage, so nothing counts
//     as spent; a model_change last names the model Pi's settings have
//     (the folder's .pi/settings.json, else its own), which Pi goes on
//     with, so it has no model of the carried lines to restore.
//   - omp: <omp sessions>/<the folder as omp names it>/, the same file
//     behind omp's 256-byte title line, and a header with the title. omp
//     passes over "<synthetic>" when it looks for a session's model, so it
//     goes on with its own default.
// A shell command is the agent's bash call and result; any other call is
// the words the agent said.

import (
	"path/filepath"
	"runtime"
	"time"

	"github.com/google/uuid"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ---- reading Pi and omp

// ---- writing Pi and omp

// piLines are items as Pi's (and omp's) message entries, each naming the
// one before it, after the entry parent; and the id of the last.
func piLines(cwd, parent string, items []store.CarryItem, now time.Time, id func() string) ([][]byte, string) {
	var lines [][]byte
	entry := func(at time.Time, message store.Ordered) {
		e := id()
		lines = append(lines, store.JSONLine(store.Obj("type", "message", "id", e, "parentId", nilIfEmpty(parent),
			"timestamp", store.CarryStamp(at, now), "message", message)))
		parent = e
	}
	ms := func(at time.Time) int64 {
		if at.IsZero() {
			at = now
		}
		return at.UnixMilli()
	}
	var said []any // the assistant's message while it goes on
	var saidAt time.Time
	flush := func(stop string) {
		if len(said) == 0 {
			return
		}
		entry(saidAt, store.Obj("role", "assistant", "content", said, "api", "carried", "provider", "carried", "model", "<synthetic>",
			"usage", store.Obj("input", 0, "output", 0, "cacheRead", 0, "cacheWrite", 0, "totalTokens", 0,
				"cost", store.Obj("input", 0, "output", 0, "cacheRead", 0, "cacheWrite", 0, "total", 0)),
			"stopReason", stop, "timestamp", ms(saidAt)))
		said = nil
	}
	say := func(at time.Time, block store.Ordered) {
		if len(said) == 0 {
			saidAt = at
		}
		said = append(said, block)
	}
	for _, it := range items {
		switch it.Kind {
		case "user":
			flush("stop")
			content := []any{}
			if it.Text != "" {
				content = append(content, store.Obj("type", "text", "text", it.Text))
			}
			for _, img := range it.Images {
				if mt, data, ok := store.SplitDataURL(img); ok {
					content = append(content, store.Obj("type", "image", "data", data, "mimeType", mt))
				}
			}
			entry(it.Time, store.Obj("role", "user", "content", content, "timestamp", ms(it.Time)))
		case "assistant":
			say(it.Time, store.Obj("type", "text", "text", it.Text))
		case "call":
			if it.Shell == "" {
				say(it.Time, store.Obj("type", "text", "text", it.Note()))
				continue
			}
			command := it.Shell
			if it.Workdir != "" && it.Workdir != cwd {
				command = "cd " + shellQuote(it.Workdir) + " && " + command
			}
			callID := "call_" + store.RandHex(12)
			say(it.Time, store.Obj("type", "toolCall", "id", callID, "name", "bash", "arguments", store.Obj("command", command)))
			flush("toolUse")
			out := it.Result
			if !it.Done {
				out = "[no output was recorded]"
			}
			entry(it.Time, store.Obj("role", "toolResult", "toolCallId", callID, "toolName", "bash",
				"content", []any{store.Obj("type", "text", "text", out)}, "isError", it.IsError, "timestamp", ms(it.Time)))
		}
	}
	flush("stop")
	return lines, parent
}

// writePiCarry writes items as a new Pi session of the folder cwd.
func writePiCarry(cwd string, items []store.CarryItem, now time.Time) (store.CarryResult, error) {
	u, err := uuid.NewV7()
	if err != nil {
		return store.CarryResult{}, err
	}
	sid := u.String()
	dir := pi.SessionDir()
	if dir == "" {
		dir = filepath.Join(pi.Dir(), "sessions", pi.FolderName(cwd))
	}
	path := filepath.Join(dir, pi.FileName(now, sid))
	id := pi.EntryIDs()
	lines := [][]byte{store.JSONLine(store.Obj("type", "session", "version", 3, "id", sid, "timestamp", store.CarryStamp(now, now), "cwd", cwd))}
	more, last := piLines(cwd, "", items, now, id)
	lines = append(lines, more...)
	if provider, model := pi.ModelChoice(cwd); provider != "" && model != "" {
		lines = append(lines, store.JSONLine(store.Obj("type", "model_change", "id", id(), "parentId", nilIfEmpty(last),
			"timestamp", store.CarryStamp(now, now), "provider", provider, "modelId", model)))
	}
	if err := writeNew(path, lines); err != nil {
		return store.CarryResult{}, err
	}
	return store.CarryResult{Agent: "pi", ID: sid, Path: path}, nil
}

// ompSessionsRoot is the folder omp keeps a new session of the default
// profile in: $XDG_DATA_HOME/omp/sessions once omp has moved its data there
// (Linux and macOS), else its agent folder's sessions/.
func ompSessionsRoot() string {
	if d := appdir.Getenv("XDG_DATA_HOME"); d != "" && runtime.GOOS != "windows" && store.DirOK(filepath.Join(d, "omp")) {
		return filepath.Join(d, "omp", "sessions")
	}
	return filepath.Join(OmpDir(), "sessions")
}

// writeOmpCarry writes items as a new omp session of the folder cwd.
func writeOmpCarry(cwd, title string, items []store.CarryItem, now time.Time) (store.CarryResult, error) {
	u, err := uuid.NewV7()
	if err != nil {
		return store.CarryResult{}, err
	}
	sid := u.String()
	path := filepath.Join(ompSessionsRoot(), pi.OmpFolderName(cwd), pi.FileName(now, sid))
	stamp := store.CarryStamp(now, now)
	slot, err := pi.OmpTitleSlot(title, stamp)
	if err != nil {
		return store.CarryResult{}, err
	}
	header := store.Obj("type", "session", "version", 3, "id", sid, "timestamp", stamp, "cwd", cwd)
	if title != "" {
		header = append(header, store.Obj("title", title, "titleSource", "auto")...)
	}
	lines := [][]byte{slot, store.JSONLine(header)}
	more, _ := piLines(cwd, "", items, now, pi.EntryIDs())
	lines = append(lines, more...)
	if err := writeNew(path, lines); err != nil {
		return store.CarryResult{}, err
	}
	return store.CarryResult{Agent: "omp", ID: sid, Path: path}, nil
}

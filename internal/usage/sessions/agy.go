package sessions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Antigravity CLI's (agy's) conversations, on the Sessions page (RickyWei on
// Discord: the ones started from magpie's Agents page were listed nowhere).
// A conversation is the folder brain/<conversation id>/ of agy's data folder
// (AgyDir); its steps are .system_generated/logs/transcript_full.jsonl, the
// file its calls are read from too (calls_agy.go). As agy 1.3.5 and 1.4.7
// write it (tried in a sandbox HOME against a fake Gemini endpoint), a line
// a step:
//
//	{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":…,
//	 "content":"<USER_REQUEST>\nread a.txt\n</USER_REQUEST>\n<ADDITIONAL_METADATA>…"}
//	{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":…,
//	 "input_tokens":1500,"cache_read_tokens":500,"output_tokens":50,
//	 "thinking":"…","tool_calls":[{"name":"read_file","args":{"Path":"…"}}]}
//	{"step_index":2,"source":"MODEL","type":"GENERIC","created_at":…,
//	 "content":"Created At: …\nCompleted At: …\nShowing lines 1-1 of 1\n1: hi"}
//	{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE",…,"content":"The folder has a.txt."}
//
// SYSTEM steps (notices, the errors of a failed request) are agy's own.
// What agy calls the conversation, and the folder it was started in, are
// its row of conversation_summaries.db beside brain/: title (written by a
// second, small model once the first reply is in, "" until then),
// preview (what the app lists the conversation as: the user's own words
// until it has a title, the title after) and workspace_uris, a JSON list
// of file:// URIs. The Antigravity app's language server is agy's, and
// keeps the same database in its own data folder (antigravity_app.go). The steps name no model:
// a conversation's tokens are counted under the model its database,
// conversations/<id>.db, names for each step (agyStepModels), as its calls
// are, and under "agy" when it names none. `agy --conversation <id>` picks one up again, from any
// folder; started on magpie's gateway, it needs the variables and --model
// the agent's row gives (AgyStart).

// agySummariesOf are the rows of the conversation_summaries.db in dir.
func agySummariesOf(dir string) map[string]store.AgySummary { return agySummariesOn(dir, runtime.GOOS) }

// agySummariesOn is agySummariesOf with the folders the rows name read as
// goos names them: "linux" for a WSL distro's, read from Windows.
func agySummariesOn(dir, goos string) map[string]store.AgySummary {
	path := filepath.Join(dir, "conversation_summaries.db")
	rev := ""
	for _, p := range []string{path, path + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			rev += strconv.FormatInt(fi.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(fi.Size(), 10) + ";"
		} else if p == path {
			return nil
		}
	}
	agy.Summaries.Lock()
	defer agy.Summaries.Unlock()
	was, seen := agy.Summaries.Read[path]
	if seen && was.Rev == rev {
		return was.Rows
	}
	rows, ok := readAgySummaries(path, goos)
	if !ok {
		return was.Rows
	}
	if agy.Summaries.Read == nil {
		agy.Summaries.Read = map[string]agy.SummaryRead{}
	}
	agy.Summaries.Read[path] = agy.SummaryRead{Rev: rev, Rows: rows}
	return rows
}

// readAgySummaries opens the database for the one read and closes it: it
// is read again only when it changed.
func readAgySummaries(path, goos string) (map[string]store.AgySummary, bool) {
	db, done, err := openAppStore(path)
	if err != nil {
		return nil, false
	}
	defer done()
	return agy.RowsOn(db, goos)
}

// agyTranscripts are each conversation's transcript_full.jsonl in an agy
// data folder, keyed agy:<conversation id>.
func agyTranscripts(dir string) []store.File {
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

// agyFiles are agy's conversations on this computer, each with its row of
// conversation_summaries.db: rev is that row, so a title agy writes after
// the transcript reads the conversation again, and only that one. Cindy's
// isolated accounts (agySessionDirs) are listed read only: agy's usual
// --conversation would open its own account, not the one Cindy kept.
func agyFiles() []store.File {
	var out []store.File
	// Parent ids are only meaningful inside one agy data folder. Cindy may
	// have the same conversation id in several isolated accounts, and one
	// account's child may name a parent id that exists only in another.
	for i, dir := range agySessionDirs() {
		fs := agyFold(agyFilesIn(dir, runtime.GOOS))
		if i > 0 {
			prefix := cindyAgyPrefix(dir)
			for j := range fs {
				fs[j].ReadOnly = true
				agy.ScopeCindyFile(&fs[j], prefix)
			}
		}
		out = append(out, fs...)
	}
	return out
}

// agyFold files each subagent's conversation under the conversation at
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
func agyFold(fs []store.File) []store.File {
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

// agyFilesIn is agyFiles of the agy data folder dir, whose rows name
// folders as goos does. A conversation with a
// row and no transcript (#1718: agy keeps each one's
// steps in conversations/<id>.db too, protobuf this doesn't read) is
// listed from its row alone: its title, folder and time, and no tokens.
func agyFilesIn(dir, goos string) []store.File {
	if !store.Reads("agy") {
		return nil
	}
	out := agyTranscripts(dir)
	rows := agySummariesOn(dir, goos)
	if len(out) == 0 && len(rows) == 0 {
		return nil
	}
	has := make(map[string]bool, len(out))
	for i := range out {
		id := strings.TrimPrefix(out[i].Key, "agy:")
		has[id] = true
		rev := ""
		if r, ok := rows[id]; ok {
			out[i].W().Agy = &r
			rev = agy.Rev(r)
		}
		// the conversation's database names its steps' models, and may
		// be written after the transcript
		for _, p := range agy.DBFiles(out[i].Path) {
			if fi, err := os.Stat(p); err == nil {
				rev += "\x00" + strconv.FormatInt(fi.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(fi.Size(), 10)
			}
		}
		if rev != "" {
			out[i].W().Rev = rev
		}
	}
	for id, r := range rows {
		if has[id] || !store.SafeID.MatchString(id) {
			continue
		}
		f := store.File{Agent: "agy", Key: "agy:" + id, Path: filepath.Join(dir, "conversations", id+".db"), Main: true}
		if store.Stat(&f) {
			m := f.W()
			m.Agy, m.Rev = &r, agy.Rev(r)
			out = append(out, f)
		}
	}
	return out
}

// parseAgy reads a transcript, on from where the read before left off when
// the file has only grown (agy appends a step at a time).
func parseAgy(f store.File, old *store.State) *store.State {
	if agy.RowOnly(f.Path) {
		s := &store.State{Size: f.Size, Mod: f.Mod.UnixNano(), StateMore: store.MoreOf(store.StateMore{DBRevision: f.M().Rev})}
		if f.M().Agy != nil {
			s.Own().Named, s.Cwd = store.Title(f.M().Agy.Title), f.M().Agy.Cwd
			// no transcript to read the prompt from: what the row lists
			// it as until it has a title
			s.Title = store.Title(f.M().Agy.Preview)
			if !f.M().Agy.Last.IsZero() {
				s.Saw(f.M().Agy.Last, f.Main)
			}
		}
		return s
	}
	var s *store.State
	c := store.AgyCarry{Last: -1, Sub: !f.Main}
	var off int64
	if old != nil && old.More().Agy != nil && old.More().Agy.Tail.Holds(f.Path) && old.More().Agy.Sub == !f.Main {
		s, c, off = old.Clone(), *old.More().Agy, old.More().Agy.Tail.Off
		steps := make(map[int]store.AgyCounted, len(c.Steps))
		for k, v := range c.Steps {
			steps[k] = v
		}
		c.Steps = steps
	} else {
		s = &store.State{}
	}
	// the database is read once a read has a model's step to count
	var models map[int]string
	read := false
	model := func(step int) string {
		if !read {
			models, read = agyStepModels(agy.ConversationDB(f.Path)), true
		}
		return models[step]
	}
	end, err := store.ScanAt(f.Path, off, nil, func(b []byte, _, _ int64) bool {
		agy.Count(s, &c, b, model)
		return true
	})
	// a model the database names after its step was counted (or a read
	// before this one counted under agyModel) moves the step's tokens
	for i, was := range c.Steps {
		if m := model(i); m != "" && m != was.Model {
			s.DropUse(was.Date, agy.ModelOr(was.Model), was.Tokens)
			s.Use(was.Date, m, was.Tokens)
			was.Model = m
			c.Steps[i] = was
		}
	}
	c.Tail = nil
	if err == nil {
		c.Tail = store.MarkTail(f.Path, end, 0, end)
	}
	s.Size, s.Mod, s.Own().DBRevision = f.Size, f.Mod.UnixNano(), f.M().Rev
	s.Own().Named, s.Cwd = "", ""
	if f.M().Agy != nil {
		s.Own().Named, s.Cwd = store.Title(f.M().Agy.Title), f.M().Agy.Cwd
	}
	s.Own().Agy = &c
	return s
}

// agyTranscript reads a conversation as it was said: what the user typed,
// the model's thinking, text and tool calls, and the tools' results. A step
// written again is said as it was written last, where it was first.
func agyTranscript(path string, keep func([]byte) bool, add func(bool, store.Part) bool) error {
	if agy.RowOnly(path) {
		return nil
	}
	order, steps, err := agyStepsIn(path, keep)
	if err != nil {
		return err
	}
	for _, i := range order {
		for _, p := range agy.Parts(steps[i]) {
			if !add(p.Role != "assistant", p) {
				return nil
			}
		}
	}
	return nil
}

// agyStepsIn are the steps of a transcript a transcript shows (agy.Said),
// by their index, in the order each was first written; a step written
// again is kept as it was written last.
func agyStepsIn(path string, keep func([]byte) bool) (order []int, steps map[int]agy.Line, err error) {
	steps = map[int]agy.Line{}
	_, err = store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		said := false
		for _, k := range agy.Said {
			if bytes.Contains(b, k) {
				said = true
				break
			}
		}
		if !said || (keep != nil && !keep(b)) {
			return true
		}
		var l agy.Line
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

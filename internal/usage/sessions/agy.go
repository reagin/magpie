package sessions

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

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
		fs := agy.Fold(agyFilesIn(dir, runtime.GOOS))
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

// agyFilesIn is agyFiles of the agy data folder dir, whose rows name
// folders as goos does. A conversation with a
// row and no transcript (#1718: agy keeps each one's
// steps in conversations/<id>.db too, protobuf this doesn't read) is
// listed from its row alone: its title, folder and time, and no tokens.
func agyFilesIn(dir, goos string) []store.File {
	if !store.Reads("agy") {
		return nil
	}
	out := agy.Transcripts(dir)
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

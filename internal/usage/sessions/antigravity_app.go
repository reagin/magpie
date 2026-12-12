package sessions

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// The Antigravity app's (the desktop IDE's, agent "antigravity") own
// conversations, on the Sessions and Usage pages, read where the app keeps
// them whether or not it reached magpie's gateway (#2190, yygutn; xxooioo
// on Discord). The app keeps each conversation as a SQLite database,
// ~/.gemini/antigravity/conversations/<conversation id>.db (Insiders uses
// ~/.gemini/antigravity-insiders/conversations), written in WAL
// mode while it runs. Its messages are encrypted at rest; the figures read
// here are not. What was said is also written in plain text beside it,
// brain/<conversation id>/.system_generated/logs/transcript_full.jsonl
// (agy.Transcript): the steps as agy CLI writes them, user turns,
// replies, tool calls and their results, which the session viewer reads
// (@yansheng1003 on X: it showed only the title and preview). As Antigravity 2.23.0 on macOS writes them (yygutn's real
// rows on #2190; the app isn't installed on any machine magpie is tried on):
//
//	steps         idx, metadata BLOB, …: one row a step
//	gen_metadata  idx, data BLOB, …: one row a generator (a model's call)
//
// steps.metadata is a plain protobuf message:
//
//	1   the step's start (google.protobuf.Timestamp: 1 seconds, 2 nanos)
//	6   when its first content came (viewable_at), on a model's step
//	7   when its model finished writing (finished_generating_at)
//	9   the model call's usage, on a model's step:
//	      2 input tokens, less what was read from the cache
//	      3 output tokens
//	      4 tokens written to the cache
//	      5 tokens read from the cache
//	      11 the vendor's response id
//	20  where the step sits: 3 the gen_metadata idx of its generator
//	    (absent for generator 0)
//
// The message is exa.cortex_pb.CortexStepMetadata, as agy 1.5.9's binary
// describes it: 1 created_at, 6 viewable_at, 7 finished_generating_at. A
// model's step is created as its request goes out, so 6 less 1 is its time to the first token and 7 less
// 1 how long the call took (agy.StepTimesOf): agy 1.5.9 against a fake Gemini
// endpoint that held its first chunk 2.01s and ended at 4.03s wrote
// 2014ms and 4032ms.
//
// gen_metadata.data's field 1 is the message asked of the model, whose
// field 19 is the model's id ("gemini-3.8-flash-n", counted as
// gemini-3.8-flash), else 21 or 22 (cc-bar's reader). Nothing else of either column is read. Each call is the app's,
// under the model its generator names; one sent through magpie is the
// gateway's to count, matched to the gateway's record by its tokens and
// time as an agy step is (usage's agyGateway: the app sends no session
// header).
//
// What the app calls a conversation is its row of
// conversation_summaries.db beside conversations/, the database agy keeps
// (agy.go): the app's language server is agy's, and Antigravity 2.29.0's
// makes the same table in ~/.gemini/antigravity on its first start. title
// is the name the app gives it, preview what it lists the conversation as
// before that (the user's own words), and workspace_uris the folders open
// when it was started, the first local one its folder on the Sessions page
// (agyFolder). Without the row, the steps' text being encrypted, a
// conversation has no name and no folder (xxooioo on Discord).
//
// A session is listed read only: the app has no command to pick a
// conversation up again from a terminal.

// antigravityFiles are stable and Insiders' conversations. Insiders' ids
// have their own prefix so a UUID present in both stores is two sessions
// with separate summaries and call ids. Stable's existing ids stay the same.
func antigravityFiles() []store.File {
	return append(antigravityFilesIn(agy.Conversations(), runtime.GOOS),
		antigravityInsiders(filepath.Join(agy.InsidersDir(), "conversations"), runtime.GOOS)...)
}

// antigravityInsiders are the Insiders app's conversation databases in dir,
// keyed apart from stable's.
func antigravityInsiders(dir, goos string) []store.File {
	out := antigravityFilesIn(dir, goos)
	for i := range out {
		out[i].Key = "antigravity:insiders-" + strings.TrimPrefix(out[i].Key, "antigravity:")
	}
	return out
}

// antigravityFilesIn are the conversation databases in dir. A file's size
// and time are the database's and its write-ahead log's together, so a
// write that is in the log alone still reads the conversation again; rev
// is its summary row, so a title the app gives it later does too. The
// row's folders are read as goos names them ("linux" in a WSL distro).
func antigravityFilesIn(dir, goos string) []store.File {
	if !store.Reads("antigravity") {
		return nil
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) == 0 {
		return nil
	}
	rows := agySummariesOn(filepath.Dir(dir), goos)
	var out []store.File
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".db")
		if !ok || !store.SafeID.MatchString(id) || dirent.IsFolder(dir, e) {
			continue
		}
		f := store.File{Agent: "antigravity", Key: "antigravity:" + id, Path: filepath.Join(dir, e.Name()), Main: true, ReadOnly: true}
		if !store.Stat(&f) {
			continue
		}
		for _, p := range []string{f.Path + "-wal", agy.Transcript(f.Path)} {
			if fi, err := os.Stat(p); err == nil {
				f.Size += fi.Size()
				if fi.ModTime().After(f.Mod.Time()) {
					f.Mod = store.ModOf(fi.ModTime())
				}
			}
		}
		if r, ok := rows[id]; ok {
			m := f.W()
			m.Agy, m.Rev = &r, agy.Rev(r)
		}
		out = append(out, f)
	}
	return out
}

// antigravityTranscriptOf reads the conversation whose database is db from
// its transcript, as agy's; ErrNoTranscript when the app wrote none.
func antigravityTranscriptOf(db string, keep func([]byte) bool, add func(bool, store.Part) bool) error {
	p := agy.Transcript(db)
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return store.ErrNoTranscript
	}
	return agyTranscript(p, keep, add)
}

// antigravityCallFiles are the same databases as call sources.
func antigravityCallFiles() []store.File { return antigravityFiles() }

// antigravityRead reads a conversation's calls, in one read transaction so
// a step and its generator come from one snapshot while the app writes on.
// A call whose response id came before is the later step of that response,
// and replaces it.
func antigravityRead(path string) ([]agy.AppCall, error) {
	db, done, err := openAppStore(path)
	if err != nil {
		return nil, err
	}
	defer done()
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	models := map[int64]string{}
	if rows, err := tx.Query("SELECT idx, data FROM gen_metadata WHERE data IS NOT NULL"); err == nil {
		for rows.Next() {
			var idx int64
			var b []byte
			if rows.Scan(&idx, &b) == nil {
				if m := agy.AppModel(b); m != "" {
					models[idx] = m
				}
			}
		}
		rows.Close()
	}
	rows, err := tx.Query("SELECT idx, metadata FROM steps WHERE metadata IS NOT NULL ORDER BY idx")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agy.AppCall
	byResponse := map[string]int{}
	for rows.Next() {
		var idx int64
		var b []byte
		if rows.Scan(&idx, &b) != nil {
			continue
		}
		c, gen, ok := agy.AppStep(b)
		if !ok {
			continue
		}
		c.Step, c.Model = idx, models[gen]
		if i, seen := byResponse[c.Response]; seen && c.Response != "" {
			if was := out[i]; !was.Began.IsZero() {
				c.Began, c.First = was.Began, cmp.Or(was.First, c.First)
			}
			out[i] = c
			continue
		}
		if c.Response != "" {
			byResponse[c.Response] = len(out)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// parseAntigravity reads a conversation for the Sessions page: its time and
// each model's tokens. A database that can't be read is no session yet.
func parseAntigravity(f store.File) *store.State {
	calls, err := antigravityRead(f.Path)
	if err != nil {
		return &store.State{}
	}
	s := &store.State{Size: f.Size, Mod: f.Mod.UnixNano(), StateMore: store.MoreOf(store.StateMore{DBRevision: f.M().Rev})}
	if r := f.M().Agy; r != nil {
		s.Own().Named, s.Title, s.Cwd = store.Title(r.Title), store.Title(r.Preview), r.Cwd
	}
	for _, c := range calls {
		model := agy.AppModelOr(c.Model)
		s.Saw(c.At, true)
		s.UseAt(c.At, model, c.Tokens)
		s.Day(store.DateOf(c.At)).Replies++
		if c.Response != "" {
			id := agy.CallID(strings.TrimPrefix(f.Key, "antigravity:"), c)
			more := s.Own()
			more.AntigravityCalls = append(more.AntigravityCalls, store.AgAppUsage{
				ID: id, Time: c.At, Model: model, Tokens: c.Tokens,
			})
		}
	}
	agyToolUse(s, agy.Transcript(f.Path))
	return s
}

// agyToolUse counts the tools and skills of the transcript at path (the
// app's own, as agy writes it: its language server is agy's) on s: each
// model step's tool calls and the skills they read (agy.Tools), and the
// skills a prompt calls up (agy.AskedSkills). A step written again counts
// once. No transcript (an app before 2.30) counts none.
func agyToolUse(s *store.State, path string) {
	seen := map[int]bool{}
	store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		var l agy.Line
		if json.Unmarshal(b, &l) != nil || l.Step == nil || seen[*l.Step] {
			return true
		}
		at, err := time.Parse(time.RFC3339Nano, l.CreatedAt)
		if err != nil {
			return true
		}
		seen[*l.Step] = true
		switch {
		case l.Source == "USER_EXPLICIT" && l.Type == "USER_INPUT":
			for _, k := range agy.AskedSkills(l.Content) {
				s.Tool(at, "", k)
			}
		case l.Source == "MODEL" && l.Type == "PLANNER_RESPONSE":
			agy.Tools(s, at, l)
		}
		return true
	})
}

// readAntigravityCalls reads a conversation's calls whole: the app writes
// its steps' rows over again as they finish.
func readAntigravityCalls(f store.File) (*store.CallFile, bool) {
	st := &store.CallFile{Agent: "antigravity", Path: f.Path, Session: strings.TrimPrefix(f.Key, "antigravity:")}
	calls, err := antigravityRead(f.Path)
	if err != nil {
		return st, false
	}
	for _, c := range calls {
		t := agy.TimesFrom(c.Began, c.First, c.Ended)
		st.Calls = append(st.Calls, store.Call{
			Agent: "antigravity", Time: c.At, Session: st.Session, Model: c.Model, Tokens: c.Tokens,
			TTFT: t.Ttft, Millis: t.Millis,
			Msg: st.Str(agy.CallID(st.Session, c)),
		})
	}
	return st, true
}

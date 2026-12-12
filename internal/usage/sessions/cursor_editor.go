package sessions

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/cursor"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Share one read-only snapshot across all editor chats in a listing. Opening
// the WAL-backed global database separately for every chat copies it N times.
func openCursorEditorDB(path string) *sql.DB {
	if db := store.DBs[path]; db != nil {
		return db
	}
	db, done, err := openCursorEditorStore(path)
	if err != nil {
		return nil
	}
	db.SetMaxOpenConns(4)
	store.DBs[path], store.DBCleanup[path] = db, done
	return db
}

// openCursorEditorStore opens the editor's state.vscdb to read it. While
// Cursor runs, its own processes share the store as readers of its -wal
// through its -shm, and magpie reads it as one more, in place: a copy of a
// store of several GB was written to the temp folder each time Cursor had
// written since the last, ~10.6 GB every few minutes on Windows, where no
// clone makes a copy free (Echo-Huang0010, #1988). Nothing magpie shows is
// read from the store's file times, so a reader's mark in -shm moves no
// chat; each chat carries its own (lastUpdatedAt). With no -shm beside a
// live -wal there is no Cursor running to share it with, and it is opened
// as a chat's store is (openCursorStore).
func openCursorEditorStore(path string) (*sql.DB, func(), error) {
	// copies an older magpie left, which no copy made here would sweep
	cursor.Snaps.Sweep.Do(cursor.SweepSnaps)
	wal, werr := os.Stat(path + "-wal")
	_, serr := os.Stat(path + "-shm")
	if !cursor.ReadInPlace || werr != nil || wal.Size() == 0 || serr != nil {
		return openCursorStore(path)
	}
	db, err := cursor.OpenSQLite(path, "mode=ro&_pragma=busy_timeout(3000)")
	if err != nil {
		return openCursorStore(path)
	}
	cursor.InPlace.Add(1)
	return db, func() { db.Close() }, nil
}

func cursorEditorFiles(cli []store.File) []store.File {
	if !store.Reads("cursor") {
		return nil
	}
	seen := map[string]bool{}
	for _, f := range cli {
		seen[strings.TrimPrefix(f.Key, "cursor:")] = true
		seen[filepath.Base(filepath.Dir(f.Path))] = true
	}
	metas := map[string]*store.CursorEditorMeta{}
	var out []store.File
	p := cursor.EditorDB()
	// read: the editor's chats are known, so a transcript none of them is
	// is Cursor's no longer (a store that can't be read knows nothing)
	read := !store.FileExists(p)
	if !read {
		if db := openCursorEditorDB(p); db != nil {
			rows, err := db.Query(cursor.ComposersQuery)
			if err == nil {
				read = true
				for rows.Next() {
					var b []byte
					var m store.CursorEditorMeta
					if rows.Scan(&b) != nil || json.Unmarshal(b, &m) != nil || !store.SafeID.MatchString(m.ID) {
						continue
					}
					m.DB, m.Revision = db, hashHead(string(b))
					metas[m.ID] = &m
				}
				read = rows.Err() == nil
				rows.Close()
			}
		}
	}
	root := filepath.Join(cursor.DataDir(), "projects")
	// Only top-level conversations; subagents are not additional user chats.
	for _, pattern := range []string{"*/agent-transcripts/*/*.jsonl", "*/agent-transcripts/*.jsonl"} {
		paths, _ := filepath.Glob(filepath.Join(root, pattern))
		for _, path := range paths {
			id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
			if !store.SafeID.MatchString(id) || seen[id] {
				continue
			}
			f := store.File{Agent: "cursor", Key: "cursor:" + id, Path: path, Main: true, ReadOnly: true, More: &store.FileMore{SID: id, Editor: metas[id], Loose: read && metas[id] == nil}}
			if !store.Stat(&f) || !cursorEditorHasMessages(path) {
				continue
			}
			if f.M().Editor != nil {
				f.W().Rev = f.M().Editor.Revision
			}
			out = append(out, f)
			seen[id] = true
		}
	}
	for id, m := range metas {
		if seen[id] || len(m.Headers) == 0 {
			continue
		}
		b, _ := json.Marshal(m)
		out = append(out, store.File{Agent: "cursor", Key: "cursor:" + id, Path: p + "#" + id, Main: true, ReadOnly: true, Size: int64(len(b)), Mod: store.ModOf(store.UnixMilli(max(m.Created, m.Updated))), More: &store.FileMore{SID: id, Editor: m, Rev: m.Revision}})
	}
	return out
}

// Failed exports are not conversations, including in the management
// page's counts, which are computed before full parsing.
func cursorEditorHasMessages(path string) bool {
	found := false
	_ = readCursorEditor(path, func(role, text string, _ time.Time) bool {
		if role == "user" {
			text, _ = cursor.Typed([]cursor.Part{{Type: "text", Text: text}})
		}
		found = (role == "user" || role == "assistant") && strings.TrimSpace(text) != ""
		return !found
	})
	return found
}

func parseCursorEditor(f store.File) *store.State {
	s := &store.State{ID: f.M().SID, Size: f.Size, Mod: f.Mod.UnixNano(), StateMore: store.MoreOf(store.StateMore{DBRevision: f.M().Rev})}
	if m := f.M().Editor; m != nil {
		s.Own().Named = cursor.Title(m.Name)
		s.Cwd = m.Workspace.URI.Path
		s.Saw(store.UnixMilli(m.Created), false)
		s.Saw(store.UnixMilli(m.Updated), false)
	}
	// Project transcripts have no timestamps: their existing modification
	// time is the only activity date available, never the time of this scan.
	s.Saw(f.Mod.Time(), false)
	message := func(role, text string, at time.Time) bool {
		if at.IsZero() {
			at = f.Mod.Time()
		}
		s.Saw(at, false)
		if role == "user" {
			typed, _ := cursor.Typed([]cursor.Part{{Type: "text", Text: text}})
			if typed != "" {
				s.Day(store.DateOf(at)).Prompts++
				if s.Title == "" {
					s.Title = store.Title(typed)
				}
			}
		} else if role == "assistant" && strings.TrimSpace(text) != "" {
			s.Day(store.DateOf(at)).Replies++
		}
		return true
	}
	if _, _, ok := cursor.EditorDatabasePath(f.Path); ok && f.M().Editor != nil && f.M().Editor.DB != nil {
		_ = cursor.EditorMessages(f.M().Editor.DB, f.M().SID, message)
	} else {
		_ = readCursorEditor(f.Path, message)
	}
	if len(s.Days) == 0 {
		// A failed transcript export may contain only an error record,
		// while the editor metadata still has a name for the empty chat.
		s.Own().Named = ""
	}
	return s
}

func readCursorEditor(path string, add func(string, string, time.Time) bool) error {
	if dbPath, id, ok := cursor.EditorDatabasePath(path); ok {
		db, done, err := openCursorEditorStore(dbPath)
		if err != nil {
			return err
		}
		defer done()
		return cursor.EditorMessages(db, id, add)
	}
	_, err := store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		var m struct {
			Role    string `json:"role"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(b, &m) != nil {
			return true
		}
		var texts []string
		for _, p := range cursor.Parts(m.Message.Content) {
			if p.Type == "text" {
				texts = append(texts, p.Text)
			}
		}
		return add(m.Role, strings.Join(texts, ""), time.Time{})
	})
	return err
}

func cursorTranscript(path string, add func(bool, store.Part) bool) error {
	emit := func(role, text string, _ time.Time) bool {
		if role == "user" {
			text, _ = cursor.Typed([]cursor.Part{{Type: "text", Text: text}})
		}
		if role != "user" && role != "assistant" {
			return true
		}
		return add(role == "user", store.TextPart(role, text))
	}
	_, _, editorDB := cursor.EditorDatabasePath(path)
	if strings.HasSuffix(path, ".jsonl") || editorDB {
		return readCursorEditor(path, emit)
	}
	db, done, err := openCursorStore(path)
	if err != nil {
		return err
	}
	defer done()
	meta, ok := cursor.ReadMeta(db)
	if !ok {
		return store.ErrNoTranscript
	}
	for _, m := range cursor.Messages(db, meta.Root) {
		if m.Role == "system" {
			// the agent's own prompt, not said in the conversation
			continue
		}
		if m.Role == "user" {
			typed, _ := cursor.Typed(cursor.Parts(m.Content))
			if !emit(m.Role, typed, time.Time{}) {
				return nil
			}
			continue
		}
		for _, p := range cursor.TranscriptParts(m) {
			if !add(false, p) {
				return nil
			}
		}
	}
	return nil
}

package sessions

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage/sessions/cursor"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	cursorstore "github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// Cursor's CLI (cursor-agent) keeps a chat in a folder of its own under its
// config folder's chats/, in a folder per working directory named by the
// MD5 of its path: chats/<md5(cwd)>/<chat id>/. store.db there is a SQLite
// file of two tables, as its run store makes them
// (cursor-sdk-local-runtime's sqlite-blob-store): meta (key, value), whose
// one row "0" is the chat's metadata as JSON written in hex — agentId, name
// (its title; "New Agent" until it has one), createdAt (milliseconds),
// lastUsedModel, latestRootBlobId (hex) and, for a subagent's chat,
// subagentInfo {parentAgentId, rootParentAgentId, toolCallId, typeName} —
// and blobs (id, data), content-addressed by the hex of their SHA-256. The
// root blob is a ConversationStateStructure (agent.v1, protobuf): field 1,
// root_prompt_messages_json, the ids of the conversation's messages in
// order; field 13, summary_archives, the ids of the archives a compaction
// left (ConversationSummaryArchive, whose field 1 names the messages it
// summed up); field 26 the time the conversation started. A message's blob
// is the AI SDK's message as JSON: role (system, user, assistant, tool) and
// content, words or parts (text, reasoning, tool-call with toolName, …).
// What the user typed is in <user_query> in a user message, beside the
// context Cursor puts in it (<user_info>, <rules>, …). Newer builds write a
// meta.json beside store.db too: title, createdAtMs, updatedAtMs,
// hasConversation, isSubagent and the cwd, which store.db doesn't name. The
// requests go to Cursor's servers only, which keep what they cost, so a
// chat here says nothing of tokens. `cursor-agent --resume <id>` picks one
// up again, in its folder: the chats are looked up by it.

// cursorTranscripts are the transcripts Cursor writes of a chat, from its
// store, under projects/<the cwd made a slug>/agent-transcripts/: <id>/
// (its own and its subagents'), and <id>.jsonl and <id>.txt of older builds.
func cursorTranscripts(cwd, id string) []string {
	slug := strings.Trim(cursor.SlugBad.ReplaceAllString(cwd, "-"), "-")
	if slug == "" || !safeID.MatchString(id) {
		return nil
	}
	dir := filepath.Join(cursor.DataDir(), "projects", slug, "agent-transcripts")
	return []string{filepath.Join(dir, id), filepath.Join(dir, id+".jsonl"), filepath.Join(dir, id+".txt")}
}

// cursorParentOf is the chat a subagent's chat ran under, "" for one of the
// user's own. A meta.json that says it isn't a subagent's is taken at its
// word; otherwise store.db is asked.
func cursorParentOf(f store.File) string {
	dir := filepath.Dir(f.Path)
	if m, ok := cursor.ReadMetaFile(dir); ok && !m.Subagent {
		return ""
	}
	cursor.Parents.Lock()
	defer cursor.Parents.Unlock()
	if p, ok := cursor.Parents.M[f.Path]; ok && p.Size == f.Size && p.Mod.Equal(f.Mod.Time()) {
		return p.Of
	}
	of := ""
	if db, done, err := openCursorStore(f.Path); err == nil {
		if m, ok := cursor.ReadMeta(db); ok && m.Subagent != nil {
			of = m.Subagent.RootParent
			if of == "" {
				of = m.Subagent.Parent
			}
		}
		done()
	}
	if cursor.Parents.M == nil {
		cursor.Parents.M = map[string]cursor.Parent{}
	}
	cursor.Parents.M[f.Path] = cursor.Parent{Size: f.Size, Mod: f.Mod.Time(), Of: of}
	return of
}

// openCursorStore opens a chat's store.db to read it without writing a byte
// in Cursor's folder. store.db is in WAL mode, and SQLite opening it even
// read-only makes its -wal and -shm files beside it when they aren't there
// (Cursor deletes them when it closes the chat) and writes its read marks
// in -shm when they are; both would change the folder and make the chat
// look written to a moment ago. A store with no log to replay is opened
// immutable, which touches nothing; one with a log is read from a copy of
// the two files, in a folder of magpie's own that close removes; a large
// store's copy is shared while it is unchanged (cursor_snapshot.go).
func openCursorStore(path string) (db *sql.DB, closeDB func(), err error) {
	return OpenUntouched(path)
}

// OpenUntouched opens another app's SQLite database at path to read it,
// as openCursorStore does, without writing a byte beside it: immutable
// with no log to replay, from a copy of it and its log with one. A
// database in WAL mode can't be opened read-only while its app is closed
// (SQLite would make its -shm file), so a reader that needs it read
// whether the app runs or not opens it this way. closeDB removes the copy.
func OpenUntouched(path string) (db *sql.DB, closeDB func(), err error) {
	open := cursor.OpenSQLite
	if fi, err := os.Stat(path + "-wal"); err != nil || fi.Size() == 0 {
		db, err := open(path, "immutable=1")
		if err != nil {
			return nil, nil, err
		}
		return db, func() { db.Close() }, nil
	}
	if stamp, size, ok := cursor.Stamp(path); ok && size >= cursor.SnapMin {
		return sharedCursorStore(path, stamp, open)
	}
	db, tmp, err := snapshotCursorStore(path, open)
	if err != nil {
		return nil, nil, err
	}
	return db, func() { db.Close(); os.RemoveAll(tmp) }, nil
}

// openAppStore opens another app's SQLite database at path to read it:
// read only, in place; or, in a WSL distro read through \\wsl.localhost
// (or \\wsl$), as OpenUntouched does. SQLite can't take the locks a WAL
// database needs over that share, so an open in place there answers
// SQLITE_BUSY, every time, after its busy_timeout (the Antigravity app
// connected to WSL, @guyng35955 on X; tried on Windows 11). done closes it.
func openAppStore(path string) (db *sql.DB, done func(), err error) {
	if cursorstore.OnWSLShare(path) {
		return OpenUntouched(path)
	}
	db, err = provider.OpenReadOnly(path)
	if err != nil {
		return nil, nil, err
	}
	return db, func() { db.Close() }, nil
}

func cursorFiles() []store.File {
	if !Reads("cursor") {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(cursor.Dir(), "chats", "*", "*", "store.db"))
	var out []store.File
	for _, p := range paths {
		dir := filepath.Dir(p)
		id := filepath.Base(dir)
		if !safeID.MatchString(id) {
			continue
		}
		f := store.File{Agent: "cursor", Key: "cursor:" + id, Path: p, Main: true}
		if !store.Stat(&f) {
			continue
		}
		// what isn't in store.db yet is in its write-ahead log; the title
		// and the cwd are in meta.json
		for _, side := range []string{p + "-wal", filepath.Join(dir, "meta.json")} {
			m := store.File{Path: side}
			if store.Stat(&m) {
				f.Size += m.Size
				if m.Mod.After(f.Mod) {
					f.Mod = m.Mod
				}
			}
		}
		if parent := cursorParentOf(f); parent != "" && parent != id && safeID.MatchString(parent) {
			f.Key, f.Main = "cursor:"+parent, false
		}
		out = append(out, f)
	}
	return append(out, cursorEditorFiles(out)...)
}

// parseCursor reads a chat's store whole.
func parseCursor(f store.File) *store.State {
	if f.ReadOnly {
		return parseCursorEditor(f)
	}
	s := &store.State{Size: f.Size, Mod: f.Mod.UnixNano()}
	dir := filepath.Dir(f.Path)
	last := f.Mod
	if m, ok := cursor.ReadMetaFile(dir); ok {
		s.Cwd = m.Cwd
		if f.Main {
			s.Own().Named = cursor.Title(m.Title)
		}
		s.Saw(opencodestore.UnixMilli(m.Created), f.Main)
		if u := opencodestore.UnixMilli(m.Updated); !u.IsZero() {
			last = store.ModOf(u)
		}
	}
	db, done, err := openCursorStore(f.Path)
	if err != nil {
		s.Saw(last.Time(), f.Main)
		return s
	}
	defer done()
	meta, ok := cursor.ReadMeta(db)
	if !ok {
		s.Saw(last.Time(), f.Main)
		return s
	}
	s.ID = filepath.Base(dir)
	if s.More().Named == "" && f.Main {
		s.Own().Named = cursor.Title(meta.Name)
	}
	s.Saw(opencodestore.UnixMilli(meta.CreatedAt), f.Main)
	s.Saw(cursor.Started(db, meta.Root), f.Main)
	s.Saw(last.Time(), f.Main)
	// the messages carry no time of their own: they count on the day the
	// chat was last at work
	date := store.DateOf(s.Last)
	for _, m := range cursor.Messages(db, meta.Root) {
		parts := cursor.Parts(m.Content)
		switch m.Role {
		case "user":
			typed, other := cursor.Typed(parts)
			if typed == "" {
				if f.Main && s.Title == "" && s.More().First == "" && other != "" {
					s.Own().First = untagged(other)
				}
				continue
			}
			if f.Main {
				s.Day(date).Prompts++
				if s.Title == "" {
					s.Title = store.Title(typed)
				}
			}
		case "assistant":
			if f.Main {
				s.Day(date).Replies++
			}
			for _, p := range parts {
				if p.Type == "tool-call" {
					s.Tool(s.Last, p.ToolName, "")
				}
			}
		}
	}
	return s
}

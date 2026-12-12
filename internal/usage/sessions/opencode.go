package sessions

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// OpenCode keeps a session as rows, not a file of lines: since 1.2 in its
// SQLite database (opencode.db: session, message and part tables, each
// message and part a JSON document), before that as JSON files under
// storage/ — session/<project>/<id>.json, message/<session>/<id>.json and
// part/<message>/<id>.json. The database is made from those files once,
// which stay behind, so where there is a database only it is read. An
// assistant message carries its model and its tokens, input without the
// cache and output without the reasoning. A subagent's work is a session
// of its own whose parent is the session it ran in, and counts there.
//
// OpenCode 2 keeps its sessions in the same database but in tables of its
// own (packages/core/src/session/sql.ts): session_v2, the session row as
// before (directory, a title that may be null, parent_id, time_created and
// _updated), and session_message, one row a message with its kind in type
// (user, assistant, synthetic, system, compaction, idle, …), its order in
// seq and the rest in data. A user message's data is its prompt, {text,
// files, …}, with no parts of its own; an assistant's has model {id,
// providerID, variant}, content (its text, reasoning and tools), cost,
// tokens {input, output, reasoning, cache {read, write}} counted as before,
// and time {created, completed} (packages/schema/src/session-message.ts,
// token-usage.ts). A compaction's data has its own tokens. On its first
// start OpenCode 2 copies every old session into these tables
// (packages/core/src/database/v1-migration.bun.ts, which records kv
// migration.v1-v2 {"phase":"completed"} when done) and leaves the old
// tables behind unwritten, so once it has, only the new tables are read;
// while it is under way, an old session not yet copied is read from the
// old ones.

// openCodeFiles are OpenCode's sessions, one "file" each: in the database
// its path is the database's and #<session id>, its size the count of its
// messages and its time that of the latest change to one; from the files
// its own file's path, the sum of its messages' sizes and the latest time.
func openCodeFiles() []store.File {
	if !Reads("opencode") {
		return nil
	}
	if db := opencode.DB(); opencodestore.FileExists(db) {
		return openCodeDBFiles("opencode", db)
	}
	return openCodeJSONFiles(filepath.Join(opencode.Dir(), "storage"))
}

// ---- the database -------------------------------------------------------------

// openCodeDBFiles are the sessions in OpenCode's database, or ZCode's.
func openCodeDBFiles(agent, path string) []store.File {
	if !Reads(agent) {
		return nil
	}
	db := opencodestore.OpenDB(path)
	if db == nil {
		return nil
	}
	return openCodeDBFilesIn(agent, path, db, "COUNT(m.id)")
}

// openCodeDBFilesIn is openCodeDBFiles on a database already open, a
// session's size what the SQL size makes of its messages m.
func openCodeDBFilesIn(agent, path string, db *sql.DB, size string) []store.File {
	var src store.OcStore = opencode.DBStore{DB: db}
	if agent == "zcode" {
		src = zcode.DBStore{DBStore: opencode.DBStore{DB: db}}
	}
	q := `SELECT s.id, COALESCE(s.parent_id, ''), s.time_updated, ` + size + `, COALESCE(MAX(m.time_updated), 0)
		FROM %s s LEFT JOIN %s m ON m.session_id = s.id %s GROUP BY s.id`
	parent := map[string]string{}
	old := fmt.Sprintf(q, "session", "message", "")
	var out []store.File
	if agent == "opencode" && opencode.HasTable(db, "session_v2") {
		out = ocDBRows(db, fmt.Sprintf(q, "session_v2", "session_message", ""), agent, path, ocV2DB{db}, parent)
		switch {
		case !opencode.HasTable(db, "session") || opencode.Migrated(db):
			old = ""
		default: // being copied over: what isn't yet
			old = fmt.Sprintf(q, "session", "message", "WHERE s.id NOT IN (SELECT id FROM session_v2)")
		}
	}
	if old != "" {
		out = append(out, ocDBRows(db, old, agent, path, src, parent)...)
	}
	return opencode.Roots(out, parent)
}

func ocDBRows(db *sql.DB, query, agent, path string, src store.OcStore, parent map[string]string) []store.File {
	rows, err := db.Query(query)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []store.File
	for rows.Next() {
		var id, par string
		var updated, n, last int64
		if rows.Scan(&id, &par, &updated, &n, &last) != nil {
			continue
		}
		parent[id] = par
		if agent == "zcode" { // a rename in the app is no change to the CLI's rows
			if t, ok := zcode.TaskOf(id); ok {
				updated = max(updated, t.Updated)
			}
		}
		out = append(out, store.File{Agent: agent, Path: path + "#" + id, Size: n, Mod: store.ModOf(opencodestore.UnixMilli(max(updated, last))), More: &store.FileMore{SID: id, Oc: src}})
	}
	return out
}

// ---- OpenCode 2's tables ------------------------------------------------------

// ocV2DB is OpenCode 2's session_v2 and session_message. Its messages are
// given as the older ones are, to be read the same way.
type ocV2DB struct{ db *sql.DB }

func (s ocV2DB) Info(sid string) (store.OcInfo, bool) {
	var i store.OcInfo
	err := s.db.QueryRow(`SELECT id, COALESCE(parent_id, ''), directory, COALESCE(title, ''), time_created, time_updated FROM session_v2 WHERE id = ?`, sid).
		Scan(&i.ID, &i.ParentID, &i.Directory, &i.Title, &i.Time.Created, &i.Time.Updated)
	return i, err == nil
}

// messages are a session's prompts, replies, compactions and skills
// brought in by themselves: a reply's model is its model's id, a
// compaction's (which may name none) the one last replied with.
func (s ocV2DB) Messages(sid string) [][]byte {
	rows, err := s.db.Query(`SELECT id, type, data FROM session_message
		WHERE session_id = ? AND type IN ('user', 'assistant', 'compaction', 'skill') ORDER BY seq`, sid)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out [][]byte
	last, lastProvider, lastVariant := "", "", ""
	for rows.Next() {
		var id, typ string
		var b []byte
		if rows.Scan(&id, &typ, &b) != nil {
			continue
		}
		var m opencode.Message
		var v struct {
			Model *struct {
				ID         string `json:"id"`
				ProviderID string `json:"providerID"`
				Variant    string `json:"variant"`
			} `json:"model"`
		}
		if json.Unmarshal(b, &m) != nil || json.Unmarshal(b, &v) != nil {
			continue
		}
		m.ID, m.Role, m.ModelID, m.ProviderID, m.Variant = id, "assistant", last, lastProvider, lastVariant
		if v.Model != nil && v.Model.ID != "" {
			m.ModelID, m.ProviderID, m.Variant = v.Model.ID, v.Model.ProviderID, v.Model.Variant
		}
		m.Calls = opencode.V2Calls(typ, b)
		switch typ {
		case "user", "skill":
			m.Role, m.ModelID, m.ProviderID, m.Variant, m.Tokens = typ, "", "", "", nil
		case "assistant":
			last, lastProvider, lastVariant = m.ModelID, m.ProviderID, m.Variant
		}
		if o, err := json.Marshal(m); err == nil {
			out = append(out, o)
		}
	}
	return out
}

// parts are a prompt's words, which OpenCode 2 keeps in the prompt itself.
func (s ocV2DB) Parts(mid string) [][]byte {
	var b []byte
	if s.db.QueryRow(`SELECT data FROM session_message WHERE id = ? AND type = 'user'`, mid).Scan(&b) != nil {
		return nil
	}
	var u struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(b, &u) != nil {
		return nil
	}
	p, _ := json.Marshal(opencode.Part{Type: "text", Text: u.Text})
	return [][]byte{p}
}

// ---- the files ----------------------------------------------------------------

// storage/

func openCodeJSONFiles(root string) []store.File {
	if !Reads("opencode") {
		return nil
	}
	infos, _ := filepath.Glob(filepath.Join(root, "session", "*", "*.json"))
	src := opencode.Files{Root: root}
	var out []store.File
	parent := map[string]string{}
	for _, p := range infos {
		b, err := os.ReadFile(p)
		var i store.OcInfo
		if err != nil || json.Unmarshal(b, &i) != nil || i.ID == "" {
			continue
		}
		f := store.File{Agent: "opencode", Path: p, More: &store.FileMore{SID: i.ID, Oc: src}}
		if !store.Stat(&f) {
			continue
		}
		// a message's file is written again as its reply goes on
		f.Size = 0
		if es, err := os.ReadDir(filepath.Join(root, "message", i.ID)); err == nil {
			for _, e := range es {
				if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
					f.Size += fi.Size()
					if fi.ModTime().After(f.Mod.Time()) {
						f.Mod = store.ModOf(fi.ModTime())
					}
				}
			}
		}
		parent[i.ID] = i.ParentID
		out = append(out, f)
	}
	return opencode.Roots(out, parent)
}

// ---- reading a session --------------------------------------------------------

// parseOpenCode reads a session whole: a message's usage is written in
// place as its reply goes on, so there is no reading on from before.
func parseOpenCode(f store.File) *store.State {
	s := &store.State{Size: f.Size, Mod: f.Mod.UnixNano()}
	if f.M().Oc == nil {
		return s
	}
	info, ok := f.M().Oc.Info(f.M().SID)
	if !ok {
		return s
	}
	s.ID, s.Cwd = info.ID, info.Directory
	if t := store.Title(info.Title); t != "" && !opencode.DefaultTitle(t) {
		s.Own().Named = t
	}
	var msgs []opencode.Message
	for _, b := range f.M().Oc.Messages(f.M().SID) {
		var m opencode.Message
		if json.Unmarshal(b, &m) == nil {
			msgs = append(msgs, m)
		}
	}
	sort.SliceStable(msgs, func(i, j int) bool {
		if msgs[i].Time.Created != msgs[j].Time.Created {
			return msgs[i].Time.Created < msgs[j].Time.Created
		}
		return msgs[i].ID < msgs[j].ID
	})
	s.Saw(opencodestore.UnixMilli(info.Time.Created), f.Main)
	for _, m := range msgs {
		at := opencodestore.UnixMilli(m.Time.Created)
		s.Saw(at, f.Main)
		for _, c := range m.Calls {
			s.Tool(cmp.Or(opencodestore.UnixMilli(c.At), at), c.Name, c.Skill)
		}
		switch m.Role {
		case "user":
			if typed := m.Semantics == nil || m.Semantics.Origin == "" || m.Semantics.Origin == "real_user"; typed && f.Main && s.Title == "" && s.More().First == "" {
				ocTitle(s, f.M().Oc.Parts(m.ID))
			}
		case "assistant":
			if done := opencodestore.UnixMilli(m.Time.Completed); !done.IsZero() {
				s.Saw(done, f.Main)
				at = done
			}
			if s.Cwd == "" && m.Path != nil {
				s.Cwd = m.Path.Cwd
			}
			if z, ok := f.M().Oc.(zcode.DBStore); ok && z.Copied(m) {
				continue // the original's session counts it
			}
			if t := m.Tokens; t != nil && m.ModelID != "" {
				u := store.Tokens{Input: t.Input, Output: t.Output + t.Reasoning, CacheRead: t.Cache.Read, CacheWrite: t.Cache.Write}
				if f.Agent == "zcode" {
					// the AI SDK's counts: input with the cache, output with the reasoning
					u.Input, u.Output = max(0, t.Input-t.Cache.Read-t.Cache.Write), t.Output
				}
				s.UseAt(at, m.ModelID, u)
			}
		}
	}
	return s
}

// ocTitle takes a session's title from its first prompt: the words typed,
// not what OpenCode put in beside them (a file read, a command's template).
func ocTitle(s *store.State, parts [][]byte) {
	var typed, other []string
	for _, b := range parts {
		var p opencode.Part
		if json.Unmarshal(b, &p) != nil || p.Type != "text" || p.Ignored || strings.TrimSpace(p.Text) == "" {
			continue
		}
		if p.Synthetic {
			other = append(other, p.Text)
		} else {
			typed = append(typed, p.Text)
		}
	}
	if t := strings.Join(typed, " "); strings.HasPrefix(strings.TrimSpace(t), "<") {
		s.Own().First = untagged(t)
	} else {
		s.Title = store.Title(t)
	}
	if s.Title == "" && s.More().First == "" {
		s.Own().First = untagged(strings.Join(other, " "))
	}
}

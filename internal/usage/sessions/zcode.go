package sessions

import (
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// ZCode's CLI, OpenCode made over, keeps its sessions in OpenCode's tables
// in a database of its own, ~/.zcode/cli/db/db.sqlite: a session row with
// how its title came about (title_source), and its messages and parts as
// JSON documents. A message counts as OpenCode's does but for its tokens,
// the AI SDK's: input with the cache in it, output with the reasoning. Its
// model is modelId (the older ones say modelID too), and a user message
// says who it is from (semantics.origin), a prompt typed a real_user's. A
// subagent's work is a session whose parent is the one it ran in, as in
// OpenCode. ZCode is a desktop app: no command picks a session up again.

func zcodeFiles() []store.File {
	if !Reads("zcode") {
		return nil
	}
	if db := zcode.DB(); opencodestore.FileExists(db) {
		return openCodeDBFiles("zcode", db)
	}
	return nil
}

// zcodeFileOf is one of ZCode's sessions as a transcript needs it: its
// row in ZCode's database, without zcodeFiles' join over every session's
// messages. That join is what the listing wants (a session's size and last
// activity) and took ~20s on a large database (zcode_titles.go); a
// transcript reads one session. Only ZCode's own database is opened, and
// only for an entry the listing could have made of it (<db>#<id>): a
// session whose path names anything else is no ZCode session, and one
// gone from the database has no transcript. mu is held by the caller, as
// opencode.OpenDB's handles expect.
func zcodeFileOf(s store.Session) (store.File, bool) {
	if !Reads("zcode") || s.ID == "" {
		return store.File{}, false
	}
	path := zcode.DB()
	if s.Path != path+"#"+s.ID || !opencodestore.FileExists(path) {
		return store.File{}, false
	}
	db := opencodestore.OpenDB(path)
	if db == nil {
		return store.File{}, false
	}
	var n int
	if db.QueryRow(`SELECT COUNT(*) FROM session WHERE id = ?`, s.ID).Scan(&n) != nil || n == 0 {
		return store.File{}, false
	}
	return store.File{Agent: "zcode", Path: s.Path, More: &store.FileMore{SID: s.ID, Oc: zcode.DBStore{DBStore: opencode.DBStore{DB: db}}}}, true
}

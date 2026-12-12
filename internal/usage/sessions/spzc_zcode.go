package sessions

import (
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// zcodeFileOf is one of ZCode's sessions as a transcript needs it: its
// row in ZCode's database, without zcodeFiles' join over every session's
// messages. That join is what the listing wants (a session's size and last
// activity) and took ~20s on a large database (zcode/titles.go); a
// transcript reads one session. Only ZCode's own database is opened, and
// only for an entry the listing could have made of it (<db>#<id>): a
// session whose path names anything else is no ZCode session, and one
// gone from the database has no transcript. mu is held by the caller, as
// opencode.OpenDB's handles expect.
func zcodeFileOf(s store.Session) (store.File, bool) {
	if !store.Reads("zcode") || s.ID == "" {
		return store.File{}, false
	}
	path := zcode.DB()
	if s.Path != path+"#"+s.ID || !store.FileExists(path) {
		return store.File{}, false
	}
	db := store.OpenDB(path)
	if db == nil {
		return store.File{}, false
	}
	var n int
	if db.QueryRow(`SELECT COUNT(*) FROM session WHERE id = ?`, s.ID).Scan(&n) != nil || n == 0 {
		return store.File{}, false
	}
	return store.File{Agent: "zcode", Path: s.Path, More: &store.FileMore{SID: s.ID, Oc: zcode.DBStore{DBStore: opencode.DBStore{DB: db}}}}, true
}

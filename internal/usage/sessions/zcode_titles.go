package sessions

import (
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// zcodeTitleFiles are ZCode's sessions as a title lookup needs them: the
// session rows alone, without the message join zcodeFiles makes for a
// session's size and last activity. Titles asks again every 15s, and that
// join over a large database took ~20s.
//
// mu is held by Titles, as opencode.OpenDB's handles expect.
func zcodeTitleFiles() []store.File {
	if !Reads("zcode") {
		return nil
	}
	path := zcode.DB()
	if !opencodestore.FileExists(path) {
		return nil
	}
	db := opencodestore.OpenDB(path)
	if db == nil {
		return nil
	}
	rows, err := db.Query(`SELECT id, COALESCE(parent_id, ''), time_updated FROM session`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	parent := map[string]string{}
	var out []store.File
	for rows.Next() {
		var id, par string
		var updated int64
		if rows.Scan(&id, &par, &updated) != nil {
			continue
		}
		parent[id] = par
		if t, ok := zcode.TaskOf(id); ok { // a rename in the app is no change to the CLI's rows
			updated = max(updated, t.Updated)
		}
		out = append(out, store.File{Agent: "zcode", Path: path + "#" + id, Mod: store.ModOf(opencodestore.UnixMilli(updated)),
			More: &store.FileMore{SID: id, Oc: zcode.DBStore{DBStore: opencode.DBStore{DB: db}}}})
	}
	return opencode.Roots(out, parent)
}

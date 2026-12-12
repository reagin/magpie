package sessions

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/hermes"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// HermesDirs includes the default store and live named profiles. A selected
// profile home resolves back to its root, as Hermes's profile resolver does.
func HermesDirs() []string {
	root := hermes.Dir()
	if filepath.Base(filepath.Dir(root)) == "profiles" {
		root = filepath.Dir(filepath.Dir(root))
	}
	dirs := []string{root}
	for _, e := range readDirectory(filepath.Join(root, "profiles")) {
		if !strings.HasPrefix(e.Name(), ".") && dirent.IsFolder(filepath.Join(root, "profiles"), e) {
			dirs = append(dirs, filepath.Join(root, "profiles", e.Name()))
		}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, dir := range dirs {
		path := hermes.CanonicalPath(filepath.Join(dir, "state.db"))
		if opencodestore.FileExists(path) && !seen[path] {
			seen[path] = true
			out = append(out, filepath.Dir(path))
		}
	}
	return out
}

func hermesFiles() []store.File {
	if !Reads("hermes") {
		return nil
	}
	var out []store.File
	for _, dir := range HermesDirs() {
		path := filepath.Join(dir, "state.db")
		db := opencodestore.OpenDB(path)
		if db == nil {
			continue
		}
		hdb := hermes.NewDB(db)
		hdb.Revision = hermes.Revision(path)
		if !hdb.Sessions["id"] {
			continue
		}
		prints := hermes.PrintsFor(path, hdb)
		storeID := hermes.StoreID(path)
		messageLast, usageLast, joins := "0", "0", ""
		if hdb.Messages["session_id"] && hdb.Messages["timestamp"] {
			messageLast = "COALESCE(m.last, 0)"
			joins += " LEFT JOIN (SELECT session_id, MAX(timestamp) AS last FROM messages GROUP BY session_id) m ON m.session_id = sessions.id"
		}
		if hdb.Usage["session_id"] && hdb.Usage["last_seen"] {
			usageLast = "COALESCE(u.last, 0)"
			joins += " LEFT JOIN (SELECT session_id, MAX(last_seen) AS last FROM session_model_usage GROUP BY session_id) u ON u.session_id = sessions.id"
		}
		query := "SELECT sessions.id, " + store.HermesSelect(
			hdb.Sessions,
			[]string{"started_at", "ended_at", "last_activity_at"},
			"0",
		) + ", " + messageLast + ", " + usageLast + " FROM sessions" + joins
		rows, err := db.Query(query)
		if err != nil {
			continue
		}
		// an id stored once as TEXT and once as BLOB is two rows under a
		// TEXT primary key and one string here: it is one session, as
		// late as the later of them (#2932)
		at := map[string]int{}
		for rows.Next() {
			var sid string
			var start, end, last, messageAt, usageAt float64
			if rows.Scan(&sid, &start, &end, &last, &messageAt, &usageAt) != nil || sid == "" {
				continue
			}
			mod := store.HermesTime(max(start, end, last, messageAt, usageAt))
			if i, ok := at[sid]; ok {
				if mod.After(out[i].Mod.Time()) {
					out[i].Mod = store.ModOf(mod)
				}
				continue
			}
			at[sid] = len(out)
			id := storeID + "-" + sid
			out = append(out, store.File{
				Agent:    "hermes",
				Key:      "hermes:" + id,
				Path:     path + "#" + url.QueryEscape(sid),
				Main:     true,
				Mod:      store.ModOf(mod),
				ReadOnly: true,
				More: &store.FileMore{
					SID:    sid,
					Hermes: hdb,
					Rev:    prints[sid], // "" when unknown: parsed again
				},
			})
		}
		rows.Close()
		if rows.Err() != nil {
			continue
		}
	}
	return out
}

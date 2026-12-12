package zcode

import (
	"database/sql"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// TitleStamps gives the ZCode sessions a name poll asks for the size
// and last activity zcodeFiles would give them, read from each one's own
// messages: ZCode writes a message without touching its session's row, so
// the row's time alone missed a first prompt typed since the last poll, and
// a stamp unlike the full listing's had the Sessions page and the poll each
// read the session again after the other. A session whose messages can't
// be read keeps its row's stamp. files is shared (allFilesForTitles keeps
// it from poll to poll, and other polls read it meanwhile), so the stamps
// go in a copy, made at the first one: the answer is files or that copy.
func TitleStamps(files []store.File, want map[string]bool) []store.File {
	type target struct {
		idx int
		sid string
	}
	var byDB map[*sql.DB][]target
	var dbOrder []*sql.DB
	for i := range files {
		f := &files[i]
		if f.Agent != "zcode" || !want[f.Key] {
			continue
		}
		zc, ok := f.M().Oc.(DBStore)
		if !ok {
			continue
		}
		if byDB == nil {
			byDB = map[*sql.DB][]target{}
		}
		if _, seen := byDB[zc.DB]; !seen {
			dbOrder = append(dbOrder, zc.DB)
		}
		byDB[zc.DB] = append(byDB[zc.DB], target{idx: i, sid: f.M().SID})
	}
	if len(byDB) == 0 {
		return files
	}
	type stamp struct{ n, last int64 }
	const chunkSz = 400
	own := false
	for _, db := range dbOrder {
		targets := byDB[db]
		stats := make(map[string]stamp, len(targets))
		for start := 0; start < len(targets); start += chunkSz {
			chunk := targets[start:min(start+chunkSz, len(targets))]
			args := make([]any, 0, len(chunk))
			seen := make(map[string]struct{}, len(chunk))
			for _, t := range chunk {
				if _, dup := seen[t.sid]; !dup {
					seen[t.sid] = struct{}{}
					args = append(args, t.sid)
				}
			}
			q := `SELECT session_id, COUNT(id), COALESCE(MAX(time_updated), 0) FROM message WHERE session_id IN (?` + strings.Repeat(",?", len(args)-1) + `) GROUP BY session_id`
			rows, err := db.Query(q, args...)
			if err != nil {
				continue
			}
			for rows.Next() {
				var sid string
				var n, last int64
				if rows.Scan(&sid, &n, &last) == nil {
					stats[sid] = stamp{n: n, last: last}
				}
			}
			qerr := rows.Err()
			rows.Close()
			if qerr != nil {
				continue
			}
			for _, t := range chunk {
				st := stats[t.sid]
				f := &files[t.idx]
				size, mod := st.n, store.ModOf(opencodestore.UnixMilli(max(f.Mod.UnixMilli(), st.last)))
				if size == f.Size && mod == f.Mod {
					continue
				}
				if !own {
					files, own = slices.Clone(files), true
				}
				files[t.idx].Size, files[t.idx].Mod = size, mod
			}
		}
	}
	return files
}

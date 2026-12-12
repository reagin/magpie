package sessions

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/grok"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Grok Build keeps a search index of its own beside the sessions it reads:
// <GROK_HOME>/sessions/session_search.sqlite copies each session's text
// into session_docs (one row a session: its id, cwd, title, the whole
// conversation as content, a hash and the offset it was indexed to), with
// session_docs_fts an FTS5 index over it kept in step by the table's own
// triggers (session_docs_ai, -ad and -au; Grok's search reads that index).
// A session's folder is therefore not the only copy of its text: deleting
// the folder alone would leave its row behind, and Grok Build's search
// would go on finding a session Grok Build no longer lists (upstream #4595).
//
// Only the deleted session's rows go. A Grok Build that has never searched
// (no index file, or one an older version made without these tables) has
// nothing to take out, and deletes as before. An index that can't be read
// is not nothing: the delete stops rather than moving files out from under
// a row it couldn't see.

// grokSearchDB is Grok Build's search index, whether or not it is there.
func grokSearchDB() string {
	return filepath.Join(GrokDir(), "sessions", "session_search.sqlite")
}

// grokSearchRowsDrop takes the given sessions' rows out of Grok Build's
// search index, their FTS entries going with them through session_docs_ad,
// and returns them so a restore can put them back. It runs before any of a
// session's files are moved, and its error stops the delete: a session still
// listed with its text still searchable is whole, where a folder moved out
// from under its row is not.
func grokSearchRowsDrop(ids []string) ([]grok.SearchRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	path := grokSearchDB()
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return nil, nil
	}
	conn, closeDB, err := grokSearchOpen(path)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	ctx := context.Background()
	// a Grok Build that keeps no such tables: nothing to do
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master
		WHERE type = 'table' AND name IN ('session_docs', 'session_docs_fts')`).Scan(&n); err != nil || n != 2 {
		return nil, err
	}
	// Grok Build may be indexing a session while the page deletes it: the
	// write lock is taken first, so this waits for its own write (up to the
	// busy timeout) instead of failing at once, and the rows taken are the
	// rows the index has when the delete goes through
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return nil, err
	}
	var took []grok.SearchRow
	for _, id := range ids {
		rows, err := grok.SearchRead(ctx, conn, id)
		if err == nil {
			_, err = conn.ExecContext(ctx, `DELETE FROM session_docs WHERE session_id = ?`, id)
		}
		if err != nil {
			conn.ExecContext(ctx, `ROLLBACK`)
			return nil, err
		}
		took = append(took, rows...)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		conn.ExecContext(ctx, `ROLLBACK`)
		return nil, err
	}
	return took, nil
}

func grokSearchOpen(path string) (*sql.Conn, func(), error) {
	db, err := sql.Open("sqlite", store.SQLiteURL(path, "_pragma=busy_timeout(5000)"))
	if err != nil {
		return nil, nil, err
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return conn, func() { conn.Close(); db.Close() }, nil
}

// grokSearchPut puts dropped rows back into the index, the FTS entries
// following through session_docs_ai. A row the index has again by then
// (Grok Build indexed the session in the meantime) is left as it is, and
// the index being gone, unreadable or of another shape is not an error a
// restore stops on: the session is whole either way.
func grokSearchPut(rows []grok.SearchRow) error {
	if len(rows) == 0 {
		return nil
	}
	path := grokSearchDB()
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	conn, closeDB, err := grokSearchOpen(path)
	if err != nil {
		return err
	}
	defer closeDB()
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	for _, r := range rows {
		if len(r.Cols) == 0 || len(r.Cols) != len(r.Vals) {
			continue
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(r.Cols)), ",")
		quoted := make([]string, len(r.Cols))
		for i, c := range r.Cols {
			quoted[i] = `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
		}
		q := `INSERT OR IGNORE INTO session_docs (` + strings.Join(quoted, ", ") + `) VALUES (` + marks + `)`
		if _, err := conn.ExecContext(ctx, q, r.Vals...); err != nil {
			conn.ExecContext(ctx, `ROLLBACK`)
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		conn.ExecContext(ctx, `ROLLBACK`)
		return err
	}
	return nil
}

package codex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// catalogNames are the Codex app's database names, by build flavor.
var catalogNames = []string{"codex.db", "codex-dev.db"}

// CatalogRow is a catalog row taken out, to be put back on Restore.
type CatalogRow struct {
	DB   string     `json:"db"`
	Cols []string   `json:"cols"`
	Vals []sqlValue `json:"vals"`
}

// sqlValue is a column's value with its SQLite type: none set is NULL.
type sqlValue struct {
	I *int64   `json:"i,omitempty"`
	R *float64 `json:"r,omitempty"`
	S *string  `json:"s,omitempty"`
	B []byte   `json:"b,omitempty"`
}

func toSQLValue(v any) sqlValue {
	switch x := v.(type) {
	case int64:
		return sqlValue{I: &x}
	case float64:
		return sqlValue{R: &x}
	case string:
		return sqlValue{S: &x}
	case []byte:
		return sqlValue{B: append([]byte{}, x...)}
	case bool:
		n := int64(0)
		if x {
			n = 1
		}
		return sqlValue{I: &n}
	case time.Time:
		s := x.Format(time.RFC3339Nano)
		return sqlValue{S: &s}
	}
	return sqlValue{}
}

func (v sqlValue) value() any {
	switch {
	case v.I != nil:
		return *v.I
	case v.R != nil:
		return *v.R
	case v.S != nil:
		return *v.S
	case v.B != nil:
		return v.B
	}
	return nil
}

// CatalogDBs are the Codex app's catalog databases of a Codex folder.
func CatalogDBs(home string) []string {
	var out []string
	for _, n := range catalogNames {
		p := filepath.Join(home, "sqlite", n)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			out = append(out, p)
		}
	}
	return out
}

// Missing says whether p is known not to be there: an error other than
// "not there" is not knowing.
func Missing(p string) bool {
	_, err := os.Lstat(p)
	return errors.Is(err, fs.ErrNotExist)
}

func ForgetIn(path string, gone map[string]bool, out map[string][]CatalogRow) error {
	db, err := sql.Open("sqlite", store.SQLiteURL(path, "_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var n int
	// another version of the app: nothing to do
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('local_thread_catalog', 'local_thread_catalog_hosts')`).Scan(&n); err != nil || n != 2 {
		return nil
	}
	ids, _ := json.Marshal(keys(gone))
	// the write lock first, so the rows read are the rows deleted
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	rs, err := conn.QueryContext(ctx, `SELECT * FROM local_thread_catalog
		WHERE thread_id IN (SELECT value FROM json_each(?))
		  AND host_id IN (SELECT host_id FROM local_thread_catalog_hosts WHERE host_kind = 'local')`, string(ids))
	if err != nil {
		return err
	}
	cols, _ := rs.Columns()
	type taken struct {
		host, thread string
		row          CatalogRow
	}
	var rows []taken
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			rs.Close()
			return err
		}
		t := taken{row: CatalogRow{DB: path, Cols: cols}}
		for i, c := range cols {
			v := toSQLValue(vals[i])
			t.row.Vals = append(t.row.Vals, v)
			if v.S != nil && c == "host_id" {
				t.host = *v.S
			}
			if v.S != nil && c == "thread_id" {
				t.thread = *v.S
			}
		}
		rows = append(rows, t)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	for _, t := range rows {
		if _, err := conn.ExecContext(ctx, `DELETE FROM local_thread_catalog WHERE host_id = ? AND thread_id = ?`, t.host, t.thread); err != nil {
			return err
		}
	}
	bumpCatalogRevision(ctx, conn)
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	done = true
	for _, t := range rows {
		out[t.thread] = append(out[t.thread], t.row)
	}
	return nil
}

// bumpCatalogRevision raises the catalog's revision, as the app does on
// each change it makes, where the database has one.
func bumpCatalogRevision(ctx context.Context, conn *sql.Conn) {
	conn.ExecContext(ctx, `UPDATE local_thread_catalog_metadata SET catalog_revision = catalog_revision + 1 WHERE id = 1`)
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// RestoreCatalog puts a restored thread's catalog rows back, with the
// columns the table has now; a row the app has again is left as it is.
func RestoreCatalog(rows []CatalogRow) error {
	by := map[string][]CatalogRow{}
	for _, r := range rows {
		if len(r.Cols) == 0 || len(r.Cols) != len(r.Vals) || !filepath.IsAbs(r.DB) || !slices.Contains(catalogNames, filepath.Base(r.DB)) {
			continue
		}
		by[r.DB] = append(by[r.DB], r)
	}
	var first error
	for p, rs := range by {
		if err := restoreIn(p, rs); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func restoreIn(path string, rows []CatalogRow) error {
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	db, err := sql.Open("sqlite", store.SQLiteURL(path, "_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	have := map[string]bool{}
	rs, err := conn.QueryContext(ctx, `SELECT name FROM pragma_table_info('local_thread_catalog')`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var n string
		if rs.Scan(&n) == nil {
			have[n] = true
		}
	}
	rs.Close()
	if !have["host_id"] || !have["thread_id"] {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	added := int64(0)
	for _, r := range rows {
		var cols, marks []string
		var args []any
		for i, c := range r.Cols {
			if have[c] {
				cols = append(cols, `"`+strings.ReplaceAll(c, `"`, `""`)+`"`)
				marks = append(marks, "?")
				args = append(args, r.Vals[i].value())
			}
		}
		res, err := conn.ExecContext(ctx, `INSERT OR IGNORE INTO local_thread_catalog (`+strings.Join(cols, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...)
		if err != nil {
			conn.ExecContext(ctx, `ROLLBACK`)
			return err
		}
		n, _ := res.RowsAffected()
		added += n
	}
	if added > 0 {
		bumpCatalogRevision(ctx, conn)
	}
	_, err = conn.ExecContext(ctx, `COMMIT`)
	return err
}

func SameDirKey(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}

var TidyOnce sync.Once

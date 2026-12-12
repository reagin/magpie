package grok

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
)

// SearchRow is one dropped row of session_docs as the index had it, every
// column by name, so Restore puts back what was there whatever columns this
// Grok Build's version keeps (1.0.67 has six; a later one may add more).
type SearchRow struct {
	Cols []string `json:"cols"`
	Vals []any    `json:"vals"`
}

// searchFile is where a trashed session's dropped rows are kept, beside
// its note. Their text can be large, so they are not in the note the Trash
// page lists.
const searchFile = "grok_search.json"

// SearchRead is the rows session_docs has of one session, whole.
func SearchRead(ctx context.Context, conn *sql.Conn, id string) ([]SearchRow, error) {
	r, err := conn.QueryContext(ctx, `SELECT * FROM session_docs WHERE session_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	cols, err := r.Columns()
	if err != nil {
		return nil, err
	}
	var out []SearchRow
	for r.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := r.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		out = append(out, SearchRow{Cols: cols, Vals: vals})
	}
	return out, r.Err()
}

// SearchKeep writes the dropped rows into the trash folder dir.
func SearchKeep(dir string, rows []SearchRow) error {
	if len(rows) == 0 {
		return nil
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, searchFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, searchFile))
}

// SearchKept reads them again; none kept (or unreadable) is none.
func SearchKept(dir string) []SearchRow {
	b, err := os.ReadFile(filepath.Join(dir, searchFile))
	if err != nil {
		return nil
	}
	var rows []SearchRow
	if json.Unmarshal(b, &rows) != nil {
		return nil
	}
	return rows
}

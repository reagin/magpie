package cursor

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// ComposersQuery lists the editor's chats by a range on the key's
// index. LIKE is case-insensitive, so SQLite can't use the index for it and
// reads the whole table: every bubble and checkpoint, often several GB. A
// live store is read from a fresh copy whenever Cursor has written, and a
// fresh copy (an APFS clone on macOS) isn't in the page cache, so every
// listing read the whole store from disk again and Sessions never finished
// loading (#1988). ';' is the character after ':'.
const ComposersQuery = "SELECT value FROM cursorDiskKV WHERE key >= 'composerData:' AND key < 'composerData;'"

func EditorDB() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "Cursor", "User", "globalStorage", "state.vscdb")
}

func EditorMessages(db *sql.DB, id string, add func(string, string, time.Time) bool) error {
	var raw []byte
	if err := db.QueryRow("SELECT value FROM cursorDiskKV WHERE key = ?", "composerData:"+id).Scan(&raw); err != nil {
		return err
	}
	var meta store.CursorEditorMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return err
	}
	const chunkSz = 200
	prefix := "bubbleId:" + id + ":"
	fallbackAt := opencodestore.UnixMilli(max(meta.Created, meta.Updated))
	for start := 0; start < len(meta.Headers); start += chunkSz {
		chunk := meta.Headers[start:min(start+chunkSz, len(meta.Headers))]
		args := make([]any, 0, len(chunk))
		seen := make(map[string]struct{}, len(chunk))
		for _, h := range chunk {
			k := prefix + h.ID
			if _, dup := seen[k]; !dup {
				seen[k] = struct{}{}
				args = append(args, k)
			}
		}
		q := "SELECT key, value FROM cursorDiskKV WHERE key IN (?" + strings.Repeat(",?", len(args)-1) + ")"
		rows, err := db.Query(q, args...)
		if err != nil {
			return err
		}
		vals := make(map[string][]byte, len(args))
		for rows.Next() {
			var k string
			var v []byte
			if err := rows.Scan(&k, &v); err != nil {
				rows.Close()
				return err
			}
			vals[k] = append([]byte(nil), v...)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, h := range chunk {
			v, ok := vals[prefix+h.ID]
			if !ok {
				continue
			}
			var b struct {
				Type    int    `json:"type"`
				Text    string `json:"text"`
				Created string `json:"createdAt"`
			}
			if json.Unmarshal(v, &b) != nil {
				continue
			}
			role := ""
			if b.Type == 1 {
				role = "user"
			} else if b.Type == 2 {
				role = "assistant"
			}
			at, _ := time.Parse(time.RFC3339Nano, b.Created)
			if at.IsZero() {
				at = fallbackAt
			}
			if role != "" && !add(role, b.Text, at) {
				return nil
			}
		}
	}
	return nil
}

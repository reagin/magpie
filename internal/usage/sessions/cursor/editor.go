package cursor

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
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
	fallbackAt := store.UnixMilli(max(meta.Created, meta.Updated))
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

func EditorDatabasePath(path string) (string, string, bool) {
	i := strings.LastIndex(path, "#")
	if i < 0 || !strings.HasSuffix(path[:i], ".vscdb") || !store.SafeID.MatchString(path[i+1:]) {
		return "", "", false
	}
	return path[:i], path[i+1:], true
}

func TranscriptParts(m Message) []store.Part {
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		return []store.Part{store.TextPart(m.Role, text)}
	}
	var blocks []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		ToolName string          `json:"toolName"`
		Input    json.RawMessage `json:"input"`
		Args     json.RawMessage `json:"args"`
		Result   json.RawMessage `json:"result"`
		Output   json.RawMessage `json:"output"`
	}
	if json.Unmarshal(m.Content, &blocks) != nil {
		return nil
	}
	var parts []store.Part
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, store.TextPart(m.Role, b.Text))
		case "reasoning":
			parts = append(parts, store.Part{Role: m.Role, Kind: "thinking", Text: b.Text})
		case "tool-call":
			args := b.Input
			if len(args) == 0 {
				args = b.Args
			}
			parts = append(parts, store.Part{Role: m.Role, Kind: "tool_use", Name: b.ToolName, Text: store.Pretty(args)})
		case "tool-result":
			result := b.Result
			if len(result) == 0 {
				result = b.Output
			}
			parts = append(parts, store.Part{Role: "tool", Kind: "tool_result", Name: b.ToolName, Text: store.ResultText(result)})
		}
	}
	return parts
}

// EditorPaths are what a delete moves of a loose editor transcript:
// the transcripts Cursor wrote of the chat in its agent-transcripts folder,
// <id>/ (its own and its subagents') and <id>.jsonl and <id>.txt. A chat
// the editor keeps, or a file that isn't such a transcript, has none.
func EditorPaths(f store.File, id string) []string {
	if !f.M().Loose || !store.SafeID.MatchString(id) || !strings.HasSuffix(f.Path, ".jsonl") {
		return nil
	}
	dir := filepath.Dir(f.Path)
	if filepath.Base(dir) == id {
		dir = filepath.Dir(dir)
	}
	if filepath.Base(dir) != "agent-transcripts" {
		return nil
	}
	return []string{filepath.Join(dir, id), filepath.Join(dir, id+".jsonl"), filepath.Join(dir, id+".txt")}
}

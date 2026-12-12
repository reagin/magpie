package devin

import (
	"database/sql"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	providerdevin "github.com/yetone/magpie/internal/provider/devin"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// CLIDirs are the folders Devin's CLI may keep sessions in.
func CLIDirs() []string {
	var out []string
	if d := appdir.Getenv("DEVIN_SESSIONS_DIR"); d != "" {
		out = append(out, filepath.Join(d, "cli"))
	}
	d := filepath.Join(filepath.Dir(providerdevin.CredentialsPath()), "cli")
	if len(out) == 0 || out[0] != d {
		out = append(out, d)
	}
	return out
}

// callList is the last listing of each sessions.db, kept while the
// database and its WAL are as they were.
var callList struct {
	sync.Mutex
	m map[string]devinListing
}

type devinListing struct {
	stamp string
	files []store.File
}

// DBFiles are a sessions.db's sessions, as db#id.
func DBFiles(path string) []store.File {
	if !opencodestore.FileExists(path) {
		return nil
	}
	stamp := opencode.Stamp(path)
	callList.Lock()
	defer callList.Unlock()
	if l, ok := callList.m[path]; ok && stamp != "" && l.stamp == stamp {
		return append([]store.File(nil), l.files...)
	}
	var out []store.File
	ok := opencode.WithCallDB(path, func(db *sql.DB) {
		rows, err := db.Query(`SELECT s.id, s.last_activity_at, COUNT(m.row_id), COALESCE(MAX(m.row_id), 0)
			FROM sessions s LEFT JOIN message_nodes m ON m.session_id = s.id GROUP BY s.id`)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var last, n, top int64
			if rows.Scan(&id, &last, &n, &top) != nil {
				continue
			}
			// a message added or taken away changes the size, as a line
			// added to a file does
			out = append(out, store.File{Agent: "devin", Key: "devin:" + id, Path: path + "#" + id, Main: true, Size: n<<32 | top, Mod: store.ModOf(time.Unix(last, 0))})
		}
	})
	if !ok {
		return nil
	}
	if callList.m == nil {
		callList.m = map[string]devinListing{}
	}
	callList.m[path] = devinListing{stamp, out}
	return append([]store.File(nil), out...)
}

// Message is a chat_message as Devin writes it, the fields a call needs.
type Message struct {
	Role     string `json:"role"`
	Metadata struct {
		RequestID string `json:"request_id"`
		Model     string `json:"generation_model"`
		CreatedAt string `json:"created_at"`
		Metrics   *struct {
			TTFT       *int64 `json:"ttft_ms"`
			Total      *int64 `json:"total_time_ms"`
			Input      *int   `json:"input_tokens"`
			Output     *int   `json:"output_tokens"`
			CacheRead  *int   `json:"cache_read_tokens"`
			CacheWrite *int   `json:"cache_creation_tokens"`
		} `json:"metrics"`
	} `json:"metadata"`
}

var Request = []byte(`"request_id"`)

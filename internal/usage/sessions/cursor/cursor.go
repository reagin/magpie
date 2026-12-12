package cursor

import (
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Dir is Cursor's CLI config folder: $CURSOR_CONFIG_DIR, else cursor
// in $XDG_CONFIG_HOME, else ~/.cursor.
func Dir() string {
	if d := strings.TrimSpace(appdir.Getenv("CURSOR_CONFIG_DIR")); d != "" {
		return d
	}
	if d := strings.TrimSpace(appdir.Getenv("XDG_CONFIG_HOME")); d != "" {
		return filepath.Join(d, "cursor")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cursor")
}

// DataDir is where Cursor keeps its projects' files, the chats'
// transcripts among them: $CURSOR_DATA_DIR, else ~/.cursor.
func DataDir() string {
	if d := strings.TrimSpace(appdir.Getenv("CURSOR_DATA_DIR")); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cursor")
}

var SlugBad = lazyre.New(`[^a-zA-Z0-9]+`)

// metaFile is a chat's meta.json.
type metaFile struct {
	Title      string `json:"title"`
	Created    int64  `json:"createdAtMs"`
	Updated    int64  `json:"updatedAtMs"`
	Subagent   bool   `json:"isSubagent"`
	Cwd        string `json:"cwd"`
	HasConvers bool   `json:"hasConversation"`
}

func ReadMetaFile(dir string) (metaFile, bool) {
	var m metaFile
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	return m, err == nil && json.Unmarshal(b, &m) == nil
}

// cursorMeta is a chat's row "0" in store.db's meta.
type cursorMeta struct {
	AgentID   string `json:"agentId"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	Model     string `json:"lastUsedModel"`
	Root      string `json:"latestRootBlobId"`
	Subagent  *struct {
		Parent     string `json:"parentAgentId"`
		RootParent string `json:"rootParentAgentId"`
	} `json:"subagentInfo"`
}

// ReadMeta reads row "0": JSON in hex, or (should a build write it so)
// the JSON itself.
func ReadMeta(db *sql.DB) (cursorMeta, bool) {
	var m cursorMeta
	var v string
	if db.QueryRow(`SELECT value FROM meta WHERE key = '0'`).Scan(&v) != nil {
		return m, false
	}
	v = strings.TrimSpace(v)
	b := []byte(v)
	if !strings.HasPrefix(v, "{") {
		d, err := hex.DecodeString(v)
		if err != nil {
			return m, false
		}
		b = d
	}
	return m, json.Unmarshal(b, &m) == nil
}

// Parents keeps, by a chat's store, the chat a subagent's ran under,
// so the stores are opened again only when they change.
var Parents struct {
	sync.Mutex
	M map[string]Parent
}

type Parent struct {
	Size int64
	Mod  time.Time
	Of   string
}

// OpenSQLite opens the SQLite database at p, with query as its URI's.
func OpenSQLite(p, query string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(p), RawQuery: query}
	if len(u.Path) >= 2 && u.Path[1] == ':' {
		u.Path = "/" + u.Path
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func CopyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// pbFields reads a protobuf message's fields of one number that are bytes
// (wire type 2), and its varints of another, without its schema.
func pbFields(b []byte, bytesField, varField int) (vals [][]byte, varint uint64) {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return
		}
		b = b[n:]
		num, typ := int(key>>3), key&7
		switch typ {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return
			}
			b = b[n:]
			if num == varField {
				varint = v
			}
		case 1:
			if len(b) < 8 {
				return
			}
			b = b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return
			}
			if num == bytesField {
				vals = append(vals, b[n:n+int(l)])
			}
			b = b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return
			}
			b = b[4:]
		default:
			return
		}
	}
	return
}

// Message is a message as the AI SDK keeps it.
type Message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type Part struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ToolName string `json:"toolName"`
}

// Messages are a chat's messages in order: those compactions summed
// up first, then the conversation's own.
func Messages(db *sql.DB, root string) []Message {
	blob := func(id []byte) []byte {
		var data []byte
		if db.QueryRow(`SELECT data FROM blobs WHERE id = ?`, hex.EncodeToString(id)).Scan(&data) != nil {
			return nil
		}
		return data
	}
	rootID, err := hex.DecodeString(root)
	if err != nil || len(rootID) == 0 {
		return nil
	}
	state := blob(rootID)
	if state == nil {
		return nil
	}
	var ids [][]byte
	archives, _ := pbFields(state, 13, 0)
	for _, a := range archives {
		if data := blob(a); data != nil {
			summed, _ := pbFields(data, 1, 0)
			ids = append(ids, summed...)
		}
	}
	own, _ := pbFields(state, 1, 0)
	ids = append(ids, own...)
	var out []Message
	for _, id := range ids {
		var m Message
		if data := blob(id); data != nil && json.Unmarshal(data, &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

// Started is when the conversation of a root blob started, if it says.
func Started(db *sql.DB, root string) time.Time {
	id, err := hex.DecodeString(root)
	if err != nil || len(id) == 0 {
		return time.Time{}
	}
	var data []byte
	if db.QueryRow(`SELECT data FROM blobs WHERE id = ?`, hex.EncodeToString(id)).Scan(&data) != nil {
		return time.Time{}
	}
	_, at := pbFields(data, -1, 26)
	return store.UnixMilli(int64(at))
}

var (
	cursorQuery = lazyre.New(`(?s)<user_query>(.*?)</user_query>`)
	// the context Cursor puts in a user message beside what was typed
	cursorContext = lazyre.New(`(?s)<(user_info|project_layout|rules|always_applied_workspace_rules|agent_requestable_workspace_rules|user_rules|agent_skills|available_skills|open_and_recently_viewed_files|system_reminder|system-reminder|instructions_update|mcp_instructions|mcp_file_system|mcp_file_system_servers|git_status|agent_transcripts|cursor_rules_context|attached_files|system_notification|task_notification|agent_notification)(?:\s[^>]*)?>.*?</(user_info|project_layout|rules|always_applied_workspace_rules|agent_requestable_workspace_rules|user_rules|agent_skills|available_skills|open_and_recently_viewed_files|system_reminder|system-reminder|instructions_update|mcp_instructions|mcp_file_system|mcp_file_system_servers|git_status|agent_transcripts|cursor_rules_context|attached_files|system_notification|task_notification|agent_notification)>`)
)

// Parts are a message's content as parts: words are one text part.
func Parts(raw json.RawMessage) []Part {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []Part{{Type: "text", Text: s}}
	}
	var parts []Part
	json.Unmarshal(raw, &parts)
	return parts
}

// Typed is what was typed in a user message: its <user_query>, else
// its words out of the context Cursor put in it; context alone is none.
func Typed(parts []Part) (typed, other string) {
	var texts []string
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	all := strings.Join(texts, "\n")
	if qs := cursorQuery.FindAllStringSubmatch(all, -1); len(qs) > 0 {
		var q []string
		for _, m := range qs {
			q = append(q, m[1])
		}
		return strings.TrimSpace(strings.Join(q, "\n")), ""
	}
	rest := strings.TrimSpace(cursorContext.ReplaceAllString(all, ""))
	if strings.HasPrefix(rest, "<") {
		return "", rest
	}
	return rest, ""
}

// Title is Cursor's title for a chat, none while it has the one it
// starts with.
func Title(t string) string {
	if t = store.Title(t); t == "New Agent" {
		return ""
	}
	return t
}

// Transcripts are the transcripts Cursor writes of a chat, from its
// store, under projects/<the cwd made a slug>/agent-transcripts/: <id>/
// (its own and its subagents'), and <id>.jsonl and <id>.txt of older builds.
func Transcripts(cwd, id string) []string {
	slug := strings.Trim(SlugBad.ReplaceAllString(cwd, "-"), "-")
	if slug == "" || !store.SafeID.MatchString(id) {
		return nil
	}
	dir := filepath.Join(DataDir(), "projects", slug, "agent-transcripts")
	return []string{filepath.Join(dir, id), filepath.Join(dir, id+".jsonl"), filepath.Join(dir, id+".txt")}
}

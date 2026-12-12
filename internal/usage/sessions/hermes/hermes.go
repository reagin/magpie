package hermes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Hermes stores canonical, non-overlapping input/cache buckets. Reasoning is
// already included in output. session_model_usage includes auxiliary tasks and
// multiple billing routes; sessions supplies only unattributed main-loop usage.
// These tables contain aggregates, not individual API request usage.
func Dir() string {
	return filepath.Clean(appdir.HermesHome())
}

// CanonicalHook, when a test sets it, runs on each CanonicalPath.
var CanonicalHook func()

func CanonicalPath(path string) string {
	if CanonicalHook != nil {
		CanonicalHook()
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return filepath.Clean(path)
}

func ID(path, sid string) string { return StoreID(path) + "-" + sid }

// StoreID is what a store's session ids begin with. Include the store
// even for the default profile so selecting another home cannot collide
// with a previously indexed store or a copied session id. Resolving the
// path walks every folder in it (EvalSymlinks), so it is done once per
// store, not once per session.
func StoreID(path string) string {
	h := sha256.Sum256([]byte(CanonicalPath(path)))
	return "h" + hex.EncodeToString(h[:8])
}

// WAL writes do not touch the main database file. Include both files in the
// cache identity, including WAL removal or truncation after a checkpoint.
func Revision(path string) string {
	var parts []string
	for _, p := range []string{path, path + "-wal"} {
		info, err := os.Stat(p)
		if err != nil {
			if p == path || !os.IsNotExist(err) {
				return "" // an unknown revision is never reused
			}
			parts = append(parts, "absent")
			continue
		}
		parts = append(parts, strconv.FormatInt(info.Size(), 10), strconv.FormatInt(info.ModTime().UnixNano(), 10))
	}
	return strings.Join(parts, ":")
}

// hermesPrinted is each store's sessions' fingerprints, as of the store's
// revision they were read at.
var hermesPrinted = struct {
	sync.Mutex
	stores map[string]printSet
}{stores: map[string]printSet{}}

type printSet struct {
	revision string
	prints   map[string]string
}

// PrintsFor is the fingerprint of each session in the store at path,
// read again only when the store's revision moved. nil when they could not
// be read: then no session's parse is reused.
func PrintsFor(path string, h *store.HermesDB) map[string]string {
	hermesPrinted.Lock()
	defer hermesPrinted.Unlock()
	if set, ok := hermesPrinted.stores[path]; ok && h.Revision != "" && set.revision == h.Revision {
		return set.prints
	}
	prints := h.Fingerprints()
	if prints != nil && h.Revision != "" {
		hermesPrinted.stores[path] = printSet{h.Revision, prints}
	} else {
		delete(hermesPrinted.stores, path)
	}
	return prints
}

func ForgetPrints() {
	hermesPrinted.Lock()
	hermesPrinted.stores = map[string]printSet{}
	hermesPrinted.Unlock()
}

// Only fixed table and column names below are interpolated. Values use bind
// parameters; absent columns on older schemas become harmless defaults.
func Columns(db *sql.DB, table string) map[string]bool {
	cols := map[string]bool{}
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return cols
	}
	defer rows.Close()
	for rows.Next() {
		var cid, required, pk int
		var name, kind string
		var def any
		if rows.Scan(&cid, &name, &kind, &required, &def, &pk) == nil {
			cols[name] = true
		}
	}
	return cols
}

func NewDB(db *sql.DB) *store.HermesDB {
	return &store.HermesDB{
		DB:       db,
		Sessions: Columns(db, "sessions"),
		Messages: Columns(db, "messages"),
		Usage:    Columns(db, "session_model_usage"),
	}
}

// Parse uses a read transaction for a consistent snapshot while the
// writer runs in WAL mode. The connection opens in mode=ro, which does not
// modify state.db itself; SQLite may create an empty state.db-wal and a
// state.db-shm when the store was cleanly closed. Cache identity includes
// the WAL: usage and titles can change without a DB-file mtime change.
func Parse(f store.File) *store.State {
	s := &store.State{Size: f.Size, Mod: f.Mod.UnixNano()}
	if f.M().Hermes == nil {
		return s
	}
	// The connection enforces mode=ro; the transaction needs only a snapshot.
	tx, err := f.M().Hermes.DB.BeginTx(context.Background(), nil)
	if err != nil {
		return s
	}
	defer tx.Rollback()
	u, err := f.M().Hermes.Metadata(tx, f.M().SID, s)
	if err != nil {
		return &store.State{}
	}
	// Activity comes from message gaps, not the entire duration of the session.
	last := s.Last
	s.Last = s.Start
	if err := f.M().Hermes.EachMessage(tx, f.M().SID, func(m store.HermesMessage) {
		at := store.HermesTime(m.At)
		s.Saw(at, true)
		d := s.Day(store.DateOf(at))
		switch m.Role {
		case "user":
			d.Prompts++
			if s.Title == "" {
				s.Title = store.Title(Text(m.Content))
			}
		case "assistant":
			d.Replies++
			for _, tool := range Tools(m.Tools) {
				s.Tool(at, tool.Function.Name, "")
			}
		}
	}); err != nil {
		return &store.State{}
	}
	if last.After(s.Last) {
		s.Last = last
	}
	usage, err := f.M().Hermes.Usages(tx, f.M().SID, u)
	if err != nil {
		return &store.State{}
	}
	for _, u := range usage {
		at := store.HermesTime(u.Last)
		if at.IsZero() {
			at = s.Last
		}
		s.UseAt(at, u.Model, u.Tokens)
		if at.After(s.Last) {
			s.Last = at
		}
	}
	s.Own().DBRevision = f.M().Rev
	return s
}

type hermesTool struct {
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

func Tools(raw string) []hermesTool {
	var tools []hermesTool
	_ = json.Unmarshal([]byte(raw), &tools)
	return tools
}

func Text(raw string) string {
	encoded, ok := strings.CutPrefix(raw, "\x00json:")
	if !ok {
		return raw
	}
	raw = encoded
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(raw), &parts) == nil {
		var text []string
		for _, p := range parts {
			if p.Type == "text" {
				text = append(text, p.Text)
			}
		}
		return strings.Join(text, "\n")
	}
	return raw
}

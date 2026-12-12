package sessions

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// Hermes stores canonical, non-overlapping input/cache buckets. Reasoning is
// already included in output. session_model_usage includes auxiliary tasks and
// multiple billing routes; sessions supplies only unattributed main-loop usage.
// These tables contain aggregates, not individual API request usage.
func HermesDir() string {
	return filepath.Clean(appdir.HermesHome())
}

// HermesDirs includes the default store and live named profiles. A selected
// profile home resolves back to its root, as Hermes's profile resolver does.
func HermesDirs() []string {
	root := HermesDir()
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
		path := canonicalHermesPath(filepath.Join(dir, "state.db"))
		if opencodestore.FileExists(path) && !seen[path] {
			seen[path] = true
			out = append(out, filepath.Dir(path))
		}
	}
	return out
}

// canonicalHook, when a test sets it, runs on each canonicalHermesPath.
var canonicalHook func()

func canonicalHermesPath(path string) string {
	if canonicalHook != nil {
		canonicalHook()
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return filepath.Clean(path)
}

func hermesID(path, sid string) string { return hermesStoreID(path) + "-" + sid }

// hermesStoreID is what a store's session ids begin with. Include the store
// even for the default profile so selecting another home cannot collide
// with a previously indexed store or a copied session id. Resolving the
// path walks every folder in it (EvalSymlinks), so it is done once per
// store, not once per session.
func hermesStoreID(path string) string {
	h := sha256.Sum256([]byte(canonicalHermesPath(path)))
	return "h" + hex.EncodeToString(h[:8])
}

// WAL writes do not touch the main database file. Include both files in the
// cache identity, including WAL removal or truncation after a checkpoint.
func hermesRevision(path string) string {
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
	stores map[string]hermesPrintSet
}{stores: map[string]hermesPrintSet{}}

type hermesPrintSet struct {
	revision string
	prints   map[string]string
}

// hermesPrintsFor is the fingerprint of each session in the store at path,
// read again only when the store's revision moved. nil when they could not
// be read: then no session's parse is reused.
func hermesPrintsFor(path string, h *store.HermesDB) map[string]string {
	hermesPrinted.Lock()
	defer hermesPrinted.Unlock()
	if set, ok := hermesPrinted.stores[path]; ok && h.Revision != "" && set.revision == h.Revision {
		return set.prints
	}
	prints := h.Fingerprints()
	if prints != nil && h.Revision != "" {
		hermesPrinted.stores[path] = hermesPrintSet{h.Revision, prints}
	} else {
		delete(hermesPrinted.stores, path)
	}
	return prints
}

func forgetHermesPrints() {
	hermesPrinted.Lock()
	hermesPrinted.stores = map[string]hermesPrintSet{}
	hermesPrinted.Unlock()
}

// Only fixed table and column names below are interpolated. Values use bind
// parameters; absent columns on older schemas become harmless defaults.
func hermesColumns(db *sql.DB, table string) map[string]bool {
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

func newHermesDB(db *sql.DB) *store.HermesDB {
	return &store.HermesDB{
		DB:       db,
		Sessions: hermesColumns(db, "sessions"),
		Messages: hermesColumns(db, "messages"),
		Usage:    hermesColumns(db, "session_model_usage"),
	}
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
		hdb := newHermesDB(db)
		hdb.Revision = hermesRevision(path)
		if !hdb.Sessions["id"] {
			continue
		}
		prints := hermesPrintsFor(path, hdb)
		storeID := hermesStoreID(path)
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

// parseHermes uses a read transaction for a consistent snapshot while the
// writer runs in WAL mode. The connection opens in mode=ro, which does not
// modify state.db itself; SQLite may create an empty state.db-wal and a
// state.db-shm when the store was cleanly closed. Cache identity includes
// the WAL: usage and titles can change without a DB-file mtime change.
func parseHermes(f store.File) *store.State {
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
				s.Title = store.Title(hermesText(m.Content))
			}
		case "assistant":
			d.Replies++
			for _, tool := range hermesTools(m.Tools) {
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

func hermesTools(raw string) []hermesTool {
	var tools []hermesTool
	_ = json.Unmarshal([]byte(raw), &tools)
	return tools
}

func hermesText(raw string) string {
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

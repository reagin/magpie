package codex

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/filelock"

	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/platform/capre"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ProviderRe is what a provider id may be: a key of config.toml's
// [model_providers], or a built-in one.
var ProviderRe = capre.MustCompile(`^[0-9A-Za-z_.-]+$`, 64)

// Move is one session moved to another provider.
type Move struct {
	ID     string   `json:"id"`
	From   string   `json:"from"`
	To     string   `json:"to"`
	Files  []string `json:"files"`
	Backup string   `json:"backup"` // its files as they were
	DB     []string `json:"db,omitempty"`
}

// MetaProvider is the model_provider the first session_meta of a
// rollout names, "openai" (Codex's default) when it names none, and "" when
// the file has no session_meta in its first lines.
func MetaProvider(path string) string {
	p, ok := metaNames(path)
	if !ok {
		return ""
	}
	if p == "" {
		return "openai"
	}
	return p
}

// metaNames is the model_provider the first session_meta of a
// rollout names, "" when it names none (no key, null or empty: a Codex
// before 0.4x wrote none), and ok false when the file has no session_meta
// in its first lines. Codex takes a rollout that names none as on the
// provider it uses now (codex-rs thread-store, read_thread_from_rollout_path),
// and its row in the state database as on the one backfill found then.
func metaNames(path string) (provider string, ok bool) {
	r, err := store.OpenLines(path)
	if err != nil {
		return "", false
	}
	defer r.Close()
	br := bufio.NewReaderSize(r, 64<<10)
	for i := 0; i < 8; i++ {
		line, err := br.ReadBytes('\n')
		if gjson.GetBytes(line, "type").String() == "session_meta" {
			return gjson.GetBytes(line, "payload.model_provider").String(), true
		}
		if err != nil {
			break
		}
	}
	return "", false
}

// codexConfig is what of a Codex folder's config.toml says where sessions
// go: the provider in use (a profile's when one is chosen), and where its
// databases are.
type codexConfig struct {
	Provider   string `toml:"model_provider"`
	Profile    string `toml:"profile"`
	SQLiteHome string `toml:"sqlite_home"`
	Profiles   map[string]struct {
		Provider string `toml:"model_provider"`
	} `toml:"profiles"`
	// the ids of its [model_providers] tables
	Providers map[string]any `toml:"model_providers"`
}

// ReadConfig is the folder's codexConfig, parsed again only when
// config.toml changes: a config.toml holding a table for each of ten
// thousand projects took ~0.15s of CPU to parse, on each visit to Sessions
// (#1665). What it gives is shared and must not be changed.
func ReadConfig(home string) codexConfig {
	c, _ := filememo.Read("sessions codex config", filepath.Join(home, "config.toml"), func(b []byte) (codexConfig, error) {
		var c codexConfig
		edit.UnmarshalTOML(edit.TOMLWithout(b, "projects"), &c)
		return c, nil
	})
	return c
}

// ProviderIn is the provider the Codex of a folder uses now, whose
// sessions its history lists: config.toml's model_provider, its profile's
// when it chooses one, else "openai".
func ProviderIn(home string) string {
	c := ReadConfig(home)
	if p, ok := c.Profiles[c.Profile]; ok && c.Profile != "" && p.Provider != "" {
		return p.Provider
	}
	if c.Provider != "" {
		return c.Provider
	}
	return "openai"
}

// PagedMemo keeps each state database's paginated threads' providers
// while the database and its write-ahead log are as they were: Sessions
// asks on every poll, and a history is thousands of rows.
var PagedMemo = struct {
	sync.Mutex
	M map[string]PagedRead
}{M: map[string]PagedRead{}}

type PagedRead struct {
	Stamp string
	Ids   map[string]string
}

// ForgetPaged drops what codexPagedProviders read: magpie wrote a row
func ForgetPaged() {
	PagedMemo.Lock()
	clear(PagedMemo.M)
	PagedMemo.Unlock()
}

func ReadPagedProviders(path string) map[string]string {
	ids := map[string]string{}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro&_pragma=busy_timeout(2000)"}
	if len(u.Path) >= 2 && u.Path[1] == ':' {
		u.Path = "/" + u.Path
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return ids
	}
	defer db.Close()
	rows, err := db.Query(`SELECT id, model_provider FROM threads WHERE history_mode = 'paginated'`)
	if err != nil {
		return ids
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var prov sql.NullString
		if rows.Scan(&id, &prov) == nil && ProviderRe.MatchString(prov.String) {
			ids[id] = prov.String
		}
	}
	return ids
}

// StuckError is a Codex session that can't be moved to another provider:
// its rollout keeps its history by byte (paginated), the new id is longer
// than the one its session_meta names, so it can't be written in place,
// and Codex's state database has no row for it to move it by instead.
// Its files are left as they were.
type StuckError struct {
	File, From, To string
}

func (e *StuckError) Error() string {
	return fmt.Sprintf("%s can't move to %s: Codex keeps its history by byte, so %q can't be written in place of %q, and Codex's database has no row for it to move it by instead. It stays on %s, as it was: Codex lists it when it uses %s again, and Delete moves it to magpie's trash, where it can be restored", e.File, e.To, e.To, e.From, e.From, e.From)
}

// ThreadBy is who started a Codex thread, and on what model.
type ThreadBy struct {
	Originator string
	Model      string
}

// ProviderTrashKeep is how long the copy a budgeted move kept of a
// thread's files stays in magpie's trash: long enough to see a move went
// wrong, and no longer, as every such move of a whole history keeps one
// of every thread again.
const ProviderTrashKeep = 30 * 24 * time.Hour

// PruneProviderTrash takes the copies budgeted moves kept (move.json's
// auto) out of magpie's trash once they are ProviderTrashKeep old, by the
// time their folder is named for. A copy of a move by hand stays, and so
// does a folder whose name or move.json can't be read.
func PruneProviderTrash(now time.Time) {
	root := filepath.Join(settings.Dir(), "trash", "codex-provider")
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range ents {
		stamp, _, ok := strings.Cut(e.Name(), "-")
		if !ok || !e.IsDir() {
			continue
		}
		at, err := time.Parse("20060102T150405.000000000", stamp)
		if err != nil || now.Sub(at) < ProviderTrashKeep {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, e.Name(), "move.json"))
		if err != nil || !gjson.GetBytes(b, "auto").Bool() {
			continue
		}
		os.RemoveAll(filepath.Join(root, e.Name()))
	}
}

// MetaOn says whether a rollout's session_meta names the provider from,
// or names none, so that its row's provider is the one it is on.
func MetaOn(path, from string) bool {
	p, ok := metaNames(path)
	return ok && (p == from || p == "")
}

// KeptCopy copies a file, keeping its mode and time.
func KeptCopy(from, to string) error {
	fi, err := os.Stat(from)
	if err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fi.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(to, fi.ModTime(), fi.ModTime())
}

// setMetaProvider is a line with its session_meta's model_provider set to
// to, every other byte as it was; any other line as it is. A session_meta
// that names no provider (a subagent's segment, an old Codex's) is left as
// it is too, so moving back gives the file it was.
func setMetaProvider(line []byte, to string) ([]byte, bool) {
	if !bytes.Contains(line[:min(len(line), 1024)], store.CxMeta) || gjson.GetBytes(line, "type").String() != "session_meta" {
		return line, false
	}
	r := gjson.GetBytes(line, "payload.model_provider")
	if r.Type != gjson.String || r.Index <= 0 || r.Str == to {
		return line, false
	}
	val, _ := json.Marshal(to)
	out := append([]byte{}, line[:r.Index]...)
	out = append(out, val...)
	return append(out, line[r.Index+len(r.Raw):]...), true
}

// RewriteProvider sets the provider of every session_meta in a rollout,
// compressed or not, and says whether anything changed. The file is written
// beside it and renamed over it, with the time it had. A session_meta of a
// paginated rollout that to is longer than the id it names is left as it
// is, and said (kept): Codex keeps places in such a rollout by byte, and
// reads its thread's provider from its row in the state database, never
// from the file (RetagPagedCodexThreads), so the row is its move.
func RewriteProvider(path, to string) (changed, kept bool, err error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, false, err
	}
	in, err := store.OpenLines(path)
	if err != nil {
		return false, false, err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".magpie-"+filepath.Base(path)+"-*")
	if err != nil {
		return false, false, err
	}
	done := false
	defer func() {
		if !done {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	var w io.Writer = tmp
	var z *zstd.Encoder
	if store.Packed(path) {
		if z, err = zstd.NewWriter(tmp); err != nil {
			return false, false, err
		}
		w = z
	}
	bw := bufio.NewWriterSize(w, 64<<10)
	br := bufio.NewReaderSize(in, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			out, ok := setMetaProvider(line, to)
			if ok {
				// a session_meta names its own history_mode: Codex keeps
				// places in a paginated rollout by byte (fitLine)
				if out, ok = fitLine(line, out, paginated(line)); !ok {
					kept = true
				}
			}
			changed = changed || ok
			if _, werr := bw.Write(out); werr != nil {
				return false, false, werr
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, false, err
		}
	}
	if !changed {
		return false, kept, nil
	}
	if err := bw.Flush(); err != nil {
		return false, false, err
	}
	if z != nil {
		if err := z.Close(); err != nil {
			return false, false, err
		}
	}
	if err := tmp.Chmod(fi.Mode().Perm()); err != nil {
		return false, false, err
	}
	// the user's session on the disk before it is renamed over the old
	// one: a machine that goes down between can leave it all zero (#1505)
	if err := steady.Sync(tmp); err != nil {
		return false, false, err
	}
	if err := tmp.Close(); err != nil {
		return false, false, err
	}
	in.Close()
	os.Chtimes(tmp.Name(), fi.ModTime(), fi.ModTime())
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, false, err
	}
	done = true
	return true, kept, nil
}

// MoveThread sets a thread's model_provider in a Codex state
// database, and says whether it had a row there. A database without the
// threads table (another version of Codex) is left alone.
func MoveThread(path, id, to string) (bool, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "_pragma=busy_timeout(5000)"}
	if len(u.Path) >= 2 && u.Path[1] == ':' {
		u.Path = "/" + u.Path
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return false, err
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('threads') WHERE name IN ('id','model_provider')`).Scan(&n); err != nil || n != 2 {
		return false, nil
	}
	defer ForgetPaged()
	res, err := db.Exec(`UPDATE threads SET model_provider = ? WHERE id = ?`, to, id)
	if err != nil {
		return false, err
	}
	rows, _ := res.RowsAffected()
	return rows > 0, nil
}

// RelabelHead writes to over from as the model_provider of a rollout's
// first line, its session_meta, in place, and puts the file's time back.
// It says whether the thread's row may follow: the file names to now, or
// it names no provider at all (no key, null or "", as Codex before 0.4x
// wrote it), which Codex reads as the provider it is on, so its row is
// all there is to move. False, with no error, for a file whose first line
// isn't a session_meta naming from, to or nothing.
func RelabelHead(path, from, to string, mod time.Time) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	// the whole first line, up to relabelLine: a session_meta carries the
	// base instructions, tens of KB, and a user's own instructions can
	// take it past a megabyte
	line, err := bufio.NewReaderSize(io.LimitReader(f, relabelLine), 64<<10).ReadBytes('\n')
	if err != nil {
		f.Close()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		return false, err
	}
	end := len(line) - 1
	line = line[:end]
	if gjson.GetBytes(line, "type").String() != "session_meta" {
		f.Close()
		return false, nil
	}
	r := gjson.GetBytes(line, "payload.model_provider")
	if !gjson.GetBytes(line, "payload").IsObject() {
		f.Close()
		return false, nil
	}
	if !r.Exists() || r.Type == gjson.Null || r.Type == gjson.String && r.Str == "" {
		f.Close()
		return true, nil
	}
	if r.Type != gjson.String || r.Index <= 0 || r.Index+len(r.Raw) > end {
		f.Close()
		return false, nil
	}
	if r.Str == to {
		f.Close()
		return true, nil
	}
	want, _ := json.Marshal(from)
	if r.Str != from || r.Raw != string(want) {
		f.Close()
		return false, nil
	}
	val, _ := json.Marshal(to)
	if _, err := f.WriteAt(val, int64(r.Index)); err != nil {
		f.Close()
		return false, err
	}
	if err := f.Close(); err != nil {
		return false, err
	}
	return true, os.Chtimes(path, mod, mod)
}

// relabelLine is the longest first line RelabelHead reads: past it the
// thread stays where it is.
const relabelLine = 64 << 20

// RetagRows sets the rows ids still on from, and paginated, to to, in one
// transaction, and says which ones it set.
func RetagRows(db *sql.DB, ids []string, from, to string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	stmt, err := tx.Prepare(`UPDATE threads SET model_provider = ? WHERE id = ? AND model_provider = ? AND history_mode = 'paginated'`)
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	var done []string
	for _, id := range ids {
		res, err := stmt.Exec(to, id, from)
		if err != nil {
			stmt.Close()
			tx.Rollback()
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			done = append(done, id)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return done, nil
}

// errThreadOpen is a thread a Codex has open: it holds the thread's writer
// lock, and writes on to the file it opened whatever takes its place. It
// is ErrActive too, so it is left, and said, as one written to in the
// last minute is.
var errThreadOpen error = threadOpen{}

type threadOpen struct{}

func (threadOpen) Error() string { return "a Codex has the session open" }

func (threadOpen) Is(target error) bool { return target == store.ErrActive }

// HoldThread holds the thread id of the Codex home home as Codex
// holds one it writes to, archives or deletes
// (codex-rs/rollout/src/writer_lock.rs, acquire): its lock file in
// thread-writer-locks, made and locked under the home's coordination
// lock. A Codex that resumes the thread meanwhile is turned away ("already
// has an active writer"). It is errThreadOpen when a Codex holds it.
// letGo lets it go and takes the lock file away under the coordination
// lock, as Codex's guard does. A home without thread-writer-locks (a Codex
// from before them) has none to hold, and is given none: the port
// (PortRollouts) takes one there for a Codex that holds its threads.
func HoldThread(home, id string) (letGo func(), err error) {
	if home == "" {
		return func() {}, nil
	}
	locks := filepath.Join(home, "thread-writer-locks")
	if fi, err := os.Stat(locks); errors.Is(err, fs.ErrNotExist) || err == nil && !fi.IsDir() {
		return func() {}, nil
	} else if err != nil {
		return nil, err
	}
	coord := filepath.Join(locks, ".coordination.lock")
	unlock, held := filelock.Lock(coord, filelock.Wait)
	if !held {
		return nil, errThreadOpen
	}
	defer unlock()
	path := filepath.Join(locks, strings.ToLower(id)+".lock")
	lf, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if got, err := filelock.TryLock(lf); !got {
		lf.Close()
		if err != nil {
			return nil, err
		}
		return nil, errThreadOpen
	}
	return func() {
		unlock, held := filelock.Lock(coord, filelock.Wait)
		filelock.Unlock(lf)
		lf.Close()
		if held {
			os.Remove(path)
			unlock()
		}
	}, nil
}

// LockedIDs are the threads of a Codex home a Codex holds open now:
// those whose lock file in thread-writer-locks is locked, as
// HoldThread finds them, by lower-case id. Each lock is tried under
// the home's coordination lock and let go at once, so a Codex taking one
// meanwhile waits on the coordination lock rather than being turned away;
// no lock file is made or taken away. A home without thread-writer-locks,
// or with none held, has none.
func LockedIDs(home string) map[string]bool {
	if home == "" {
		return nil
	}
	locks := filepath.Join(home, "thread-writer-locks")
	ents, err := os.ReadDir(locks)
	if err != nil {
		return nil
	}
	var ids []string
	for _, e := range ents {
		if id, ok := strings.CutSuffix(e.Name(), ".lock"); ok && !e.IsDir() && store.SafeID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	unlock, ok := filelock.Lock(filepath.Join(locks, ".coordination.lock"), filelock.Wait)
	if !ok {
		return nil
	}
	defer unlock()
	out := map[string]bool{}
	for _, id := range ids {
		f, err := os.OpenFile(filepath.Join(locks, id+".lock"), os.O_RDWR, 0)
		if err != nil {
			continue
		}
		got, err := filelock.TryLock(f)
		if got {
			filelock.Unlock(f)
		} else if err == nil {
			out[strings.ToLower(id)] = true
		}
		f.Close()
	}
	return out
}

// RetagPaged is RetagPagedCodexThreads for one state database, a chunk of
// threads held and written in one transaction at a time; with only, those
// of its ids alone.
func RetagPaged(home, path, from, to string, only []string) ([]string, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "_pragma=busy_timeout(5000)"}
	if len(u.Path) >= 2 && u.Path[1] == ':' {
		u.Path = "/" + u.Path
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('threads') WHERE name IN ('id','model_provider','history_mode','rollout_path')`).Scan(&n); err != nil || n != 4 {
		return nil, nil
	}
	type row struct{ id, path string }
	var rows []row
	rs, err := db.Query(`SELECT id, rollout_path FROM threads WHERE model_provider = ? AND history_mode = 'paginated'`, from)
	if err != nil {
		return nil, err
	}
	for rs.Next() {
		var r row
		if rs.Scan(&r.id, &r.path) == nil && store.SafeID.MatchString(r.id) && (only == nil || slices.Contains(only, r.id)) {
			rows = append(rows, r)
		}
	}
	rs.Close()
	var moved []string
	var first error
	now := time.Now()
	const chunk = 200
	for len(rows) > 0 {
		part := rows[:min(chunk, len(rows))]
		rows = rows[len(part):]
		var held []string
		var letGos []func()
		for _, r := range part {
			if r.path != "" {
				if fi, err := os.Stat(filepath.Clean(r.path)); err == nil && now.Sub(fi.ModTime()) < store.ActiveWindow {
					continue
				}
			}
			letGo, err := HoldThread(home, r.id)
			if err != nil {
				if !errors.Is(err, store.ErrActive) && first == nil {
					first = fmt.Errorf("thread %s: %w", r.id, err)
				}
				continue
			}
			letGos = append(letGos, letGo)
			held = append(held, r.id)
		}
		done, err := RetagRows(db, held, from, to)
		ForgetPaged()
		for _, letGo := range letGos {
			letGo()
		}
		moved = append(moved, done...)
		if err != nil && first == nil {
			first = err
		}
	}
	return moved, first
}

package sessions

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// PI-Desktop (vastsa/PI-Desktop) keeps its chats as its own jsonl, not
// Pi's, and their names only in its index database: pi.sqlite's sessions
// table (id, title, deleted_at; its crates/host-core/src/db/schema.rs). A
// chat it sends through magpie with X-Magpie-Session is a gateway session
// with no file magpie reads, so it went by its id (#1967, dgmico); these
// are the names it goes by instead.

// PIDesktopTitles are the titles PI-Desktop gave the chats ids name, those
// it has one for. pi.sqlite is only read: opened immutable, or from a copy
// when its write-ahead log holds what isn't in it yet, as Cursor's
// store.db is (openCursorStore). A database that can't be read leaves the
// names last read standing: unknown, not untitled.
func PIDesktopTitles(ids []string) map[string]string {
	if !store.Reads("pi") {
		return map[string]string{}
	}
	out := map[string]string{}
	if len(ids) == 0 {
		return out
	}
	pi.DesktopTitles.Lock()
	defer pi.DesktopTitles.Unlock()
	if pi.DesktopTitles.Names == nil || time.Since(pi.DesktopTitles.At) >= pi.DesktopTitlesHeld {
		scanPIDesktopTitles()
	}
	for _, id := range ids {
		if name := pi.DesktopTitles.Names[id]; name != "" {
			out[id] = name
		}
	}
	return out
}

// scanPIDesktopTitles reads the names again when pi.sqlite or its log
// changed; the caller holds pi.DesktopTitles.
func scanPIDesktopTitles() {
	pi.DesktopTitles.At = time.Now()
	dir := pi.DesktopDir()
	if dir == "" {
		return
	}
	path := filepath.Join(dir, "pi.sqlite")
	main, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		pi.DesktopTitles.Names, pi.DesktopTitles.Stamp = map[string]string{}, ""
		return
	} else if err != nil {
		return
	}
	// the path too: another folder's database of the same size and time
	// is another's names (#9593)
	stamp := path + "|" + main.ModTime().String() + "|" + strconv.FormatInt(main.Size(), 10)
	if wal, err := os.Stat(path + "-wal"); err == nil {
		stamp += "|" + wal.ModTime().String() + "|" + strconv.FormatInt(wal.Size(), 10)
	}
	if pi.DesktopTitles.Names != nil && stamp == pi.DesktopTitles.Stamp {
		return
	}
	db, closeDB, err := openCursorStore(path)
	if err != nil {
		return
	}
	defer closeDB()
	rows, err := db.Query(`SELECT id, title FROM sessions WHERE deleted_at IS NULL AND title != ''`)
	if err != nil {
		return
	}
	defer rows.Close()
	names := map[string]string{}
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) == nil && id != "" {
			names[id] = store.Title(name)
		}
	}
	if rows.Err() != nil {
		return
	}
	pi.DesktopTitles.Names, pi.DesktopTitles.Stamp = names, stamp
}

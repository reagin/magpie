package cursor

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// A Cursor store with a live -wal is read from a copy (see openCursorStore).
// Cursor's editor keeps every chat in one state.vscdb, often several GB, and
// a listing, the stats, the manage page, a transcript and a search over its
// chats each opened it again, so one visit to Sessions wrote the whole file
// to the temp folder five or more times (#1988). A copy of a large store is
// now kept while the store and its -wal are unchanged and shared by every
// reader, and is removed SnapLinger after its last reader lets go.
var (
	SnapLinger       = 30 * time.Second
	SnapMin    int64 = 16 << 20
	// a magpie-cursor-* folder older than this is a copy a killed magpie
	// left behind; a shared copy in use is touched on every reuse
	SnapStale = time.Hour
	Copies    atomic.Int64
	// editor stores read in place beside a live Cursor (openCursorEditorStore)
	InPlace atomic.Int64
	// false only in a test of the copy path
	ReadInPlace = true
)

type Snap struct {
	Path, Dir, Stamp string
	Db               *sql.DB
	Users            int
	last             time.Time
	Gone             bool
}

var Snaps struct {
	sync.Mutex
	M     map[string]*Snap
	Sweep sync.Once
}

// Stamp names a store's state by its and its -wal's size and time.
func Stamp(path string) (stamp string, size int64, ok bool) {
	for _, side := range []string{"", "-wal"} {
		fi, err := os.Stat(path + side)
		if err != nil {
			return "", 0, false
		}
		stamp += fmt.Sprintf("%d/%d;", fi.Size(), fi.ModTime().UnixNano())
		size += fi.Size()
	}
	return stamp, size, true
}

func (s *Snap) Release() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			Snaps.Lock()
			defer Snaps.Unlock()
			s.Users--
			s.last = time.Now()
			if s.Users > 0 {
				return
			}
			if s.Gone {
				s.Drop()
				return
			}
			time.AfterFunc(SnapLinger, func() {
				Snaps.Lock()
				defer Snaps.Unlock()
				if s.Gone || s.Users > 0 || time.Since(s.last) < SnapLinger {
					return
				}
				if Snaps.M[s.Path] == s {
					delete(Snaps.M, s.Path)
				}
				s.Gone = true
				s.Drop()
			})
		})
	}
}

func (s *Snap) Drop() {
	s.Db.Close()
	os.RemoveAll(s.Dir)
}

// SweepSnaps removes copies an earlier magpie was killed holding.
func SweepSnaps() {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "magpie-cursor-*"))
	for _, d := range old {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() && time.Since(fi.ModTime()) > SnapStale {
			os.RemoveAll(d)
		}
	}
}

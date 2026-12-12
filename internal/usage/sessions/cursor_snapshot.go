package sessions

import (
	"database/sql"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/cursor"
)

// sharedCursorStore hands out the kept copy of path while stamp still
// matches, and makes one otherwise.
func sharedCursorStore(path, stamp string, open func(string, string) (*sql.DB, error)) (*sql.DB, func(), error) {
	cursor.Snaps.Lock()
	defer cursor.Snaps.Unlock()
	if s := cursor.Snaps.M[path]; s != nil {
		if s.Stamp == stamp {
			s.Users++
			now := time.Now()
			os.Chtimes(s.Dir, now, now)
			return s.Db, s.Release(), nil
		}
		delete(cursor.Snaps.M, path)
		s.Gone = true
		if s.Users == 0 {
			s.Drop()
		}
	}
	db, dir, err := snapshotCursorStore(path, open)
	if err != nil {
		return nil, nil, err
	}
	s := &cursor.Snap{Path: path, Dir: dir, Stamp: stamp, Db: db, Users: 1}
	if cursor.Snaps.M == nil {
		cursor.Snaps.M = map[string]*cursor.Snap{}
	}
	cursor.Snaps.M[path] = s
	return db, s.Release(), nil
}

// snapshotCursorStore copies path and its -wal into a folder of magpie's
// own, cloning where the file system can so the copy takes no space.
func snapshotCursorStore(path string, open func(string, string) (*sql.DB, error)) (*sql.DB, string, error) {
	cursor.Snaps.Sweep.Do(cursor.SweepSnaps)
	tmp, err := os.MkdirTemp("", "magpie-cursor-")
	if err != nil {
		return nil, "", err
	}
	copied := filepath.Join(tmp, "store.db")
	for _, side := range []string{"", "-wal"} {
		if cloneFile(path+side, copied+side) == nil {
			continue
		}
		os.Remove(copied + side)
		if err := cursor.CopyFile(path+side, copied+side); err != nil {
			os.RemoveAll(tmp)
			return nil, "", err
		}
	}
	cursor.Copies.Add(1)
	db, err := open(copied, "_pragma=busy_timeout(3000)")
	if err != nil {
		os.RemoveAll(tmp)
		return nil, "", err
	}
	return db, tmp, nil
}

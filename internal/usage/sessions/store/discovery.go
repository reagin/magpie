package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
)

// Directory membership changes with the directory's mtime; file contents don't.
// Keep names only, and always stat candidate files for current size/mtime. This
// avoids rereading every Cowork project directory at each five-second refresh.
var DirectoryCache = struct {
	sync.Mutex
	Entries map[string]DirectoryEntry
}{Entries: map[string]DirectoryEntry{}}

type DirectoryEntry struct {
	mod     time.Time
	size    int64
	at      time.Time // when it was listed
	entries []os.DirEntry
}

// racyDirectory is how close to a directory's mtime a listing can't be
// trusted: mtimes are coarse (a Linux kernel tick, a second on some
// filesystems) and a directory's size often doesn't change, so an entry
// added in the same tick as a listing left the mtime as it was and stayed
// hidden. Such a listing is read again until it's older than this.
const racyDirectory = 2 * time.Second

// ReadDirectory is path's entries. A folder that isn't there lists as none.
// One that couldn't be read (a stat or listing refused: too many files open
// under a long history's parse, a sharing violation while an antivirus or
// a sync client holds it, a network home that stalled) is unknown, not
// empty: its last good listing stands. Taken for none, every session in it
// left the Sessions page, and its parses were let go with them, until a
// later poll read the folder again and parsed them anew.
func ReadDirectory(path string) []os.DirEntry {
	mod, size, dir, err := appdir.DirStat(path)
	if err != nil {
		return unreadDirectory(path, err)
	}
	if !dir {
		return nil
	}
	DirectoryCache.Lock()
	old, ok := DirectoryCache.Entries[path]
	DirectoryCache.Unlock()
	if ok && old.mod.Equal(mod) && old.size == size && old.at.Sub(old.mod) > racyDirectory {
		return old.entries
	}
	at := time.Now()
	entries, err := os.ReadDir(path)
	if err != nil {
		if kept := unreadDirectory(path, err); kept != nil {
			return kept
		}
		return nil
	}
	entries = compactEntries(path, entries)
	DirectoryCache.Lock()
	if len(DirectoryCache.Entries) >= 16384 {
		DirectoryCache.Entries = map[string]DirectoryEntry{}
	}
	DirectoryCache.Entries[path] = DirectoryEntry{mod, size, at, entries}
	DirectoryCache.Unlock()
	return entries
}

// keptEntry is a kept listing's entry. A listing is kept as long as its
// folder doesn't change, ~16k of them across a long Claude Code history, so
// they sit in one array its entries point into: os.ReadDir gives each its
// own allocation, and the slice it returns room to grow (#2278).
type keptEntry struct {
	dir, name string
	typ       fs.FileMode
}

func (e *keptEntry) Name() string { return e.name }

func (e *keptEntry) IsDir() bool { return e.typ.IsDir() }

func (e *keptEntry) Type() fs.FileMode { return e.typ }

func (e *keptEntry) Info() (fs.FileInfo, error) { return os.Lstat(filepath.Join(e.dir, e.name)) }

func (e *keptEntry) String() string { return fs.FormatDirEntry(e) }

// compactEntries is entries, read from dir, held as keptEntry. Not on
// Windows, whose entries carry what Info answers and keptEntry would stat for.
func compactEntries(dir string, entries []os.DirEntry) []os.DirEntry {
	if runtime.GOOS == "windows" {
		return entries
	}
	all := make([]keptEntry, len(entries))
	out := make([]os.DirEntry, len(entries))
	for i, e := range entries {
		all[i] = keptEntry{dir, e.Name(), e.Type()}
		out[i] = &all[i]
	}
	return out
}

// unreadDirectory is what a folder lists as when reading it failed with
// err: nothing when it is gone, else the last good listing, if there is
// one.
func unreadDirectory(path string, err error) []os.DirEntry {
	if errors.Is(err, fs.ErrNotExist) {
		DirectoryCache.Lock()
		delete(DirectoryCache.Entries, path)
		DirectoryCache.Unlock()
		return nil
	}
	DirectoryCache.Lock()
	defer DirectoryCache.Unlock()
	return DirectoryCache.Entries[path].entries
}

// Package daylog keeps records a day at a time in a folder, one JSON line a
// record: a day is a file of its own, going on in a file of its next number
// past a size, and a day that is over is gzipped, the records being much
// alike. Kept so many days, and so many bytes for the days that are over,
// the oldest days going first: dropped, or with Slim kept for good as what
// Slim keeps of each record. The gateway keeps its routing history in one
// (history.go).
package daylog

import (
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Form is how a day is named: its files are 2026-11-13.jsonl, then
// 2026-11-13.1.jsonl and on, and 2026-11-13.jsonl.gz once it is over.
const Form = "2006-01-02"

// Store is a folder of days. Its fields are set before its first use. Its
// lock is held while a record is added and the days are pruned; a reader
// that must not see a day's file half gzipped holds it too.
type Store struct {
	sync.Mutex
	Dir   func() string         // the folder, asked at each use
	Zone  func() *time.Location // the zone the days are cut in
	Clock func() time.Time      // now: which day is today, and which are over or too old
	Days  int                   // the days kept
	Bytes int64                 // what the days that are over may take in all

	// A day written plain was bounded by nothing: one reached 7.25 GB, and
	// gzipping it took a 1.6 GB host down (tsingchao on X). Past
	// FileBytes a day goes on in a file of its next number
	// (2026-11-13.1.jsonl), and past DayBytes in all its oldest files go.
	FileBytes int64
	DayBytes  int64

	// Slim, when set, is what a day keeps of a record once it is older
	// than Days or past Bytes: the day's files become one,
	// 2026-11-13.slim.jsonl.gz, kept whatever its age and counted in
	// neither, where without Slim the day is dropped. A record Slim
	// returns nil for is left out.
	Slim func(line []byte) []byte

	pruned time.Time
}

// Clear removes every day the store keeps, a .gz.tmp a stopped gzip left
// too, under its lock: a record added meanwhile starts the next day's file
// afresh. What else is in the folder stays.
func (s *Store) Clear() error {
	s.Lock()
	defer s.Unlock()
	return s.ClearLocked()
}

// ClearLocked is Clear with the store's lock held: a caller that keeps
// what it read of the days under the same lock forgets it in the same
// hold.
func (s *Store) ClearLocked() error {
	dir := s.Dir()
	var errs []error
	for _, d := range Files(dir) {
		if err := os.Remove(d.Path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".jsonl.gz.tmp") {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	return errors.Join(errs...)
}

// Day is the day t falls on in the store's zone.
func (s *Store) Day(t time.Time) string { return t.In(s.Zone()).Format(Form) }

// Append adds line to the day t falls on, and prunes the days at most once
// an hour. Errors are swallowed: keeping the records must never break what
// they record.
func (s *Store) Append(t time.Time, line []byte) {
	s.Lock()
	defer s.Unlock()
	dir := s.Dir()
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	f, err := os.OpenFile(s.appendPath(dir, s.Day(t)), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	f.Write(append(line, '\n'))
	f.Close()
	if now := s.Clock(); now.Sub(s.pruned) > time.Hour {
		s.pruned = now
		s.Prune(dir, now)
	}
}

// appendPath is the file a day's next record is written to: the first of
// its numbered files with room.
func (s *Store) appendPath(dir, day string) string {
	for n := 0; ; n++ {
		p := filepath.Join(dir, day+".jsonl")
		if n > 0 {
			p = filepath.Join(dir, day+"."+strconv.Itoa(n)+".jsonl")
		}
		if fi, err := os.Stat(p); err != nil || fi.Size() < s.FileBytes {
			return p
		}
	}
}

// capDay removes the oldest of a day's numbered files while they hold more
// than DayBytes, the latest one staying whatever its size.
func (s *Store) capDay(dir, today string) {
	type part struct {
		n    int
		path string
		size int64
	}
	var parts []part
	var total int64
	for _, d := range Files(dir) {
		name := filepath.Base(d.Path)
		if d.Day != today || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(name, today), "."), ".jsonl"))
		parts = append(parts, part{n, d.Path, d.Size})
		total += d.Size
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].n < parts[j].n })
	for i := 0; i < len(parts)-1 && total > s.DayBytes; i++ {
		if os.Remove(parts[i].path) == nil {
			total -= parts[i].size
		}
	}
}

// Prune gzips the days that are over, holds today's files to DayBytes, and
// drops the days older than Days, then the oldest until the days that are
// over fit Bytes — or slims them, with Slim. A day goes whole, as it does
// once its late records are in its .gz: a late record's file left beside
// the .gz (Gzip) goes with it. A file that can't be removed stays.
func (s *Store) Prune(dir string, now time.Time) {
	// a .gz.tmp left by a magpie stopped before renaming it (Gzip) goes
	// once it is an hour old: a younger one may be another magpie's, still
	// being written
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".jsonl.gz.tmp") {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > time.Hour {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	today := s.Day(now)
	for _, d := range Files(dir) {
		if d.Day < today && !strings.HasSuffix(d.Path, ".gz") {
			Gzip(d.Path)
		}
	}
	s.capDay(dir, today)
	oldest := now.In(s.Zone()).AddDate(0, 0, -s.Days+1).Format(Form)
	days := Files(dir)
	// the days that are over, held to Bytes: today's file isn't
	// counted, being kept whatever its size and written plain, at many
	// times the size it is gzipped at once it is over. Counted, a busy
	// day's plain file took the room of the days before it, and the
	// Context tab showed only today's sessions (linkaww on Discord)
	var total int64
	for _, d := range days {
		if d.Day != today && !d.Slim {
			total += d.Size
		}
	}
	drop := ""               // the day being dropped, whole: Files puts its files next to each other
	for _, d := range days { // oldest first
		if d.Slim || d.Day != drop && (d.Day >= oldest && total <= s.Bytes || d.Day == today) {
			continue
		}
		if s.Slim != nil {
			if d.Day != drop {
				total -= s.slimDay(dir, d.Day, days)
			}
			drop = d.Day
			continue
		}
		drop = d.Day
		if os.Remove(d.Path) == nil {
			total -= d.Size
		}
	}
}

// slimDay writes what Slim keeps of day's records into its .slim.jsonl.gz,
// after what a slim file of it had (a late record's, slimmed later), and
// removes the day's other files once it is in place: the bytes freed. A
// file that can't be written leaves the day as it was, for a later prune.
func (s *Store) slimDay(dir, day string, files []File) int64 {
	out := filepath.Join(dir, day+slimTail)
	tmp := out + ".tmp" // a .gz.tmp, which Prune clears when it is left
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0
	}
	zw := gzip.NewWriter(f)
	ok := true
	write := func(line []byte) bool {
		if _, err := zw.Write(line); err != nil {
			ok = false
		} else if _, err := zw.Write([]byte{'\n'}); err != nil {
			ok = false
		}
		return ok
	}
	var full []File
	for _, d := range files {
		if d.Day != day {
			continue
		}
		if d.Slim {
			Read(d.Path, write)
			continue
		}
		full = append(full, d)
		Read(d.Path, func(line []byte) bool {
			if b := s.Slim(line); b != nil {
				return write(b)
			}
			return true
		})
	}
	if zw.Close() != nil || f.Close() != nil || !ok || os.Rename(tmp, out) != nil {
		os.Remove(tmp)
		return 0
	}
	var freed int64
	for _, d := range full {
		if os.Remove(d.Path) == nil {
			freed += d.Size
		}
	}
	return freed
}

// slimTail ends a day's slim file: 2026-11-13.slim.jsonl.gz.
const slimTail = ".slim.jsonl.gz"

// File is one of a kept day's files. Slim: it is the day's slim file.
type File struct {
	Day, Path string
	Size      int64
	Slim      bool
}

// Files are the kept days' files in dir, oldest day first.
func Files(dir string) []File {
	es, _ := os.ReadDir(dir)
	var out []File
	for _, e := range es {
		name := e.Name()
		day, _, _ := strings.Cut(name, ".")
		if _, err := time.Parse(Form, day); err != nil || !(strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.gz")) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, File{day, filepath.Join(dir, name), info.Size(), strings.HasSuffix(name, slimTail)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return out
}

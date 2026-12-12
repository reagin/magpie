package codex

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

const (
	copiesDiffer = iota
	copiesEqual
	firstPrefix
	secondPrefix
	maxCopyPairs = 4096
)

type copyPair struct{ First, Second string }

type copyResult struct {
	First, Second os.FileInfo
	Relation      int
}

var copyCache = struct {
	sync.Mutex
	Pairs map[copyPair]copyResult
}{Pairs: map[copyPair]copyResult{}}

// Windows replaces this with a same-handle stat carrying ChangeTime.
var DiscoveryStat = os.Stat

var CompareCopies = readCopies

var DiscoveryNow = time.Now

// A file system stamps change times from the clock tick, not the precise
// clock: NTFS from Windows' system time (0.5 ms to 15.6 ms), Linux from the
// coarse kernel clock. Two writes within one tick get the same change time,
// so a comparison is cached only for files whose change time is older than
// this when it starts. A later rewrite is then in a later tick and changes
// the stamp; a file changed more recently is compared again.
const stampSettle = time.Second

type DiscoveryInfo struct {
	os.FileInfo
	ChangeTime time.Time
}

// ChangeTime is the file's change time, zero when the file system
// doesn't expose one.
func ChangeTime(info os.FileInfo) time.Time {
	if wrapped, ok := info.(DiscoveryInfo); ok {
		return wrapped.ChangeTime
	}
	// Darwin and Linux expose nanosecond ctime under different field names.
	// An unsupported filesystem gets no cached content comparison: mtime
	// alone cannot detect a same-size rewrite with a restored timestamp.
	v := reflect.ValueOf(info.Sys())
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return time.Time{}
	}
	for _, name := range []string{"Ctimespec", "Ctim"} {
		c := v.FieldByName(name)
		if c.IsValid() && c.Kind() == reflect.Struct {
			sec, nsec := c.FieldByName("Sec"), c.FieldByName("Nsec")
			if sec.IsValid() && nsec.IsValid() && sec.CanInt() && nsec.CanInt() {
				return time.Unix(sec.Int(), nsec.Int())
			}
		}
	}
	return time.Time{}
}

// settledStamp reports whether a comparison of this file, started at
// start, can be cached: it has a change time from before the current tick.
func settledStamp(info os.FileInfo, start time.Time) bool {
	c := ChangeTime(info)
	return !c.IsZero() && c.Before(start.Add(-stampSettle))
}

func sameSnapshot(a, b os.FileInfo) bool {
	if a == nil || b == nil || a.Size() != b.Size() || !a.ModTime().Equal(b.ModTime()) || !ChangeTime(a).Equal(ChangeTime(b)) {
		return false
	}
	if wrapped, ok := a.(DiscoveryInfo); ok {
		a = wrapped.FileInfo
	}
	if wrapped, ok := b.(DiscoveryInfo); ok {
		b = wrapped.FileInfo
	}
	return os.SameFile(a, b)
}

// Only a proven decoded prefix is a redundant copy. A shared thread/name
// alone cannot establish ownership of divergent logs or distinct segments.
func DistinctFiles(files []store.File) []store.File {
	// a name's first file, and the rest of its files, which few names
	// have: a slice made for every name was ~45 MB of a minute of the
	// page's polls (#2278)
	first := nameFirsts()
	defer putNameFirsts(first)
	var more map[string][]int
	keep := make([]bool, len(files))
	for i, f := range files {
		keep[i] = true
		name := strings.TrimSuffix(filepath.Base(f.Path), store.ZstSuffix)
		j0, seen := first[name]
		if !seen {
			first[name] = i
			continue
		}
		for _, j := range slices.Concat([]int{j0}, more[name]) {
			if !keep[j] {
				continue
			}
			switch copyRelation(files[j].Path, f.Path) {
			case copiesEqual, secondPrefix:
				keep[i] = false
			case firstPrefix:
				keep[j] = false
			}
			if !keep[i] {
				break
			}
		}
		if more == nil {
			more = map[string][]int{}
		}
		more[name] = append(more[name], i)
	}
	// files may be a list kept and read elsewhere: one left out is left
	// out of a copy, and files is given back when none is
	if !slices.Contains(keep, false) {
		return files
	}
	out := make([]store.File, 0, len(files)-1)
	for i, f := range files {
		if keep[i] {
			out = append(out, f)
		}
	}
	return out
}

// nameFirstSets are DistinctFiles' sets of names, kept on a shelf from
// poll to poll as pathSets are: made new for ~13k rollouts, each was ~0.4
// MB of every Sessions poll (#2278).
var nameFirstSets store.Shelf[map[string]int]

func nameFirsts() map[string]int {
	if m, ok := nameFirstSets.Take(nil); ok {
		return m
	}
	return map[string]int{}
}

func putNameFirsts(m map[string]int) {
	clear(m)
	nameFirstSets.Give(m, nil)
}

func copyRelation(first, second string) int {
	start := DiscoveryNow()
	a, errA := DiscoveryStat(first)
	b, errB := DiscoveryStat(second)
	if errA != nil || errB != nil {
		return copiesDiffer
	}
	key := copyPair{first, second}
	cacheable := settledStamp(a, start) && settledStamp(b, start)
	copyCache.Lock()
	saved, found := copyCache.Pairs[key]
	copyCache.Unlock()
	if cacheable && found && sameSnapshot(a, saved.First) && sameSnapshot(b, saved.Second) {
		return saved.Relation
	}
	relation, err := CompareCopies(first, second)
	if err != nil {
		return copiesDiffer
	}
	// A comparison spanning an append/replacement is not a stable proof.
	afterA, errA := DiscoveryStat(first)
	afterB, errB := DiscoveryStat(second)
	if errA != nil || errB != nil || !sameSnapshot(a, afterA) || !sameSnapshot(b, afterB) {
		return copiesDiffer
	}
	if cacheable {
		copyCache.Lock()
		if len(copyCache.Pairs) >= maxCopyPairs {
			for old := range copyCache.Pairs {
				delete(copyCache.Pairs, old)
				break
			}
		}
		copyCache.Pairs[key] = copyResult{a, b, relation}
		copyCache.Unlock()
	}
	return relation
}

// Stream comparisons use constant memory. When one stream ends, consume the
// other to validate its compression trailer before selecting the longer copy.
func readCopies(first, second string) (int, error) {
	a, err := store.OpenLines(first)
	if err != nil {
		return 0, err
	}
	defer a.Close()
	b, err := store.OpenLines(second)
	if err != nil {
		return 0, err
	}
	defer b.Close()
	x, y := make([]byte, 32<<10), make([]byte, 32<<10)
	for {
		nx, endA, ex := readChunk(a, x)
		ny, endB, ey := readChunk(b, y)
		if ex != nil {
			return 0, ex
		}
		if ey != nil {
			return 0, ey
		}
		if !bytes.Equal(x[:min(nx, ny)], y[:min(nx, ny)]) {
			return copiesDiffer, nil
		}
		if nx < ny {
			_, err = io.Copy(io.Discard, b)
			return firstPrefix, err
		}
		if ny < nx {
			_, err = io.Copy(io.Discard, a)
			return secondPrefix, err
		}
		if endA && endB {
			return copiesEqual, nil
		}
	}
}

// io.ReadFull turns a clean short EOF into ErrUnexpectedEOF, making it
// indistinguishable from a truncated zstd frame. Preserve that distinction.
func readChunk(r io.Reader, b []byte) (n int, end bool, err error) {
	for n < len(b) {
		read, err := r.Read(b[n:])
		n += read
		if err == io.EOF {
			return n, true, nil
		}
		if err != nil {
			return n, false, err
		}
		if read == 0 {
			return n, false, io.ErrNoProgress
		}
	}
	return n, false, nil
}

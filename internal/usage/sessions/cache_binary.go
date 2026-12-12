package sessions

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"maps"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unique"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// cacheMagic starts a kept file written in binary. The JSON one it
// replaced took json.Unmarshal 320 to 440ms of every start for a long
// history's 40MB, and json's reflection allocated ~20MB to encode it on
// each save; this form is a few times smaller and read and written without
// reflection. A file without it is the old JSON, read once and written
// back in this form; an older magpie finds this one invalid and reads its
// files again, as it would any file of another version.
const cacheMagic = "MGPSC\x01"

// encodeCache writes c in the binary form, a file's parse at a time:
// a header (the magic, version, zone and parsers), the number of files,
// and each file's name and its state, the state's length first so the
// states can be read on several goroutines.
func encodeCache(w io.Writer, c cacheFile) error {
	b := make([]byte, 0, 256<<10)
	b = append(b, cacheMagic...)
	b = binary.AppendUvarint(b, uint64(c.Version))
	b = store.AppendStr(b, c.Zone)
	b = binary.AppendUvarint(b, uint64(len(c.Parsers)))
	for _, k := range slices.Sorted(maps.Keys(c.Parsers)) {
		b = store.AppendStr(b, k)
		b = binary.AppendVarint(b, int64(c.Parsers[k]))
	}
	if c.Files == nil {
		b = append(b, 0) // no files at all, as JSON's null
		_, err := w.Write(b)
		return err
	}
	b = append(b, 1)
	b = binary.AppendUvarint(b, uint64(len(c.Files)))
	var rec []byte
	for _, k := range slices.Sorted(maps.Keys(c.Files)) {
		b = store.AppendStr(b, k)
		st := c.Files[k]
		if st == nil {
			b = append(b, 0)
		} else {
			var err error
			if rec, err = st.AppendBinary(rec[:0]); err != nil {
				return err
			}
			b = binary.AppendUvarint(b, uint64(len(rec))+1)
			b = append(b, rec...)
		}
		if len(b) >= 256<<10 {
			if _, err := w.Write(b); err != nil {
				return err
			}
			b = b[:0]
		}
	}
	_, err := w.Write(b)
	return err
}

// reader reads the binary form; a read past its end, or of a number that
// isn't one, leaves it bad and every later read empty.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) fail() { r.bad, r.b = true, nil }

func (r *reader) uvarint() uint64 {
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.fail()
		return 0
	}
	r.b = r.b[n:]
	return v
}

func (r *reader) varint() int64 {
	v, n := binary.Varint(r.b)
	if n <= 0 {
		r.fail()
		return 0
	}
	r.b = r.b[n:]
	return v
}

func (r *reader) int() int { return int(r.varint()) }

func (r *reader) take(n uint64) []byte {
	if n > uint64(len(r.b)) {
		r.fail()
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) byte() byte {
	if b := r.take(1); len(b) == 1 {
		return b[0]
	}
	return 0
}

// str is a copy of a string read: the bytes read are the mapped file's.
func (r *reader) str() string { return string(r.take(r.uvarint())) }

// name is a string many states repeat, held once (unique).
func (r *reader) name() string {
	b := r.take(r.uvarint())
	if len(b) == 0 {
		return ""
	}
	return unique.Make(string(b)).Value()
}

// count is a number of things to read, each at least a byte long: more
// than are left is a bad file, not a large allocation.
func (r *reader) count() int {
	n := r.uvarint()
	if n > uint64(len(r.b)) {
		r.fail()
		return 0
	}
	return int(n)
}

func (r *reader) tokens() store.Tokens {
	return store.Tokens{Input: r.int(), Output: r.int(), CacheRead: r.int(), CacheWrite: r.int(), CacheWrite1h: r.int()}
}

func (r *reader) time() time.Time {
	n := r.byte()
	if n == 0 {
		return time.Time{}
	}
	var t time.Time
	if t.UnmarshalBinary(r.take(uint64(n))) != nil {
		r.fail()
	}
	return t
}

// sorted is whether name comes after the last entry's: a named is kept in
// its names' order, which find's binary search needs.
func sorted[V any](n store.Named[V], name string) bool {
	return len(n) == 0 || n[len(n)-1].Name < name
}

func (r *reader) namedTokens() store.Named[store.Tokens] {
	k := r.count()
	if k == 0 {
		return nil
	}
	n := make(store.Named[store.Tokens], 0, k)
	for range k {
		name := r.name()
		if !sorted(n, name) {
			r.fail()
		}
		n = append(n, store.Entry[store.Tokens]{Name: name, V: r.tokens()})
		if r.bad {
			return nil
		}
	}
	return n
}

func (r *reader) namedInt() store.Named[int] {
	k := r.count()
	if k == 0 {
		return nil
	}
	n := make(store.Named[int], 0, k)
	for range k {
		name := r.name()
		if !sorted(n, name) {
			r.fail()
		}
		n = append(n, store.Entry[int]{Name: name, V: r.int()})
		if r.bad {
			return nil
		}
	}
	return n
}

// json reads a value appendJSON wrote into v.
func (r *reader) json(v any) {
	j := r.take(r.uvarint())
	if r.bad || json.Unmarshal(j, v) != nil {
		r.fail()
	}
}

// state reads what appendBinary wrote, and fails on anything left over.
func (r *reader) state() *store.State {
	st := &store.State{}
	flags := r.uvarint()
	st.Agent = r.name()
	if flags&store.StHead != 0 {
		copy(st.Head[:], r.take(uint64(len(st.Head))))
	}
	st.HeadSize = int32(r.varint())
	st.CdRead = flags&store.StCdRead != 0
	if flags&store.StContentHash != 0 {
		copy(st.ContentHash[:], r.take(uint64(len(st.ContentHash))))
	}
	st.Size, st.Mod, st.Off = r.varint(), r.varint(), r.varint()
	st.ID = r.str()
	st.Cwd = r.name()
	st.Title = r.name()
	st.Start, st.Last = r.time(), r.time()
	st.Models = r.namedTokens()
	if k := r.count(); k > 0 {
		st.Days = make(store.Named[*store.Day], 0, k)
		for range k {
			name := r.name()
			if !sorted(st.Days, name) {
				r.fail()
			}
			var d *store.Day
			if r.byte() == 1 {
				d = &store.Day{Models: r.namedTokens(), Active: r.varint()}
				if h := r.count(); h > 0 {
					d.Hours = make(store.Hours, h)
					for i := range d.Hours {
						d.Hours[i] = r.uvarint()
					}
				}
				d.Prompts, d.Replies = r.int(), r.int()
				d.Tools, d.Skills = r.namedInt(), r.namedInt()
				if flags&store.StPeaks != 0 {
					d.Peaks = r.namedTokens()
				}
			}
			if r.bad {
				return nil
			}
			st.Days = append(st.Days, store.Entry[*store.Day]{Name: name, V: d})
		}
	}
	st.Entry = r.name()
	st.Msg = r.str()
	st.MsgModel = r.name()
	st.MsgUse = r.tokens()
	st.MsgDay = r.name()
	st.Model = r.name()
	if flags&store.StTotal != 0 {
		t := r.tokens()
		st.Total = &t
	}
	st.Provider = r.name()
	if flags&store.StClaude != 0 {
		r.json(&st.Claude)
	}
	if flags&store.StCodexIdentity != 0 {
		r.json(&st.CodexIdentity)
	}
	if flags&store.StMore != 0 {
		r.json(&st.StateMore)
	}
	if flags >= store.StPeaks<<1 || len(r.b) > 0 {
		r.fail()
	}
	if r.bad {
		return nil
	}
	st.Share()
	return st
}

// decodeCacheBinary is decodeCache of a file in the binary form.
func decodeCacheBinary(b []byte, zone string) (map[string]*store.State, bool) {
	c, ok := readCacheBinary(b)
	if !ok || !readsVersion(c.Version) || c.Zone != zone || c.Files == nil {
		return nil, false
	}
	return keepCurrent(c.Files, c.Parsers, c.Version), true
}

// readCacheBinary is the kept file b in the binary form as it was written,
// its states read on a few goroutines; false when it doesn't read whole.
func readCacheBinary(b []byte) (cacheFile, bool) {
	var c cacheFile
	r := reader{b: b[len(cacheMagic):]}
	c.Version = int(r.uvarint())
	c.Zone = r.str()
	c.Parsers = map[string]int{}
	for range r.count() {
		k := r.str()
		c.Parsers[k] = int(r.varint())
	}
	switch r.byte() {
	case 0:
		return c, !r.bad && len(r.b) == 0
	case 1:
	default:
		return c, false
	}
	n := r.count()
	keys := make([]string, 0, n)
	recs := make([][]byte, 0, n)
	for range n {
		keys = append(keys, r.str())
		size := r.uvarint()
		if size == 0 {
			recs = append(recs, nil)
		} else {
			recs = append(recs, r.take(size-1))
		}
		if r.bad {
			return c, false
		}
	}
	if r.bad || len(r.b) > 0 {
		return c, false
	}
	parsed := make([]*store.State, len(recs))
	var bad atomic.Bool
	one := func(i int) {
		if recs[i] == nil {
			return
		}
		rr := reader{b: recs[i]}
		if parsed[i] = rr.state(); parsed[i] == nil {
			bad.Store(true)
		}
	}
	if workers := min(runtime.GOMAXPROCS(0), 8, len(recs)/1024); workers < 2 {
		for i := range recs {
			one(i)
		}
	} else {
		var next atomic.Int64
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for {
					i := int(next.Add(256)) - 256
					if i >= len(recs) || bad.Load() {
						return
					}
					for j := i; j < min(i+256, len(recs)); j++ {
						one(j)
					}
				}
			})
		}
		wg.Wait()
	}
	if bad.Load() {
		return c, false
	}
	c.Files = make(map[string]*store.State, len(keys))
	for i, k := range keys {
		c.Files[k] = parsed[i]
	}
	return c, true
}

// isBinaryCache: b is a kept file in the binary form.
func isBinaryCache(b []byte) bool { return bytes.HasPrefix(b, []byte(cacheMagic)) }

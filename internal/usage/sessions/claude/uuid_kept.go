package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

func UUIDFile(dir, path string) string {
	h := sha256.Sum256([]byte(path))
	return filepath.Join(dir, hex.EncodeToString(h[:12])+".bin")
}

const UUIDMagic = "ccu1"

// UUIDDirty is the files whose uuids changed since they were written.
// Under mu.
var UUIDDirty = map[string]bool{}

// ccUUIDWrites orders the writes of each kept file, by its path. Saved
// waits for them with or without mu, so the map has a lock of its own.
var ccUUIDWrites = struct {
	sync.Mutex
	m map[string]*keptWriter
}{m: map[string]*keptWriter{}}

func UUIDWriter(fp string) *keptWriter {
	ccUUIDWrites.Lock()
	defer ccUUIDWrites.Unlock()
	w := ccUUIDWrites.m[fp]
	if w == nil {
		w = &keptWriter{}
		ccUUIDWrites.m[fp] = w
	}
	return w
}

// UUIDWait waits for the uuid files being written.
func UUIDWait() {
	ccUUIDWrites.Lock()
	ws := make([]*keptWriter, 0, len(ccUUIDWrites.m))
	for _, w := range ccUUIDWrites.m {
		ws = append(ws, w)
	}
	ccUUIDWrites.Unlock()
	for _, w := range ws {
		w.Wait()
	}
}

var ErrUUIDFile = errors.New("not a kept uuid file")

// UUIDPruned is the folder of kept uuids last pruned: once a start.
// Under mu.
var UUIDPruned string

// UUIDPathOf is the path of the file whose uuids fp keeps, read from
// its head; ok false with "?" when fp can't be read, with "" when it is
// not a kept uuid file.
func UUIDPathOf(fp string) (string, bool) {
	f, err := os.Open(fp)
	if err != nil {
		return "?", false
	}
	defer f.Close()
	b := make([]byte, 4096+len(UUIDMagic)+binary.MaxVarintLen64)
	k, _ := io.ReadFull(f, b)
	b = b[:k]
	if !bytes.HasPrefix(b, []byte(UUIDMagic)) {
		return "", false
	}
	b = b[len(UUIDMagic):]
	l, n := binary.Uvarint(b)
	if n <= 0 {
		return "", false
	}
	if l > uint64(len(b)-n) {
		return "?", false // a path longer than the head read
	}
	return string(b[n : n+int(l)]), true
}

const ccRestIDsMagic = "ccr1"

var RestIDWrites keptWriter

func EncodeRestIDs(ids map[string][][16]byte) []byte {
	var b bytes.Buffer
	b.WriteString(ccRestIDsMagic)
	var n [binary.MaxVarintLen64]byte
	keys := make([]string, 0, len(ids))
	for k := range ids {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		b.Write(n[:binary.PutUvarint(n[:], uint64(len(k)))])
		b.WriteString(k)
		b.Write(n[:binary.PutUvarint(n[:], uint64(len(ids[k])))])
		for _, id := range ids[k] {
			b.Write(id[:])
		}
	}
	return b.Bytes()
}

func DecodeRestIDs(b []byte) map[string][][16]byte {
	if !bytes.HasPrefix(b, []byte(ccRestIDsMagic)) {
		return nil
	}
	b = b[len(ccRestIDsMagic):]
	out := map[string][][16]byte{}
	for len(b) > 0 {
		l, k := binary.Uvarint(b)
		if k <= 0 || l > uint64(len(b)-k) {
			return nil
		}
		key := string(b[k : k+int(l)])
		b = b[k+int(l):]
		c, k := binary.Uvarint(b)
		if k <= 0 || c > uint64(len(b)-k)/16 {
			return nil
		}
		b = b[k:]
		ids := make([][16]byte, c)
		for i := range ids {
			copy(ids[i][:], b[i*16:])
		}
		b = b[c*16:]
		out[key] = ids
	}
	return out
}

// The uuids read of each file of a group that starts alike (ccUUIDsOf),
// and of what a copy holds that its keeper doesn't (claude.RestOf.ids), are
// kept on disk as well. In memory only, a start had none of them, so the
// first turn after it of a session resumed into copies read every file of
// the group whole: for a long session resumed many times (Claude Code's
// older --resume wrote each a whole copy, ~100 MB a file for the reporter
// on X) that was gigabytes and many seconds on each start after a turn.
// Kept, a file that grew is read on from where it was read to, as it is
// while magpie runs, as long as what was read is still the file's start
// (store.PrefixHash).

// What a copy holds that its keeper doesn't is kept with the uuids of the
// messages it was read from (claude.RestOf.ids) in cc-rest-ids.bin, beside the
// rests (cc-rest.json), by the same key: without them, a keeper that grew
// after a start had every copy of it read whole again.

// ccUUIDDir holds one file for each file whose uuids are kept, named by a
// hash of its path, so a turn writes the uuids of the file it grew only.
func ccUUIDDir() string { return filepath.Join(filepath.Dir(store.CachePath()), "cc-uuids") }

func EncodeUUIDs(path string, m *UUIDs) []byte {
	var b bytes.Buffer
	b.WriteString(UUIDMagic)
	var n [binary.MaxVarintLen64]byte
	str := func(s string) {
		b.Write(n[:binary.PutUvarint(n[:], uint64(len(s)))])
		b.WriteString(s)
	}
	num := func(v int64) { b.Write(n[:binary.PutVarint(n[:], v)]) }
	str(path)
	num(m.Size)
	num(m.Mod)
	num(m.Off)
	b.Write(m.Hash[:])
	str(m.Forked)
	b.Write(n[:binary.PutUvarint(n[:], uint64(len(m.Set)))])
	keys := make([][16]byte, 0, len(m.Set))
	for k := range m.Set {
		keys = append(keys, k)
	}
	// in order, so the same set writes the same bytes
	slices.SortFunc(keys, func(a, c [16]byte) int { return bytes.Compare(a[:], c[:]) })
	for _, k := range keys {
		b.Write(k[:])
	}
	return b.Bytes()
}

func DecodeUUIDs(b []byte) (string, *UUIDs, error) {
	if !bytes.HasPrefix(b, []byte(UUIDMagic)) {
		return "", nil, ErrUUIDFile
	}
	b = b[len(UUIDMagic):]
	bad := false
	uv := func() uint64 {
		v, k := binary.Uvarint(b)
		if k <= 0 {
			bad = true
			return 0
		}
		b = b[k:]
		return v
	}
	num := func() int64 {
		v, k := binary.Varint(b)
		if k <= 0 {
			bad = true
			return 0
		}
		b = b[k:]
		return v
	}
	str := func() string {
		l := uv()
		if bad || l > uint64(len(b)) {
			bad = true
			return ""
		}
		s := string(b[:l])
		b = b[l:]
		return s
	}
	path := str()
	m := &UUIDs{}
	m.Size, m.Mod, m.Off = num(), num(), num()
	if bad || len(b) < len(m.Hash) {
		return "", nil, ErrUUIDFile
	}
	copy(m.Hash[:], b)
	b = b[len(m.Hash):]
	m.Forked = str()
	count := uv()
	if bad || count*16 != uint64(len(b)) {
		return "", nil, ErrUUIDFile
	}
	m.Set = make(store.UUIDSet, count)
	for i := uint64(0); i < count; i++ {
		var k [16]byte
		copy(k[:], b[i*16:])
		m.Set[k] = struct{}{}
	}
	return path, m, nil
}

// UUIDKept is f's uuids as kept on disk, when what they were read from
// is still f's start; nil otherwise, and f is read from its start. Under
// mu.
func UUIDKept(f store.File) *UUIDs {
	b, err := os.ReadFile(UUIDFile(ccUUIDDir(), f.Path))
	if err != nil {
		return nil
	}
	path, m, err := DecodeUUIDs(b)
	if err != nil || path != f.Path || f.Size < m.Size || f.Size == m.Size && f.Mod.UnixNano() != m.Mod ||
		m.Off > f.Size || m.Hash == (store.Digest{}) || store.PrefixHash(f.Path, m.Off) != m.Hash {
		return nil
	}
	return m
}

// UUIDSave writes the uuids that changed. Encoded under mu, written
// behind it.
func UUIDSave() {
	if len(UUIDDirty) == 0 {
		return
	}
	dir := ccUUIDDir()
	for p := range UUIDDirty {
		m := UUIDMemo[p]
		if m == nil || m.Hash == (store.Digest{}) {
			continue
		}
		fp := UUIDFile(dir, p)
		UUIDWriter(fp).Write(fp, EncodeUUIDs(p, m))
	}
	clear(UUIDDirty)
}

// UUIDDrop lets the kept uuids of the file at path go, as when it is
// moved to the trash. Under mu.
func UUIDDrop(path string) {
	delete(UUIDMemo, path)
	delete(UUIDDirty, path)
	fp := UUIDFile(ccUUIDDir(), path)
	UUIDWriter(fp).Wait()
	os.Remove(fp)
}

// UUIDPrune removes, once a start, the kept uuids of files that are
// gone. Of the files still there, those in no group that starts alike
// any more stay: a caller judges some of the files only (ccFamily), so
// what it left out says nothing of them.
func UUIDPrune() {
	dir := ccUUIDDir()
	if UUIDPruned == dir {
		return
	}
	UUIDPruned = dir
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".bin") {
			continue
		}
		fp := filepath.Join(dir, n)
		path, ok := UUIDPathOf(fp)
		if ok {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				continue
			}
		} else if path == "?" {
			continue // not read: unknown, not gone
		}
		UUIDWriter(fp).Wait()
		os.Remove(fp)
	}
}

func RestIDsPath() string { return filepath.Join(filepath.Dir(store.CachePath()), "cc-rest-ids.bin") }

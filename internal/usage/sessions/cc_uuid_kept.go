package sessions

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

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

// ccUUIDDir holds one file for each file whose uuids are kept, named by a
// hash of its path, so a turn writes the uuids of the file it grew only.
func ccUUIDDir() string { return filepath.Join(filepath.Dir(store.CachePath()), "cc-uuids") }

func encodeUUIDs(path string, m *ccUUIDs) []byte {
	var b bytes.Buffer
	b.WriteString(claude.UUIDMagic)
	var n [binary.MaxVarintLen64]byte
	str := func(s string) {
		b.Write(n[:binary.PutUvarint(n[:], uint64(len(s)))])
		b.WriteString(s)
	}
	num := func(v int64) { b.Write(n[:binary.PutVarint(n[:], v)]) }
	str(path)
	num(m.size)
	num(m.mod)
	num(m.off)
	b.Write(m.hash[:])
	str(m.forked)
	b.Write(n[:binary.PutUvarint(n[:], uint64(len(m.set)))])
	keys := make([][16]byte, 0, len(m.set))
	for k := range m.set {
		keys = append(keys, k)
	}
	// in order, so the same set writes the same bytes
	slices.SortFunc(keys, func(a, c [16]byte) int { return bytes.Compare(a[:], c[:]) })
	for _, k := range keys {
		b.Write(k[:])
	}
	return b.Bytes()
}

func decodeUUIDs(b []byte) (string, *ccUUIDs, error) {
	if !bytes.HasPrefix(b, []byte(claude.UUIDMagic)) {
		return "", nil, claude.ErrUUIDFile
	}
	b = b[len(claude.UUIDMagic):]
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
	m := &ccUUIDs{}
	m.size, m.mod, m.off = num(), num(), num()
	if bad || len(b) < len(m.hash) {
		return "", nil, claude.ErrUUIDFile
	}
	copy(m.hash[:], b)
	b = b[len(m.hash):]
	m.forked = str()
	count := uv()
	if bad || count*16 != uint64(len(b)) {
		return "", nil, claude.ErrUUIDFile
	}
	m.set = make(store.UUIDSet, count)
	for i := uint64(0); i < count; i++ {
		var k [16]byte
		copy(k[:], b[i*16:])
		m.set[k] = struct{}{}
	}
	return path, m, nil
}

// ccUUIDKept is f's uuids as kept on disk, when what they were read from
// is still f's start; nil otherwise, and f is read from its start. Under
// mu.
func ccUUIDKept(f store.File) *ccUUIDs {
	b, err := os.ReadFile(claude.UUIDFile(ccUUIDDir(), f.Path))
	if err != nil {
		return nil
	}
	path, m, err := decodeUUIDs(b)
	if err != nil || path != f.Path || f.Size < m.size || f.Size == m.size && f.Mod.UnixNano() != m.mod ||
		m.off > f.Size || m.hash == (store.Digest{}) || store.PrefixHash(f.Path, m.off) != m.hash {
		return nil
	}
	return m
}

// ccUUIDSave writes the uuids that changed. Encoded under mu, written
// behind it.
func ccUUIDSave() {
	if len(claude.UUIDDirty) == 0 {
		return
	}
	dir := ccUUIDDir()
	for p := range claude.UUIDDirty {
		m := ccUUIDMemo[p]
		if m == nil || m.hash == (store.Digest{}) {
			continue
		}
		fp := claude.UUIDFile(dir, p)
		claude.UUIDWriter(fp).Write(fp, encodeUUIDs(p, m))
	}
	clear(claude.UUIDDirty)
}

// ccUUIDDrop lets the kept uuids of the file at path go, as when it is
// moved to the trash. Under mu.
func ccUUIDDrop(path string) {
	delete(ccUUIDMemo, path)
	delete(claude.UUIDDirty, path)
	fp := claude.UUIDFile(ccUUIDDir(), path)
	claude.UUIDWriter(fp).Wait()
	os.Remove(fp)
}

// ccUUIDPrune removes, once a start, the kept uuids of files that are
// gone. Of the files still there, those in no group that starts alike
// any more stay: a caller judges some of the files only (ccFamily), so
// what it left out says nothing of them.
func ccUUIDPrune() {
	dir := ccUUIDDir()
	if claude.UUIDPruned == dir {
		return
	}
	claude.UUIDPruned = dir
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
		path, ok := claude.UUIDPathOf(fp)
		if ok {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				continue
			}
		} else if path == "?" {
			continue // not read: unknown, not gone
		}
		claude.UUIDWriter(fp).Wait()
		os.Remove(fp)
	}
}

// What a copy holds that its keeper doesn't is kept with the uuids of the
// messages it was read from (claude.RestOf.ids) in cc-rest-ids.bin, beside the
// rests (cc-rest.json), by the same key: without them, a keeper that grew
// after a start had every copy of it read whole again.

func ccRestIDsPath() string { return filepath.Join(filepath.Dir(store.CachePath()), "cc-rest-ids.bin") }

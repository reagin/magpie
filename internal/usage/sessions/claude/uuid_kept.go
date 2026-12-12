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
	"sync"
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

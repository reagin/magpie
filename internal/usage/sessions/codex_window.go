package sessions

import (
	"bufio"
	"encoding/binary"
	"encoding/gob"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// A Codex rollout's summary window (state.Codex) lived in memory alone, as
// its calls' (cxRun) did, so once magpie started again the first line a
// live rollout added had it read again from its first line, for the
// summary and for the calls: a 100 MB rollout took 2.2 s of the first
// Sessions list after it grew on an M5, and over ten seconds on a slower
// Windows PC (shangyuan0818 on X). Like a Claude session's (#3493), the
// window of a rollout being written is kept on disk with where the read
// that made it stopped: the summary's beside sessions.json, written with
// it, and the calls' beside the file's shard (writeCallRevisions).

// codexWindowHead says which read a kept summary window is of. It is
// written ahead of the window, so readsWhole reads it alone.
type codexWindowHead struct {
	Version     int
	Parser      int // parseVersions["codex"]
	Size, Off   int64
	ContentHash string
}

func codexWindowDir() string { return filepath.Join(filepath.Dir(store.CachePath()), "codex-windows") }

func codexWindowPath(path string) string {
	return filepath.Join(codexWindowDir(), hashHead(path)+".gob")
}

type codexWindowReader struct {
	br  *bufio.Reader
	dec *gob.Decoder // non-nil for legacy gob files
}

func (r *codexWindowReader) decodeBody(w *store.CodexUsageState) bool {
	if r.dec != nil {
		return r.dec.Decode(w) == nil
	}
	body, err := io.ReadAll(r.br)
	if err != nil {
		return false
	}
	s, ok := decodeCodexUsageStateBin(body)
	if !ok {
		return false
	}
	*w = s
	return true
}

// codexWindowHeadOf is the head of the window kept for path, and the
// reader its window is read on from.
func codexWindowHeadOf(path string) (codexWindowHead, *codexWindowReader, func(), bool) {
	var h codexWindowHead
	in, err := os.Open(codexWindowPath(path))
	if err != nil {
		return h, nil, nil, false
	}
	br := bufio.NewReader(in)
	peek, err := br.Peek(4)
	if err == nil && hasBinMagic(peek, binMagicCodexWindow) {
		var hdr [8]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			in.Close()
			return h, nil, nil, false
		}
		headLen := binary.LittleEndian.Uint32(hdr[4:])
		if headLen > 1<<20 {
			in.Close()
			return h, nil, nil, false
		}
		var stack [256]byte
		var hb []byte
		if int(headLen) <= len(stack) {
			hb = stack[:headLen]
		} else {
			hb = make([]byte, headLen)
		}
		if _, err := io.ReadFull(br, hb); err != nil {
			in.Close()
			return h, nil, nil, false
		}
		h, ok := decodeCodexWindowHeadBin(hb)
		if !ok {
			in.Close()
			return h, nil, nil, false
		}
		return h, &codexWindowReader{br: br}, func() { in.Close() }, true
	}
	dec := gob.NewDecoder(br)
	if dec.Decode(&h) != nil {
		in.Close()
		return h, nil, nil, false
	}
	return h, &codexWindowReader{dec: dec}, func() { in.Close() }, true
}

func (h codexWindowHead) of(s *store.State) bool {
	return s != nil && h.Version == codex.WindowVersion && h.Parser == parseVersions["codex"] && s.ContentHash != (store.Digest{}) && h.Size == s.Size && h.Off == s.Off && store.ParseDigest(h.ContentHash) == s.ContentHash
}

// codexWindowKept says whether a window of old's read is kept for f.
func codexWindowKept(f store.File, old *store.State) bool {
	h, _, done, ok := codexWindowHeadOf(f.Path)
	if ok {
		done()
	}
	return ok && h.of(old)
}

// codexWindowed is old with the window kept for its read, when old is a
// rollout's summary without one; old as it is otherwise. A window kept
// for another read, or none, leaves old as it is, read again whole.
func codexWindowed(f store.File, old *store.State) *store.State {
	if f.Agent != "codex" || old == nil || old.Codex != nil {
		return old
	}
	h, rd, done, ok := codexWindowHeadOf(f.Path)
	if !ok {
		return old
	}
	defer done()
	var w store.CodexUsageState
	if !h.of(old) || !rd.decodeBody(&w) {
		return old
	}
	c := *old
	c.Codex = &w
	return &c
}

// writeCodexWindows keeps the windows of files' rollouts on disk, and
// takes away those of rollouts that have none now. The windows in the
// cache are already only those trimSummaryRevisions keeps.
func writeCodexWindows(files map[string]*store.State) {
	codex.WindowsWritten.Lock()
	defer codex.WindowsWritten.Unlock()
	dir := codexWindowDir()
	keep := map[string]bool{}
	written := map[string]*store.State{}
	for path, s := range files {
		if s == nil || s.Agent != "codex" || s.Codex == nil || s.ContentHash == (store.Digest{}) {
			continue
		}
		name := filepath.Base(codexWindowPath(path))
		if codex.WindowsWritten.Files[path] == s {
			keep[name], written[path] = true, s
			continue
		}
		bp := getBinBuf()
		encoded, ok := appendCodexWindowBin(*bp, codexWindowHead{Version: codex.WindowVersion, Parser: parseVersions["codex"], Size: s.Size, Off: s.Off, ContentHash: s.ContentHash.String()}, s.Codex)
		if !ok {
			putBinBuf(bp)
			continue
		}
		*bp = encoded
		if os.MkdirAll(dir, 0o700) != nil {
			putBinBuf(bp)
			return
		}
		out, err := os.CreateTemp(dir, "window-*.tmp")
		if err != nil {
			putBinBuf(bp)
			return
		}
		_, err = out.Write(encoded)
		putBinBuf(bp)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(out.Name(), codexWindowPath(path))
		}
		if err != nil {
			os.Remove(out.Name())
			continue
		}
		keep[name], written[path] = true, s
	}
	codex.WindowsWritten.Files = written
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !keep[e.Name()] && (strings.HasSuffix(e.Name(), ".gob") || strings.HasSuffix(e.Name(), ".tmp")) {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

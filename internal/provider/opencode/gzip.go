package opencode

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
)

// GzipOff leaves bodies to OpenCode's gateway plain, for tests
// alone: the fakes of most of the gateway's and provider's tests read the
// body as it comes, so those packages' TestMain sets it
// (OpenCodeGzipForTests(false)), and the tests of the compression clear
// it again.
var GzipOff atomic.Bool

// OpenCodeGzipForTests sets whether bodies to OpenCode's gateway go
// gzipped, for a test, and returns what puts it back.
func OpenCodeGzipForTests(on bool) (restore func()) {
	was := GzipOff.Swap(!on)
	return func() { GzipOff.Store(was) }
}

// GzipFast is the size past which OpenCode gzips at level 1
// (fastGzipThreshold, measured in the body's characters).
const GzipFast = 2 << 20

// Gzip is body gzipped as the zlib in OpenCode's Bun writes it:
// no name or time, the OS byte zlib gives the system it runs on (19 on
// macOS, 10 on Windows, 3 elsewhere: Bun 1.4.2's gzipSync on macOS writes
// 1f8b0800000000000013), and zlib's default level, or 1 past
// GzipFast.
func Gzip(body []byte) ([]byte, error) {
	level := gzip.DefaultCompression
	if len(body) > GzipFast {
		level = gzip.BestSpeed
	}
	var b bytes.Buffer
	b.Grow(len(body)/4 + 64)
	w, err := gzip.NewWriterLevel(&b, level)
	if err != nil {
		return nil, err
	}
	switch runtime.GOOS {
	case "darwin", "ios":
		w.OS = 19
	case "windows":
		w.OS = 10
	default:
		w.OS = 3
	}
	if _, err := w.Write(body); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// OpenCodePlain is a body req sends, read back plain: gunzipped when req
// says it went gzipped (OpenCodeCompressed), else as it is.
func OpenCodePlain(h http.Header, sent []byte) []byte {
	if !strings.EqualFold(h.Get("Content-Encoding"), "gzip") {
		return sent
	}
	r, err := gzip.NewReader(bytes.NewReader(sent))
	if err != nil {
		return sent
	}
	defer r.Close()
	var b bytes.Buffer
	if _, err := b.ReadFrom(r); err != nil {
		return sent
	}
	return b.Bytes()
}

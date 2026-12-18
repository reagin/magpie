package mcp

import (
	"context"
	"io"
	"sync"
	"time"
)

// stdioWriteMax is how long a write to a command's input may wait when
// the request it is for has no end of its own: a command that stopped
// reading its input fills the pipe, and the write waited on it forever.
var stdioWriteMax = 30 * time.Second

// deadlinedWriter writes to a command's input, each write ended by its
// context (a pipe of os.Pipe, which exec's StdinPipe is, takes a
// deadline).
type deadlinedWriter struct {
	w io.Writer
	d interface{ SetWriteDeadline(time.Time) error }
	// gen tells a write's own end from a later write's: an end that fires
	// after its write is done sets no deadline on the next
	mu  sync.Mutex
	gen int
}

func deadlined(w io.Writer) *deadlinedWriter {
	dw := &deadlinedWriter{w: w}
	dw.d, _ = w.(interface{ SetWriteDeadline(time.Time) error })
	return dw
}

// write writes b, at most until ctx ends or, with no end, stdioWriteMax.
// Only one write at a time: the caller holds its own lock.
func (dw *deadlinedWriter) write(ctx context.Context, b []byte) (int, error) {
	if dw.d == nil {
		return dw.w.Write(b)
	}
	dl, ok := ctx.Deadline()
	if !ok {
		dl = time.Now().Add(stdioWriteMax)
	}
	dw.mu.Lock()
	dw.gen++
	mine := dw.gen
	dw.d.SetWriteDeadline(dl)
	dw.mu.Unlock()
	stop := context.AfterFunc(ctx, func() {
		dw.mu.Lock()
		defer dw.mu.Unlock()
		if dw.gen == mine {
			dw.d.SetWriteDeadline(time.Unix(1, 0))
		}
	})
	n, err := dw.w.Write(b)
	stop()
	dw.mu.Lock()
	dw.gen++
	dw.mu.Unlock()
	return n, err
}

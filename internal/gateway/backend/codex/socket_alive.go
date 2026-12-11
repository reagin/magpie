package codex

import (
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

var (
	// SocketQuiet is how long a socket waiting on the backend hears
	// nothing before it is pinged.
	SocketQuiet = 30 * time.Second
	// SocketPong is how long a ping's pong is waited for, beyond
	// the time what was sent ahead of it takes (SocketSlowest).
	SocketPong = 20 * time.Second
	// SocketStall is how long a write may move no bytes.
	SocketStall = 2 * time.Minute
	// SocketTick is how often a socket is looked at.
	SocketTick = 5 * time.Second
)

// AliveBounds are the bounds above as a socket read them when it
// opened.
type AliveBounds struct{ Quiet, Pong, Stall, Tick time.Duration }

// SocketSlowest is the uplink, in bytes a second, the pong's wait
// allows for what was sent ahead of the ping, which the pong comes after.
const SocketSlowest = 8 << 10

// codexWireChunk is the most written to the connection at once, so a
// write that moves is told from one that doesn't.
const codexWireChunk = 16 << 10

// Frame is a read of the socket: a message or the error that ended it.
type Frame struct {
	Typ  websocket.MessageType
	Data []byte
	Err  error
}

// Wire is the connection under a socket, counting what is written
// to it and when a write last moved.
type Wire struct {
	rwc     io.ReadWriteCloser
	Written atomic.Int64
	// since is when the write under way last moved, 0 for none under way
	since atomic.Int64
}

func (w *Wire) Read(p []byte) (int, error) { return w.rwc.Read(p) }

func (w *Wire) Close() error { return w.rwc.Close() }

func (w *Wire) Write(p []byte) (n int, err error) {
	defer w.since.Store(0)
	for len(p) > 0 {
		c := p[:min(len(p), codexWireChunk)]
		w.since.Store(time.Now().UnixNano())
		m, err := w.rwc.Write(c)
		n += m
		w.Written.Add(int64(m))
		if err != nil {
			return n, err
		}
		p = p[m:]
	}
	return n, nil
}

// Stalled says a write has moved nothing for d.
func (w *Wire) Stalled(d time.Duration) bool {
	s := w.since.Load()
	return s != 0 && time.Since(time.Unix(0, s)) >= d
}

// WireTrip hands the socket's handshake on to next and the
// connection it upgrades to, as wire, to the socket.
type WireTrip struct {
	Next http.RoundTripper
	Wire *Wire
}

func (t WireTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.Next.RoundTrip(req)
	if err == nil && res.StatusCode == http.StatusSwitchingProtocols {
		if rwc, ok := res.Body.(io.ReadWriteCloser); ok {
			t.Wire.rwc = rwc
			res.Body = t.Wire
		}
	}
	return res, err
}

// ErrCodexSocketDead says the socket's watch found it dead.
var ErrCodexSocketDead = errors.New("codex websocket: the connection went silent")

package gateway

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
)

// A socket to the backend may die without a close: a proxy's TUN or a
// NAT drops the flow, and the connection under the socket, often to a
// proxy on this computer, stays open. Nothing then says so: a write goes
// into the local buffers, or waits once they are full, and a read waits
// for ever (M4n5ter on X: codex/* through magpie often hangs; #7448 waited
// 10 minutes in a kept socket's Write). TCP's keepalive is answered by the
// local proxy, so only the socket's own ping goes the whole way.
//
// So each socket has a reader for its whole life (pump), which a turn
// reads its frames from, and a watch: once nothing came for codex.SocketQuiet
// while the reader waits, the socket is pinged, and one whose pong doesn't
// come in codex.SocketPong (and the time what was sent since anything came
// takes at codex.SocketSlowest) is dead. A live backend answers a ping while
// its model thinks, so a turn that thinks for minutes before its first
// frame (#6163 saw 66 to 155 s) is waited for as before. A write that moves
// no bytes for codex.SocketStall is dead too: a slow upload still moves.
//
// A dead socket is closed. Kept, it is let go; one a turn has just taken
// is pinged once the turn is written, and a dead one sends the turn whole
// on a new socket (codex.ErrCodexSocketAgain), as any kept socket that fails
// before the reply is handed on; a new socket's turn goes over HTTP; and a
// reply under way ends cut, as a dropped connection's does. A socket the
// backend closes while kept is let go then, not at codex.KeepIdle.

// start runs k's reader and its watch until ctx, the socket's, ends.
func (k *codexKept) start(ctx context.Context) {
	k.bounds = codex.AliveBounds{Quiet: codex.SocketQuiet, Pong: codex.SocketPong, Stall: codex.SocketStall, Tick: codex.SocketTick}
	k.frames = make(chan codex.Frame)
	k.probe = make(chan struct{}, 1)
	k.done = ctx.Done()
	k.hear()
	go k.pump(ctx)
	go k.watch(ctx)
}

// hear notes that the backend was heard from.
func (k *codexKept) hear() {
	if k.wire != nil {
		k.heardAt.Store(k.wire.Written.Load())
	}
	k.heard.Store(time.Now().UnixNano())
}

// pump reads k's socket for its whole life, handing each read to the turn
// reading it; one that ends the socket while it is kept lets it go.
func (k *codexKept) pump(ctx context.Context) {
	for {
		k.reading.Store(true)
		typ, data, err := k.c.Read(ctx)
		k.reading.Store(false)
		k.reads.Add(1)
		if err == nil {
			k.hear()
		} else {
			codexKeepDrop(k)
		}
		select {
		case k.frames <- codex.Frame{Typ: typ, Data: data, Err: err}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

// next is k's next read, for a turn whose context is ctx.
func (k *codexKept) next(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case f := <-k.frames:
		if f.Err != nil && k.dead.Load() != nil {
			return 0, nil, k.deadErr()
		}
		return f.Typ, f.Data, f.Err
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-k.done:
		if k.dead.Load() != nil {
			return 0, nil, k.deadErr()
		}
		return 0, nil, fmt.Errorf("failed to read: %w", io.ErrClosedPipe)
	}
}

func (k *codexKept) deadErr() error {
	return fmt.Errorf("%w (%s)", codex.ErrCodexSocketDead, *k.dead.Load())
}

// probed has k's watch ping it now, as a turn sent on it once kept.
func (k *codexKept) probed() {
	select {
	case k.probe <- struct{}{}:
	default:
	}
}

func (k *codexKept) watch(ctx context.Context) {
	t := time.NewTicker(k.bounds.Tick)
	defer t.Stop()
	for {
		probe := false
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-k.probe:
			probe = true
		}
		if why := k.check(ctx, probe); why != "" {
			k.die(why)
			return
		}
	}
}

// check is why k is dead, "" while it isn't known to be.
func (k *codexKept) check(ctx context.Context, probe bool) string {
	if k.wire.Stalled(k.bounds.Stall) {
		return fmt.Sprintf("a write moved nothing for %s", k.bounds.Stall)
	}
	if k.writing.Load() || !k.reading.Load() {
		// a ping waits behind a turn's message; with no read under way,
		// as while the client takes its time, no pong would be read
		return ""
	}
	if !probe && time.Since(time.Unix(0, k.heard.Load())) < k.bounds.Quiet {
		return ""
	}
	reads, heard := k.reads.Load(), k.heard.Load()
	ahead := max(k.wire.Written.Load()-k.heardAt.Load(), 0)
	wait := k.bounds.Pong + time.Duration(ahead)*time.Second/codex.SocketSlowest
	pctx, cancel := context.WithTimeout(ctx, wait)
	err := k.c.Ping(pctx)
	cancel()
	if err == nil || ctx.Err() != nil {
		return ""
	}
	if k.heard.Load() != heard || k.reads.Load() != reads || !k.reading.Load() {
		// heard from, or the read the pong would come in ended
		return ""
	}
	if pctx.Err() == nil {
		// closed under the ping: the reader says why
		return ""
	}
	return fmt.Sprintf("no pong in %s", wait.Round(time.Millisecond))
}

// die closes k, found dead for why, and lets it go if it is kept.
func (k *codexKept) die(why string) {
	if !k.dead.CompareAndSwap(nil, &why) {
		return
	}
	codexKeepDrop(k)
	k.close()
}

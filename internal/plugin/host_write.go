package plugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
)

// ctrl is a call's pending control work: credit coalesces, an abort is once.
type ctrl struct {
	c      *call
	abort  bool
	credit int
}

// writeReq is one message for the writer: its result goes to done, when the
// sender needs it (a control abort, whose slot comes back once it is written).
type writeReq struct {
	b    []byte
	done chan error
}

// enqueue hands one message to the writer goroutine. It waits only for room in
// the bounded queue, honoring ctx and the host's own end, so a caller is never
// parked in a blocked write and a host that is gone makes it return. Messages
// keep their order, so an abort is written after the fetch it belongs to.
func (h *host) enqueue(ctx context.Context, v any) error {
	return h.enqueueDone(ctx, v, nil)
}

// enqueueDone is enqueue, asking the writer to report the write's result on
// done (nil for a write that succeeded).
func (h *host) enqueueDone(ctx context.Context, v any, done chan error) error {
	return h.enqueueCall(ctx, v, done, nil)
}

// enqueueCall commits acceptance with the lifecycle while holding h.mu.
// Waiting for writer room owns no lifecycle lock, so cancellation can
// release an unsent call and the next attempt cannot enqueue it.
func (h *host) enqueueCall(ctx context.Context, v any, done chan error, c *call) error {
	return h.enqueueOwned(ctx, v, done, c, callSending)
}

func (h *host) enqueueOwned(ctx context.Context, v any, done chan error, c *call, state callState) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return h.enqueueLine(ctx, append(b, '\n'), done, c, state)
}

// fetchLine is Fetch's call id for r, as the line the host reads, byte
// for byte what json.Marshal wrote of it: its body in base64, written
// once into a line made for it. json.Marshal grew its buffer to the
// encoded body twice over and copied it out twice more, so a 1 MB request
// was some 5 MB more before it reached the plugin (#3472).
func fetchLine(id int64, r FetchRequest) ([]byte, error) {
	head, err := json.Marshal(map[string]any{"id": id, "method": "fetch", "params": r})
	if err != nil {
		return nil, err
	}
	// head ends in params' "}" and the call's: body and window go before
	// them, in the order the params struct gave them
	tail := `,"window":` + strconv.Itoa(streamWindow) + "}}\n"
	n := len(head) - 2 + len(tail)
	if len(r.Body) > 0 {
		n += len(`,"body":""`) + base64.StdEncoding.EncodedLen(len(r.Body))
	}
	b := make([]byte, 0, n)
	b = append(b, head[:len(head)-2]...)
	if len(r.Body) > 0 {
		b = append(b, `,"body":"`...)
		b = base64.StdEncoding.AppendEncode(b, r.Body)
		b = append(b, '"')
	}
	return append(b, tail...), nil
}

// callLine is the line of call id: params marshalled with it, or, when
// they were built as a line's already (paramsBuf), the call's head
// written into the room left before them, the body not copied again.
func callLine(id int64, method string, params any) ([]byte, error) {
	p, ok := params.(lineParams)
	if !ok {
		b, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
		return append(b, '\n'), err
	}
	m, err := json.Marshal(method)
	if err != nil {
		return nil, err
	}
	var at [lineHead]byte
	head := strconv.AppendInt(append(at[:0], `{"id":`...), id, 10)
	head = append(append(head, `,"method":`...), m...)
	head = append(head, `,"params":`...)
	if len(head) > lineHead {
		return slices.Concat(head, p.b[lineHead:], []byte("}\n")), nil
	}
	start := lineHead - len(head)
	copy(p.b[start:], head)
	return append(p.b, "}\n"...)[start:], nil
}

// lineHead is the room a paramsBuf leaves before its params for a call's
// head: {"id":…,"method":"gatewayRequest","params": fits in it.
const lineHead = 64

// lineParams is a call's params object as JSON, compacted, after
// lineHead bytes of room for the head of the line it goes in.
type lineParams struct{ b []byte }

// paramsBuf builds a call's params with raw JSON values written straight
// into the line they go in, compacted: json.Marshal took a RawMessage
// through a buffer grown to it twice over, copied it out, and once more
// for the line's newline, so a hook's request and reply were some five
// times their size on every request a gateway hook saw.
type paramsBuf struct{ b []byte }

// newParams is a paramsBuf with room for size bytes of raw values.
func newParams(size int) *paramsBuf {
	b := make([]byte, lineHead+1, lineHead+size+512)
	b[lineHead] = '{'
	return &paramsBuf{b: b}
}

// raw puts key's value v in, compacted, as json.Marshal puts a
// RawMessage (a nil one is null). It says false, and puts nothing in,
// when v isn't JSON.
func (p *paramsBuf) raw(key string, v []byte) bool {
	if v == nil {
		v = []byte("null")
	}
	mark := len(p.b)
	p.b = append(append(append(p.b, '"'), key...), `":`...)
	buf := bytes.NewBuffer(p.b)
	if json.Compact(buf, v) != nil {
		p.b = p.b[:mark]
		return false
	}
	p.b = append(escapeSeps(buf.Bytes(), mark), ',')
	return true
}

// escapeSeps writes each U+2028 and U+2029 in b[from:] as \u2028 and
// \u2029, as json.Marshal does, so no reader of the host's lines takes
// either for the end of one. It moves the bytes after each one along in
// place, from the end, and copies nothing when there are none.
func escapeSeps(b []byte, from int) []byte {
	n := bytes.Count(b[from:], lineSep) + bytes.Count(b[from:], paraSep)
	if n == 0 {
		return b
	}
	r := len(b)
	b = slices.Grow(b, 3*n)[:r+3*n]
	w := len(b)
	for n > 0 {
		i := from + bytes.LastIndex(b[from:r], lineSep[:2])
		if b[i+2] != lineSep[2] && b[i+2] != paraSep[2] {
			// another character with these two bytes: keep looking before it
			k := r - i
			copy(b[w-k:w], b[i:r])
			w, r = w-k, i
			continue
		}
		last := b[i+2]
		k := r - (i + 3)
		copy(b[w-k:w], b[i+3:r])
		w -= k + 6
		copy(b[w:], `\u2028`)
		if last == paraSep[2] {
			b[w+5] = '9'
		}
		r = i
		n--
	}
	return b
}

var lineSep, paraSep = []byte("\u2028"), []byte("\u2029")

// with is the params: what raw put in, then small's members.
func (p *paramsBuf) with(small map[string]any) (lineParams, error) {
	rest, err := json.Marshal(small)
	if err != nil {
		return lineParams{}, err
	}
	if len(rest) == 2 { // {}
		if p.b[len(p.b)-1] == ',' {
			p.b = p.b[:len(p.b)-1]
		}
		return lineParams{append(p.b, '}')}, nil
	}
	return lineParams{append(p.b, rest[1:]...)}, nil
}

// enqueueLine is enqueueOwned for a call already a line.
func (h *host) enqueueLine(ctx context.Context, line []byte, done chan error, c *call, state callState) error {
	req := writeReq{b: line, done: done}
	for {
		h.mu.Lock()
		if !h.alive() {
			h.mu.Unlock()
			return errHostGone
		}
		if err := ctx.Err(); err != nil {
			h.mu.Unlock()
			return err
		}
		if c != nil && c.state != state {
			h.mu.Unlock()
			if err := c.givenUp(); err != nil {
				return err
			}
			return errHostGone
		}
		select {
		case h.out <- req:
			if c != nil && state == callSending {
				c.transitionLocked(callAccepted, nil, nil)
			}
			h.mu.Unlock()
			return nil
		default:
		}
		if h.outSpace == nil {
			h.outSpace = make(chan struct{})
		}
		space := h.outSpace
		h.mu.Unlock()
		select {
		case <-space:
		case <-ctx.Done():
			return ctx.Err()
		case <-h.dead:
			return errHostGone
		}
	}
}

func (h *host) tookWrite() {
	h.mu.Lock()
	if h.outSpace != nil {
		close(h.outSpace)
		h.outSpace = nil
	}
	h.mu.Unlock()
}

// writerLoop is the one goroutine that writes the child's stdin, until the
// host is gone or a write fails. A failed write fails the host, so nobody
// waiting on a write result is left waiting for a host that is already gone.
func (h *host) writerLoop() {
	for {
		select {
		case <-h.dead:
			return
		case req := <-h.out:
			h.tookWrite()
			if !h.alive() {
				if req.done != nil {
					req.done <- errHostGone
				}
				return
			}
			_, err := h.in.Write(req.b)
			if err != nil {
				// End the host before the writer's caller hears of it, so a
				// caller freed by the failure finds the host already dead.
				h.fail(fmt.Errorf("writing to the plugin host: %w", err))
			}
			if req.done != nil {
				req.done <- err
			}
			if err != nil {
				return
			}
		}
	}
}

// credit queues the bytes the reader gave back for a call. The control loop
// coalesces them with any already waiting, so a fast reader's many small
// credits become one write.
func (h *host) credit(c *call, n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ctrlMu.Lock()
	if !h.alive() || c.state != callActive {
		h.ctrlMu.Unlock()
		return
	}
	ct := h.ctrl[c.id]
	if ct == nil {
		ct = &ctrl{c: c}
		h.ctrl[c.id] = ct
	}
	ct.credit += n
	h.ctrlMu.Unlock()
	h.wakeCtrl()
}

// abort queues a fetch to stop. It is not dropped: the call keeps its slot
// until the abort is written (or the host dies), so a child that stopped
// reading its stdin cannot grow the backlog past the call limit.
func (h *host) abort(c *call) {
	c.settle(context.Canceled)
}

func (h *host) wakeCtrl() {
	select {
	case h.ctrlWake <- struct{}{}:
	default:
	}
}

// ctrlLoop is the one goroutine that writes control work to the child, until
// the host is gone.
func (h *host) ctrlLoop() {
	for {
		select {
		case <-h.dead:
			h.dropCtrl()
			return
		case <-h.ctrlWake:
		}
		h.pumpCtrl()
	}
}

// pumpCtrl writes the control work waiting, an abort before a credit, until
// none is left. A call settling with an abort owed keeps its slot until that
// abort's write is known (written, or failed with the host), so a child that
// stopped reading its stdin cannot grow the backlog past the call limit.
func (h *host) pumpCtrl() {
	for {
		h.ctrlMu.Lock()
		var ct *ctrl
		for id, v := range h.ctrl {
			ct = v
			delete(h.ctrl, id)
			break
		}
		h.ctrlMu.Unlock()
		if ct == nil {
			return
		}
		if ct.abort {
			done := make(chan error, 1)
			if err := h.enqueueOwned(h.ctx, map[string]any{"method": "abort", "params": map[string]any{"id": ct.c.id}}, done, ct.c, callAborting); err == nil {
				select {
				case <-done:
				case <-h.dead:
				}
			}
			ct.c.transition(callAbortWritten, nil, nil)
		}
		if ct.credit > 0 {
			_ = h.enqueueOwned(h.ctx, map[string]any{"method": "credit", "params": map[string]any{"id": ct.c.id, "n": ct.credit}}, nil, ct.c, callActive)
		}
	}
}

// dropCtrl drops work after lifecycle transitions have released failed calls.
func (h *host) dropCtrl() {
	h.ctrlMu.Lock()
	defer h.ctrlMu.Unlock()
	for id := range h.ctrl {
		delete(h.ctrl, id)
	}
}

package plugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/netproxy"
)

// FetchRequest is a request a provider's plugin makes.
type FetchRequest struct {
	Provider string            `json:"provider"`
	Account  string            `json:"account,omitempty"` // the provider's first when ""
	Model    string            `json:"model"`
	NPM      string            `json:"npm"`
	URL      string            `json:"url"`
	Method   string            `json:"method"`
	Headers  map[string]string `json:"headers"`
	Body     []byte            `json:"-"`
	Session  string            `json:"session,omitempty"`
	// Proxy is the provider's or the account's own proxy (netproxy.With):
	// "direct", or its URL; "" follows magpie's. Fetch takes it from ctx
	// when it isn't set.
	Proxy string `json:"proxy,omitempty"`
}

// Fetch sends r through the provider's plugin — its loader's fetch, or
// Bun's own when it gives none — and streams back the reply.
func Fetch(ctx context.Context, r FetchRequest) (*http.Response, error) {
	if err := netproxy.Held(ctx); err != nil {
		return nil, err
	}
	if r.Proxy == "" {
		r.Proxy = proxyOf(ctx)
	}
	var (
		h  *host
		id int64
		c  *call
	)
	err := onHost(func() (*host, error) { return get(ctx) }, func(got *host) (err error) {
		h = got
		id, c, err = h.beginStream(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	noteFetch()
	line, err := fetchLine(id, r)
	if err != nil {
		c.settle(err)
		return nil, err
	}
	c.watchCtx(ctx)
	err = h.enqueueLine(ctx, line, nil, c, callSending)
	if err != nil {
		c.settle(err)
		return nil, err
	}
	head, answer, err := c.headRead(ctx)
	if err != nil {
		// Settling either releases a completed answer or stops an active fetch.
		c.settle(err)
		return nil, err
	}
	b := &body{h: h, id: id, c: c, ctx: ctx, answer: answer, closed: make(chan struct{})}
	res := &http.Response{
		StatusCode: head.Status,
		Status:     fmt.Sprintf("%d %s", head.Status, http.StatusText(head.Status)),
		Header:     http.Header{},
		Body:       b,
		Proto:      "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
	}
	for k, v := range head.Headers {
		res.Header.Set(k, v)
	}
	// the body is decoded already: fetch takes the Content-Encoding off
	res.Header.Del("Content-Encoding")
	res.Header.Del("Content-Length")
	return res, nil
}

// errBodyClosed is what a read after the body was closed gets.
var errBodyClosed = errors.New("the reply's body was closed")

// bodyIdleWait is how long a reply's body may say nothing — no byte between
// the last and the next — before its read gives the fetch up: a network that
// died mid-stream can leave a local proxy's socket open but soundless, and a
// read waiting on the plugin's next chunk then never ends (a stalled read
// ends only on a chunk, an answer, a close, a cancelled ctx or the host's
// death). The wait is between bytes, not the reply's whole length: every
// chunk resets it, so a stream a slow model feeds goes on however long it
// talks. Thirty minutes, the silence the gateway keeps a translated
// reply's client alive through (translatedQuietLongest): a reply that
// comes in one burst at its end (a model at its highest effort, a relay
// that buffers) is silent for its whole generation, past 10 minutes, and
// is not cut; a dead connection's read ends at the same bound.
var bodyIdleWait = 30 * time.Minute

// ReplyWaitForTest sets bodyIdleWait, the head's and the body's wait, to d
// until restore.
func ReplyWaitForTest(d time.Duration) (restore func()) {
	old := bodyIdleWait
	bodyIdleWait = d
	return func() { bodyIdleWait = old }
}

// headRead waits for the call's reply head, giving back the answer it read on
// the way: the body has to end with that answer too, error and all.
//
// The head is waited on for bodyIdleWait at most, as the body's silence
// is: a plugin may answer only once its vendor has sent the reply's first
// words (the Devin plugin does), so a request its vendor took and never
// answered left the head unsent, and the gateway kept the agent alive
// with keepalives and nothing else, for as long as the agent waited
// (wu_chong4136 on X: 10 to 20 minutes, until the effort or the
// conversation changed). Given up, the fetch fails with an error that
// names the wait, which the next account or the agent's retry takes up.
func (c *call) headRead(ctx context.Context) (head message, answer *message, err error) {
	idle := time.NewTimer(bodyIdleWait)
	defer idle.Stop()
	for {
		if m, ok := c.pop(); ok {
			return m, nil, nil
		}
		if err := c.givenUp(); err != nil {
			return message{}, nil, err
		}
		if m := c.result(); m != nil {
			// The head may have arrived with this answer after the empty
			// queue check above. Drain it before interpreting the answer,
			// just as when done wakes the reader below.
			if hm, ok := c.pop(); ok {
				return hm, m, nil
			}
			if m.Error != nil {
				return message{}, m, errors.New(m.Error.Message)
			}
			return message{}, m, errors.New("the plugin answered no response")
		}
		select {
		case <-c.wake:
		case m := <-c.done:
			// the answer came with the head: keep it for the body
			if hm, ok := c.pop(); ok {
				return hm, &m, nil
			}
			if m.Error != nil {
				return message{}, &m, errors.New(m.Error.Message)
			}
			return message{}, &m, errors.New("the plugin answered no response")
		case <-ctx.Done():
			return message{}, nil, ctx.Err()
		case <-c.h.dead:
			// the host is gone: no head is coming, so the fetch gives up
			// rather than waiting on a context that may never end
			continue
		case <-idle.C:
			return message{}, nil, fmt.Errorf("the plugin sent no reply in %s; that fetch was given up on", bodyIdleWait)
		}
	}
}

// body is a fetch's reply body. Its reader takes the chunks the call queued,
// in the order they came; whoever reads it does the waiting, so nothing of
// magpie's is parked while a consumer that stopped reading holds one. A
// cancelled ctx is noticed in Read and Close; a consumer that neither reads
// nor closes is not waited on, and the stall watchdog gives it up when its
// backlog passes the watermark.
type body struct {
	h      *host
	id     int64
	c      *call
	ctx    context.Context
	buf    []byte        // the chunk in hand, not yet read
	frame  int           // the frame in hand's overhead, credited when it is done
	answer *message      // the call's answer, once it came
	closed chan struct{} // closed when the body is closed or given up on
	once   sync.Once
}

func (b *body) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil // a read that asks for nothing reads nothing
	}
	// the idle watchdog: what waits here with no bytes in hand is ended
	// bodyIdleWait after the last one came, so a plugin gone silent mid-reply
	// (its socket half-alive on a dead network, #4934) ends the read instead
	// of holding it for ever. The wait runs only while this Read is the one
	// waiting, and every pass through the loop waits on a fresh window.
	idle := time.NewTimer(bodyIdleWait)
	defer idle.Stop()
	for {
		// the end comes first, every time round: a closed body reads
		// nothing more, and a cancel is not left behind what is queued
		select {
		case <-b.closed:
			return 0, errBodyClosed
		default:
		}
		if err := b.ctx.Err(); err != nil {
			b.giveUp()
			return 0, err
		}
		if len(b.buf) > 0 {
			n := copy(p, b.buf)
			b.buf = b.buf[n:]
			// the bytes are the reader's now: give the child that much
			// credit back, so a slow reader pauses its upstream and a fast
			// one keeps it flowing
			b.c.credit(n)
			return n, nil
		}
		if m, ok := b.c.pop(); ok {
			if b.frame > 0 {
				// the frame that was in hand is done: its overhead comes back
				// with the bytes already credited for it
				b.c.credit(b.frame)
			}
			b.buf = m.raw
			b.frame = frameOverhead
			continue
		}
		if err := b.c.givenUp(); err != nil {
			b.giveUp()
			return 0, err
		}
		if b.answer != nil {
			// the answer ends the reply: its error, or the end of it
			b.c.release()
			if b.answer.Error != nil {
				return 0, errors.New(b.answer.Error.Message)
			}
			return 0, io.EOF
		}
		if m := b.c.result(); m != nil {
			b.answer = m
			continue
		}
		select {
		case <-b.c.wake:
		case m := <-b.c.done:
			// the chunks came before the answer: what is still queued is
			// read first, at the top of the loop
			b.answer = &m
		case <-b.closed:
			return 0, errBodyClosed
		case <-b.ctx.Done():
			b.giveUp()
			return 0, b.ctx.Err()
		case <-b.h.dead:
			continue
		case <-idle.C:
			b.giveUp()
			return 0, fmt.Errorf("the plugin sent nothing for %s; that fetch was given up on", bodyIdleWait)
		}
		// whatever the wait answered, the silence counts afresh from here
		if !idle.Stop() {
			select {
			case <-idle.C:
			default:
			}
		}
		idle.Reset(bodyIdleWait)
	}
}

// Close gives the call up: what a consumer that stopped reading, or is
// through, calls. It never waits on the child.
func (b *body) Close() error {
	b.giveUp()
	return nil
}

// giveUp ends the call once, however many of the body's paths get there: what
// it queued is dropped, and the child is told to stop the fetch if this is
// what took the call out of the host's hands.
func (b *body) giveUp() {
	b.once.Do(func() {
		close(b.closed)
		why := errBodyClosed
		if err := context.Cause(b.ctx); err != nil {
			why = err
		}
		b.c.settle(why)
	})
}

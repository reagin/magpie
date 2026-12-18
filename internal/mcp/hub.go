package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/mcp/mcpauth"
	"github.com/yetone/magpie/internal/platform/proc"
)

// Router is the MCP router as the gateway asks it (gateway.MCPHub).
var Router mcpserver.Hub = theHub{}

// hubIdle is how long a command the router started is kept with no call.
var hubIdle = 10 * time.Minute

// ---- what the gateway asks -------------------------------------------------

type theHub struct{}

// On is whether the router has a server on: with none, the gateway lists
// no tool and runs none.
func (theHub) On() bool { return len(given()) > 0 }

// given are the servers the router serves: mcp.json's, but those turned
// off. A file that can't be read gives none.
func given() []*Server {
	f, err := loaded()
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(f.Servers), func(s *Server) bool { return s.Off })
}

func (theHub) Servers(string) []mcpserver.HubServer { return hubAbouts(given()) }

// hubAbouts are ss as a client is told of them.
func hubAbouts(ss []*Server) []mcpserver.HubServer {
	out := make([]mcpserver.HubServer, len(ss))
	for i, s := range ss {
		out[i] = hubServerOf(s)
	}
	return out
}

// visitorServers are ss without those the router's caller of ctx isn't
// given (mcpserver.HubGiven): the gateway leaves them out too, and this
// holds when it doesn't.
func visitorServers(ctx context.Context, ss []*Server) []*Server {
	return slices.DeleteFunc(ss, func(s *Server) bool { ok, _ := mcpserver.HubGiven(ctx, hubServerOf(s)); return !ok })
}

func (theHub) Tools(ctx context.Context, _ string) []mcpserver.HubTool {
	ss := visitorServers(ctx, given())
	lists := make([][]mcpserver.HubTool, len(ss))
	var wg sync.WaitGroup
	for i, s := range ss {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ts, err := backendOf(s).tools(ctx)
			if err != nil {
				return
			}
			for _, t := range ts {
				var name string
				if json.Unmarshal(t["name"], &name) != nil || name == "" || slices.Contains(s.DisabledTools, name) {
					continue
				}
				lists[i] = append(lists[i], mcpserver.HubTool{Server: s.Name, Tool: name, Spec: t, Wait: s.callWait()})
			}
		}()
	}
	wg.Wait()
	var out []mcpserver.HubTool
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

func (theHub) Call(ctx context.Context, _, server, tool string, args json.RawMessage) (json.RawMessage, error) {
	ss := given()
	i := slices.IndexFunc(ss, func(s *Server) bool { return s.Name == server })
	if i < 0 {
		return nil, errNoServer
	}
	s := ss[i]
	if ok, why := mcpserver.HubGiven(ctx, hubServerOf(s)); !ok {
		return nil, errors.New("it isn't given to this caller. " + why)
	}
	if slices.Contains(s.DisabledTools, tool) {
		return nil, errors.New("the tool is turned off in the MCP router")
	}
	return backendOf(s).call(ctx, tool, args, nil)
}

func (theHub) Stop() { hubStopAll() }

func (theHub) Prune() { hubPrune() }

// hubPrune ends each server the router holds that mcp.json no longer gives
// as it was started: removed, turned off or edited. A file that can't be
// read ends nothing.
func hubPrune() {
	hubPool.Lock()
	held := len(hubPool.m)
	hubPool.Unlock()
	if held == 0 {
		return
	}
	f, err := load()
	if err != nil {
		return
	}
	keys := map[string]string{}
	for _, s := range f.Servers {
		if !s.Off {
			keys[s.Name] = hubKey(s)
		}
	}
	var gone []*backend
	hubPool.Lock()
	for name, b := range hubPool.m {
		if k, ok := keys[name]; !ok || k != b.key {
			gone = append(gone, b)
			delete(hubPool.m, name)
		}
	}
	hubPool.Unlock()
	for _, b := range gone {
		b.stop()
	}
}

// ---- the servers it runs -----------------------------------------------------

// hubPool is each server the hub uses, by name.
var hubPool = struct {
	sync.Mutex
	m map[string]*backend
}{m: map[string]*backend{}}

// hubKey is the server as it is run: an edit, or a sign-in since, is
// another to start.
func hubKey(s *Server) string {
	c := *s.live()
	c.DisabledTools, c.Accounts, c.Account, c.Note, c.Off = nil, nil, "", "", false
	b, _ := json.Marshal(c)
	// the sign-in in use too: another account is another to start
	in := s.Transport == "http" && mcpauth.SignedIn(s.Name, s.URL)
	return fmt.Sprintf("%s|%v|%s", b, in, map[bool]string{true: mcpauth.InUse(s.Name)}[in])
}

func backendOf(s *Server) *backend {
	key := hubKey(s)
	hubPool.Lock()
	defer hubPool.Unlock()
	b := hubPool.m[s.Name]
	if b != nil && b.key != key {
		go b.stop()
		b = nil
	}
	if b == nil {
		c := *s
		b = &backend{s: &c, key: key}
		// its tools as it last listed them, kept from before (cards.go):
		// listed without starting it, and listed again once it is
		if card := cardOf(s); card != nil {
			b.list, b.has = card.Specs, true
			b.says = serverSays{Title: card.Title, Says: card.Says}
		}
		hubPool.m[s.Name] = b
	}
	return b
}

// hubStopAll ends every server the hub started, and waits for them.
func hubStopAll() {
	hubPool.Lock()
	all := hubPool.m
	hubPool.m = map[string]*backend{}
	hubPool.Unlock()
	var wg sync.WaitGroup
	for _, b := range all {
		wg.Add(1)
		go func() { defer wg.Done(); b.stop() }()
	}
	wg.Wait()
}

// hubConn is a connection to a server the hub holds.
type hubConn interface {
	ask(ctx context.Context, method string, params any) (*rpcMsg, error)
	alive() bool
	close()
	// said is what the server said of itself in initialize's result
	said() serverSays
}

// backend is one server the hub uses: its connection while it has one,
// and the tools it last listed.
type backend struct {
	s   *Server
	key string

	mu    sync.Mutex
	conn  hubConn
	ready chan struct{} // while it is being connected to
	err   error         // why the last connection failed
	// list is the tools it last listed, while has; fresh until then
	// (tools), and listed again after in the background
	list  []map[string]json.RawMessage
	has   bool
	until time.Time
	says  serverSays // what the server said of itself when it was connected to
	busy  int
	idle  *time.Timer
	// listing is closed when the list being asked for now is in
	// (refresh): every other list waits for it, not asking again
	listing chan struct{}
	listErr error
	// fails counts its failures to start or to list in a row, failErr
	// the last: it isn't started or listed again before retry (backoff)
	fails   int
	failErr error
	retry   time.Time
	// probing while it is asked ping after a call it didn't answer
	probing bool
	stopped bool
}

// hubBackoff is how long a server that failed to start or to list is
// left before it is tried again, by its failures in a row: meanwhile its
// tools are listed as it last listed them, and a call of one fails at
// once, saying why, rather than waiting on it again (a server that
// doesn't answer held every list for its whole wait).
var hubBackoff = []time.Duration{5 * time.Second, 15 * time.Second, time.Minute, 5 * time.Minute}

// hubListFor is how long a list is taken as the server's tools before it
// is asked for again, in the background: the server's own ttlMs within
// hubListMin and hubListMax, else hubListFor. A server says when its tools
// change (notifications/tools/list_changed), and they are listed again
// then too.
var (
	hubListFor = 10 * time.Minute
	hubListMin = 30 * time.Second
	hubListMax = time.Hour
)

// failedLocked notes a failure to start or to list. Held under b.mu.
func (b *backend) failedLocked(err error) {
	b.fails++
	b.failErr = err
	b.retry = time.Now().Add(hubBackoff[min(b.fails, len(hubBackoff))-1])
}

// workedLocked notes the server answering. Held under b.mu.
func (b *backend) workedLocked() { b.fails, b.failErr, b.retry = 0, nil, time.Time{} }

// waitingLocked is why the server isn't tried now, nil when it may be.
// Held under b.mu.
func (b *backend) waitingLocked() error {
	if b.fails == 0 || !time.Now().Before(b.retry) {
		return nil
	}
	n := "once"
	if b.fails > 1 {
		n = fmt.Sprintf("%d times in a row", b.fails)
	}
	return fmt.Errorf("%w (it failed %s; magpie tries it again in %s)", b.failErr, n, time.Until(b.retry).Round(time.Second))
}

// hubPingWait is how long a server asked ping after a call or a list it
// didn't answer in time may take to answer it.
var hubPingWait = 15 * time.Second

// probe asks c, the server's connection, ping after a call or a list it
// didn't answer in time: one that doesn't answer that either is taken as
// hung, closed and backed off, so the next call starts it again rather
// than waiting on it (a command stuck in a loop held every call for its
// whole wait). One probe at a time.
func (b *backend) probe(c hubConn) {
	b.mu.Lock()
	if b.probing || b.conn != c {
		b.mu.Unlock()
		return
	}
	b.probing = true
	b.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hubPingWait)
		_, err := c.ask(ctx, "ping", nil)
		cancel()
		b.mu.Lock()
		b.probing = false
		if err == nil || b.conn != c {
			b.mu.Unlock()
			return
		}
		b.conn = nil
		b.failedLocked(errors.New("it stopped answering: it didn't answer a ping either"))
		b.mu.Unlock()
		c.close()
	}()
}

// tryNow forgets the server's failures: a check of it just worked.
func (b *backend) tryNow() {
	b.mu.Lock()
	b.workedLocked()
	b.mu.Unlock()
}

var errHubStopped = errors.New("magpie stopped it")

// connect is the connection to the server, made when there is none: a
// command started, a URL initialized. A start goes on when ctx ends, for
// the next to use.
func (b *backend) connect(ctx context.Context) (hubConn, error) {
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return nil, errHubStopped
	}
	if b.conn != nil && !b.conn.alive() {
		go b.conn.close()
		b.conn = nil
	}
	if b.conn != nil {
		c := b.conn
		b.mu.Unlock()
		return c, nil
	}
	if b.ready == nil {
		if err := b.waitingLocked(); err != nil {
			b.mu.Unlock()
			return nil, err
		}
		b.ready = make(chan struct{})
		go b.start(b.ready)
	}
	ready := b.ready
	b.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		return b.conn, nil
	}
	if b.err == nil {
		return nil, errHubStopped
	}
	return nil, b.err
}

func (b *backend) start(ready chan struct{}) {
	each := remoteStep
	if b.s.Transport == "stdio" {
		each = stdioStep
	}
	ctx, cancel := context.WithTimeout(context.Background(), each)
	defer cancel()
	c, err := dialHub(ctx, b.s, b.changed)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped && c != nil {
		go c.close()
		c = nil
	}
	b.conn, b.err, b.ready = c, err, nil
	switch {
	case err != nil && !b.stopped:
		b.failedLocked(err)
	case c != nil:
		b.says = c.said()
		// a command listed from its card, or a server whose list is
		// from before, may have other tools now
		if b.has {
			b.refreshLocked()
		}
	}
	close(ready)
}

// said is what the server said of itself when it was last connected to.
func (b *backend) said() serverSays {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.says
}

// relist lists the server's tools again, in the background: it said they
// changed. The list in hand is given out meanwhile.
func (b *backend) relist() {
	b.mu.Lock()
	b.until = time.Time{}
	b.refreshLocked()
	b.mu.Unlock()
}

// use and done count the calls using the server; it is ended hubIdle after
// the last, or the server's own idle timeout, and never with KeepAlive
// (Server.idleFor).
func (b *backend) use() {
	b.mu.Lock()
	b.busy++
	if b.idle != nil {
		b.idle.Stop()
		b.idle = nil
	}
	b.mu.Unlock()
}

func (b *backend) done() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy--
	if b.busy > 0 || b.stopped {
		return
	}
	d := b.s.idleFor(hubIdle)
	if d <= 0 {
		return
	}
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		b.mu.Lock()
		if b.idle != t || b.busy > 0 || b.conn == nil {
			b.mu.Unlock()
			return
		}
		c := b.conn
		b.conn, b.idle = nil, nil
		b.mu.Unlock()
		c.close()
	})
	b.idle = t
}

// stop ends the server for good: it was edited, the hub turned off, or
// magpie is stopping.
func (b *backend) stop() {
	b.mu.Lock()
	b.stopped = true
	if b.idle != nil {
		b.idle.Stop()
		b.idle = nil
	}
	c := b.conn
	b.conn = nil
	b.mu.Unlock()
	if c != nil {
		c.close()
	}
}

// tools are the tools the server lists, every page of them: those in
// hand, listed again in the background once they are older than the
// server lets them be (hubListFor), or else the list being asked for now,
// waited for until ctx ends. One list is asked for at a time, whoever
// wants it: a server that reaches this router again (mcp-remote at this
// magpie's /mcp/magpie/router) asks for its list while its own is being
// asked for, and is given the list in hand, or none, rather than asking
// again without end.
func (b *backend) tools(ctx context.Context) ([]map[string]json.RawMessage, error) {
	b.mu.Lock()
	if b.has {
		ts := b.list
		if !time.Now().Before(b.until) {
			b.refreshLocked()
		}
		b.mu.Unlock()
		return ts, nil
	}
	if err := b.waitingLocked(); err != nil {
		b.mu.Unlock()
		return nil, err
	}
	wait := b.refreshLocked()
	b.mu.Unlock()
	select {
	case <-wait:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.has {
		return b.list, nil
	}
	if b.listErr == nil {
		return nil, errHubStopped
	}
	return nil, b.listErr
}

// refreshLocked has the server's tools listed again, in the background,
// unless they are being listed now; the channel is closed once they are.
// A server backing off isn't asked, and neither is a command that isn't
// running whose tools are in hand: it isn't started only to list them.
// Held under b.mu.
func (b *backend) refreshLocked() <-chan struct{} {
	if b.listing != nil {
		return b.listing
	}
	done := make(chan struct{})
	if b.stopped || b.waitingLocked() != nil || b.has && b.conn == nil && b.s.Transport == "stdio" {
		close(done)
		return done
	}
	b.listing = done
	go b.refresh(done)
	return done
}

// refresh lists the server's tools, connecting to it first when it has to,
// and keeps them (and its card) when it answers; a server that doesn't is
// backed off (hubBackoff), its list in hand kept. The router's clients are
// told when the tools changed.
func (b *backend) refresh(done chan struct{}) {
	b.use()
	defer b.done()
	// a start has its own time (stdioStep, remoteStep), and counts its
	// own failure
	c, err := b.connect(context.Background())
	var all []map[string]json.RawMessage
	ttl := hubListFor
	listed := false
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), hubRelistWait)
		all, ttl, err = listAll(ctx, c)
		if err != nil && ctx.Err() != nil {
			b.probe(c)
		}
		cancel()
		listed = err == nil
	}
	b.mu.Lock()
	b.listing, b.listErr = nil, err
	if !listed {
		if c != nil && !b.stopped {
			b.failedLocked(err)
		}
		b.mu.Unlock()
		close(done)
		return
	}
	b.workedLocked()
	changed := !b.has || !sameTools(b.list, all)
	if changed {
		// the Version changes before the list is given out: a reader
		// that has the new list has its Version too (#8375)
		hubGen.Add(1)
	}
	b.list, b.has, b.until = all, true, time.Now().Add(ttl)
	s, says := b.s, b.says
	b.mu.Unlock()
	noteCard(s, says, all)
	close(done)
	if changed {
		mcpserver.HubChanged()
	}
}

// listAll asks c for its server's tools, every page of them, and is how
// long they may be kept (hubListFor).
func listAll(ctx context.Context, c hubConn) ([]map[string]json.RawMessage, time.Duration, error) {
	all := []map[string]json.RawMessage{}
	ttl := hubListFor
	cursor := ""
	for page := 0; page < maxToolPages; page++ {
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		m, err := c.ask(ctx, "tools/list", params)
		if err != nil {
			return nil, 0, err
		}
		if m.Error != nil {
			if m.Error.Code == -32601 || page > 0 {
				break
			}
			return nil, 0, errors.New("tools/list: " + m.Error.Message)
		}
		var r struct {
			Tools      []map[string]json.RawMessage `json:"tools"`
			NextCursor string                       `json:"nextCursor"`
			// how long the list may be kept, from 2026-07-28 (spec
			// server/utilities/caching.mdx)
			TTLMs *int64 `json:"ttlMs"`
		}
		if err := json.Unmarshal(m.Result, &r); err != nil {
			return nil, 0, errors.New("tools/list: " + err.Error())
		}
		all = append(all, r.Tools...)
		if r.TTLMs != nil {
			ttl = min(max(time.Duration(*r.TTLMs)*time.Millisecond, hubListMin), hubListMax)
		}
		if r.NextCursor == "" || r.NextCursor == cursor {
			break
		}
		cursor = r.NextCursor
	}
	return all, ttl, nil
}

// call runs one tool, with meta as its _meta when there is one, and is its
// result as the server gave it.
func (b *backend) call(ctx context.Context, tool string, args json.RawMessage, meta map[string]any) (json.RawMessage, error) {
	b.use()
	defer b.done()
	c, err := b.connect(ctx)
	if err != nil {
		return nil, err
	}
	note, progress := mcpserver.HubNoteOf(ctx)
	if ask := mcpserver.HubAskOf(ctx); note != nil || ask != nil {
		// the agent is told what the server says of this call
		// (mcp_hub_notes.go): asked for progress, under a token of its
		// own; and asked what the server asks during it
		n := newCallNotes(note)
		n.ctx, n.ask = ctx, ask
		if progress {
			if meta == nil {
				meta = map[string]any{}
			}
			meta["progressToken"] = n.token
		}
		ctx = withNotes(ctx, n)
	}
	params := map[string]any{"name": tool, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	for round := 0; ; round++ {
		m, err := c.ask(ctx, "tools/call", params)
		if err != nil {
			if ctx.Err() != nil {
				b.probe(c)
			}
			return nil, err
		}
		b.mu.Lock()
		b.workedLocked()
		b.mu.Unlock()
		if m.Error != nil {
			return nil, mcpserver.RPCError{Code: m.Error.Code, Message: m.Error.Message}
		}
		// a server of the versions with no initialize asks for input in
		// its result, and is asked the call again, under a new id, with
		// the answers and its state (spec basic/patterns/mrtr.mdx)
		r := inputRequiredOf(m.Result)
		if r == nil {
			return asBefore(m.Result), nil
		}
		if round == maxInputRounds {
			return nil, fmt.Errorf("it asked for input %d times and didn't answer", round+1)
		}
		answers, err := r.answer(ctx)
		if err != nil {
			return nil, err
		}
		params = r.again(params, answers)
	}
}

// healthErr is a check's finding as the hub tells an agent.
func healthErr(h ServerHealth) error {
	var s string
	switch {
	case h.State == "auth":
		s = "it asks for a sign-in or a key: sign in to it, or give it its key, in magpie's Library"
	case h.Why == "notfound":
		s = "its command " + h.Detail + " wasn't found"
	case h.Why == "start":
		s = "it couldn't be started: " + h.Detail
	case h.Why == "exited":
		s = "it exited"
		if h.Code != 0 {
			s += fmt.Sprintf(" (%d)", h.Code)
		}
		if h.Detail != "" {
			s += ": " + h.Detail
		}
	case h.Why == "timeout":
		s = "it didn't answer in time"
		if h.Step != "" {
			s = "it didn't answer " + h.Step + " in time"
		}
	case h.Why == "http":
		s = "it answered " + h.Detail
	case h.Why == "refused" || h.Why == "unreachable":
		s = "it couldn't be reached: " + h.Detail
	case h.Why == "nobrowser":
		s = "it starts a Chrome, and there is none where magpie runs: use Magpie Browser, or give it " + h.Detail + " for a Chrome it can reach"
	case h.Why == "novar":
		s = h.Detail + " isn't set where magpie runs"
	case h.Why == "version":
		s = "it speaks only MCP " + h.Detail + ", which magpie doesn't speak yet: make it direct in magpie's Library (magpie library mcp router <name> direct), so each agent connects to it itself"
	default:
		s = h.Detail
	}
	return errors.New(s)
}

// dialHub connects to s, initialized, for the hub; changed is called when
// it says its tools changed.
func dialHub(ctx context.Context, s *Server, changed func()) (hubConn, error) {
	var c *streamConn
	var err error
	switch s.Transport {
	case "stdio":
		c, err = dialStdio(s, changed)
	case "sse":
		c, err = dialSSE(ctx, s, changed)
	default:
		hc, err := dialHTTP(ctx, s, changed)
		if err != nil {
			return nil, err
		}
		return hc, nil
	}
	if err != nil {
		return nil, err
	}
	o := checkOpening("", map[string]any{"elicitation": map[string]any{}})
	if s.Transport == "stdio" {
		o.key = stdioKey(s)
	}
	op, h := openServer(ctx, o, func(ctx context.Context, _ int, method string, params any) (*rpcMsg, *ServerHealth) {
		if s.Transport != "stdio" && method == "server/discover" {
			// an SSE server is one of the versions before 2026-07-28: the
			// versions after have no such transport
			return nil, nil
		}
		m, err := c.ask(ctx, method, params)
		if err != nil {
			h := failed("dial", err.Error())
			return nil, &h
		}
		return m, nil
	})
	if h != nil {
		c.close()
		return nil, healthErr(*h)
	}
	if op.md != nil {
		// no session to open; the server is told what magpie is with
		// each request, and tells of its tools changing on a listen of
		// its own (spec basic/patterns/subscriptions.mdx)
		c.md = op.md
		c.says = saysOf(op.md.result)
		if l := op.md.listen("magpie-listen"); l != nil {
			_ = c.send(ctx, l)
		}
		return c, nil
	}
	if err := c.send(ctx, initializedNote); err != nil {
		c.close()
		return nil, err
	}
	c.says = saysOf(op.init.Result)
	return c, nil
}

// waiters are the requests sent on a stream (a command's stdout, an SSE
// stream) waiting for their replies, by id.
type waiters struct {
	mu   sync.Mutex
	next int
	wait map[string]chan *rpcMsg
	// notes are the waiting calls' that are told the server's
	// notifications about them (mcp_hub_notes.go)
	notes map[string]*callNotes
	gone  error
}

func (w *waiters) open(n *callNotes) (int, chan *rpcMsg, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gone != nil {
		return 0, nil, w.gone
	}
	w.next++
	ch := make(chan *rpcMsg, 1)
	if w.wait == nil {
		w.wait = map[string]chan *rpcMsg{}
	}
	w.wait[fmt.Sprint(w.next)] = ch
	if n != nil {
		if w.notes == nil {
			w.notes = map[string]*callNotes{}
		}
		w.notes[fmt.Sprint(w.next)] = n
	}
	return w.next, ch, nil
}

func (w *waiters) drop(id int) {
	w.mu.Lock()
	delete(w.wait, fmt.Sprint(id))
	delete(w.notes, fmt.Sprint(id))
	w.mu.Unlock()
}

// progressOf is the waiting call the server was given tok for.
func (w *waiters) progressOf(tok string) *callNotes {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, n := range w.notes {
		if n.token == tok {
			return n
		}
	}
	return nil
}

// lone is the notes of the one request waiting, when only one is: a log
// line on a stream that every reply shares is that request's, and whose
// it is isn't known while two are waiting.
func (w *waiters) lone() *callNotes {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.wait) != 1 {
		return nil
	}
	for id := range w.wait {
		return w.notes[id]
	}
	return nil
}

func (w *waiters) deliver(m *rpcMsg) {
	id := string(bytes.TrimSpace(m.ID))
	w.mu.Lock()
	ch := w.wait[id]
	delete(w.wait, id)
	delete(w.notes, id)
	w.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}

// end fails every request waiting, and those after: the stream ended.
func (w *waiters) end(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gone != nil {
		return
	}
	w.gone = err
	for id, ch := range w.wait {
		close(ch)
		delete(w.wait, id)
	}
	w.notes = nil
}

func (w *waiters) err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.gone
}

// streamConn is a connection whose replies come on a stream: a command's
// stdout or an SSE stream. send writes a message to the server.
type streamConn struct {
	w       waiters
	send    func(ctx context.Context, b []byte) error
	stopped func()
	once    sync.Once
	says    serverSays
	// md: a command of the versions with no initialize, told what magpie
	// is with each request (mcp_modern.go)
	md *modern
}

// read takes one message off the stream: a reply is its request's, a
// request of the server's own is answered (ping; nothing else is offered),
// a note that its tools changed has them listed again, and a call's
// progress or log line goes to the call it is about (mcp_hub_notes.go).
func (c *streamConn) read(b []byte, changed func()) {
	var m rpcMsg
	if json.Unmarshal(b, &m) != nil {
		// a line that isn't JSON-RPC is a server logging to the wrong
		// stream; agents pass over it too
		return
	}
	id := bytes.TrimSpace(m.ID)
	switch {
	case m.Method != "" && len(id) > 0 && string(id) != "null":
		// on a stream every reply shares, a question is the one call's
		// waiting then
		answerServer(&m, c.w.lone, c.send)
	case m.Method == "notifications/tools/list_changed":
		changed()
	case m.Method == "notifications/progress":
		c.w.progressOf(progressTokenOf(&m)).take(&m)
	case m.Method == "notifications/message":
		c.w.lone().take(&m)
	case m.Method == "":
		c.w.deliver(&m)
	}
}

func (c *streamConn) ask(ctx context.Context, method string, params any) (*rpcMsg, error) {
	id, ch, err := c.w.open(notesOf(ctx))
	if err != nil {
		return nil, err
	}
	defer c.w.drop(id)
	if c.md != nil {
		params = c.md.params(params)
	}
	if err := c.send(ctx, request(id, method, params)); err != nil {
		if gone := c.w.err(); gone != nil {
			return nil, gone
		}
		return nil, err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, c.w.err()
		}
		return m, nil
	case <-ctx.Done():
		// the server can stop working on it
		note, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id, "reason": "the agent's call ended"}})
		go func() {
			c2, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = c.send(c2, note)
		}()
		return nil, errors.New("it didn't answer in time")
	}
}

func (c *streamConn) alive() bool { return c.w.err() == nil }

func (c *streamConn) said() serverSays { return c.says }

func (c *streamConn) close() {
	c.once.Do(func() {
		c.w.end(errHubStopped)
		c.stopped()
	})
}

// dialStdio starts the command s runs, as the check starts it.
func dialStdio(s *Server, changed func()) (*streamConn, error) {
	// the hub's server lives until the hub ends it, not with a request
	tree, stdin, stdout, errs, bad := startServer(s, "")
	if bad != nil {
		return nil, healthErr(*bad)
	}
	var exitErr error
	exited, read := make(chan struct{}), make(chan struct{})
	before, grace := beforeServerRead, proc.OutputGrace
	go func() {
		exitErr = tree.Wait()
		close(exited)
		closeOut(stdout, read, grace)
	}()
	var wmu sync.Mutex
	c := &streamConn{}
	w := deadlined(stdin)
	c.send = func(ctx context.Context, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		n, err := w.write(ctx, append(b, '\n'))
		if err != nil && n > 0 {
			// part of a line went: what it reads after can't be read as
			// messages, so it is started again
			c.w.end(errors.New("it stopped taking input"))
		}
		return err
	}
	c.stopped = func() {
		// asked to end first, as an agent leaving it does: its stdin
		// closed; then its tree, whatever it started
		stdin.Close()
		select {
		case <-exited:
		case <-time.After(time.Second):
		}
		select {
		case <-tree.Stop(2 * time.Second):
		case <-time.After(5 * time.Second):
		}
	}
	go func() {
		before(exited)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 16<<20)
		for sc.Scan() {
			c.read(sc.Bytes(), changed)
		}
		close(read)
		// its output ended: it is ending, and says why once it has
		select {
		case <-exited:
			c.w.end(healthErr(exitHealth(exitErr, errs)))
		case <-time.After(2 * time.Second):
			c.w.end(errors.New("it closed its output: " + errs.last()))
		}
	}()
	return c, nil
}

// dialSSE opens s's event stream, which names where to post to.
func dialSSE(ctx context.Context, s *Server, changed func()) (*streamConn, error) {
	hdr, bad := remoteHeaders(ctx, s)
	if bad != nil {
		return nil, healthErr(*bad)
	}
	stream, cancel := context.WithCancel(context.Background())
	// the stream outlives the dial, which only bounds its start
	unbind := context.AfterFunc(ctx, cancel)
	req, err := http.NewRequestWithContext(stream, http.MethodGet, s.URL, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "text/event-stream")
	res, err := checkClient.Do(req)
	if err != nil {
		cancel()
		return nil, healthErr(netHealth(ctx, err))
	}
	if res.StatusCode/100 != 2 {
		res.Body.Close()
		cancel()
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, healthErr(refused(res))
		}
		return nil, healthErr(statusHealth(res))
	}
	events := sseEvents(res.Body, stream.Done())
	var endpoint *url.URL
	for endpoint == nil {
		e, ok := <-events
		if !ok {
			res.Body.Close()
			cancel()
			if ctx.Err() != nil {
				return nil, errors.New("it didn't open its event stream in time")
			}
			return nil, errors.New("its event stream ended")
		}
		if e.name == "endpoint" {
			base, _ := url.Parse(s.URL)
			if endpoint, err = base.Parse(strings.TrimSpace(e.data)); err != nil {
				res.Body.Close()
				cancel()
				return nil, errors.New("endpoint: " + err.Error())
			}
		}
	}
	unbind()
	c := &streamConn{}
	c.send = func(ctx context.Context, b []byte) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(b))
		if err != nil {
			return err
		}
		for k, v := range hdr {
			req.Header[k] = v
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := checkClient.Do(req)
		if err != nil {
			return healthErr(netHealth(ctx, err))
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
		if res.StatusCode/100 != 2 {
			if res.StatusCode == 401 || res.StatusCode == 403 {
				return healthErr(refused(res))
			}
			return healthErr(statusHealth(res))
		}
		return nil
	}
	c.stopped = func() { cancel(); res.Body.Close() }
	go func() {
		for e := range events {
			if e.name == "" || e.name == "message" {
				c.read([]byte(e.data), changed)
			}
		}
		c.w.end(errors.New("its event stream ended"))
	}()
	return c, nil
}

// httpConn is a streamable HTTP server's session, held by the hub.
type httpConn struct {
	c   *httpSession
	ids atomic.Int64
	// reopen is held while a session the server forgot is opened again
	reopen sync.Mutex
	// ended ends with the connection: its event stream with it (watch)
	ended context.Context
	end   context.CancelFunc
}

// dialHTTP opens a session with s over streamable HTTP for the hub;
// changed is called when it says its tools changed, on a request's stream
// or on the stream it is watched on (watch).
func dialHTTP(ctx context.Context, s *Server, changed func()) (*httpConn, error) {
	c, bad := newHTTPSession(ctx, s)
	if bad != nil {
		return nil, healthErr(*bad)
	}
	c.hub, c.changed = true, changed
	if h := c.initialize(ctx); h != nil {
		return nil, healthErr(*h)
	}
	hc := &httpConn{c: c}
	hc.ended, hc.end = context.WithCancel(context.Background())
	hc.ids.Store(1)
	go hc.watch(changed)
	return hc, nil
}

// watchPause is the first pause before a watch stream the server ended is
// opened again, doubled each time one ends soon, to watchPauseMax.
var (
	watchPause    = time.Second
	watchPauseMax = 5 * time.Minute
)

// watch holds a stream the server tells of its tools changing on, for as
// long as the connection lasts: a GET for a version with initialize, and
// subscriptions/listen for one with none that offers it
// (transports.mdx "Listening for Messages from the Server",
// basic/patterns/subscriptions.mdx). A server that offers no such stream
// (405, or no listChanged) isn't asked again; one that ends it is, after
// a pause. Its tools are listed again besides, every so often (hubListFor).
func (h *httpConn) watch(changed func()) {
	pause := watchPause
	for h.ended.Err() == nil {
		opened := time.Now()
		res, err := h.openWatch()
		if res == nil && err == nil {
			return // it offers none
		}
		if err == nil {
			switch {
			case res.StatusCode == http.StatusMethodNotAllowed || res.StatusCode == http.StatusBadRequest:
				res.Body.Close()
				return
			case res.StatusCode/100 == 2 && strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream"):
				h.readWatch(res.Body, changed)
			}
			res.Body.Close()
		}
		if time.Since(opened) > time.Minute {
			pause = watchPause
		}
		select {
		case <-h.ended.Done():
			return
		case <-time.After(pause):
		}
		pause = min(pause*2, watchPauseMax)
	}
}

// openWatch opens the stream watch holds: nil, and no error, when the
// server offers none.
func (h *httpConn) openWatch() (*http.Response, error) {
	h.c.mu.Lock()
	md, session, version := h.c.md, h.c.session, h.c.version
	hdr := h.c.hdr.Clone()
	h.c.mu.Unlock()
	if md != nil {
		l := md.listen("magpie-listen")
		if l == nil {
			return nil, nil
		}
		return h.c.post(h.ended, l)
	}
	req, err := http.NewRequestWithContext(h.ended, http.MethodGet, h.c.s.URL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
		req.Header.Set("MCP-Protocol-Version", version)
	}
	return checkClient.Do(req)
}

// readWatch reads a watch stream until it ends: a note that the tools
// changed calls changed, and the server's ping is answered.
func (h *httpConn) readWatch(r io.Reader, changed func()) {
	done := make(chan struct{})
	defer close(done)
	answer := func(ctx context.Context, b []byte) error {
		res, err := h.c.post(ctx, b)
		if err != nil {
			return err
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		return res.Body.Close()
	}
	for e := range sseEvents(r, done) {
		if e.name != "" && e.name != "message" {
			continue
		}
		var m rpcMsg
		if json.Unmarshal([]byte(e.data), &m) != nil {
			continue
		}
		switch {
		case m.Method == "notifications/tools/list_changed":
			changed()
		case m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null":
			answerServer(&m, func() *callNotes { return nil }, answer)
		}
	}
}

func (h *httpConn) said() serverSays {
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	return saysOf(h.c.init)
}

func (h *httpConn) ask(ctx context.Context, method string, params any) (*rpcMsg, error) {
	for try := 0; ; try++ {
		id := int(h.ids.Add(1))
		h.c.mu.Lock()
		session := h.c.session
		h.c.mu.Unlock()
		m, bad := h.c.call(ctx, id, request(id, method, params))
		if bad != nil && ctx.Err() != nil {
			h.cancelled(id)
		}
		if bad == nil && m.Error != nil && m.Error.Code == codeHeaderMismatch && method == "tools/call" && try == 0 {
			// its headers for a tool's arguments weren't the ones it
			// takes: its tools are listed again, for theirs, and the call
			// asked again (streamable-http.mdx, "Server Behavior")
			h.relist(ctx)
			continue
		}
		if bad == nil {
			// a token renewed and taken is one to renew again next time
			// it runs out
			h.c.mu.Lock()
			h.c.renewed = false
			h.c.mu.Unlock()
			return m, nil
		}
		// a session the server no longer knows (it restarted) is opened
		// again, once
		if bad.Code == http.StatusNotFound && session != "" && try == 0 {
			h.reopen.Lock()
			h.c.mu.Lock()
			same := h.c.session == session
			if same {
				h.c.session = ""
			}
			h.c.mu.Unlock()
			var again *ServerHealth
			if same {
				again = h.c.initialize(ctx)
			}
			h.reopen.Unlock()
			if again != nil {
				return nil, healthErr(*again)
			}
			continue
		}
		return nil, healthErr(*bad)
	}
}

// cancelled tells the server that request id ended before its answer: a
// version with initialize takes a request's stream closing as nothing, and
// is told so (basic/utilities/cancellation.mdx); one with none takes the
// stream closing itself as the request cancelled.
func (h *httpConn) cancelled(id int) {
	h.c.mu.Lock()
	legacy := h.c.md == nil && h.c.session != ""
	h.c.mu.Unlock()
	if !legacy {
		return
	}
	note, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id, "reason": "the agent's call ended"}})
	go func() {
		ctx, cancel := context.WithTimeout(h.ended, 5*time.Second)
		defer cancel()
		if res, err := h.c.post(ctx, note); err == nil {
			io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
			res.Body.Close()
		}
	}()
}

// relist lists a server's tools again, for the arguments each takes as
// headers (httpSession.headerTools).
func (h *httpConn) relist(ctx context.Context) {
	cursor := ""
	for page := 0; page < maxToolPages; page++ {
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		id := int(h.ids.Add(1))
		m, bad := h.c.call(ctx, id, request(id, "tools/list", params))
		if bad != nil || m.Error != nil {
			return
		}
		var r struct {
			NextCursor string `json:"nextCursor"`
		}
		if json.Unmarshal(m.Result, &r) != nil || r.NextCursor == "" || r.NextCursor == cursor {
			return
		}
		cursor = r.NextCursor
	}
}

func (h *httpConn) alive() bool { return true }

func (h *httpConn) close() { h.end(); h.c.end() }

var (
	_ hubConn = (*streamConn)(nil)
	_ hubConn = (*httpConn)(nil)
)

package plugin

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
)

//go:embed host.js
var hostJS []byte

// piJS loads pi's extensions as plugins; host.js imports it when a plugin
// is pi's.
//
//go:embed pi.js
var piJS []byte

// opensJS is preloaded into the host and the Bun scripts it starts: it
// refuses a command that would open an empty target, which opens the
// program's own folder (plugin-work) in Explorer instead.
//
//go:embed opens.js
var opensJS []byte

// message is a line the host writes.
type message struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Event   string            `json:"event"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Data    string            `json:"data"`
	// raw is Data decoded, filled by push so the body reads it without
	// decoding the same frame a second time. It is never on the wire.
	raw      []byte
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Said     string `json:"said"`
	Level    string `json:"level"`
	Message  string `json:"message"`
	Title    string `json:"title"`
	Variant  string `json:"variant"`
	Count    int    `json:"count"`
	// Again is an "auth" event's account signed in already and only
	// saved again: a token renewed, a field its plugin keeps beside it
	Again bool `json:"again"`
	// Loads is a "load" event's models and how busy each is, a percent;
	// -1 clears one (magpie.load in host.js)
	Loads map[string]float64 `json:"loads"`
	// Tags is a "tag" event's models and the tag each shows now, "" for
	// none; nil gives the model its listed tag back (magpie.tag in host.js)
	Tags map[string]*string `json:"tags"`
	// Usage is a "usage" event's request, one the plugin sent its vendor
	// on its own (magpie.usage in host.js)
	Usage *OwnCall `json:"usage"`
}

// OwnCall is a request a plugin sent its vendor on its own, outside any
// request magpie handed it, as it reported it (magpie.usage in host.js):
// Devin's cache keepalive ping (plugins#592). Kind says what it was for
// ("cache_keepalive"), Model is the model's id as magpie handed it to the
// plugin, Input the prompt's tokens without the cache's, Status the
// vendor's (0 for none) and Millis how long it took.
type OwnCall struct {
	Kind       string `json:"kind"`
	Model      string `json:"model"`
	Input      int    `json:"input"`
	Output     int    `json:"output"`
	CacheRead  int    `json:"cacheRead"`
	CacheWrite int    `json:"cacheWrite"`
	Status     int    `json:"status"`
	Millis     int64  `json:"ms"`
	Error      string `json:"error"`
}

// host is one Bun process running host.js.
type host struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	// out carries messages to the single writer goroutine that owns the
	// child's stdin. A caller enqueues and returns, so it is never parked in
	// a blocked write; the queue is bounded by the call limit, so a wedged
	// child applies backpressure instead of growing the backlog.
	out      chan writeReq
	outSpace chan struct{}
	mu       sync.Mutex
	calls    map[int64]*call
	next     int64
	dead     chan struct{}
	err      error
	loaded   []Loaded
	// renewing is how many sign-ins the host is renewing: stop lets them
	// end, their new tokens saved, before it kills the host
	renewing atomic.Int32
	// slots bounds every live or retiring call together (see callLimit), so
	// neither the calls nor the control backlog can grow without bound.
	slots chan struct{}
	// streams bounds the streaming calls to the budget's windows (see
	// streamLimit), counted apart from slots so the RPC reserve is kept.
	streams chan struct{}
	// ctrl is the control work waiting for the child: credit to give back
	// and fetches to abort. One goroutine (ctrlLoop) writes it, so a fetch's
	// reader never blocks on the child's stdin; the backlog is bounded by
	// slots, one entry a call, so no control message is dropped.
	ctrlMu   sync.Mutex
	ctrl     map[int64]*ctrl
	ctrlWake chan struct{}
	// ctx ends when the host does, so a control write waiting on the child
	// gives up rather than parking on a host that is gone.
	ctx    context.Context
	cancel context.CancelFunc
	// maxLine overrides maxWireLine for this host; tests lower it.
	maxLine int
	// stopping is set, under mu, before the child's stdin is closed: admit
	// takes no call after it. A caller handed the host just before it was
	// retired idle had its call written to the closed stdin (#9495).
	stopping bool
	// failOnce makes the one failure that ends the host run once, whatever
	// noticed it (the stdout reader or the stdin writer).
	failOnce sync.Once
	// proxy is the proxy the host was started with (hostProxy), which
	// host.js keeps for its life; proxyAt is when get last compared it
	// with magpie's now (proxyMoved), zero for a host not started here.
	proxy   string
	proxyAt time.Time
	// addr is the gateway's address the host was told (hostAddr)
	addr string
	// started is when its child was started; zero in the tests' fake
	// hosts (staleWait)
	started time.Time
	// output is the child's stdout and stderr, read apart from its Wait,
	// and waited gives what that Wait said; both are nil in the tests'
	// fake hosts, which have no child
	output *proc.Output
	waited func() error
	// tree is the child with what it starts (Output.StartTree), ended
	// together; nil in the fake hosts
	tree *proc.Tree
}

// wait is the child's end: what Wait said, once it has ended and the
// reader is done with its stdout.
func (h *host) wait() error {
	if h.waited == nil {
		return h.cmd.Wait()
	}
	return h.waited()
}

// reap ends the host the moment its child ends, not once its stdout
// does. A program the host started that kept the host's stdout (a
// plugin's Bun.spawn given a copy of fd 1, a daemon it left behind) held
// the pipe open past the host's end, so the reader never reached EOF,
// the child was never waited for, and every host stopped left a
// <defunct> magpie-bun behind until magpie quit (acezan on Discord: 57
// after 47 hours as a systemd service). proc.Output waits for the child
// at once and closes the pipe a moment later, which ends the reader too.
func (h *host) reap() {
	h.fail(quitErr(h.wait()))
	live.Lock()
	delete(live.hosts, h)
	live.Unlock()
}

// live are the hosts started and not yet reaped, the retired ones on their
// way out among them.
var live = struct {
	sync.Mutex
	hosts map[*host]bool
	// ended is set by EndHosts: no host starts after it
	ended bool
	// efficient puts running and newly started hosts in Windows' EcoQoS
	efficient bool
}{hosts: map[*host]bool{}}

// errHostsEnded is a host asked for once EndHosts has run.
var errHostsEnded = errors.New("magpie is restarting; the plugins are back in a moment")

// EndHosts stops every plugin host, waits until each has been waited for,
// and starts none after: what magpie runs before it puts a new version in
// its own place (a re-exec). A host still running at the exec was one
// nothing waited for after it, so each restart to update (magpie web's
// AutoRestart) left one <defunct> magpie-bun under magpie's pid for as long
// as it ran (#3285, found by skygunner and AAEE86; acezan on Discord saw
// 57 after 47 hours as a systemd service).
func EndHosts() {
	live.Lock()
	live.ended = true
	hs := make([]*host, 0, len(live.hosts))
	for h := range live.hosts {
		hs = append(hs, h)
	}
	live.Unlock()
	hostMu.Lock()
	current = nil
	hostMu.Unlock()
	var wg sync.WaitGroup
	for _, h := range hs {
		wg.Go(func() {
			h.stop()
			_ = h.wait()
		})
	}
	wg.Wait()
}

// quitErr is the error of a host whose child ended with err.
func quitErr(err error) error {
	if err == nil {
		err = errors.New("the plugin host quit")
	}
	return fmt.Errorf("the plugin host quit: %v", err)
}

// hostLock is a lock a caller stops waiting for when its context ends: a
// host starting holds it while its Bun downloads (bunReadyWait at most),
// and a request is not held past its own deadline behind that (#6735).
type hostLock chan struct{}

func (l hostLock) Lock() { l <- struct{}{} }

func (l hostLock) TryLock() bool {
	select {
	case l <- struct{}{}:
		return true
	default:
		return false
	}
}

func (l hostLock) LockCtx(ctx context.Context) error {
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l hostLock) Unlock() {
	select {
	case <-l:
	default:
		panic("plugin: unlock of unlocked hostMu")
	}
}

var (
	hostMu  = make(hostLock, 1)
	current *host
	// generation counts the hosts started, so a caller can tell a
	// restart happened (the provider cache is then stale)
	generation atomic.Int64
	// onChange are told a sign-in or the plugins changed.
	onChange   []func()
	onChangeMu sync.Mutex
	// onChangeNow are run before changed or listed returns (OnChangeNow)
	onChangeNow []func()
)

// telling counts the hooks told of a change or of a sign-in (OnChange,
// OnSignIn) that are still running, for Told. It is a count, not a WaitGroup: a host can tell a change while
// Told waits.
var telling struct {
	sync.Mutex
	*sync.Cond
	n int
}

func init() { telling.Cond = sync.NewCond(&telling.Mutex) }

// Running is whether a host is up.
func Running() bool {
	hostMu.Lock()
	defer hostMu.Unlock()
	return current != nil && current.alive()
}

// Warm starts the host if none is up and Bun is here. A plugin's page in
// the window whose plugin has a part for the host too (a local service
// its page goes to, as Magiczerowxy/magpie-chat's does) is served by the
// host, which is otherwise started only by a call: at launch, while the
// providers are first read, and after every Restart (a plugin installed,
// updated or set, a Bun update) only once something asks a plugin again.
// Opening such a page is that ask. A host that is up goes through get
// too, so one started before the gateway moved (hostAddr) is started
// again with the address the page's service needs.
func Warm(ctx context.Context) error {
	if !Running() && !HasBun() {
		return nil
	}
	_, err := get(ctx)
	return err
}

func (h *host) alive() bool {
	select {
	case <-h.dead:
		return false
	default:
		return true
	}
}

// get is the running host, started (Bun downloaded, the plugins loaded)
// when there is none.
func get(ctx context.Context) (*host, error) {
	checkList()
	if err := hostMu.LockCtx(ctx); err != nil {
		if e := bunNotReadyNow(err); e != nil {
			return nil, e
		}
		return nil, fmt.Errorf("waiting for the plugin host: %w", err)
	}
	defer hostMu.Unlock()
	return getLocked(ctx)
}

// getLocked requires hostMu. Gateway hooks bound both the lock wait and
// startup with their request-hook budget.
func getLocked(ctx context.Context) (*host, error) {
	if current == nil {
		hostStale.Store(false)
	} else if hostStale.Load() {
		if wait := staleWait(current); wait > 0 {
			// the plugins keep changing: this host goes on until it has
			// lived its wait (staleWait), then the change is taken
			staleLater(wait)
		} else if hostStale.Swap(false) {
			staleRetired(current)
			go current.retire()
			current = nil
		}
	}
	if current != nil && current.alive() && current.proxyMoved() {
		go current.retire()
		current = nil
	}
	if current != nil && current.alive() {
		return current, nil
	}
	h, err := start(ctx)
	if err != nil {
		return nil, err
	}
	current = h
	return h, nil
}

// fail ends the host once: its context and dead channel, every message still
// queued for the writer answered with err, and every incomplete call let go —
// so no caller waits for a write that will never come, and a body nothing reads
// or closes cannot keep its buffer or slot.
func (h *host) fail(err error) {
	h.failOnce.Do(func() {
		h.mu.Lock()
		if h.err == nil {
			h.err = err
		}
		why := h.err
		close(h.dead)
		var stops []func() bool
		for _, c := range h.calls {
			if stop := c.transitionLocked(callHostFailed, why, nil); stop != nil {
				stops = append(stops, stop)
			}
		}
		h.mu.Unlock()
		for _, stop := range stops {
			stop()
		}
		h.cancel()
		h.dropCtrl()
	drain:
		for {
			select {
			case req := <-h.out:
				if req.done != nil {
					req.done <- err
				}
			default:
				break drain
			}
		}
	})
}

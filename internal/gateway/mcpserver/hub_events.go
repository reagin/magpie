package mcpserver

import (
	"sync"
	"time"
)

// HubWatchEvery is how often the hub's Version is read while a client
// holds the stream: the Library can be changed by another process (the
// window, the CLI), so it is looked at, not only told (HubChanged).
var HubWatchEvery = 2 * time.Second

// HubBeat is how often a quiet stream gets a comment, so a proxy or a
// tunnel between doesn't end it as idle.
var HubBeat = 25 * time.Second

const HubListChanged = "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n"

// hubWatchers are the streams open, each told when the Version changed;
// one goroutine reads it while there are any.
var hubWatchers = struct {
	sync.Mutex
	subs    map[chan struct{}]bool
	poke    chan struct{}
	last    string
	running bool
}{subs: map[chan struct{}]bool{}, poke: make(chan struct{}, 1)}

func hubVersion() string {
	v := ""
	if MCPHub != nil {
		v = MCPHub.Version()
	}
	if OwnState != nil {
		v += "/" + OwnState()
	}
	return v
}

// OwnState is which of magpie's own tools the hub lists now, set by the
// gateway: a model set up or turned off in Settings changes it, and the
// hub's clients are given their list again.
var OwnState func() string

// HubWatch is a channel told when the hub's Version changes from now on,
// and the function that ends it.
func HubWatch() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	hubWatchers.Lock()
	if len(hubWatchers.subs) == 0 {
		hubWatchers.last = hubVersion()
	}
	hubWatchers.subs[c] = true
	start := !hubWatchers.running
	hubWatchers.running = true
	hubWatchers.Unlock()
	if start {
		go hubWatchLoop()
	}
	return c, func() {
		hubWatchers.Lock()
		delete(hubWatchers.subs, c)
		hubWatchers.Unlock()
	}
}

// HubChanged is the library telling the hub that a list it gives may have
// changed: its Version is read now, not at the next look.
func HubChanged() {
	select {
	case hubWatchers.poke <- struct{}{}:
	default:
	}
}

// hubWatchLoop reads the Version while a stream is open, and tells each
// when it changed. It ends with the last stream.
func hubWatchLoop() {
	tick := time.NewTicker(HubWatchEvery)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
		case <-hubWatchers.poke:
		}
		// MCPHub is read only while a stream is open (tests swap it)
		hubWatchers.Lock()
		if len(hubWatchers.subs) == 0 {
			hubWatchers.running = false
			hubWatchers.Unlock()
			return
		}
		hubWatchers.Unlock()
		v := hubVersion()
		hubWatchers.Lock()
		if v != hubWatchers.last && len(hubWatchers.subs) > 0 {
			hubWatchers.last = v
			for c := range hubWatchers.subs {
				select {
				case c <- struct{}{}:
				default:
				}
			}
		}
		hubWatchers.Unlock()
	}
}

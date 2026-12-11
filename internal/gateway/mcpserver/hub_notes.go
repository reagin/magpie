package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"sync"
)

// HubNote takes one notification the server behind a hub call sent about
// it: notifications/progress (its progressToken the one the library gave
// the server) or notifications/message. It never blocks: it is called on
// the goroutine that reads the server's every reply.
type HubNote func(method string, params json.RawMessage)

type hubNoteKey struct{}

type hubNoted struct {
	n        HubNote
	progress bool
}

// WithHubNote is ctx carrying n, for the call ctx is of; progress is
// whether the agent asked for the call's progress, so the server is asked
// for it too.
func WithHubNote(ctx context.Context, n HubNote, progress bool) context.Context {
	return context.WithValue(ctx, hubNoteKey{}, hubNoted{n, progress})
}

// HubNoteOf is where a hub call's notifications go, and whether its
// progress is wanted; nil when the agent asked for none or can't be told
// them, and the server then isn't asked for progress.
func HubNoteOf(ctx context.Context) (HubNote, bool) {
	n, _ := ctx.Value(hubNoteKey{}).(hubNoted)
	return n.n, n.n != nil && n.progress
}

// HubLogLevels are MCP's log levels, least severe first (RFC 5424's).
var HubLogLevels = []string{"debug", "info", "notice", "warning", "error", "critical", "alert", "emergency"}

// HubLevels are the log levels clients of the router set (logging/setLevel),
// by their path's agent and session: the level is a session's, and one
// server behind the router serves every agent, so it is applied here, to
// what this client is told, not passed on to the servers.
var HubLevels = struct {
	sync.Mutex
	M map[string]int
}{M: map[string]int{}}

// HubLevelsMost is how many sessions' levels are kept; past it one is let
// go, and that session is told every level again.
const HubLevelsMost = 4096

// HubProgressToken is the call's own progressToken, when it is one MCP
// takes (a string or an integer).
func HubProgressToken(t json.RawMessage) json.RawMessage {
	t = bytes.TrimSpace(t)
	if len(t) == 0 || string(t) == "null" {
		return nil
	}
	var s string
	var n int64
	if t[0] == '"' && json.Unmarshal(t, &s) == nil || t[0] != '"' && json.Unmarshal(t, &n) == nil {
		return t
	}
	return nil
}

// HubRelayQueue is how many notifications wait for a slow agent; past it
// the newest are dropped, never the server's reader held up.
const HubRelayQueue = 64

// HubRelay tells one agent's call the notifications of the servers it
// runs on, on the call's own event stream.
type HubRelay struct {
	X        *Exchange
	Token    json.RawMessage // the agent's progressToken; nil: none relayed
	Progress bool            // false: progress isn't relayed (run_code's several calls)
	Level    int             // the least level of a log line relayed

	mu     sync.Mutex
	Q      chan any
	closed bool
	Done   chan struct{}
}

// Note is the relay's HubNote.
func (h *HubRelay) Note(method string, params json.RawMessage) {
	var p map[string]json.RawMessage
	if json.Unmarshal(params, &p) != nil || p == nil {
		return
	}
	switch method {
	case "notifications/progress":
		if !h.Progress {
			return
		}
		// the agent's own token, not the one the server was given
		p["progressToken"] = h.Token
	case "notifications/message":
		var level string
		json.Unmarshal(p["level"], &level)
		if i := slices.Index(HubLogLevels, level); i >= 0 && i < h.Level {
			return
		}
	default:
		return
	}
	m := map[string]any{"jsonrpc": "2.0", "method": method, "params": p}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	select {
	case h.Q <- m:
	default:
	}
}

// End stops the relay once what it holds is sent, before the call's result
// is: nothing is written for the call after it.
func (h *HubRelay) End() {
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		close(h.Q)
	}
	h.mu.Unlock()
	<-h.Done
}

package mcpserver

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// HubAsk asks the agent of a hub call what the server running it asked
// during the call, ctx (the call's), and is the agent's result or JSON-RPC
// error. It blocks until the agent answers, ctx ends or HubAskWait passes.
type HubAsk func(ctx context.Context, method string, params json.RawMessage) (result, rpcErr json.RawMessage, err error)

type hubAskKey struct{}

// WithHubAsk is ctx carrying a, for the call ctx is of.
func WithHubAsk(ctx context.Context, a HubAsk) context.Context {
	return context.WithValue(ctx, hubAskKey{}, a)
}

// HubAskOf is how the agent of the call ctx is of is asked; nil when it
// can't be.
func HubAskOf(ctx context.Context) HubAsk {
	a, _ := ctx.Value(hubAskKey{}).(HubAsk)
	return a
}

// HubAsked are the methods a server's request is asked on to the agent.
var HubAsked = []string{"elicitation/create"}

// HubAskWait is how long a user is given to answer a server's question.
var HubAskWait = 10 * time.Minute

// HubAsks are the capabilities clients of the router declared at
// initialize, of those it asks on (HubAsked), by their path's agent and
// session, as hubLevels keeps their log levels.
var HubAsks = struct {
	sync.Mutex
	M map[string]map[string]bool
}{M: map[string]map[string]bool{}}

// HubWaitTimer ends a call's context once its wait passes, and is held
// while the agent's user is asked something: the wait starts again once
// they answer.
type HubWaitTimer struct {
	mu     sync.Mutex
	wait   time.Duration
	t      *time.Timer
	asking int
}

func NewHubWaitTimer(wait time.Duration, cancel func()) *HubWaitTimer {
	return &HubWaitTimer{wait: wait, t: time.AfterFunc(wait, cancel)}
}

func (w *HubWaitTimer) Hold() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asking++
	w.t.Stop()
}

func (w *HubWaitTimer) Again() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.asking--; w.asking == 0 {
		w.t.Reset(w.wait)
	}
}

func (w *HubWaitTimer) Stop() { w.t.Stop() }

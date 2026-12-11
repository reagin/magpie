package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// A request magpie's own MCP server makes of its client while it answers
// one of the client's (MCP Streamable HTTP): the POST is answered with an
// event stream instead of JSON, the request is one event on it, the client
// POSTs its answer, and the reply ends the stream. The hub asks so for an
// agent's roots (hubRoots).

// ExchangeKey keys the Exchange of a POST in its context.
type ExchangeKey struct{}

// Exchange is one POST's answer: CanStream when the client takes an
// event stream back for it, Streamed once the stream has begun.
type Exchange struct {
	W         http.ResponseWriter
	CanStream bool
	mu        sync.Mutex
	Streamed  bool
}

// Send writes m as one event of the stream, beginning it.
func (x *Exchange) Send(m any) {
	b, _ := json.Marshal(m)
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.Streamed {
		h := x.W.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		x.W.WriteHeader(http.StatusOK)
		x.Streamed = true
	}
	fmt.Fprintf(x.W, "event: message\ndata: %s\n\n", b)
	http.NewResponseController(x.W).Flush()
}

// clientAsked are the requests made of clients, by id, each waiting for its answer.
var clientAsked sync.Map // string(id) -> chan Message

// ClientAnswered hands a client's answer to the request it is of; one of
// nothing asked is let be.
func ClientAnswered(m Message) {
	if ch, ok := clientAsked.LoadAndDelete(string(m.ID)); ok {
		ch.(chan Message) <- m
	}
}

var errCantAsk = errors.New("the client takes no event stream back")

// AskClient makes a request of the client whose call ctx is of, and is its
// answer, given within wait.
func AskClient(ctx context.Context, method string, params any, wait time.Duration) (Message, error) {
	x, _ := ctx.Value(ExchangeKey{}).(*Exchange)
	if x == nil || !x.CanStream {
		return Message{}, errCantAsk
	}
	id, _ := json.Marshal("magpie-" + rand.Text())
	ch := make(chan Message, 1)
	clientAsked.Store(string(id), ch)
	defer clientAsked.Delete(string(id))
	req := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method}
	if params != nil {
		req["params"] = params
	}
	x.Send(req)
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case m := <-ch:
		return m, nil
	case <-t.C:
		return Message{}, fmt.Errorf("the client didn't answer %s in %s", method, wait)
	case <-ctx.Done():
		return Message{}, ctx.Err()
	}
}

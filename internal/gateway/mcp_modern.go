package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// magpie's own MCP servers, the router among them, at the versions with no
// initialize (mcpserver.ModernVersions): each request is served on its
// own, as its _meta says, with no session. server/discover answers what
// initialize did; subscriptions/listen holds open the stream that tells
// the client its tools changed, as the GET stream does for the versions
// before; and a call whose server asks the agent something (elicitation)
// answers with the question (input_required) and goes on when the agent
// sends the call again with the answer (mrtrCall).

// serveModern answers m, a request POSTed in r at a version with no
// initialize, with call.
func (s *Server) serveModern(w http.ResponseWriter, r *http.Request, server string, m mcpserver.Message, call func(*http.Request, mcpserver.Message) (any, map[string]any)) {
	if len(m.ID) == 0 || bytes.Equal(m.ID, []byte("null")) {
		if m.Method == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32600, "message": "invalid request: a client of a version with no initialize sends the server no responses"}})
			return
		}
		// these versions define no notification a client sends over HTTP
		// (a call is cancelled by closing its stream)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	md, bad := mcpserver.CheckModern(r, m)
	if bad != nil {
		writeJSON(w, bad.Status, map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": bad.Err})
		return
	}
	x := &mcpserver.Exchange{W: w, CanStream: strings.Contains(r.Header.Get("Accept"), "text/event-stream")}
	ctx := context.WithValue(mcpserver.WithModern(r.Context(), md), mcpserver.ExchangeKey{}, x)
	r = r.WithContext(ctx)
	var result any
	var rpcErr map[string]any
	switch m.Method {
	case "subscriptions/listen":
		s.modernListen(w, r, m)
		return
	case "server/discover":
		result, rpcErr = modernDiscover(r, m, call)
	case "initialize", "logging/setLevel":
		// a session's, which these versions have none of
		rpcErr = map[string]any{"code": -32601, "message": "method not found: " + m.Method + " is of the versions with initialize; at " + md.Version + " each request says it in its _meta"}
	case "tools/call":
		result, rpcErr = modernCall(r, server, m, call)
	case "tools/list":
		if result, rpcErr = call(r, m); rpcErr == nil {
			result = mcpserver.KeyList(r, server, result)
		}
	default:
		result, rpcErr = call(r, m)
	}
	status := http.StatusOK
	reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
	if rpcErr != nil {
		reply["error"] = rpcErr
		if code, _ := rpcErr["code"].(int); code == -32601 {
			status = http.StatusNotFound
		}
	} else {
		reply["result"] = mcpserver.Complete(result, m.Method, map[string]any{"name": server, "version": Version})
	}
	x.Reply(reply, status)
}

// modernDiscover is server/discover's result: what the server's initialize
// says of it, at these versions.
func modernDiscover(r *http.Request, m mcpserver.Message, call func(*http.Request, mcpserver.Message) (any, map[string]any)) (any, map[string]any) {
	md := mcpserver.ModernOf(r.Context())
	params, _ := json.Marshal(map[string]any{"protocolVersion": mcpserver.SearchVersions[0], "capabilities": md.Caps})
	res, rpcErr := call(r, mcpserver.Message{JSONRPC: "2.0", ID: m.ID, Method: "initialize", Params: params})
	if rpcErr != nil {
		return nil, rpcErr
	}
	var init struct {
		Capabilities map[string]any `json:"capabilities"`
		ServerInfo   map[string]any `json:"serverInfo"`
		Instructions string         `json:"instructions"`
	}
	b, _ := json.Marshal(res)
	json.Unmarshal(b, &init)
	caps := init.Capabilities
	if caps == nil {
		caps = map[string]any{}
	}
	// a change of its tools is told on subscriptions/listen
	tools, _ := caps["tools"].(map[string]any)
	if tools == nil {
		tools = map[string]any{}
	}
	tools["listChanged"] = true
	caps["tools"] = tools
	out := map[string]any{"supportedVersions": append(slices.Clone(mcpserver.ModernVersions), mcpserver.SearchVersions...), "capabilities": caps}
	if init.Instructions != "" {
		out["instructions"] = init.Instructions
	}
	if init.ServerInfo != nil {
		out["_meta"] = map[string]any{mcpserver.MetaServerInfo: init.ServerInfo}
	}
	return out, nil
}

// modernListen holds open the stream of subscriptions/listen: the
// acknowledgment of what it will tell, then notifications/tools/list_changed
// whenever the tools may have changed (mcpserver.HubWatch), when asked
// for, and a comment every mcpserver.HubBeat. It ends when the client goes,
// and, with the subscription's own result, when the gateway stops.
func (s *Server) modernListen(w http.ResponseWriter, r *http.Request, m mcpserver.Message) {
	var p struct {
		Notifications struct {
			Tools bool `json:"toolsListChanged"`
		} `json:"notifications"`
	}
	json.Unmarshal(m.Params, &p)
	meta := map[string]any{mcpserver.MetaSubscriptionID: m.ID}
	honored := map[string]any{}
	var changes <-chan struct{}
	if p.Notifications.Tools {
		honored["toolsListChanged"] = true
		c, stop := mcpserver.HubWatch()
		defer stop()
		changes = c
	}
	rc := http.NewResponseController(w)
	defer rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(text string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(w, text); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	event := func(msg map[string]any) string {
		b, _ := json.Marshal(msg)
		return "event: message\ndata: " + string(b) + "\n\n"
	}
	if !send(event(map[string]any{"jsonrpc": "2.0", "method": "notifications/subscriptions/acknowledged", "params": map[string]any{"_meta": meta, "notifications": honored}})) {
		return
	}
	beat := time.NewTicker(mcpserver.HubBeat)
	defer beat.Stop()
	for {
		var text string
		select {
		case <-r.Context().Done():
			return
		case <-s.streamsEnding():
			send(event(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"resultType": "complete", "_meta": meta}}))
			return
		case <-changes:
			text = event(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed", "params": map[string]any{"_meta": meta}})
		case <-beat.C:
			text = ": \n\n"
		}
		if !send(text) {
			return
		}
	}
}

// modernCall runs a tools/call at a version with no initialize as an
// mrtrCall, apart from the request: one whose server asks the agent
// something is answered with the question, and goes on when the agent
// sends the call again with the answer (spec basic/patterns/mrtr.mdx).
func modernCall(r *http.Request, server string, m mcpserver.Message, call func(*http.Request, mcpserver.Message) (any, map[string]any)) (any, map[string]any) {
	var p struct {
		Name           string                     `json:"name"`
		Meta           mcpserver.HubCallMeta      `json:"_meta"`
		RequestState   *string                    `json:"requestState"`
		InputResponses map[string]json.RawMessage `json:"inputResponses"`
	}
	json.Unmarshal(m.Params, &p)
	key := access.Caller(r.Context()).KeyID
	if p.RequestState != nil {
		c := mrtrResume(*p.RequestState, server, key, p.Name)
		if c == nil {
			return mcpserver.Reject("the call these answers are for is no longer waiting for them (it waited " + mcpserver.HubAskWait.String() + ", or magpie was restarted): call " + p.Name + " again"), nil
		}
		c.answer(p.InputResponses)
		return c.await(r)
	}
	// an agent that asked for its call's progress is told it on the
	// call's stream while it answers it; the router relays its servers'
	// itself
	end := func() {}
	if server != mcpserver.HubLogName {
		r, end = withHubRelay(r, "", p.Meta.ProgressToken, true)
	}
	c := startMRTR(r, server, key, p.Name, func(r *http.Request) (any, map[string]any) {
		defer end()
		// a tool the key may not use is a call turned away, written in
		// the request log as the tool's own refusals are
		return callMCPTool(r, server, m, func(r *http.Request, m mcpserver.Message) (any, map[string]any) {
			if why := mcpserver.KeyCall(r, server, m); why != "" {
				return mcpserver.Reject(why), nil
			}
			return call(r, m)
		})
	})
	return c.await(r)
}

// mrtrInput is the key the question of an mrtrCall is asked under, and
// its answer read from.
const mrtrInput = "magpie"

// mrtrCall is a tool call of a client of a version with no initialize,
// run apart from the requests that carry it: the first starts it, and
// each after, the call sent again with the answer to what it asked,
// resumes it, by the requestState it was given.
type mrtrCall struct {
	server, key, tool string
	cancel            context.CancelFunc
	asked             chan *mrtrAsk // a question of the call's, for the client
	done              chan struct{}
	result            any
	rpcErr            map[string]any
	mu                sync.Mutex
	waiting           *mrtrAsk    // asked, the client's answer still to come
	lapse             *time.Timer // gives the call up when no answer comes
}

// mrtrAsk is one question of a call's, and where its answer goes.
type mrtrAsk struct {
	method string
	params json.RawMessage
	reply  chan mrtrAnswer
}

type mrtrAnswer struct {
	res json.RawMessage
	err error
}

// mrtrStates are the calls waiting on their client's answer, by the
// requestState each was given.
var mrtrStates sync.Map

type mrtrKey struct{}

// mrtrOf is the call ctx is of, nil for one that can't ask its client.
func mrtrOf(ctx context.Context) *mrtrCall {
	c, _ := ctx.Value(mrtrKey{}).(*mrtrCall)
	return c
}

// startMRTR starts run as a call of server's tool by key: with r's
// caller and agent but not its end, which cancels it only while r waits
// on it (await).
func startMRTR(r *http.Request, server, key, tool string, run func(*http.Request) (any, map[string]any)) *mrtrCall {
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	c := &mrtrCall{server: server, key: key, tool: tool, cancel: cancel, asked: make(chan *mrtrAsk), done: make(chan struct{})}
	in := r.WithContext(context.WithValue(ctx, mrtrKey{}, c))
	go func() {
		defer cancel()
		c.result, c.rpcErr = run(in)
		close(c.done)
	}()
	return c
}

// ask puts a question of the call's to its client, and is the answer.
func (c *mrtrCall) ask(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	a := &mrtrAsk{method: method, params: params, reply: make(chan mrtrAnswer, 1)}
	select {
	case c.asked <- a:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case ans := <-a.reply:
		return ans.res, ans.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// await is the answer of the request r to the call: its result once it
// ends, or what it asks of the client (input_required) and the state to
// send the answer back with. The client going (its stream closed) ends
// the call.
func (c *mrtrCall) await(r *http.Request) (any, map[string]any) {
	select {
	case <-c.done:
		return c.result, c.rpcErr
	case a := <-c.asked:
		state := "magpie-" + mcpserver.RandomHex(16)
		c.mu.Lock()
		c.waiting = a
		c.lapse = time.AfterFunc(mcpserver.HubAskWait, func() {
			if mrtrStates.CompareAndDelete(state, c) {
				c.cancel()
			}
		})
		c.mu.Unlock()
		mrtrStates.Store(state, c)
		return map[string]any{
			"resultType":    "input_required",
			"inputRequests": map[string]any{mrtrInput: map[string]any{"method": a.method, "params": a.params}},
			"requestState":  state,
		}, nil
	case <-r.Context().Done():
		c.cancel()
		return nil, map[string]any{"code": -32800, "message": "the client closed the call's stream"}
	}
}

// mrtrResume is the call waiting under state for an answer from key, to
// tool of server; nil when none is.
func mrtrResume(state, server, key, tool string) *mrtrCall {
	v, ok := mrtrStates.Load(state)
	if !ok {
		return nil
	}
	c := v.(*mrtrCall)
	if c.server != server || c.key != key || c.tool != tool || !mrtrStates.CompareAndDelete(state, c) {
		return nil
	}
	c.mu.Lock()
	c.lapse.Stop()
	c.mu.Unlock()
	return c
}

// answer hands the client's answers to the question the call waits on.
func (c *mrtrCall) answer(responses map[string]json.RawMessage) {
	c.mu.Lock()
	a := c.waiting
	c.waiting = nil
	c.mu.Unlock()
	if a == nil {
		return
	}
	res, ok := responses[mrtrInput]
	if !ok || len(res) == 0 || string(res) == "null" {
		a.reply <- mrtrAnswer{err: errors.New("the agent sent the call again without an answer to " + a.method)}
		return
	}
	a.reply <- mrtrAnswer{res: res}
}

package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
)

// modernBody is a request of the version with no initialize, its _meta
// declaring caps.
func modernBody(id int, method string, params map[string]any, caps map[string]any) []byte {
	if params == nil {
		params = map[string]any{}
	}
	if caps == nil {
		caps = map[string]any{}
	}
	params["_meta"] = map[string]any{mcpserver.MetaVersion: "2026-07-28", mcpserver.MetaClientCaps: caps, mcpserver.MetaClientInfo: map[string]any{"name": "test", "version": "1"}}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return b
}

// modernReq POSTs body to path with the headers that mirror it.
func modernReq(path string, body []byte) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	r.RemoteAddr, r.Host = here, "127.0.0.1:3425"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	var m struct {
		Method string
		Params struct {
			Name *string
			Meta map[string]any `json:"_meta"`
		}
	}
	json.Unmarshal(body, &m)
	if v, _ := m.Params.Meta[mcpserver.MetaVersion].(string); v != "" {
		r.Header.Set("MCP-Protocol-Version", v)
	}
	r.Header.Set("Mcp-Method", m.Method)
	if m.Params.Name != nil {
		r.Header.Set("Mcp-Name", *m.Params.Name)
	}
	return r
}

type modernReply struct {
	Result map[string]any
	Error  *struct {
		Code    int
		Message string
		Data    map[string]any
	}
}

// One of magpie's own servers serves a client of 2026-07-28 with no
// initialize: server/discover says what initialize did, each result is
// complete and names the server, a list says how long it may be kept, a
// call is answered as at the versions before; a request whose headers
// don't mirror its body, at a version it doesn't speak, or without the
// client's capabilities is refused with that version's errors, and no
// session is given.
func TestModernMCPOwnServer(t *testing.T) {
	fresh(t)
	apis := newSearchAPIs(t)
	if err := provider.SetSearchAPI(apis.api("tavily", "tvly-k")); err != nil {
		t.Fatal(err)
	}
	h := lanGuard(serverOf(t).Handler())
	do := func(r *http.Request) (*httptest.ResponseRecorder, modernReply) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var m modernReply
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w, m
	}

	w, m := do(modernReq(mcpserver.SearchPath, modernBody(1, "server/discover", nil, nil)))
	d := m.Result
	caps, _ := d["capabilities"].(map[string]any)
	tools, _ := caps["tools"].(map[string]any)
	info, _ := d["_meta"].(map[string]any)[mcpserver.MetaServerInfo].(map[string]any)
	versions, _ := json.Marshal(d["supportedVersions"])
	if w.Code != 200 || d["resultType"] != "complete" || !strings.Contains(string(versions), `"2026-07-28"`) || !strings.Contains(string(versions), `"2025-06-18"`) ||
		tools["listChanged"] != true || info["name"] != "magpie-web-search" || d["cacheScope"] != "private" || d["ttlMs"] == nil || w.Header().Get("Mcp-Session-Id") != "" {
		t.Fatalf("server/discover: %d %s", w.Code, w.Body)
	}
	w, m = do(modernReq(mcpserver.SearchPath, modernBody(2, "tools/list", nil, nil)))
	if l, _ := m.Result["tools"].([]any); w.Code != 200 || len(l) != 2 || m.Result["resultType"] != "complete" || m.Result["ttlMs"] == nil {
		t.Fatalf("tools/list: %d %s", w.Code, w.Body)
	}
	call := modernBody(3, "tools/call", map[string]any{"name": "web_search", "arguments": map[string]any{"query": "latest go"}}, nil)
	w, m = do(modernReq(mcpserver.SearchPath, call))
	if sc, _ := m.Result["structuredContent"].(map[string]any); w.Code != 200 || m.Result["resultType"] != "complete" || m.Result["isError"] == true || sc["results"] == nil || m.Result["ttlMs"] != nil {
		t.Fatalf("tools/call: %d %s", w.Code, w.Body)
	}

	refused := map[string]struct {
		r            *http.Request
		status, code int
	}{}
	r := modernReq(mcpserver.SearchPath, call)
	r.Header.Set("Mcp-Name", "web_fetch")
	refused["Mcp-Name another tool's"] = struct {
		r            *http.Request
		status, code int
	}{r, 400, mcpserver.CodeHeaderMismatch}
	r = modernReq(mcpserver.SearchPath, call)
	r.Header.Del("MCP-Protocol-Version")
	refused["no MCP-Protocol-Version"] = struct {
		r            *http.Request
		status, code int
	}{r, 400, mcpserver.CodeHeaderMismatch}
	r = modernReq(mcpserver.SearchPath, bytes.Replace(call, []byte(`"2026-07-28"`), []byte(`"2099-01-01"`), 1))
	refused["a version it doesn't speak"] = struct {
		r            *http.Request
		status, code int
	}{r, 400, mcpserver.CodeUnsupportedVersion}
	r = modernReq(mcpserver.SearchPath, bytes.Replace(call, []byte(`"`+mcpserver.MetaClientCaps+`":{},`), nil, 1))
	refused["no client capabilities"] = struct {
		r            *http.Request
		status, code int
	}{r, 400, -32602}
	refused["a method it hasn't"] = struct {
		r            *http.Request
		status, code int
	}{modernReq(mcpserver.SearchPath, modernBody(4, "prompts/get", map[string]any{"name": "x"}, nil)), 404, -32601}
	for name, c := range refused {
		w, m := do(c.r)
		if w.Code != c.status || m.Error == nil || m.Error.Code != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if c.code == mcpserver.CodeUnsupportedVersion && !slices.Contains(m.Error.Data["supported"].([]any), any("2026-07-28")) {
			t.Errorf("%s: names %v", name, m.Error.Data)
		}
	}
	if len(apis.asked) != 1 {
		t.Fatalf("searched %q", apis.asked)
	}
}

// A client of 2026-07-28 listens for the router's tools changing on
// subscriptions/listen: acknowledged first, then told of each change,
// every message naming the subscription.
func TestModernMCPListen(t *testing.T) {
	fresh(t)
	was := mcpserver.HubWatchEvery
	mcpserver.HubWatchEvery = 50 * time.Millisecond
	t.Cleanup(func() { mcpserver.HubWatchEvery = was })
	f := &fakeHub{on: true, version: "1"}
	withHub(t, f)
	srv := httptest.NewServer(serverOf(t).Handler())
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	body := modernBody(7, "subscriptions/listen", map[string]any{"notifications": map[string]any{"toolsListChanged": true, "promptsListChanged": true}}, nil)
	r := modernReq(mcpserver.HubPath+"claude", body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+mcpserver.HubPath+"claude", bytes.NewReader(body))
	req.Header = r.Header
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("listen: %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	events := make(chan map[string]any, 8)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var m map[string]any
				json.Unmarshal([]byte(d), &m)
				events <- m
			}
		}
	}()
	next := func(what string) map[string]any {
		select {
		case m := <-events:
			return m
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s", what)
		}
		return nil
	}
	sub := func(m map[string]any) any {
		p, _ := m["params"].(map[string]any)
		meta, _ := p["_meta"].(map[string]any)
		return meta[mcpserver.MetaSubscriptionID]
	}
	ack := next("acknowledgment")
	honored, _ := ack["params"].(map[string]any)["notifications"].(map[string]any)
	if ack["method"] != "notifications/subscriptions/acknowledged" || sub(ack) != float64(7) || honored["toolsListChanged"] != true || honored["promptsListChanged"] != nil {
		t.Fatalf("acknowledged %v", ack)
	}
	f.setVersion("2")
	mcpserver.HubChanged()
	if m := next("list_changed"); m["method"] != "notifications/tools/list_changed" || sub(m) != float64(7) {
		t.Fatalf("told %v", m)
	}
}

// A server behind the router that asks the user something while it runs a
// call (elicitation) has a client of 2026-07-28 asked in the call's
// result, input_required: the call goes on when the client sends it again
// with the answer and the state it was given, which serve once; a client
// that didn't declare elicitation isn't asked.
func TestModernMCPRouterAsksInTheResult(t *testing.T) {
	fresh(t)
	f := &fakeHub{on: true, tools: map[string][]mcpserver.HubTool{"claude": {{Server: "fs", Tool: "write", Spec: hubSpec("write")}}}}
	f.call = func(ctx context.Context, server, tool string) (json.RawMessage, error) {
		ask := mcpserver.HubAskOf(ctx)
		if ask == nil {
			return json.RawMessage(`{"content":[{"type":"text","text":"not asked"}]}`), nil
		}
		res, _, err := ask(ctx, "elicitation/create", json.RawMessage(`{"message":"Overwrite it?","requestedSchema":{"type":"object","properties":{}}}`))
		if err != nil {
			return nil, err
		}
		text, _ := json.Marshal("answered " + string(res))
		return json.RawMessage(`{"content":[{"type":"text","text":` + string(text) + `}]}`), nil
	}
	withHub(t, f)
	h := lanGuard(serverOf(t).Handler())
	post := func(body []byte) modernReply {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, modernReq(mcpserver.HubPath+"claude", body))
		var m modernReply
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return m
	}
	elicits := map[string]any{"elicitation": map[string]any{}}
	args := map[string]any{"q": "a.txt"}
	m := post(modernBody(1, "tools/call", map[string]any{"name": "fs__write", "arguments": args}, elicits))
	q, _ := m.Result["inputRequests"].(map[string]any)["magpie"].(map[string]any)
	state, _ := m.Result["requestState"].(string)
	if m.Result["resultType"] != "input_required" || q["method"] != "elicitation/create" || !strings.HasPrefix(q["params"].(map[string]any)["message"].(string), "fs: ") || state == "" {
		t.Fatalf("asked %v", m.Result)
	}
	again := modernBody(2, "tools/call", map[string]any{"name": "fs__write", "arguments": args, "requestState": state, "inputResponses": map[string]any{"magpie": map[string]any{"action": "accept", "content": map[string]any{}}}}, elicits)
	m = post(again)
	content, _ := m.Result["content"].([]any)
	if m.Result["resultType"] != "complete" || len(content) != 1 || !strings.Contains(content[0].(map[string]any)["text"].(string), `"action":"accept"`) {
		t.Fatalf("answered %v", m.Result)
	}
	if m = post(again); m.Result["isError"] != true {
		t.Fatalf("a state used twice: %v", m.Result)
	}
	m = post(modernBody(3, "tools/call", map[string]any{"name": "fs__write", "arguments": args}, nil))
	if content, _ := m.Result["content"].([]any); m.Result["resultType"] != "complete" || len(content) != 1 || content[0].(map[string]any)["text"] != "not asked" {
		t.Fatalf("a client that can't be asked: %v", m.Result)
	}
	if n := len(f.ran()); n != 2 {
		t.Fatalf("the server ran %d calls", n)
	}
}

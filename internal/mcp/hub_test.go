package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"
)

// fakeEnv started as the test binary's environment makes it a stdio MCP
// server (fakeServer) rather than the tests; fakeLog is a file it adds a
// line to each time it starts, and fakeMode one that, saying "hang", has
// it answer no initialize, and saying "mute", answer nothing more from
// the next call on.
const (
	fakeEnv  = "MAGPIE_MCP_FAKE_SERVER"
	fakeLog  = "MAGPIE_MCP_FAKE_LOG"
	fakeMode = "MAGPIE_MCP_FAKE_MODE"
)

func TestMain(m *testing.M) {
	if os.Getenv(fakeEnv) == "1" {
		fakeServer()
		os.Exit(0)
	}
	testenv.Main(m)
}

// fakeServer answers initialize, tools/list and tools/call on stdin and
// stdout: tools echo and hidden, echo answering with its text argument.
func fakeServer() {
	if p := os.Getenv(fakeLog); p != "" {
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			f.WriteString("start\n")
			f.Close()
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
			continue // a notification
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
		switch m.Method {
		case "initialize":
			if b, _ := os.ReadFile(os.Getenv(fakeMode)); string(b) == "hang" {
				continue
			}
			reply["result"] = map[string]any{
				"protocolVersion": mcpProtocol,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake", "title": "Fake server", "version": "1"},
			}
		case "tools/list":
			reply["result"] = map[string]any{"tools": []any{
				map[string]any{"name": "echo", "description": "Answers with its text", "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": "hidden", "description": "Turned off", "inputSchema": map[string]any{"type": "object"}},
			}}
		case "tools/call":
			if b, _ := os.ReadFile(os.Getenv(fakeMode)); string(b) == "mute" {
				select {}
			}
			var p struct {
				Arguments struct {
					Text string `json:"text"`
				} `json:"arguments"`
			}
			json.Unmarshal(m.Params, &p)
			reply["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo: " + p.Arguments.Text}}}
		default:
			reply["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		b, _ := json.Marshal(reply)
		os.Stdout.Write(append(b, '\n'))
	}
}

// fake is the router's server that runs this test binary as fakeServer.
func fake(t *testing.T) Server {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Server{Name: "fake", Transport: "stdio", Command: exe, Env: map[string]string{fakeEnv: "1"}, DisabledTools: []string{"hidden"}}
}

// A command in mcp.json is started for the router's first list, its tools
// but those turned off are listed, a call reaches it, and a server turned
// off leaves the router.
func TestRouterServesACommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	defer Router.Stop()
	s := fake(t)
	if err := Put(s); err != nil {
		t.Fatal(err)
	}
	if !Router.On() {
		t.Fatal("a server on, the router is off")
	}
	ts := Router.Tools(ctx, "")
	if len(ts) != 1 || ts[0].Server != "fake" || ts[0].Tool != "echo" {
		t.Fatalf("listed %+v", ts)
	}
	out, err := Router.Call(ctx, "", "fake", "echo", json.RawMessage(`{"text":"hi"}`))
	if err != nil || !strings.Contains(string(out), "echo: hi") {
		t.Fatalf("call: %s %v", out, err)
	}
	if _, err := Router.Call(ctx, "", "fake", "hidden", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a tool turned off was called")
	}
	if ss := Router.Servers(""); len(ss) != 1 || ss[0].Title != "Fake server" || !ss[0].Program {
		t.Fatalf("servers: %+v", ss)
	}
	s.Off = true
	if err := Put(s); err != nil {
		t.Fatal(err)
	}
	if Router.On() || len(Router.Tools(ctx, "")) != 0 {
		t.Fatal("a server turned off is still served")
	}
	if _, err := Router.Call(ctx, "", "fake", "echo", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a server turned off was called")
	}
}

// A command's tools are kept from its last list (cards.go): a router
// started again lists them without starting it. A command that then
// doesn't start is left alone for a while (hubBackoff): its tools stay
// listed, and a call of one fails at once, saying why, rather than
// waiting on it again.
func TestRouterKeepsACommandsToolsAndBacksOff(t *testing.T) {
	old := stdioStep
	stdioStep = 300 * time.Millisecond
	t.Cleanup(func() { stdioStep = old })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	defer Router.Stop()
	dir := t.TempDir()
	log, mode := filepath.Join(dir, "starts"), filepath.Join(dir, "mode")
	s := fake(t)
	s.Env[fakeLog], s.Env[fakeMode] = log, mode
	if err := Put(s); err != nil {
		t.Fatal(err)
	}
	starts := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "start\n")
	}
	if ts := Router.Tools(ctx, ""); len(ts) != 1 || ts[0].Tool != "echo" || starts() != 1 {
		t.Fatalf("listed %+v, started %d times", ts, starts())
	}
	Router.Stop()
	if err := os.WriteFile(mode, []byte("hang"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if ts := Router.Tools(ctx, ""); len(ts) != 1 || ts[0].Tool != "echo" || starts() != 1 || time.Since(at) > time.Second {
		t.Fatalf("listed again %+v after %s, started %d times", ts, time.Since(at), starts())
	}
	// a call starts it, and it doesn't answer
	if _, err := Router.Call(ctx, "", "fake", "echo", json.RawMessage(`{"text":"hi"}`)); err == nil || starts() != 2 {
		t.Fatalf("a call of a command that hangs: %v, started %d times", err, starts())
	}
	at = time.Now()
	_, err := Router.Call(ctx, "", "fake", "echo", json.RawMessage(`{"text":"hi"}`))
	if err == nil || !strings.Contains(err.Error(), "magpie tries it again in") || time.Since(at) > 100*time.Millisecond || starts() != 2 {
		t.Fatalf("a call while it is left alone: %v after %s, started %d times", err, time.Since(at), starts())
	}
	if ts := Router.Tools(ctx, ""); len(ts) != 1 || ts[0].Tool != "echo" {
		t.Fatalf("its tools while it is left alone: %+v", ts)
	}
}

// Check connects to a server as the router does and counts its tools.
func TestCheckCountsTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if h := Check(ctx, fake(t)); h.State != "ok" || h.Tools != 2 {
		t.Fatalf("check: %+v", h)
	}
	missing := Server{Name: "gone", Transport: "stdio", Command: "magpie-no-such-command"}
	if h := Check(ctx, missing); h.State != "error" || h.Why != "notfound" {
		t.Fatalf("a missing command: %+v", h)
	}
}

// The servers library.json kept are taken from it while mcp.json isn't
// there, one turned off there off here.
func TestServersFromLibrary(t *testing.T) {
	lib := `{"mcp":[{"name":"docs","transport":"http","url":"https://example.com/mcp","agents":["claude"]},{"name":"old","transport":"stdio","command":"npx","hidden":true}]}`
	if err := os.MkdirAll(dirOf(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirOf(Path()), "library.json"), []byte(lib), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(filepath.Join(dirOf(Path()), "library.json")) })
	os.Remove(Path())
	ss, err := List()
	if err != nil || len(ss) != 2 || ss[0].Name != "docs" || ss[0].Off || !ss[1].Off {
		t.Fatalf("from library.json: %+v %v", ss, err)
	}
}

func dirOf(p string) string { return filepath.Dir(p) }

// A command that stops answering is asked ping once a call of it runs out
// of time, and, not answering that either, is ended and backed off: the
// call after starts it again, rather than waiting on it.
func TestRouterRestartsACommandThatHangs(t *testing.T) {
	oldPing, oldBack := hubPingWait, hubBackoff
	hubPingWait, hubBackoff = 200*time.Millisecond, []time.Duration{50 * time.Millisecond}
	t.Cleanup(func() { hubPingWait, hubBackoff = oldPing, oldBack })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	defer Router.Stop()
	dir := t.TempDir()
	log, mode := filepath.Join(dir, "starts"), filepath.Join(dir, "mode")
	s := fake(t)
	s.Env[fakeLog], s.Env[fakeMode] = log, mode
	if err := Put(s); err != nil {
		t.Fatal(err)
	}
	starts := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "start\n")
	}
	if _, err := Router.Call(ctx, "", "fake", "echo", json.RawMessage(`{"text":"hi"}`)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mode, []byte("mute"), 0o600); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	_, err := Router.Call(short, "", "fake", "echo", json.RawMessage(`{"text":"hi"}`))
	stop()
	if err == nil {
		t.Fatal("a call of a command that stopped answering answered")
	}
	os.Remove(mode)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		out, err := Router.Call(ctx, "", "fake", "echo", json.RawMessage(`{"text":"again"}`))
		if err == nil && strings.Contains(string(out), "echo: again") && starts() == 2 {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("not started again: %s %v, started %d times", out, err, starts())
		}
	}
}

// A server reached over streamable HTTP is watched for its tools changing
// on a stream of its own (a GET, for a version with initialize): told so,
// its tools are listed again, without a client asking.
func TestRouterHearsAnHTTPServersToolsChange(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var tools atomic.Value
	tools.Store("before")
	watched, notify := make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.Header.Get("Mcp-Session-Id") != "s1" {
				http.Error(w, "no session", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case watched <- struct{}{}:
			default:
			}
			select {
			case <-notify:
				fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			case <-r.Context().Done():
			}
			return
		case http.MethodDelete:
			return
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		json.NewDecoder(r.Body).Decode(&m)
		if m.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
		switch m.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "s1")
			reply["result"] = map[string]any{"protocolVersion": mcpProtocol, "capabilities": map[string]any{"tools": map[string]any{"listChanged": true}}, "serverInfo": map[string]any{"name": "remote", "version": "1"}}
		case "tools/list":
			reply["result"] = map[string]any{"tools": []any{map[string]any{"name": tools.Load(), "inputSchema": map[string]any{"type": "object"}}}}
		default:
			reply["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	defer Router.Stop()
	if err := Put(Server{Name: "remote", Transport: "http", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Remove("remote") })
	// the other tests' servers are in mcp.json too
	remote := func() []string {
		var out []string
		for _, x := range Router.Tools(ctx, "") {
			if x.Server == "remote" {
				out = append(out, x.Tool)
			}
		}
		return out
	}
	if ts := remote(); len(ts) != 1 || ts[0] != "before" {
		t.Fatalf("listed %v", ts)
	}
	select {
	case <-watched:
	case <-ctx.Done():
		t.Fatal("the server was never watched")
	}
	tools.Store("after")
	close(notify)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if ts := remote(); len(ts) == 1 && ts[0] == "after" {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("its tools after it said they changed: %v", remote())
		}
	}
}

package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"
)

// fakeEnv started as the test binary's environment makes it a stdio MCP
// server (fakeServer) rather than the tests.
const fakeEnv = "MAGPIE_MCP_FAKE_SERVER"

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
	os.Remove(Path())
	ss, err := List()
	if err != nil || len(ss) != 2 || ss[0].Name != "docs" || ss[0].Off || !ss[1].Off {
		t.Fatalf("from library.json: %+v %v", ss, err)
	}
}

func dirOf(p string) string { return filepath.Dir(p) }

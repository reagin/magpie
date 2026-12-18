package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/mcp/mcpauth"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/platform/proc/tool"
)

// What the router speaks to a server: JSON-RPC over a command's stdin and
// stdout, over streamable HTTP or over SSE. Check connects to a server as
// the router does, asks it for its tools and ends: what the admin page
// shows of whether it works.

// ServerHealth is what a check of one server found.
type ServerHealth struct {
	// State is ok (it answered, with Tools tools), auth (it asks for a
	// sign-in or a key) or error (Why says what went wrong)
	State string `json:"state"`
	Tools int    `json:"tools"`
	// ToolList is each tool's name and what it says it does, as tools/list
	// gave them, for the page to list (nf1qaz2w on Discord); at most
	// maxToolList, while Tools counts every one
	ToolList []Tool `json:"toolList,omitempty"`
	// Why is the kind of error: notfound, start, exited, timeout, http,
	// refused, unreachable, protocol, novar (a ${NAME} the environment
	// hasn't: Detail names them) or version (it takes only MCP versions
	// with no initialize, statelessFrom: Detail lists them)
	Why    string `json:"why,omitempty"`
	Code   int    `json:"code,omitempty"`   // the exit code, or the HTTP status
	Detail string `json:"detail,omitempty"` // the last line it wrote to stderr, or the error's text
	// OAuth is a refusal that named a sign-in (WWW-Authenticate), which
	// magpie can do itself for a streamable HTTP server
	OAuth bool `json:"oauth,omitempty"`
	// SignIn is magpie's sign-in to a streamable HTTP server as the check
	// left it: one whose renewed token the server refused has run out
	// since, and the page's tag says so (新v学员 on Discord)
	SignIn *mcpauth.Status `json:"signIn,omitempty"`
	// Step is what a server that timed out was asked and didn't answer
	// (initialize, notifications/initialized, tools/list, or connect: an
	// SSE server's stream), and Waited how long it was waited for, in ms
	Step   string `json:"step,omitempty"`
	Waited int64  `json:"waited,omitempty"`
	// Stateless is the MCP version with no initialize a server was opened
	// at, with server/discover (modern.go).
	Stateless string `json:"stateless,omitempty"`
	At        int64  `json:"at"` // when it was checked, unix ms
}

// Each step of a check (initialize, notifications/initialized, tools/list)
// has a budget of its own, not one for the whole check: a remote server
// that is slow but healthy took 0.6-12s to initialize and 38-53s to list
// its tools (#1467, xiaozhu1337), which a 15s budget for all of it always
// called "no answer". A command gets less: it runs on this machine, though
// npx fetching a package the first time can take a while.
var (
	stdioStep  = 30 * time.Second
	remoteStep = 60 * time.Second
)

const mcpProtocol = "2025-06-18"

var checkClient = &http.Client{Transport: checkTransport()}

func checkTransport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = netproxy.Func
	return netproxy.Dispatch(t)
}

// Check connects to s as the router does and asks it for its tools.
func Check(ctx context.Context, s Server) ServerHealth {
	each := remoteStep
	if s.Transport == "stdio" {
		each = stdioStep
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st := &checkSteps{step: "initialize", each: each, timer: time.AfterFunc(each, cancel)}
	defer st.timer.Stop()
	ctx = context.WithValue(ctx, stepsKey{}, st)
	live := s.live()
	var h ServerHealth
	switch s.Transport {
	case "stdio":
		h = checkStdio(ctx, live)
	case "sse":
		h = checkSSE(ctx, live)
	default:
		h = checkHTTP(ctx, live)
	}
	h.At = time.Now().UnixMilli()
	if h.State == "ok" {
		// the router tries a server it was leaving alone again at once
		hubPool.Lock()
		b := hubPool.m[s.Name]
		hubPool.Unlock()
		if b != nil && b.key == hubKey(&s) {
			b.tryNow()
		}
	}
	if s.Transport == "http" {
		// only a server magpie is signed in to has one to report
		if st := mcpauth.StatusOf(s.Name, s.URL); st.SignedIn || st.Dead {
			h.SignIn = &st
		}
	}
	return h
}

func failed(why, detail string) ServerHealth {
	return ServerHealth{State: "error", Why: why, Detail: detail}
}

// checkSteps is the step a check is at, and the timer that ends the check
// when the step takes longer than each.
type checkSteps struct {
	mu    sync.Mutex
	step  string
	each  time.Duration
	timer *time.Timer
}

type stepsKey struct{}

// stepTo starts the check's next step, with a budget of its own.
func stepTo(ctx context.Context, step string) {
	st, _ := ctx.Value(stepsKey{}).(*checkSteps)
	if st == nil || ctx.Err() != nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.step = step
	st.timer.Reset(st.each)
}

// timedOut is a server that didn't answer a step in time; the page says
// which step, and how long it waited.
func timedOut(ctx context.Context) ServerHealth {
	h := failed("timeout", "")
	if st, _ := ctx.Value(stepsKey{}).(*checkSteps); st != nil {
		st.mu.Lock()
		h.Step, h.Waited = st.step, st.each.Milliseconds()
		st.mu.Unlock()
	}
	return h
}

// rpcMsg is a JSON-RPC message from the server: a reply has an id.
type rpcMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

func (m *rpcMsg) is(id int) bool { return string(bytes.TrimSpace(m.ID)) == fmt.Sprint(id) }

func request(id int, method string, params any) []byte {
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	b, _ := json.Marshal(m)
	return b
}

func initializeReq() []byte { return initializeAt(1, mcpProtocol) }

// initializeAt is initialize under id, asking for protocol version v.
func initializeAt(id int, v string) []byte { return request(id, "initialize", initParamsAt(v)) }

// initializeAt is initialize under id at version v, as the session's
// client asks it.
func (c *httpSession) initializeAt(id int, v string) []byte {
	if c.hub {
		return request(id, "initialize", hubInitParamsAt(v))
	}
	return initializeAt(id, v)
}

// hubInitParamsAt is initialize's params from the hub: it answers a
// server's questions for the user, asked of the agent of the call
// (gateway.HubAsked; form mode alone, as an empty elicitation says).
func hubInitParamsAt(v string) map[string]any {
	p := initParamsAt(v)
	p["capabilities"] = map[string]any{"elicitation": map[string]any{}}
	return p
}

func initParamsAt(v string) map[string]any {
	return map[string]any{
		"protocolVersion": v,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "magpie", "version": gateway.Version},
	}
}

// initAgainID is the id initialize is asked again under, at the version
// the server named (versionAsked): an id is used once in a session.
const initAgainID = 1000

// versionAsked is the protocol version to ask initialize again with, when
// the server refused the one sent: the spec's error for that ("Unsupported
// protocol version") names the versions it supports in data.supported.
// Affinity's server (cpp-mcp) takes its one version alone, 2025-11-25,
// and refuses every other with that error (Vokeeeeee on X). The newest
// version named that opens with initialize (before statelessFrom), other
// than sent; "" when the error names none.
func versionAsked(m *rpcMsg, sent string) string {
	best := ""
	for _, v := range versionsNamed(m) {
		// a version is a date, YYYY-MM-DD, so the newest sorts last
		if v != sent && v < statelessFrom && v > best {
			best = v
		}
	}
	return best
}

// statelessFrom is the first MCP version with no initialize: from
// 2026-07-28 each request carries its version and the client's
// capabilities in _meta, server/discover stands for the handshake, and a
// server asks for input in its result (input_required) where it used to
// send a request. Every client here opens a session with initialize, so a
// server that names only such versions can't be asked again at one
// (#6137: NVIDIA Nsight Graphics 2026.4's ngfx-mcp answers -32022 "This
// MCP requires protocol 2026-07-28 and server/discover; initialize is
// unsupported").
const statelessFrom = "2026-07-28"

// versionsNamed are the protocol versions a refused initialize names as
// the server's (data.supported: a list, or one), well-formed ones only.
func versionsNamed(m *rpcMsg) []string {
	if m == nil || m.Error == nil || len(m.Error.Data) == 0 {
		return nil
	}
	var d struct {
		Supported json.RawMessage `json:"supported"`
	}
	if json.Unmarshal(m.Error.Data, &d) != nil {
		return nil
	}
	var named []string
	if json.Unmarshal(d.Supported, &named) != nil {
		var one string
		if json.Unmarshal(d.Supported, &one) != nil {
			return nil
		}
		named = []string{one}
	}
	return slices.DeleteFunc(named, func(v string) bool { return !isProtocolVersion(v) })
}

// statelessOnly are the versions a refused initialize names when each is
// one with no initialize (statelessFrom); nil when it names none, or any
// version magpie can open a session at.
func statelessOnly(m *rpcMsg) []string {
	named := versionsNamed(m)
	if len(named) == 0 || slices.ContainsFunc(named, func(v string) bool { return v < statelessFrom }) {
		return nil
	}
	return named
}

func isProtocolVersion(v string) bool {
	if len(v) != 10 || v[4] != '-' || v[7] != '-' {
		return false
	}
	for i, c := range v {
		if i != 4 && i != 7 && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

var initializedNote = []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

// Tool is one tool a server listed: its name, and the first paragraph of
// its description, cut short.
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// What of the tools a check keeps: every tool's name up to maxToolList,
// a description up to maxToolDesc runes, and up to maxToolPages pages of
// tools/list, each with a step's budget of its own.
const (
	maxToolList  = 500
	maxToolName  = 128
	maxToolDesc  = 500
	maxToolPages = 10
)

// clip is s with its whitespace runs made one space, cut at n runes.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return s
}

// toolDesc is the first paragraph of a tool's description: the rest is
// usually how to call it, which the agent reads, not the person.
func toolDesc(d string) string {
	d = strings.TrimSpace(strings.ReplaceAll(d, "\r\n", "\n"))
	if i := strings.Index(d, "\n\n"); i >= 0 {
		d = d[:i]
	}
	return clip(d, maxToolDesc)
}

// toolsOf is the health one reply to tools/list says, and the cursor of
// the page after it: a server with no tools may not know the method at all.
func toolsOf(m *rpcMsg) (ServerHealth, string) {
	if m.Error != nil {
		if m.Error.Code == -32601 {
			return ServerHealth{State: "ok"}, ""
		}
		return failed("protocol", "tools/list: "+m.Error.Message), ""
	}
	var r struct {
		Tools []struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"tools"`
		NextCursor string `json:"nextCursor"`
	}
	if err := json.Unmarshal(m.Result, &r); err != nil {
		return failed("protocol", "tools/list: "+err.Error()), ""
	}
	h := ServerHealth{State: "ok", Tools: len(r.Tools)}
	for _, t := range r.Tools {
		if len(h.ToolList) == maxToolList {
			break
		}
		d := toolDesc(t.Description)
		if d == "" {
			d = clip(t.Title, maxToolDesc)
		}
		h.ToolList = append(h.ToolList, Tool{Name: clip(t.Name, maxToolName), Description: d})
	}
	return h, r.NextCursor
}

// listTools asks for the server's tools, a page at a time while it names
// a next one, up to maxToolPages. ask sends a request and reads the reply
// to its id. A page after the first that is refused ends the list there.
func listTools(ctx context.Context, ask func(id int, req []byte) (*rpcMsg, *ServerHealth)) ServerHealth {
	var all ServerHealth
	cursor := ""
	for page := 0; page < maxToolPages; page++ {
		stepTo(ctx, "tools/list")
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		id := 2 + page
		m, bad := ask(id, request(id, "tools/list", params))
		if bad != nil {
			return *bad
		}
		h, next := toolsOf(m)
		if h.State != "ok" {
			if page == 0 {
				return h
			}
			break
		}
		all.State = "ok"
		all.Tools += h.Tools
		for _, t := range h.ToolList {
			if len(all.ToolList) < maxToolList {
				all.ToolList = append(all.ToolList, t)
			}
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return all
}

// initError is what an error reply to initialize says.
func initError(m *rpcMsg) *ServerHealth {
	if m.Error == nil {
		return nil
	}
	// a server of the stateless versions only: the row says which, and
	// that it works direct, where each agent's own client connects
	if v := statelessOnly(m); v != nil {
		h := failed("version", strings.Join(v, ", "))
		return &h
	}
	h := failed("protocol", "initialize: "+m.Error.Message)
	return &h
}

// ---- a command ---------------------------------------------------------------

// tail keeps the end of what a server writes to stderr: its last line is
// usually why it stopped.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 8192 {
		t.buf = t.buf[len(t.buf)-8192:]
	}
	return len(p), nil
}

func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.buf)), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if len(l) > 300 {
		l = l[:300] + "…"
	}
	return l
}

// stdioProgram is the program checkStdio starts for a server's command,
// and the folder it was found in when magpie's PATH lacks it. A bare name
// PATH doesn't have is looked for as a terminal would find it
// (tool.Find: the folders a user's tools are installed in, fnm's Nodes
// among them, #2685), and that folder goes on the child's PATH, as it is
// on a terminal's: npx's package runs the node beside it by name. A path
// is taken as it is. Claude Desktop's claude.exe on PATH isn't Claude
// Code's claude (tool.ClaudeDesktop): Claude Code is looked for past it.
func stdioProgram(name string) (prog, found string) {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return name, ""
	}
	if p, err := exec.LookPath(name); err == nil && !tool.ClaudeDesktop(p) {
		return name, ""
	}
	if p := tool.Find(name); p != "" {
		return p, filepath.Dir(p)
	}
	return name, ""
}

// withPath is env with dir after the folders its PATH has (Path, as
// Windows spells it, too).
func withPath(env []string, dir string) []string {
	out := slices.Clone(env)
	for i := len(out) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(out[i], "=")
		if ok && (k == "PATH" || runtime.GOOS == "windows" && strings.EqualFold(k, "PATH")) {
			if v != "" {
				v += string(os.PathListSeparator)
			}
			out[i] = k + "=" + v + dir
			return out
		}
	}
	return append(out, "PATH="+dir)
}

// startServer starts the command s runs: in the container's environment,
// with the server's own variables over it, in home (or dir). Its stdin and
// stdout are the MCP connection, and its caller closes stdout once the
// server has been waited for (closeOut); what it writes to stderr is kept
// in errs.
func startServer(s *Server, dir string) (tree *proc.Tree, stdin io.WriteCloser, stdout io.ReadCloser, errs *tail, bad *ServerHealth) {
	fail := func(h ServerHealth) (*proc.Tree, io.WriteCloser, io.ReadCloser, *tail, *ServerHealth) {
		return nil, nil, nil, nil, &h
	}
	env, unset := expandAll(s.Env)
	if len(unset) > 0 {
		return fail(failed("novar", strings.Join(unset, ", ")))
	}
	prog, found := stdioProgram(s.Command)
	cmd := proc.Command(prog, s.Args...)
	// a server that writes into "." would die in a folder it can't write:
	// it runs in home, as a terminal's command does
	cmd.Env = os.Environ()
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	if dir != "" {
		cmd.Dir = dir
		// and PWD with it, as exec does itself only when Env is nil
		cmd.Env = append(cmd.Env, "PWD="+dir)
	}
	if found != "" {
		cmd.Env = withPath(cmd.Env, found)
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return fail(failed("start", err.Error()))
	}
	// its stdout is a pipe of magpie's own, not cmd.StdoutPipe's, which
	// Wait closes as the server exits: a reply it wrote just before it
	// exited was lost with the pipe (#5652). Its reader closes it
	// (closeOut).
	out, w, err := os.Pipe()
	if err != nil {
		in.Close()
		return fail(failed("start", err.Error()))
	}
	cmd.Stdout = w
	errs = &tail{}
	cmd.Stderr = errs
	tree, err = proc.StartTree(cmd)
	w.Close() // the server has its own copy
	if err != nil {
		out.Close()
		h := failed("start", err.Error())
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			h = failed("notfound", s.Command)
		}
		return fail(h)
	}
	return tree, in, out, errs, nil
}

// closeOut closes out, a command server's stdout, after the server has
// been waited for: once read, its reader done, or else after grace
// (proc.OutputGrace, taken by the caller as it starts the server). What
// the server started (a daemon in a session of its own, which the tree's
// sweep misses) can hold a copy of it, and the reader would never see
// its end; Wait closing it was what ended that reader before. A daemon
// that holds its stderr too keeps Wait itself from returning (exec
// copies stderr into a tail and waits for the copy), as it did before.
func closeOut(out io.Closer, read <-chan struct{}, grace time.Duration) {
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-read:
	case <-t.C:
	}
	out.Close()
}

// beforeServerRead runs as a command server's stdout starts to be read,
// given what closes once the server has been waited for: for a test to
// read only after it has exited (TestServerReplyReadAfterExit,
// TestRunReplyReadAfterExit). Taken before the reader's goroutine
// starts, so a test can put it back as the readers of servers it
// started still run.
var beforeServerRead = func(waited <-chan struct{}) {}

// checkStdio starts the command in home and asks it for its tools.
func checkStdio(ctx context.Context, s *Server) ServerHealth {
	tree, stdin, stdout, errs, bad := startServer(s, "")
	if bad != nil {
		return *bad
	}
	var exitErr error
	exited, read := make(chan struct{}), make(chan struct{})
	before, grace := beforeServerRead, proc.OutputGrace
	go func() {
		exitErr = tree.Wait()
		close(exited)
		closeOut(stdout, read, grace)
	}()
	// the server ends with the check, and whatever it started with it
	defer func() {
		stdin.Close()
		tree.Kill()
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
		}
	}()

	msgs := make(chan *rpcMsg, 16)
	go func() {
		defer close(msgs)
		defer close(read)
		before(exited)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 16<<20)
		for sc.Scan() {
			var m rpcMsg
			// a line that isn't JSON-RPC is a server logging to the wrong
			// stream; agents pass over it too
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			select {
			case msgs <- &m:
			case <-ctx.Done():
				return
			}
		}
	}()
	send := func(b []byte) error {
		_, err := stdin.Write(append(b, '\n'))
		return err
	}
	// a reply, or why there is none: the process ended or time ran out. A
	// process that ended may still have lines to read, the reply among
	// them, so its output is read to the end first.
	out, gone, ended := msgs, exited, false
	await := func(ctx context.Context, id int) (*rpcMsg, *ServerHealth) {
		for {
			select {
			case m, ok := <-out:
				if !ok {
					out = nil
					if ended {
						h := exitHealth(exitErr, errs)
						return nil, &h
					}
					continue
				}
				if m.is(id) {
					return m, nil
				}
			case <-gone:
				gone, ended = nil, true
				if out == nil {
					h := exitHealth(exitErr, errs)
					return nil, &h
				}
			case <-ctx.Done():
				h := timedOut(ctx)
				h.Detail = errs.last()
				return nil, &h
			}
		}
	}
	ask := func(ctx context.Context, id int, method string, params any) (*rpcMsg, *ServerHealth) {
		if err := send(request(id, method, params)); err != nil {
			if _, h := await(ctx, id); h != nil {
				return nil, h
			}
			h := failed("start", err.Error())
			return nil, &h
		}
		return await(ctx, id)
	}
	op, bad := openServer(ctx, checkOpening(stdioKey(s), map[string]any{}), ask)
	if bad != nil {
		return *bad
	}
	if op.md == nil {
		_ = send(initializedNote)
	}
	h := listTools(ctx, func(id int, req []byte) (*rpcMsg, *ServerHealth) {
		if op.md != nil {
			req = op.md.body(req)
		}
		_ = send(req)
		return await(ctx, id)
	})
	if op.md != nil {
		h.Stateless = op.md.version
	}
	return h
}

// checkOpening is how a check, or the hub (caps), opens the server of key.
func checkOpening(key string, caps map[string]any) opening {
	return opening{key: key, again: true, caps: caps, client: clientInfo(), initAt: func(v string) any {
		p := initParamsAt(v)
		p["capabilities"] = caps
		return p
	}}
}

func exitHealth(err error, errs *tail) ServerHealth {
	h := failed("exited", errs.last())
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		h.Code = ee.ExitCode()
	}
	return h
}

// ---- a URL -------------------------------------------------------------------

// remoteHeaders are the server's own headers, with magpie's token when it
// is signed in to it: the agents reach it with that too.
func remoteHeaders(ctx context.Context, s *Server) (http.Header, *ServerHealth) {
	s = s.live()
	h := http.Header{}
	headers, unset := expandAll(s.Headers)
	if len(unset) > 0 {
		f := failed("novar", strings.Join(unset, ", "))
		return nil, &f
	}
	for k, v := range headers {
		h.Set(k, v)
	}
	// another magpie's router is told the call is a router's, for it not
	// to ask this one's back (bridge_mcp.go), and which routers it came
	// through: a router that finds itself among them, this one at its own
	// address included, gives nothing (gateway.RouterVia); a request of a
	// session sends the routers of its own call (httpSession.post)
	if u, err := url.Parse(s.URL); err == nil && strings.HasPrefix(u.Path, mcpserver.HubAll) {
		h.Set(mcpserver.RouterHeader, mcpserver.RouterVia(ctx))
	}
	if s.Transport == "http" && mcpauth.SignedIn(s.Name, s.URL) {
		tok, err := mcpauth.Token(ctx, s.Name)
		if err != nil {
			return nil, renewHealth(err, 0)
		}
		h.Set("Authorization", "Bearer "+tok)
	}
	return h, nil
}

// renewHealth distinguishes a renewal waiting to retry from a sign-in
// that needs the user to act.
func renewHealth(err error, code int) *ServerHealth {
	if errors.Is(err, mcpauth.ErrRateLimited) {
		h := failed("ratelimited", err.Error())
		return &h
	}
	if errors.Is(err, mcpauth.ErrRenewalUnavailable) {
		h := failed("renewal-unavailable", err.Error())
		return &h
	}
	return &ServerHealth{State: "auth", Code: code, OAuth: true, Detail: err.Error()}
}

// netHealth puts a failed request in the page's words.
func netHealth(ctx context.Context, err error) ServerHealth {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return timedOut(ctx)
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return failed("refused", err.Error())
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return failed("unreachable", "can't find "+dns.Name)
	}
	return failed("unreachable", err.Error())
}

// refused is the health of a 401 or 403: the server wants a sign-in, or a
// key it wasn't given.
func refused(res *http.Response) ServerHealth {
	return ServerHealth{State: "auth", Code: res.StatusCode, OAuth: res.Header.Get("WWW-Authenticate") != ""}
}

func statusHealth(res *http.Response) ServerHealth {
	h := failed("http", res.Status)
	h.Code = res.StatusCode
	return h
}

// httpSession is a connection to a streamable HTTP server: its headers,
// with magpie's token when it is signed in to it, and the session the
// server gave. A check holds one for its few requests, the hub for as long
// as the server is used (mcp_hub.go).
type httpSession struct {
	s *Server

	mu  sync.Mutex
	hdr http.Header
	// tok is magpie's own token, when it is signed in: one the server
	// refuses is renewed once and asked again with, as the gateway's
	// relay does, and one refused just after it was renewed is a sign-in
	// that has run out
	tok              string
	renewed          bool
	session, version string
	// init is initialize's result
	init json.RawMessage
	// hub: the session is the hub's, which says it answers what it asks
	// of the agents (hubInitParamsAt)
	hub bool
	// md: the server speaks only versions with no initialize, and has no
	// session (mcp_modern.go); params are its tools' arguments it takes
	// as headers too, by tool (x-mcp-header)
	md     *modern
	params map[string][]headerParam
	// changed, for the hub's session, is called when the server says on
	// a request's stream that its tools changed
	changed func()
}

func newHTTPSession(ctx context.Context, s *Server) (*httpSession, *ServerHealth) {
	hdr, bad := remoteHeaders(ctx, s)
	if bad != nil {
		return nil, bad
	}
	c := &httpSession{s: s, hdr: hdr, version: mcpProtocol}
	if s.Transport == "http" && mcpauth.SignedIn(s.Name, s.URL) {
		c.tok = strings.TrimPrefix(hdr.Get("Authorization"), "Bearer ")
	}
	return c, nil
}

func (c *httpSession) post(ctx context.Context, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.s.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	for k, v := range c.hdr {
		req.Header[k] = slices.Clone(v)
	}
	session, version, params := c.session, c.version, c.params
	c.mu.Unlock()
	if req.Header.Get(mcpserver.RouterHeader) != "" {
		// the routers this request's call came through, not the dial's: a
		// session is held for every agent (remoteHeaders)
		req.Header.Set(mcpserver.RouterHeader, mcpserver.RouterVia(ctx))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if hs := modernHeaders(body, params); hs != nil {
		// a request of a version with no initialize says its version,
		// method and name in headers, and no session
		for k, v := range hs {
			req.Header.Set(k, v)
		}
	} else if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
		req.Header.Set("MCP-Protocol-Version", version)
	}
	return checkClient.Do(req)
}

// answerer POSTs magpie's answer to a request the server made, for the
// call ctx is of (its routers).
func (c *httpSession) answerer(ctx context.Context) func(context.Context, []byte) error {
	call := context.WithoutCancel(ctx)
	return func(sent context.Context, b []byte) error {
		dl, _ := sent.Deadline()
		ctx, cancel := context.WithDeadline(call, dl)
		defer cancel()
		res, err := c.post(ctx, b)
		if err != nil {
			return err
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		return res.Body.Close()
	}
}

// call posts a request and reads its reply, as JSON or from an event
// stream; what else the stream says about it goes to ctx's call
// (mcp_hub_notes.go).
func (c *httpSession) call(ctx context.Context, id int, body []byte) (*rpcMsg, *ServerHealth) {
	c.mu.Lock()
	md := c.md
	c.mu.Unlock()
	if md != nil {
		body = md.body(body)
	}
	res, err := c.post(ctx, body)
	if err != nil {
		h := netHealth(ctx, err)
		return nil, &h
	}
	defer res.Body.Close()
	c.mu.Lock()
	tok, renewed := c.tok, c.renewed
	c.mu.Unlock()
	if res.StatusCode == 401 && tok != "" {
		if renewed {
			mcpauth.Rejected(c.s.Name, tok)
		} else {
			io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
			fresh, err := mcpauth.Renew(ctx, c.s.Name, tok)
			if err != nil {
				return nil, renewHealth(err, 401)
			}
			c.mu.Lock()
			c.renewed, c.tok = true, fresh
			c.hdr.Set("Authorization", "Bearer "+fresh)
			c.mu.Unlock()
			return c.call(ctx, id, body)
		}
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		h := refused(res)
		return nil, &h
	}
	if res.StatusCode/100 != 2 {
		// a server of the versions with no initialize refuses a request
		// with a 4xx whose body is the JSON-RPC error
		// (streamable-http.mdx): m, beside the status
		h := statusHealth(res)
		m := errorBody(res)
		if m != nil && md != nil {
			return m, nil
		}
		return m, &h
	}
	if sid := res.Header.Get("Mcp-Session-Id"); sid != "" && md == nil {
		c.mu.Lock()
		c.session = sid
		c.mu.Unlock()
	}
	m, err := replyOf(res, id, notesOf(ctx), c.answerer(ctx), c.changed)
	if err != nil {
		if ctx.Err() != nil {
			h := timedOut(ctx)
			return nil, &h
		}
		h := failed("protocol", err.Error())
		return nil, &h
	}
	if md != nil && m.Error == nil && methodOf(body) == "tools/list" {
		m.Result = c.headerTools(body, m.Result)
	}
	return m, nil
}

// errorBody is the JSON-RPC error a refused request's body is, nil for
// one that isn't.
func errorBody(res *http.Response) *rpcMsg {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	var m rpcMsg
	if json.Unmarshal(b, &m) != nil || m.Error == nil {
		return nil
	}
	return &m
}

// headerTools is a page of tools/list from a server with no session, with
// each tool whose x-mcp-header annotations are invalid left out, as an
// HTTP client of its versions must; the others' are kept, for a call's
// headers (streamable-http.mdx, "Custom Headers from Tool Parameters").
func (c *httpSession) headerTools(body []byte, result json.RawMessage) json.RawMessage {
	var r map[string]json.RawMessage
	var tools []json.RawMessage
	if json.Unmarshal(result, &r) != nil || json.Unmarshal(r["tools"], &tools) != nil {
		return result
	}
	var asked struct {
		Params struct {
			Cursor string `json:"cursor"`
		} `json:"params"`
	}
	_ = json.Unmarshal(body, &asked)
	c.mu.Lock()
	defer c.mu.Unlock()
	if asked.Params.Cursor == "" || c.params == nil {
		c.params = map[string][]headerParam{}
	}
	kept := make([]json.RawMessage, 0, len(tools))
	for _, t := range tools {
		var tool struct {
			Name   string          `json:"name"`
			Schema json.RawMessage `json:"inputSchema"`
		}
		_ = json.Unmarshal(t, &tool)
		hp, err := headerParamsOf(tool.Schema)
		if err != nil {
			log.Printf("library: %s's tool %s is left out: %v", c.s.Name, tool.Name, err)
			continue
		}
		if len(hp) > 0 {
			c.params[tool.Name] = hp
		}
		kept = append(kept, t)
	}
	r["tools"], _ = json.Marshal(kept)
	out, err := json.Marshal(r)
	if err != nil {
		return result
	}
	return out
}

// initialize opens the session: initialize, and the note that it is; or,
// for a server of the versions with no initialize, server/discover
// (openServer).
func (c *httpSession) initialize(ctx context.Context) *ServerHealth {
	caps := map[string]any{}
	if c.hub {
		caps = map[string]any{"elicitation": map[string]any{}}
	}
	op, h := openServer(ctx, checkOpening("http "+c.s.URL, caps), func(ctx context.Context, id int, method string, params any) (*rpcMsg, *ServerHealth) {
		return c.call(ctx, id, request(id, method, params))
	})
	if h != nil {
		return h
	}
	if op.md != nil {
		c.mu.Lock()
		c.md, c.init, c.version, c.session = op.md, op.md.result, op.md.version, ""
		c.mu.Unlock()
		return nil
	}
	m, asked := op.init, op.asked
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	c.mu.Lock()
	c.init = m.Result
	c.version = asked
	if json.Unmarshal(m.Result, &r) == nil && r.ProtocolVersion != "" {
		c.version = r.ProtocolVersion
	}
	c.mu.Unlock()
	stepTo(ctx, "notifications/initialized")
	if res, err := c.post(ctx, initializedNote); err == nil {
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
	} else if ctx.Err() != nil {
		h := timedOut(ctx)
		return &h
	}
	return nil
}

// end tells the server the session is done with, when it gave one.
func (c *httpSession) end() {
	c.mu.Lock()
	hdr, session := c.hdr.Clone(), c.session
	c.mu.Unlock()
	if session != "" {
		endSession(c.s.URL, hdr, session)
	}
}

func checkHTTP(ctx context.Context, s *Server) ServerHealth {
	c, bad := newHTTPSession(ctx, s)
	if bad != nil {
		return *bad
	}
	if h := c.initialize(ctx); h != nil {
		return *h
	}
	defer c.end()
	h := listTools(ctx, func(id int, body []byte) (*rpcMsg, *ServerHealth) { return c.call(ctx, id, body) })
	if c.md != nil {
		h.Stateless = c.md.version
	}
	return h
}

// endSession tells the server the check is done with its session, as a
// client leaving should; one that doesn't take it is no matter.
func endSession(u string, hdr http.Header, session string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Mcp-Session-Id", session)
	if res, err := checkClient.Do(req); err == nil {
		res.Body.Close()
	}
}

// replyOf is the reply to id in a response: its JSON body, or the event
// stream's message that carries it. A note on the stream that the
// server's tools changed calls changed, when there is one.
func replyOf(res *http.Response, id int, notes *callNotes, answer func(context.Context, []byte) error, changed func()) (*rpcMsg, error) {
	ct := res.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "text/event-stream") {
		done := make(chan struct{})
		defer close(done)
		for e := range sseEvents(res.Body, done) {
			if e.name != "" && e.name != "message" {
				continue
			}
			var m rpcMsg
			if json.Unmarshal([]byte(e.data), &m) != nil {
				continue
			}
			if m.is(id) {
				return &m, nil
			}
			if m.Method == "notifications/tools/list_changed" && changed != nil {
				changed()
				continue
			}
			if m.Method != "" && len(m.ID) == 0 {
				// sent on this request's stream: about it
				notes.take(&m)
			}
			if m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null" {
				// a question on this request's stream: of its call, POSTed
				// back (mcp_hub_notes.go)
				answerServer(&m, func() *callNotes { return notes }, answer)
			}
		}
		return nil, errors.New("the event stream ended without a reply")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	var m rpcMsg
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("not an MCP reply (%s): %s", ct, snippet(b))
	}
	return &m, nil
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

type sseEvent struct{ name, data string }

// sseEvents reads an event stream's events until it ends.
// done ends the reading once the events are no longer wanted.
func sseEvents(r io.Reader, done <-chan struct{}) <-chan sseEvent {
	out := make(chan sseEvent)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 16<<20)
		var e sseEvent
		var data []string
		for sc.Scan() {
			l := strings.TrimSuffix(sc.Text(), "\r")
			switch {
			case l == "":
				if len(data) > 0 {
					e.data = strings.Join(data, "\n")
					select {
					case out <- e:
					case <-done:
						return
					}
				}
				e, data = sseEvent{}, nil
			case strings.HasPrefix(l, "event:"):
				e.name = strings.TrimSpace(l[6:])
			case strings.HasPrefix(l, "data:"):
				data = append(data, strings.TrimPrefix(l[5:], " "))
			}
		}
	}()
	return out
}

// checkSSE checks a server on the older SSE transport: its stream names
// where to post, and the replies come back on the stream.
func checkSSE(ctx context.Context, s *Server) ServerHealth {
	hdr, bad := remoteHeaders(ctx, s)
	if bad != nil {
		return *bad
	}
	stepTo(ctx, "connect")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return failed("unreachable", err.Error())
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "text/event-stream")
	res, err := checkClient.Do(req)
	if err != nil {
		return netHealth(ctx, err)
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return refused(res)
	}
	if res.StatusCode/100 != 2 {
		return statusHealth(res)
	}
	events := sseEvents(res.Body, ctx.Done())
	next := func() (sseEvent, *ServerHealth) {
		select {
		case e, ok := <-events:
			if !ok {
				h := timedOut(ctx)
				if ctx.Err() == nil {
					h = failed("protocol", "the event stream ended")
				}
				return e, &h
			}
			return e, nil
		case <-ctx.Done():
			h := timedOut(ctx)
			return sseEvent{}, &h
		}
	}
	var endpoint *url.URL
	for endpoint == nil {
		e, h := next()
		if h != nil {
			return *h
		}
		if e.name == "endpoint" {
			base, _ := url.Parse(s.URL)
			endpoint, err = base.Parse(strings.TrimSpace(e.data))
			if err != nil {
				return failed("protocol", "endpoint: "+err.Error())
			}
		}
	}
	post := func(body []byte) *ServerHealth {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
		if err != nil {
			h := failed("protocol", err.Error())
			return &h
		}
		for k, v := range hdr {
			req.Header[k] = v
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := checkClient.Do(req)
		if err != nil {
			h := netHealth(ctx, err)
			return &h
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
		if res.StatusCode == 401 || res.StatusCode == 403 {
			h := refused(res)
			return &h
		}
		if res.StatusCode/100 != 2 {
			h := statusHealth(res)
			return &h
		}
		return nil
	}
	await := func(id int) (*rpcMsg, *ServerHealth) {
		for {
			e, h := next()
			if h != nil {
				return nil, h
			}
			var m rpcMsg
			if json.Unmarshal([]byte(e.data), &m) == nil && m.is(id) {
				return &m, nil
			}
		}
	}
	stepTo(ctx, "initialize")
	if h := post(initializeReq()); h != nil {
		return *h
	}
	m, h := await(1)
	if h != nil {
		return *h
	}
	if v := versionAsked(m, mcpProtocol); v != "" {
		if h := post(initializeAt(initAgainID, v)); h != nil {
			return *h
		}
		if m, h = await(initAgainID); h != nil {
			return *h
		}
	}
	if h := initError(m); h != nil {
		return *h
	}
	stepTo(ctx, "notifications/initialized")
	if h := post(initializedNote); h != nil && h.Why == "timeout" {
		return *h
	}
	return listTools(ctx, func(id int, req []byte) (*rpcMsg, *ServerHealth) {
		if h := post(req); h != nil {
			return nil, h
		}
		return await(id)
	})
}

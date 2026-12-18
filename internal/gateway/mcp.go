package gateway

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/mcp/mcpauth"
	"github.com/yetone/magpie/internal/platform/netproxy"
)

// mcpClient relays the agents' requests to a remote MCP server magpie is
// signed in to. It has no timeout: a GET's event stream stays open for as
// long as the agent keeps it.
var mcpClient = &http.Client{Transport: mcpTransport(nil)}

// mcpTransport sends the relay's requests, a body that stops moving over
// HTTP/2 given up like every upstream's (stallGuard). tc is the TLS config
// to trust, nil for the system's.
func mcpTransport(tc *tls.Config) http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = tc
	t.Proxy = netproxy.Func
	t.ResponseHeaderTimeout = 2 * time.Minute
	return stallGuard{netproxy.Dispatch(t)}
}

// mcpProxy is /mcp/<server>: a remote MCP server magpie signed in to once,
// for every agent the Library gives it to (#615). The agent speaks to it as
// to the server itself (streamable HTTP: a POST answered with JSON or an
// event stream, a GET's event stream, a DELETE that ends the session, with
// Mcp-Session-Id), and magpie sends it on with its own token, renewing it
// when it runs out or the server says it has. The server is the Library's
// as it is now: at its URL there, refused while turned off, its turned-off
// tools left out, and each tools/call written in the request log as the
// router's are.
func (s *Server) mcpProxy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !local(r) && !sharedWith(r) {
		http.Error(w, "magpie lends its MCP sign-ins to another machine only when magpie is shared on the local network and the request carries its API key", http.StatusForbidden)
		return
	}
	// a web page can make the browser send a request here too (a form, or
	// a hostname of its own pointed at 127.0.0.1), and magpie would carry
	// it to the server with the user's sign-in; agents send no Origin and
	// name this computer, as the MCP spec has servers check
	if r.Header.Get("Origin") != "" || !sharedWith(r) && !mcpserver.LoopbackHost(r.Host) {
		http.Error(w, "magpie lends its MCP sign-ins to agents, not to web pages", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPost, http.MethodGet, http.MethodDelete:
	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		http.Error(w, "an MCP server is spoken to with POST, GET and DELETE", http.StatusMethodNotAllowed)
		return
	}
	var lib mcpserver.RelayedServer
	ok := mcpserver.Relayed != nil
	if ok {
		lib, ok = mcpserver.Relayed(name)
	}
	switch {
	case !ok || !lib.HTTP:
		http.Error(w, "magpie's Library has no streamable HTTP MCP server called "+name, http.StatusNotFound)
		return
	case lib.Off:
		http.Error(w, "the MCP server "+name+" is turned off in magpie's Library", http.StatusForbidden)
		return
	case !mcpauth.SignedIn(name, lib.URL):
		// a sign-in to the URL the server had before is to another server
		http.Error(w, "magpie isn't signed in to the MCP server "+name+" at the URL magpie's Library has for it: sign in to it in magpie's Library", http.StatusNotFound)
		return
	}
	// a gateway key held to some MCP servers or tools (access.Key.MCP),
	// and the tools turned off in the Library; a body cut at the limit
	// would go to the server as a shorter message, so it is read whole
	w, body, calls, done, held := mcpRelayGuard(w, r, name, lib)
	if !held {
		return
	}
	defer done()
	if len(calls) > 0 {
		rc := &relayCalls{ResponseWriter: w, r: r, server: name, calls: calls, start: time.Now()}
		defer rc.done()
		w = rc
	}
	target, err := url.Parse(lib.URL)
	if err != nil {
		http.Error(w, "the server's URL isn't one: "+err.Error(), http.StatusBadGateway)
		return
	}
	if r.URL.RawQuery != "" {
		q := target.Query()
		for k, v := range r.URL.Query() {
			q[k] = v
		}
		target.RawQuery = q.Encode()
	}
	token, err := mcpauth.Token(r.Context(), name)
	if err != nil {
		mcpserver.Refused(w, name, err)
		return
	}
	send := func(token string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for k, v := range r.Header {
			// nor what a proxy in front of magpie says of the caller
			if mcpserver.Hop[http.CanonicalHeaderKey(k)] || proxyIdentity(k) {
				continue
			}
			// the gateway's own key, which the caller check put there
			if strings.EqualFold(k, "x-api-key") && len(v) == 1 && v[0] == Token {
				continue
			}
			req.Header[k] = v
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body == nil {
			req.ContentLength = 0
		}
		return mcpClient.Do(req)
	}
	resp, err := send(token)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		fresh, rerr := mcpauth.Renew(r.Context(), name, token)
		if rerr != nil {
			mcpserver.Refused(w, name, rerr)
			return
		}
		resp, err = send(fresh)
		if err == nil && resp.StatusCode == http.StatusUnauthorized {
			// a token just renewed and refused all the same: the sign-in
			// has run out, as the Library then says (新v学员 on Discord)
			mcpauth.Rejected(name, fresh)
		}
	}
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("mcp %s: %v", name, err)
		}
		http.Error(w, "couldn't reach the MCP server "+name+": "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		// the agent would start a sign-in of its own, at magpie's address
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		mcpserver.Refused(w, name, mcpauth.ErrExpired)
		return
	}
	for k, v := range resp.Header {
		if mcpserver.Hop[http.CanonicalHeaderKey(k)] || strings.EqualFold(k, "WWW-Authenticate") {
			continue
		}
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	// an event stream's headers go at once: a GET's stream may send nothing
	// until the server has something to say, and net/http holds the headers
	// until the first byte, while a client such as agy's waits on them to
	// finish connecting (wjhwjhn, #7744)
	if flusher != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/event-stream") {
		flusher.Flush()
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// relayReadMost is how much of a relayed answer relayCalls reads for its
// calls' failures; past it they are written as answered.
const relayReadMost = 4 << 20

// relayCalls writes each tools/call a relayed request carries in the
// request log once its answer is through, as the router's calls are: the
// tool, how long it took, and what failed, read from the answer (JSON,
// or the events of a stream) as it passes.
type relayCalls struct {
	http.ResponseWriter
	r      *http.Request
	server string
	calls  []mcpserver.Message
	start  time.Time
	status int
	buf    bytes.Buffer
	over   bool
}

func (c *relayCalls) WriteHeader(code int) {
	if c.status == 0 {
		c.status = code
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *relayCalls) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if !c.over {
		if c.buf.Len()+len(b) > relayReadMost {
			c.over = true
			c.buf = bytes.Buffer{}
		} else {
			c.buf.Write(b)
		}
	}
	return c.ResponseWriter.Write(b)
}

func (c *relayCalls) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// done writes the calls' rows.
func (c *relayCalls) done() {
	answers := map[string]mcpserver.Message{}
	body := c.buf.Bytes()
	var msgs []mcpserver.Message
	if strings.HasPrefix(strings.ToLower(c.Header().Get("Content-Type")), "text/event-stream") {
		for _, line := range bytes.Split(body, []byte("\n")) {
			if d, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte("data:")); ok {
				var m mcpserver.Message
				if json.Unmarshal(bytes.TrimSpace(d), &m) == nil {
					msgs = append(msgs, m)
				}
			}
		}
	} else if t := bytes.TrimSpace(body); len(t) > 0 && t[0] == '[' {
		json.Unmarshal(t, &msgs)
	} else {
		var m mcpserver.Message
		if json.Unmarshal(t, &m) == nil {
			msgs = append(msgs, m)
		}
	}
	for _, m := range msgs {
		if m.Method == "" && len(m.ID) > 0 {
			answers[string(m.ID)] = m
		}
	}
	took := time.Since(c.start)
	for _, m := range c.calls {
		var failure string
		var rejected bool
		a, answered := answers[string(m.ID)]
		switch {
		case answered:
			var rpcErr map[string]any
			json.Unmarshal(a.Error, &rpcErr)
			failure, rejected = mcpserver.Failure(a.Result, rpcErr)
		case c.status >= http.StatusBadRequest:
			failure = "the MCP server answered " + strconv.Itoa(c.status) + " " + http.StatusText(c.status)
		case c.r.Context().Err() != nil:
			failure = "the agent stopped waiting for the answer"
		}
		logMCPCall(c.r, "", c.server, c.r.URL.Path, mcpserver.CallName(m.Params), "", "", c.start, took, failure, rejected)
	}
}

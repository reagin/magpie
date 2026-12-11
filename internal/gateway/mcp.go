package gateway

import (
	"bytes"
	"crypto/tls"
	"io"
	"log"
	"net/http"
	"net/url"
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
// when it runs out or the server says it has.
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
	// a gateway key held to some MCP servers or tools (access.Key.MCP)
	w, r, done, held := mcpKeyGuard(w, r, name)
	if !held {
		return
	}
	defer done()
	rec, ok := mcpauth.Get(name)
	if !ok {
		http.Error(w, "magpie isn't signed in to an MCP server called "+name+": sign in to it in magpie's Library", http.StatusNotFound)
		return
	}
	// a body cut at the limit would go to the server as a shorter message
	body, ok := mcpserver.ReadBody(w, r, 32<<20)
	if !ok {
		return
	}
	target, err := url.Parse(rec.URL)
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

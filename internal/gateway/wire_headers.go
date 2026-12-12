package gateway

// A call's headers, both ways (usrname1833 on Discord: 查看原始请求和原始响应的
// http头, for debugging what a capture would show): the client's request
// as it reached magpie, and each request magpie sent upstream for it —
// its method and address, the headers it went with, and the status,
// protocol and headers that came back. Recent calls and the Routing page
// open them beside the bodies, and the request archive keeps them.
//
// They cost a request one map copy each way, at most wire.HeaderTriesMost of
// them: nothing is masked, sorted or written as it goes. The secrets are
// taken out only when they are read (CallHeaders), by what each header is
// (redact.ScrubHeader): Authorization, x-api-key, cookies, any *-Token,
// *-Secret, *-Key a credential is in, and any value that is a Bearer or a
// key. Nothing is kept past the ring's 40 calls but in the archive, which
// keeps them masked, as it keeps everything.

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/privacy/redact"
	"github.com/yetone/magpie/internal/provider"
)

// headerLog is one call's headers, as they went: the client's, and each
// upstream request's.
type headerLog struct {
	mu    sync.Mutex
	in    http.Header
	tries []wire.HeaderTry
	more  int
}

// headerLogged gives each request a client makes of the gateway a log of
// its headers, the client's taken now, before a guard takes a key off
// them. A GET (a model list, a page) has none: it is no call.
func headerLogged(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			h.ServeHTTP(w, r)
			return
		}
		if _, ok := r.Context().Value(wire.HeaderLogKey{}).(*headerLog); ok {
			h.ServeHTTP(w, r) // a socket's turn, or one handed on inside
			return
		}
		l := &headerLog{in: r.Header.Clone()}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), wire.HeaderLogKey{}, l)))
	})
}

// headerLogOf is the log of the call ctx is for, nil when it keeps none.
func headerLogOf(ctx context.Context) *headerLog {
	l, _ := ctx.Value(wire.HeaderLogKey{}).(*headerLog)
	return l
}

// upstreamBegins notes req, about to go out for the call its context is
// for, and is to be told what came back for it. plugin names the plugin
// it is handed to, "" for one sent to its address. Its headers are taken
// now, as they go, before a transport under it can add to them.
func upstreamBegins(req *http.Request, plugin string) func(*http.Response, error) {
	l := headerLogOf(req.Context())
	if l == nil {
		return func(*http.Response, error) {}
	}
	t := wire.HeaderTry{Method: req.Method, URL: req.URL, Sent: req.Header.Clone(), Plugin: plugin, Start: time.Now()}
	if t.Sent == nil {
		t.Sent = http.Header{}
	}
	if req.Host != "" && req.URL != nil && req.Host != req.URL.Host {
		t.Sent.Set("Host", req.Host)
	}
	return func(res *http.Response, err error) {
		t.Took = time.Since(t.Start)
		if err != nil {
			t.Err = err.Error()
		} else if res != nil {
			t.Status, t.Proto, t.Got = res.StatusCode, res.Proto, res.Header.Clone()
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if len(l.tries) >= wire.HeaderTriesMost {
			l.more++
			return
		}
		l.tries = append(l.tries, t)
	}
}

func init() {
	// a plugin's account sends through the plugin, past the gateway's
	// transport (provider.Provider.Do)
	provider.SendsThroughPlugin = func(id string, req *http.Request) func(*http.Response, error) {
		return upstreamBegins(req, id)
	}
}

// Headers is c's headers both ways, masked, nil when none were kept (a
// call from before this, or one magpie made for itself).
func (c Call) Headers() *wire.CallHeaders {
	return c.headers.masked()
}

func (l *headerLog) masked() *wire.CallHeaders {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	tries := append([]wire.HeaderTry(nil), l.tries...)
	more := l.more
	l.mu.Unlock()
	// kept as each was answered: shown as each went
	slices.SortStableFunc(tries, func(a, b wire.HeaderTry) int { return a.Start.Compare(b.Start) })
	out := &wire.CallHeaders{Request: scrubHeaders(l.in), Upstream: make([]wire.UpstreamHeaders, 0, len(tries)), More: more}
	for _, t := range tries {
		u := wire.UpstreamHeaders{Method: t.Method, URL: scrubURL(t.URL), Plugin: t.Plugin, Request: scrubHeaders(t.Sent),
			Millis: t.Took.Milliseconds(), Status: t.Status, Proto: t.Proto, Error: redact.Scrub(t.Err)}
		if t.Got != nil {
			u.Response = scrubHeaders(t.Got)
		}
		out.Upstream = append(out.Upstream, u)
	}
	return out
}

// scrubURL is an address with what may be a secret in it taken out: a
// password, a key= in its query, a key in its path.
func scrubURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	c := *u
	c.User = nil
	c.Path, c.RawPath = redact.Scrub(c.Path), ""
	if c.RawQuery != "" {
		c.RawQuery = scrubQuery(c.RawQuery)
	}
	c.Fragment, c.RawFragment = "", ""
	return c.String()
}

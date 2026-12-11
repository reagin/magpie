package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/provider"
)

// A streamed turn to the ChatGPT backend (CodexBase/responses) goes over
// the backend's WebSocket, as Codex's own client sends it, and comes back
// to magpie's caller as the server-sent events the HTTP route answers with.
// On some networks a streamed HTTP reply from chatgpt.com is cut at about
// 120 s, before response.completed, while the same turn over the WebSocket
// runs to its end (brickhao on Discord: 120.7 s through magpie, 121.5 s
// over HTTP without it, both cut; 124.5 s and 131.4 s over the WebSocket,
// both whole). Codex itself still speaks HTTP to magpie, over loopback:
// it is the leg from magpie to the vendor that was cut.
//
// What goes on the socket is what Codex 0.16x sends there (codex-rs
// ResponseCreateWsRequest, build_websocket_headers): the handshake carries
// the turn's headers with OpenAI-Beta: responses_websockets=2026-02-06 and
// neither x-codex-turn-state nor the responses-lite header, which go in
// the message's client_metadata instead; the message is the HTTP body with
// "type":"response.create" ahead of it. Every event comes back a frame;
// codex.rate_limits and codex.response.metadata, which the HTTP route says
// in headers, are told in headers too (x-codex-*, x-codex-turn-state).
//
// Anything the socket can't do falls back to the HTTP request as it was:
// a refused handshake (and that host is spoken HTTP for codex.SocketShun),
// a connection limit, a body that isn't a streamed turn, and a socket
// that ends, or won't take the message, before any of the reply was
// handed on. That last one is Lamrfu's (Discord): chatgpt.com closed the
// socket 1009 (message too big) on a long conversation's turn, and the
// turn was a 502. Codex's own client sends a turn on a kept socket as a
// delta after previous_response_id, so its messages stay small; magpie
// does too (codex_socket_keep.go). A message as big as one refused 1009
// goes straight over HTTP to that host for codex.SocketShun (codex.TooBig).

// codexSocket sends a streamed turn to the ChatGPT backend over its
// WebSocket, and one to a Responses provider whose Socket is set over
// the same WebSocket at its Responses URL (#5781); every other request
// goes through next.
type codexSocket struct{ next http.RoundTripper }

func (t codexSocket) RoundTrip(req *http.Request) (*http.Response, error) {
	if codex.SocketOff.Load() || req.Method != http.MethodPost || req.GetBody == nil {
		return t.next.RoundTrip(req)
	}
	turn, shun := provider.SocketTurn(req)
	if !turn || (shun && codex.Shunned(req.URL.Host)) {
		return t.next.RoundTrip(req)
	}
	res, err := t.overSocket(req, shun, shun && provider.SocketRelay(req))
	if res != nil && res.StatusCode == http.StatusOK && res.Header.Get("Content-Type") == "" &&
		!provider.CodexTurnURL(req.URL) {
		// what a Responses provider's stream is said to be over HTTP;
		// chatgpt.com's turns go on as they always have
		res.Header.Set("Content-Type", "text/event-stream")
	}
	return res, err
}

// overSocket is RoundTrip for a turn that may go over the socket; shun
// says a refused handshake leaves the host to HTTP for a while, and relay
// that it is a relay's (provider.SocketRelay).
func (t codexSocket) overSocket(req *http.Request, shun, relay bool) (*http.Response, error) {
	overHTTP := false
	toSocket(req.Context())
	defer func() { sentOnSocket(req.Context(), !overHTTP) }()
	viaHTTP := func() (*http.Response, error) {
		if !overHTTP {
			toHTTP(req.Context())
		}
		overHTTP = true
		return t.next.RoundTrip(req)
	}
	body, ok := codexSocketMessage(req)
	copilot := provider.CopilotSocketTurn(req)
	if !ok || (copilot && !provider.CopilotSocketModel(fastjson.TopGet(body, "model").String())) {
		return viaHTTP()
	}
	create := codex.Create
	if copilot {
		initiator := "agent"
		if strings.EqualFold(req.Header.Get("X-Initiator"), "user") {
			initiator = "user"
		}
		create = func(body []byte) []byte { return codex.CopilotCreate(body, initiator) }
	}
	msg := create(body)
	var shape *codexTurnShape
	key := codex.KeepKey(req, body)
	if key == "" && copilot {
		// Copilot is sent no conversation's id: the conversation is how
		// it opens, as a delta goes only after the turn it carries on
		key = codex.KeepKeyOf(req, conversationID(req.Header, body), "")
	}
	if key != "" {
		if s, ok := codexShape(body); ok {
			shape = s
		} else {
			key = ""
		}
	}
	if k := codexKeepTake(key); k != nil && netproxy.FreshAsked(req.Context()) {
		// asked again on a connection of its own (FirstToken's one more
		// try): the kept socket may be the one that stalled
		k.close()
	} else if k != nil {
		send, after := msg, ""
		translated, _ := req.Context().Value(codex.TranslatedSocketInputKey{}).(bool)
		if relay && codex.DeltaLapsed(req.URL.Host) {
			// it answered a delta not as one lately: whole on its socket
		} else if d, ok := k.delta(body, shape, translated); ok {
			send = create(d)
			if relay {
				after = k.replyID
			}
		}
		if codex.MessageTooBig(req.URL.Host, len(send)) {
			k.close()
		} else {
			res, err := t.turn(req, k, send, shape, true, after)
			if !errors.Is(err, codex.ErrCodexSocketAgain) {
				return res, err
			}
		}
	}
	if codex.MessageTooBig(req.URL.Host, len(msg)) {
		return viaHTTP()
	}
	res, err := t.socket(req, msg, key, shape, shun, relay, copilot)
	if errors.Is(err, codex.ErrCodexSocketRelayError) {
		// a relay's socket answered a new turn with an error: HTTP
		// answers it, and a relay whose HTTP takes the turn it refused
		// is one whose socket isn't to be asked
		res, err := viaHTTP()
		if err == nil && res.StatusCode < 400 {
			codex.ShunCodexSocket(req.URL.Host, "an error frame its HTTP route answered", codex.RelayShun)
		}
		return res, err
	}
	if errors.Is(err, codex.ErrCodexSocketFallBack) {
		return viaHTTP()
	}
	return res, err
}

// codexSocketMessage is req's turn as the body of the socket's
// response.create message, and false for a body that isn't a streamed
// turn.
func codexSocketMessage(req *http.Request) ([]byte, bool) {
	rc, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	plain := rc
	if enc := req.Header.Get("Content-Encoding"); enc != "" {
		switch strings.ToLower(strings.TrimSpace(enc)) {
		case "zstd", "gzip", "x-gzip":
		default:
			return nil, false
		}
		d := &http.Request{Header: http.Header{"Content-Encoding": {enc}}, Body: rc}
		if plain, err = decodedBody(d); err != nil {
			return nil, false
		}
		defer plain.Close()
	}
	body, err := io.ReadAll(io.LimitReader(plain, defaultBodyLimit+1))
	if err != nil || len(body) > defaultBodyLimit {
		return nil, false
	}
	body = bytes.TrimSpace(body)
	if len(body) < 2 || body[0] != '{' || !gjson.ValidBytes(body) {
		return nil, false
	}
	if !fastjson.TopGet(body, "stream").Bool() || fastjson.TopGet(body, "type").Exists() {
		return nil, false
	}
	// what Codex says in a header over HTTP and in client_metadata here
	meta := map[string]string{}
	if v := req.Header.Get("X-Codex-Turn-State"); v != "" {
		meta["x-codex-turn-state"] = v
	}
	if strings.EqualFold(req.Header.Get("X-OpenAI-Internal-Codex-Responses-Lite"), "true") {
		meta["ws_request_header_x_openai_internal_codex_responses_lite"] = "true"
	}
	if len(meta) > 0 {
		return codex.WithClientMetadata(body, meta)
	}
	return body, true
}

// socket opens a socket for the turn and sends msg on it; one that
// carries on with key's conversation is kept for its next turn. A host
// that refuses the handshake is left to HTTP for a while when shun says
// so (a provider's Socket "on" never is).
func (t codexSocket) socket(req *http.Request, msg []byte, key string, shape *codexTurnShape, shun, relay, copilot bool) (*http.Response, error) {
	// the socket may outlive the request, kept for the next turn: only
	// the handshake ends with it
	ctx, cancel := context.WithCancel(context.WithoutCancel(req.Context()))
	stop := context.AfterFunc(req.Context(), cancel)
	timer := time.AfterFunc(codex.SocketDial, cancel)
	u := *req.URL
	k := &codexKept{key: key, host: u.Host, copilot: copilot, relay: relay, wire: &codex.Wire{}}
	c, hs, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{
		HTTPClient:      &http.Client{Transport: codex.WireTrip{Next: t.next, Wire: k.wire}, CheckRedirect: provider.KeepsCredentials},
		HTTPHeader:      codex.SocketHeaders(req, copilot),
		CompressionMode: websocket.CompressionNoContextTakeover,
		OnPongReceived:  func(context.Context, []byte) { k.hear() },
	})
	stopped := timer.Stop()
	going := stop()
	if err != nil {
		cancel()
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		switch {
		case !shun:
			// tried again next turn
		case hs == nil && relay:
			// a relay that never answers the handshake costs a turn
			// codex.SocketDial each time it is asked
			codex.ShunCodexSocket(u.Host, err.Error(), codex.RelayShun)
		case hs == nil:
			codex.ShunCodexSocket(u.Host, err.Error(), codex.SocketShun)
		case relay && (hs.StatusCode == http.StatusTooManyRequests || hs.StatusCode >= 500):
			codex.ShunCodexSocket(u.Host, hs.Status, codex.SocketShun)
		case relay:
			// a 401 too: a relay that answers HTTP with the same key
			// may answer the socket's path with anything
			codex.ShunCodexSocket(u.Host, hs.Status, codex.RelayShun)
		case hs.StatusCode == http.StatusUnauthorized || hs.StatusCode == http.StatusPaymentRequired ||
			hs.StatusCode == http.StatusTooManyRequests || hs.StatusCode >= 500:
			// the account's or a passing fault: HTTP says it as it is,
			// and the account rests on it. A 402 too: Copilot's quota
			// spent (copilotQuotaOut) is one account's, and shunning the
			// host sent every account there over HTTP for 10 minutes,
			// the spent one's socket tried again each time it ended
			// (plugins#2123)
		default:
			codex.ShunCodexSocket(u.Host, hs.Status, codex.SocketShun)
		}
		return nil, codex.ErrCodexSocketFallBack
	}
	if !stopped || !going {
		c.CloseNow()
		cancel()
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		return nil, codex.ErrCodexSocketFallBack
	}
	c.SetReadLimit(-1)
	header := http.Header{}
	for k, vs := range hs.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Connection", "Upgrade", "Content-Length", "Content-Type":
			continue
		}
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "Sec-Websocket-") {
			continue
		}
		header[k] = vs
	}
	k.c, k.cancel, k.header, k.opened = c, cancel, header, time.Now()
	k.start(ctx)
	return t.turn(req, k, msg, shape, false, "")
}

// turn sends msg on k and reads the frames ahead of the reply proper. On
// a kept socket (reused), whatever fails before the reply is handed on
// is codex.ErrCodexSocketAgain. after is the response a relay's delta was sent
// after: its reply is handed on only once response.created names it
// (provider.SocketRelay); one that doesn't is sent again whole.
func (t codexSocket) turn(req *http.Request, k *codexKept, msg []byte, shape *codexTurnShape, reused bool, after string) (*http.Response, error) {
	ended := func(err error) error {
		if req.Context().Err() != nil {
			return req.Context().Err()
		}
		err = codex.SocketEnded(k.host, len(msg), err)
		if reused {
			return codex.ErrCodexSocketAgain
		}
		return err
	}
	trace := codex.SocketTrace(req, reused)
	k.writing.Store(true)
	err := k.c.Write(req.Context(), websocket.MessageText, msg)
	k.writing.Store(false)
	if err != nil {
		k.close()
		return nil, ended(err)
	}
	if reused {
		// it waited since its last turn: a dead one is found now, while
		// the turn can still go on a new one
		k.probed()
	}
	wroteSocket(req.Context(), len(msg))
	if trace != nil && trace.WroteRequest != nil {
		trace.WroteRequest(httptrace.WroteRequestInfo{})
	}
	header := k.header.Clone()
	if reused {
		// the handshake's cookies were kept from its first turn; said
		// again on a later one they would put back what a reply since
		// changed (backend/codex/cookies.go)
		header.Del("Set-Cookie")
	}
	body := &codexSocketBody{ctx: req.Context(), k: k, shape: shape}
	for i := range codex.SocketPrelude {
		frame, err := body.frame()
		if i == 0 && err == nil && trace != nil && trace.GotFirstResponseByte != nil {
			trace.GotFirstResponseByte()
		}
		if err != nil {
			body.Close()
			// nothing of the reply has been handed on yet
			return nil, ended(err)
		}
		if frame == nil { // dropped
			continue
		}
		kind := fastjson.TopGet(frame, "type").String()
		switch kind {
		case "codex.rate_limits":
			codex.LimitHeaders(header, frame)
		case "codex.response.metadata":
			fastjson.TopGet(frame, "headers").ForEach(func(k, v gjson.Result) bool {
				if header.Get(k.String()) == "" {
					header.Set(k.String(), v.String())
				}
				return true
			})
		case "error":
			if reused {
				// previous_response_not_found, the connection limit, or
				// any other fault: a new socket answers for itself
				body.Close()
				return nil, codex.ErrCodexSocketAgain
			}
			if k.relay {
				body.Close()
				return nil, codex.ErrCodexSocketRelayError
			}
			// ahead of the reply: it stands for the HTTP route's status
			if res, fall := codex.SocketError(req, header, frame, k.copilot); fall || res != nil {
				body.Close()
				if fall {
					return nil, codex.ErrCodexSocketFallBack
				}
				return res, nil
			}
		}
		if after != "" && kind != "codex.rate_limits" && kind != "codex.response.metadata" &&
			(kind != "response.created" || fastjson.TopGet(frame, "response").Get("previous_response_id").String() != after) {
			// a relay that answers the new input alone as a whole
			// conversation: nothing has been handed on, and the turn goes
			// whole on a new socket
			body.Close()
			codex.DeltaIgnored(k.host)
			return nil, codex.ErrCodexSocketAgain
		}
		body.pending = append(body.pending, codex.SseEvent(kind, frame)...)
		if kind != "codex.rate_limits" && kind != "codex.response.metadata" {
			break
		}
	}
	return &http.Response{
		Status:        "200 OK",
		StatusCode:    http.StatusOK,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          body,
		ContentLength: -1,
		Request:       req,
	}, nil
}

// codexSocketBody is the socket's frames read as server-sent events.
type codexSocketBody struct {
	ctx    context.Context
	k      *codexKept
	shape  *codexTurnShape // nil: the socket isn't kept after the turn
	output []itemSum
	// sealed: which of output are reasoning items (codexKept.sealed)
	sealed  []bool
	pending []byte
	done    bool
	err     error
	closed  atomic.Bool
}

// frame is the socket's next frame, nil for one the reply leaves out.
func (b *codexSocketBody) frame() ([]byte, error) {
	if b.done {
		return nil, io.EOF
	}
	typ, data, err := b.k.next(b.ctx)
	if err != nil {
		b.done = true
		b.k.close()
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return nil, io.EOF
		}
		if b.closed.Load() {
			return nil, io.ErrClosedPipe
		}
		return nil, fmt.Errorf("codex websocket: %w", err)
	}
	if typ != websocket.MessageText {
		return nil, nil
	}
	data = bytes.TrimSpace(data)
	switch fastjson.TopGet(data, "type").String() {
	case "responsesapi.websocket_timing":
		return nil, nil
	case "response.output_item.done":
		if b.shape != nil {
			if sum, ok := codexReplyItem(data); ok {
				b.output = append(b.output, sum)
				b.sealed = append(b.sealed, fastjson.TopGet(data, "item").Get("type").String() == "reasoning")
			} else {
				b.shape = nil
			}
		}
	case "response.completed":
		b.done = true
		if id := fastjson.TopGet(data, "response").Get("id").String(); id != "" && b.shape != nil {
			// kept for the conversation's next turn, which may carry on
			// from this one
			b.k.fields, b.k.input = b.shape.fields, b.shape.sums
			b.k.output, b.k.sealed, b.k.replyID = b.output, b.sealed, id
			codexKeepPut(b.k)
		} else {
			b.k.closeNormally()
		}
	case "response.failed", "response.incomplete", "response.done", "error":
		b.done = true
		b.k.closeNormally()
	}
	return data, nil
}

func (b *codexSocketBody) Read(p []byte) (int, error) {
	for len(b.pending) == 0 {
		if b.err != nil {
			return 0, b.err
		}
		if b.done {
			return 0, io.EOF
		}
		frame, err := b.frame()
		if err != nil {
			if errors.Is(err, io.EOF) {
				// the backend ended the socket before the reply's end:
				// the stream is cut, as an HTTP reply cut short is
				err = io.ErrUnexpectedEOF
			}
			b.err = err
			continue
		}
		if frame != nil {
			b.pending = codex.SseEvent(fastjson.TopGet(frame, "type").String(), frame)
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}

// Close ends a turn read only in part, and its socket; a socket whose
// turn was read to its end is kept or closed already.
func (b *codexSocketBody) Close() error {
	if b.closed.Swap(true) {
		return nil
	}
	if !b.done {
		b.k.close()
	}
	return nil
}

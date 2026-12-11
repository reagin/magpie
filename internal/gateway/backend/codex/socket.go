package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// SocketOff turns the socket off: the gateway's tests' fakes of the
// ChatGPT backend speak HTTP, so TestMain sets it, and codex_socket_test
// clears it.
var SocketOff atomic.Bool

// SocketBeta is the OpenAI-Beta Codex's WebSocket handshake carries.
const SocketBeta = "responses_websockets=2026-02-06"

// SocketShun is how long a host that refused the handshake is
// spoken HTTP before it is tried again.
var SocketShun = 10 * time.Minute

// RelayShun is how long a relay (provider.SocketRelay) that refused
// the socket is spoken HTTP: most relays never take it (tried 11-21:
// DeepSeek 405, OpenRouter, AiHubMix and OpenCode Go 404), and asking
// every ten minutes cost each a refused handshake ahead of a turn. A
// passing fault (429, 5xx) is still SocketShun's.
var RelayShun = 6 * time.Hour

// codexDeltaLapse is how long a relay that answered a delta not as one
// (DeltaIgnored) is sent each turn whole, on its socket still.
var codexDeltaLapse = 24 * time.Hour

// SocketDial bounds the handshake, as Codex's own
// websocket_connect_timeout does.
var SocketDial = 30 * time.Second

// SocketPrelude is how many frames ahead of the reply proper are read
// for headers before the reply is handed on.
const SocketPrelude = 8

var (
	ShunMu sync.Mutex
	Shun   = map[string]time.Time{}
	// TooBig is the smallest message a host closed 1009 on, and
	// until when messages that big go to it over HTTP; under ShunMu.
	TooBig = map[string]tooBig{}
	// NoDelta is until when a relay's turns go whole
	// (DeltaIgnored); under ShunMu.
	NoDelta = map[string]time.Time{}
)

// DeltaIgnored notes that host answered a turn sent after
// previous_response_id without saying it followed that response, as a
// relay that drops the field would; its turns go whole for
// codexDeltaLapse.
func DeltaIgnored(host string) {
	ShunMu.Lock()
	_, was := NoDelta[host]
	NoDelta[host] = time.Now().Add(codexDeltaLapse)
	ShunMu.Unlock()
	if !was {
		log.Printf("codex: %s answered a turn after previous_response_id without naming it; its turns go whole for %s", host, codexDeltaLapse)
	}
}

func DeltaLapsed(host string) bool {
	ShunMu.Lock()
	defer ShunMu.Unlock()
	until, ok := NoDelta[host]
	if ok && time.Now().After(until) {
		delete(NoDelta, host)
		return false
	}
	return ok
}

type tooBig struct {
	size  int
	until time.Time
}

// MessageTooBig says whether a message of size bytes is as big as
// one host refused, and so goes over HTTP.
func MessageTooBig(host string, size int) bool {
	ShunMu.Lock()
	defer ShunMu.Unlock()
	tb, ok := TooBig[host]
	if ok && time.Now().After(tb.until) {
		delete(TooBig, host)
		return false
	}
	return ok && size >= tb.size
}

func refusedTooBig(host string, size int) {
	ShunMu.Lock()
	tb, was := TooBig[host]
	if !was || size < tb.size || time.Now().After(tb.until) {
		tb.size = size
	}
	tb.until = time.Now().Add(SocketShun)
	TooBig[host] = tb
	ShunMu.Unlock()
	if !was {
		log.Printf("codex: %s closed the WebSocket on a %d-byte turn as too big; turns that big go over HTTP for %s", host, size, SocketShun)
	}
}

func Shunned(host string) bool {
	ShunMu.Lock()
	defer ShunMu.Unlock()
	until, ok := Shun[host]
	if ok && time.Now().After(until) {
		delete(Shun, host)
		return false
	}
	return ok
}

func ShunCodexSocket(host string, why string, d time.Duration) {
	ShunMu.Lock()
	until, was := Shun[host]
	if t := time.Now().Add(d); !was || t.After(until) {
		Shun[host] = t
	}
	ShunMu.Unlock()
	if !was {
		log.Printf("codex: %s refused the WebSocket (%s); its turns go over HTTP for %s", host, why, d)
	}
}

type TranslatedSocketInputKey struct{}

var (
	// ErrCodexSocketFallBack says the turn goes over HTTP after all.
	ErrCodexSocketFallBack = errors.New("codex: over HTTP")
	// ErrCodexSocketAgain says a kept socket failed before the reply was
	// handed on, and the turn goes whole on a new one.
	ErrCodexSocketAgain = errors.New("codex: on a new socket")
	// ErrCodexSocketRelayError says a relay's new socket answered with
	// an error frame ahead of the reply: the turn goes over HTTP.
	ErrCodexSocketRelayError = errors.New("codex: a relay's error over HTTP")
)

// Create is body, a JSON object, as a response.create message.
func Create(body []byte) []byte {
	rest := bytes.TrimSpace(body[1:])
	out := make([]byte, 0, len(body)+32)
	out = append(out, `{"type":"response.create"`...)
	if len(rest) > 0 && rest[0] != '}' {
		out = append(out, ',')
	}
	return append(out, rest...)
}

// CopilotCreate is body, a JSON object, as Copilot's response.create
// message: without stream, and with whether the user or the agent asked
// the turn (initiator, said in X-Initiator over HTTP), as Copilot Chat
// sends it (chatWebSocketManager.ts sendRequest).
func CopilotCreate(body []byte, initiator string) []byte {
	who, _ := json.Marshal(initiator)
	out := make([]byte, 0, len(body)+48)
	out = append(out, `{"type":"response.create","initiator":`...)
	out = append(out, who...)
	gjson.ParseBytes(body).ForEach(func(k, v gjson.Result) bool {
		switch k.String() {
		case "stream", "type", "initiator":
			return true
		}
		out = append(out, ',')
		out = append(out, k.Raw...)
		out = append(out, ':')
		out = append(out, v.Raw...)
		return true
	})
	return append(out, '}')
}

// WithoutClientMetadata is body with key gone from its client_metadata,
// every other byte as it was, and body itself when it has no such key.
func WithoutClientMetadata(body []byte, key string) []byte {
	cm := fastjson.TopGet(body, "client_metadata")
	if !cm.IsObject() || cm.Index <= 0 || !cm.Get(gjson.Escape(key)).Exists() {
		return body
	}
	have := map[string]any{}
	if json.Unmarshal([]byte(cm.Raw), &have) != nil {
		return body
	}
	delete(have, key)
	raw, err := json.Marshal(have)
	if err != nil {
		return body
	}
	out := make([]byte, 0, len(body))
	out = append(out, body[:cm.Index]...)
	out = append(out, raw...)
	return append(out, body[cm.Index+len(cm.Raw):]...)
}

// WithClientMetadata is body with meta's keys set in its client_metadata,
// every other byte as it was.
func WithClientMetadata(body []byte, meta map[string]string) ([]byte, bool) {
	cm := fastjson.TopGet(body, "client_metadata")
	have := map[string]any{}
	if cm.Exists() && cm.Type != gjson.Null {
		if !cm.IsObject() || json.Unmarshal([]byte(cm.Raw), &have) != nil {
			return nil, false
		}
	}
	for k, v := range meta {
		if _, ok := have[k]; !ok {
			have[k] = v
		}
	}
	raw, err := json.Marshal(have)
	if err != nil {
		return nil, false
	}
	if cm.Exists() && cm.Index > 0 {
		out := make([]byte, 0, len(body)+len(raw))
		out = append(out, body[:cm.Index]...)
		out = append(out, raw...)
		return append(out, body[cm.Index+len(cm.Raw):]...), true
	}
	end := bytes.LastIndexByte(body, '}')
	out := make([]byte, 0, len(body)+len(raw)+20)
	out = append(out, bytes.TrimRight(body[:end], " \t\r\n")...)
	if out[len(out)-1] != '{' {
		out = append(out, ',')
	}
	out = append(out, `"client_metadata":`...)
	out = append(out, raw...)
	return append(out, '}'), true
}

// SocketHeaders are req's headers as the handshake carries them.
// Copilot's carries no OpenAI-Beta, as Copilot Chat's
// (createResponsesWebSocket in @vscode/copilot-api), and no X-Initiator,
// which each turn's message says.
func SocketHeaders(req *http.Request, copilot bool) http.Header {
	h := http.Header{}
	for k, vs := range req.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Content-Type", "Content-Length", "Content-Encoding", "Accept", "Accept-Encoding",
			"X-Idempotency-Key", "Idempotency-Key", "X-Codex-Turn-State",
			"X-Openai-Internal-Codex-Responses-Lite", "Host", "Openai-Beta":
			continue
		}
		if HopHeader(k) || strings.HasPrefix(http.CanonicalHeaderKey(k), "Sec-Websocket-") {
			continue
		}
		if copilot && http.CanonicalHeaderKey(k) == "X-Initiator" {
			continue
		}
		h[k] = vs
	}
	if !copilot {
		h.Set("OpenAI-Beta", SocketBeta)
	}
	return h
}

// SocketTrace tells req's client trace (TryNet, the usage record's
// split) of the turn going out on the socket, as Go's client tells it of
// an HTTP request: a turn on a kept socket is a request on an open
// connection, which has no handshake of its own, and the frames' first is
// the reply's first byte. Without it a kept socket's turn, nearly every
// Codex turn after a conversation's first, wrote no request the trace
// saw, and the Routing page's "Where the time went" said only its
// masking (buhaodeshiyehao on X, Codex through Lody). On a new socket
// the handshake went through the client and the trace has its DNS,
// connect and TLS; the socket is the connection, got once the handshake
// is answered, so the handshake's round trip is the wait for it. The
// caller tells it WroteRequest once the message is written, and
// GotFirstResponseByte at the first frame.
func SocketTrace(req *http.Request, reused bool) *httptrace.ClientTrace {
	trace := httptrace.ContextClientTrace(req.Context())
	if trace == nil {
		return nil
	}
	if reused && trace.GetConn != nil {
		trace.GetConn(req.URL.Host)
	}
	if trace.GotConn != nil {
		trace.GotConn(httptrace.GotConnInfo{Reused: reused})
	}
	return trace
}

// SocketEnded is the turn going over HTTP after the socket ended,
// or failed to take the message, before any of the reply was handed on:
// whatever the close (1009 message too big, 1011, 1012, 1013, a dropped
// connection, a normal close with no reply), nothing has reached the
// caller and the backend has begun no reply, so the same body is asked
// over HTTP, which answers as the route does. A 1009 is remembered for
// that host (refusedTooBig).
func SocketEnded(host string, size int, err error) error {
	if websocket.CloseStatus(err) == websocket.StatusMessageTooBig {
		refusedTooBig(host, size)
	}
	return ErrCodexSocketFallBack
}

// SocketError is the HTTP reply an error frame that comes ahead of
// the reply stands for, and true when the turn is to go over HTTP
// instead; neither for one the stream carries on with.
func SocketError(req *http.Request, header http.Header, frame []byte, copilot bool) (*http.Response, bool) {
	code := fastjson.TopGet(frame, "error").Get("code").String()
	if code == "websocket_connection_limit_reached" {
		return nil, true
	}
	status := int(fastjson.TopGet(frame, "status").Int())
	if status == 0 {
		status = int(fastjson.TopGet(frame, "status_code").Int())
	}
	if status < 400 || status > 599 {
		// Copilot's error frames name no status
		// ({"type":"error","error":{"code":"bad_request",...}}): the
		// turn is asked over HTTP, whose reply has the status the
		// account's resting and retries read
		return nil, copilot
	}
	h := header.Clone()
	for _, path := range []string{"headers", "error.headers"} {
		gjson.GetBytes(frame, path).ForEach(func(k, v gjson.Result) bool {
			h.Set(k.String(), v.String())
			return true
		})
	}
	h.Set("Content-Type", "application/json")
	var b []byte
	if e := fastjson.TopGet(frame, "error"); e.IsObject() {
		b = []byte(`{"error":` + e.Raw + `}`)
	} else {
		b = frame
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode:    status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(b)),
		ContentLength: int64(len(b)),
		Request:       req,
	}, false
}

// LimitHeaders tells a codex.rate_limits event in the x-codex-*
// headers the HTTP route carries (codex-api's parse_rate_limit_for_limit),
// each only where the handshake didn't say it already.
func LimitHeaders(h http.Header, frame []byte) {
	ev := gjson.ParseBytes(frame)
	name := ev.Get("metered_limit_name").String()
	if name == "" {
		name = ev.Get("limit_name").String()
	}
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "_", "-")
	if name == "" {
		name = "codex"
	}
	set := func(k, v string) {
		if v != "" && h.Get(k) == "" {
			h.Set(k, v)
		}
	}
	num := func(r gjson.Result) string {
		if !r.Exists() || r.Type != gjson.Number {
			return ""
		}
		return strconv.FormatFloat(r.Float(), 'f', -1, 64)
	}
	if p := ev.Get("plan_type").String(); p != "" {
		set("x-codex-plan-type", p)
	}
	for _, which := range []string{"primary", "secondary"} {
		w := ev.Get("rate_limits." + which)
		if !w.IsObject() {
			continue
		}
		pre := "x-" + name + "-" + which + "-"
		set(pre+"used-percent", num(w.Get("used_percent")))
		set(pre+"window-minutes", num(w.Get("window_minutes")))
		set(pre+"reset-at", num(w.Get("reset_at")))
		set(pre+"reset-after-seconds", num(w.Get("reset_after_seconds")))
	}
	if cr := ev.Get("credits"); cr.IsObject() {
		tf := func(r gjson.Result) string {
			if r.Type == gjson.True {
				return "True"
			}
			if r.Type == gjson.False {
				return "False"
			}
			return ""
		}
		set("x-codex-credits-has-credits", tf(cr.Get("has_credits")))
		set("x-codex-credits-unlimited", tf(cr.Get("unlimited")))
		if b := cr.Get("balance"); b.Exists() && b.Type != gjson.Null {
			set("x-codex-credits-balance", b.String())
		}
	}
}

// SseEvent is a frame as the HTTP route sends it.
func SseEvent(kind string, frame []byte) []byte {
	if bytes.ContainsAny(frame, "\r\n") {
		var b bytes.Buffer
		if json.Compact(&b, frame) == nil {
			frame = b.Bytes()
		}
	}
	out := make([]byte, 0, len(kind)+len(frame)+18)
	if kind != "" {
		out = append(out, "event: "...)
		out = append(out, kind...)
		out = append(out, '\n')
	}
	out = append(out, "data: "...)
	out = append(out, frame...)
	return append(out, "\n\n"...)
}

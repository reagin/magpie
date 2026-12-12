package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// SocketOriginKey holds the request a socket was opened with.
type SocketOriginKey struct{}

type SocketOrigin struct {
	Ctx context.Context // the request's own, before any guard's
	Req *http.Request   // as it arrived: URL, Host, RemoteAddr, headers
	Via http.Handler    // where it arrived, which each turn goes through
}

// WantsSocket: r asks for a WebSocket.
func WantsSocket(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// SocketEntry is where a request reaches the gateway (Front, Handler): a
// socket's turns are sent through it again, as they arrived.
func SocketEntry(next http.Handler) http.Handler {
	var self http.Handler
	self = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if WantsSocket(r) && r.Context().Value(SocketOriginKey{}) == nil {
			o := &SocketOrigin{Ctx: r.Context(), Req: r.Clone(r.Context()), Via: self}
			r = r.WithContext(context.WithValue(r.Context(), SocketOriginKey{}, o))
		}
		next.ServeHTTP(w, r)
	})
	return self
}

const (
	// SocketKeep is how many replies a socket holds: Codex names only the
	// last, and a warmup's before its first turn
	SocketKeep = 2
	// SocketErrMax is the most of an error reply sent on
	SocketErrMax = 1 << 20
)

// HeldTurn is one reply a socket holds: the conversation up to and
// with it.
type HeldTurn struct {
	ID    string
	Items []json.RawMessage
}

type SocketMsg struct {
	Data []byte
	Err  error
}

func InterruptReply(kind, id string) []byte {
	b, _ := json.Marshal(map[string]string{"type": kind, "response_id": id})
	return b
}

// SocketTurnRun is what a turn in flight has said so far.
type SocketTurnRun struct {
	Mu            sync.Mutex
	Ids           []string // the response ids it gave
	Cut           bool     // its reply ended before its end
	InterruptedID string   // an explicitly accepted interrupt, not a client disconnect
}

func (t *SocketTurnRun) Interrupt(id string) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	for _, have := range t.Ids {
		if have == id {
			t.InterruptedID = id
			return true
		}
	}
	return false
}

// InterruptedCalls is what an interrupted reply leaves of its delivered
// items (#8430): the tool calls the client may have run, whose results
// its next turn can name, and the reasoning items before the last of them,
// which a call is replayed with as a turn that wasn't interrupted has it
// (OpenAI refuses a call without its reasoning item). The reply's message
// output was discarded, and is not replayed.
func InterruptedCalls(items []json.RawMessage) []json.RawMessage {
	isCall := func(item json.RawMessage) bool {
		return strings.HasSuffix(fastjson.TopGet(item, "type").String(), "_call") && fastjson.TopGet(item, "call_id").String() != ""
	}
	last := -1
	for i, item := range items {
		if isCall(item) {
			last = i
		}
	}
	var kept []json.RawMessage
	for _, item := range items[:last+1] {
		if isCall(item) || fastjson.TopGet(item, "type").String() == "reasoning" {
			kept = append(kept, item)
		}
	}
	return kept
}

// OwnItems are items copied into one buffer of their own.
func OwnItems(items []json.RawMessage) []json.RawMessage {
	n := 0
	for _, it := range items {
		n += len(it)
	}
	buf := make([]byte, 0, n)
	out := make([]json.RawMessage, len(items))
	for i, it := range items {
		buf = append(buf, it...)
		out[i] = buf[len(buf)-len(it) : len(buf) : len(buf)]
	}
	return out
}

// SocketTurnBody, set by the tests, is handed each body a turn is served
// with, to see that nothing keeps it once the turn is over.
var SocketTurnBody func(body []byte)

// TurnBody is json.Marshal(q) with input, as json.Marshal writes it, for
// q's input, written once into a slice of about its size. A turn wrote
// its conversation with json.Marshal twice, the list and then q around
// it, through encoding/json's scanner a byte at a time and a buffer that
// doubles and is copied out: about five copies of a long conversation on
// every turn, the garbage that sets the peak (marshalRaw has the rest).
func TurnBody(q map[string]json.RawMessage, input []json.RawMessage) ([]byte, error) {
	q["input"] = nil
	n := 2
	keys := make([]string, 0, len(q))
	for k, raw := range q {
		n += len(k) + escapedSize(raw) + 4
		keys = append(keys, k)
	}
	for _, raw := range input {
		n += escapedSize(raw) + 1
	}
	slices.Sort(keys)
	dst := make([]byte, 0, n)
	dst = append(dst, '{')
	ok := true
	for i, k := range keys {
		if i > 0 {
			dst = append(dst, ',')
		}
		if dst, ok = fastjson.AppendKey(dst, k, true); !ok {
			break
		}
		dst = append(dst, ':')
		if k != "input" {
			if dst, ok = fastjson.AppendRaw(dst, q[k], true); !ok {
				break
			}
			continue
		}
		if input == nil {
			dst = append(dst, "null"...)
			continue
		}
		dst = append(dst, '[')
		for j, raw := range input {
			if j > 0 {
				dst = append(dst, ',')
			}
			if dst, ok = fastjson.AppendRaw(dst, raw, true); !ok {
				break
			}
		}
		if !ok {
			break
		}
		dst = append(dst, ']')
	}
	if ok {
		return append(dst, '}'), nil
	}
	// a value encoding/json refuses: it says why
	in, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	q["input"] = in
	return json.Marshal(q)
}

// escapedSize is about what fastjson.AppendRaw writes of raw: its length, and
// the five bytes each <, > and & grows by as \u003c and the like. Code
// is full of them, and a slice that grows doubles.
func escapedSize(raw []byte) int {
	return len(raw) + 5*(bytes.Count(raw, []byte("<"))+bytes.Count(raw, []byte(">"))+bytes.Count(raw, []byte("&")))
}

// SocketPostBody owns the serialized turn. GetBody reads the same immutable bytes with an independent cursor.
type SocketPostBody struct{ *bytes.Buffer }

func (SocketPostBody) Close() error { return nil }

// CodexLimitsFrame is the codex.rate_limits event the x-codex-* headers
// of a reply say (codex.LimitHeaders, the other way), nil for none.
func CodexLimitsFrame(h http.Header) []byte {
	windows := map[string]any{}
	for _, which := range []string{"primary", "secondary"} {
		used := h.Get("x-codex-" + which + "-used-percent")
		p, err := strconv.ParseFloat(used, 64)
		if err != nil {
			continue
		}
		w := map[string]any{"used_percent": p}
		if v, err := strconv.ParseInt(h.Get("x-codex-"+which+"-window-minutes"), 10, 64); err == nil {
			w["window_minutes"] = v
		}
		if v, err := strconv.ParseInt(h.Get("x-codex-"+which+"-reset-at"), 10, 64); err == nil {
			w["reset_at"] = v
		}
		windows[which] = w
	}
	if len(windows) == 0 {
		return nil
	}
	ev := map[string]any{"type": "codex.rate_limits", "rate_limits": windows}
	if p := h.Get("x-codex-plan-type"); p != "" {
		ev["plan_type"] = p
	}
	has, unl := h.Get("x-codex-credits-has-credits"), h.Get("x-codex-credits-unlimited")
	if has != "" && unl != "" {
		cr := map[string]any{"has_credits": strings.EqualFold(has, "true"), "unlimited": strings.EqualFold(unl, "true")}
		if b := h.Get("x-codex-credits-balance"); b != "" {
			cr["balance"] = b
		}
		ev["credits"] = cr
	}
	b, _ := json.Marshal(ev)
	return b
}

// WithModelsEtag is a codex.response.metadata event with its
// x-models-etag set to v, every other member as it was.
func WithModelsEtag(data []byte, v string) ([]byte, bool) {
	var top map[string]json.RawMessage
	var h map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil || json.Unmarshal(top["headers"], &h) != nil {
		return nil, false
	}
	h["x-models-etag"], _ = json.Marshal(v)
	top["headers"], _ = json.Marshal(h)
	b, err := json.Marshal(top)
	return b, err == nil
}

package gateway

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// cutMidReply is what a stream whose read failed mid-reply is ended with:
// the connection lost, said in so many words. Go's own "unexpected EOF"
// (every stream on an HTTP/2 connection that dropped ends so) was taken by
// dsh's pi-ai for an error it doesn't retry, and the turn failed (#470).
func cutMidReply(name string, err error) string {
	return name + ": connection lost mid-reply (" + err.Error() + ")"
}

// noteSaidStatus carries the status a relayed stream's error frame named
// for itself onto the try's writer (#4855), for the routing loop and
// restAfter to read (namedStatusHeader); the client never sees it. A
// try the holdWriter failed on the error event, as the agent's protocol
// says it (with no status: read from its words, 502 for most), fails as
// that status: agy-cli's 403 for an account Google suspended was a 502
// that passes, and every account was asked again round after round
// (plugins#1563).
func noteSaidStatus(w http.ResponseWriter, status int) {
	if h, ok := w.(*holdWriter); ok {
		h.note(namedStatusHeader, strconv.Itoa(status))
		h.mu.Lock()
		if h.failure != 0 && !h.refused {
			h.failure = status
		}
		h.mu.Unlock()
	}
}

// streamFailure is an error event ending a stream in proto, as each
// protocol's own server sends one mid-reply.
func streamFailure(proto provider.Protocol, msg string) []byte {
	return streamFailureAt(proto, msg, respTail{})
}

// streamFailureAt is streamFailure after what a Responses stream said of
// its response (tail). A response.failed is a whole Response, as OpenAI's
// own is: Grok Build reads it as async-openai's, which needs the
// response's id, created_at, model and output, and the event's
// sequence_number (one without created_at was "serialization error:
// missing field `created_at`", plugins#852). The response is the one the
// stream began, numbered after its last event.
func streamFailureAt(proto provider.Protocol, msg string, tail respTail) []byte {
	var name string
	var v map[string]any
	switch proto {
	case provider.Chat:
		v = map[string]any{"error": map[string]any{"message": msg, "type": "api_error"}}
	case provider.Responses:
		name = "response.failed"
		id := cmp.Or(tail.id, "resp_"+wire.NewID())
		created := tail.created
		if created <= 0 {
			created = time.Now().Unix()
		}
		v = map[string]any{"type": name, "sequence_number": tail.next, "response": map[string]any{
			"id": id, "object": "response", "created_at": created, "status": "failed",
			"model": tail.model, "output": []any{}, "parallel_tool_calls": true, "tool_choice": "auto", "tools": []any{},
			"error": map[string]any{"code": "server_error", "message": msg}}}
	case provider.Gemini:
		// Gemini's own mid-stream error, as geminiEncoder writes it: a
		// data line alone, Google's SDK reads no event names
		v = map[string]any{"error": map[string]any{"code": 502, "message": msg, "status": "UNAVAILABLE"}}
	default:
		name = "error"
		v = map[string]any{"type": name, "error": map[string]any{"type": "api_error", "message": msg}}
	}
	b, _ := json.Marshal(v)
	var out []byte
	if name != "" {
		out = append(out, "event: "+name+"\n"...)
	}
	out = append(out, "data: "...)
	out = append(out, b...)
	return append(out, "\n\n"...)
}

// eventStream reports whether a reply is server-sent events. The header
// says so for most vendors; where it doesn't, the body's first bytes
// decide, and the header is set right for whoever reads it. The ChatGPT
// backend sends no type at all, and a vendor's stream may come under
// another one (application/octet-stream, application/json): read as a
// whole reply, it reached the agent only at its end, its thinking all at
// once (uk.jent on Discord: MiniMax Code to Grok Build, "Thought for
// 0.0s"). A JSON or binary body never begins with a line of an event
// stream.
func eventStream(res *http.Response) (io.Reader, bool) {
	// an error the upstream wrote as a JSON line of its own goes on as
	// the data event it means (sseio.BareErrors): to a decoder, a sniffer and
	// a client the stream is relayed to alike
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		return sseio.BareErrors(res.Body), true
	}
	br := bufio.NewReaderSize(res.Body, 4<<10)
	head, _ := br.Peek(16)
	if eventsStart(bytes.TrimLeft(head, " \t\r\n")) {
		res.Header.Set("Content-Type", "text/event-stream")
		return sseio.BareErrors(br), true
	}
	return br, false
}

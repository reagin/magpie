package gateway

import (
	"bytes"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// responsesEnumTidy keeps events outside the Responses enum out of a reply
// to a client that isn't Codex. A client with a closed event enum reads one
// and gives up on the whole turn; Codex has names for the backend's own
// events and reads its limits from them, so its own request still gets every
// event as it came.
type responsesEnumTidy struct {
	buf []byte
}

func (t *responsesEnumTidy) write(b []byte) []byte {
	t.buf = append(t.buf, b...)
	out, rest := sseio.TidyEvents(t.buf, t.event)
	t.buf = rest
	return out
}

func (t *responsesEnumTidy) flush() []byte {
	b := t.buf
	t.buf = nil
	return b
}

// event is one whole SSE event, dropped when it is outside the enum. A
// keepalive goes on as an SSE comment, which every client skips, so a quiet
// upstream's heartbeat still keeps the client's idle timer from running out.
func (t *responsesEnumTidy) event(ev []byte) []byte {
	if responsesEnumAllowed(ev) {
		return ev
	}
	if sseEventName(ev) == "keepalive" {
		return []byte(": keepalive\n\n")
	}
	return nil
}

// responsesEnumAllowed says an event may go to a Responses client: its SSE
// name, or the type its data carries where the stream names none, is in the
// enum. A frame with neither is a comment or a blank separator, not an
// event, and goes as it is.
func responsesEnumAllowed(ev []byte) bool {
	name := sseEventName(ev)
	if name == "" {
		return true
	}
	_, ok := wire.ResponsesEnum[name]
	return ok
}

// sseEventName is a frame's `event:` name, else the `type` its data carries,
// else "".
func sseEventName(ev []byte) string {
	for _, line := range bytes.Split(ev, []byte("\n")) {
		v, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte("event:"))
		if !ok {
			continue
		}
		return strings.TrimSpace(string(v))
	}
	data := sseio.EventData(ev)
	if len(data) == 0 {
		return ""
	}
	return fastjson.TopGet(data, "type").String()
}

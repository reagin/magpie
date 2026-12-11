package gateway

import (
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// The hub's event stream: Streamable HTTP's GET, which an MCP client
// opens after initialize for what the server says unasked. The hub says
// one thing there, notifications/tools/list_changed, whenever its
// Version changes, so a client lists its tools again: an agent sees a
// server added in the Library without starting again, and a magpie that
// has this one as a Remote magpie (library/bridge_mcp.go) lists this
// router's tools again rather than keep the ones it listed first, which
// it did until it was restarted (jjiabdhhdhjiann on X).

// hubEvents holds the hub's event stream open: a list_changed whenever
// the hub's Version changes, a comment every mcpserver.HubBeat. It ends when the
// client goes or the gateway stops serving (streamsEnding).
func (s *Server) hubEvents(w http.ResponseWriter, r *http.Request) {
	changes, stop := mcpserver.HubWatch()
	defer stop()
	rc := http.NewResponseController(w)
	defer rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	if id := r.Header.Get("Mcp-Session-Id"); id != "" {
		h.Set("Mcp-Session-Id", id)
	}
	w.WriteHeader(http.StatusOK)
	send := func(text string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(w, text); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send(": magpie\n\n") {
		return
	}
	beat := time.NewTicker(mcpserver.HubBeat)
	defer beat.Stop()
	for {
		var text string
		select {
		case <-r.Context().Done():
			return
		case <-s.streamsEnding():
			return
		case <-changes:
			text = mcpserver.HubListChanged
		case <-beat.C:
			text = ": \n\n"
		}
		if !send(text) {
			return
		}
	}
}

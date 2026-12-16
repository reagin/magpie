package gateway

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/provider"
)

func TestTranslatedResponsesTurnsReplaceChatPlaceholderIDs(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "stream"}[stream], func(t *testing.T) {
			turn := func() string {
				t.Helper()
				req := &Request{Request: ir.Request{Model: "model", Stream: stream}}
				var usage ir.Usage
				rec := httptest.NewRecorder()
				if stream {
					enc := encoder(provider.Responses, sseio.NewWriter(rec), req, &usage)
					enc.event(ir.Event{Kind: ir.KStart, MsgID: "chatcmpl"})
					enc.event(ir.Event{Kind: ir.KText, Text: "answer"})
					enc.finish()
				} else {
					res := ir.Result{ID: "chatcmpl", Parts: []ir.Part{{Kind: ir.Text, Text: "answer"}}}
					rec.Write(renderUsage(provider.Responses, res, req, &usage))
				}
				id := clientResponseID(t, provider.Responses, rec.Body.String(), stream)
				if !strings.HasPrefix(id, "resp_") || usage.ResponseID != id {
					t.Fatalf("client ID %q, recorded ID %q", id, usage.ResponseID)
				}
				return id
			}
			if first, second := turn(), turn(); first == second {
				t.Fatalf("two turns share client ID %q", first)
			}
		})
	}
}

func TestRelayResponsesUseHTTPByDefault(t *testing.T) {
	socketOn(t)
	f := &fakeSocketBackend{keep: true, whole: true}
	f.frames = keptReply(f)
	asked := httpsAt(t, f, "relay", "relay.example", "")
	relayPost(t, keptTurn("conv-1", "relay/m1", userPing))
	relayPost(t, keptTurn("conv-1", "relay/m1", userPing, asstPong, userAgain))
	if posts, sockets := f.counts(); posts != 2 || sockets != 0 || asked.Load() != 0 {
		t.Fatalf("%d HTTP posts, %d socket turns on %d handshakes; want HTTP alone", posts, sockets, asked.Load())
	}
}

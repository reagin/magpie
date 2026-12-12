package gateway

import (
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// stillClock holds wire.NewID's clock on one instant for the test, as Windows'
// clock does for up to 15.6ms.
func stillClock(t *testing.T) {
	at := time.Unix(1790000000, 0)
	wire.IDClock = func() time.Time { return at }
	t.Cleanup(func() { wire.IDClock = time.Now })
}

// Gemini (Code Assist) names no id for its function calls, so the gateway
// makes them up. Two parallel calls in one chunk must still get two ids, or
// the client cannot tell their results apart.
func TestCodeAssistParallelCallsGetDistinctIDs(t *testing.T) {
	stillClock(t)
	chunk := `{"response":{"candidates":[{"content":{"role":"model","parts":[` +
		`{"functionCall":{"name":"read","args":{"path":"a"}}},` +
		`{"functionCall":{"name":"read","args":{"path":"b"}}},` +
		`{"functionCall":{"name":"read","args":{"path":"c"}}}]},"finishReason":"STOP"}]}}`
	var col ir.Collector
	d := &codeAssistDecoder{}
	if err := d.decode(chunk, col.Add); err != nil {
		t.Fatal(err)
	}
	res := col.Finish()
	seen := map[string]bool{}
	for _, p := range res.Parts {
		if p.Kind != ir.ToolCall {
			continue
		}
		if seen[p.ID] {
			t.Fatalf("two tool calls share the id %q: %+v", p.ID, res.Parts)
		}
		seen[p.ID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("got %d distinct calls, want 3", len(seen))
	}
}

func TestNewIDUnique(t *testing.T) {
	stillClock(t)
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := wire.NewID()
		if seen[id] {
			t.Fatalf("newID repeated %q after %d calls", id, i)
		}
		seen[id] = true
	}
}

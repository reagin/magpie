package fastjson

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/gwtest"
)

// Only a request's own body is shared: bytes Decode is handed from
// anywhere else — a buffer a stream fills again — are copied, so a raw
// value outlives what is written over them.
func TestDecodeJSONCopiesWhatIsNotHeld(t *testing.T) {
	buf := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("x", MemoMin) + `"}]}`)
	var q struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := Decode(buf, &q); err != nil {
		t.Fatal(err)
	}
	want := string(q.Messages[0])
	copy(buf, bytes.Repeat([]byte("y"), len(buf)))
	if string(q.Messages[0]) != want {
		t.Fatal("a raw value decoded from bytes not held changed with them")
	}
}

// heldBodies is bounded: requests whose context never ends, or more than
// heldBodiesMost at once, go without sharing rather than growing the list.
func TestHeldBodiesBounded(t *testing.T) {
	before := HeldCount()
	Hold(context.Background(), gwtest.PromptBody(t.Name()))
	if HeldCount() != before {
		t.Fatal("a body whose context never ends was held")
	}
	ctx, done := context.WithCancel(context.Background())
	defer done()
	for i := range heldBodiesMost + 10 {
		Hold(ctx, gwtest.PromptBody(t.Name()+string(rune('a'+i%26))))
	}
	if n := HeldCount(); n > heldBodiesMost {
		t.Fatalf("%d bodies held, past %d", n, heldBodiesMost)
	}
	done()
	for deadline := time.Now().Add(5 * time.Second); HeldCount() > before; {
		if time.Now().After(deadline) {
			t.Fatalf("%d bodies still held after their requests ended", HeldCount()-before)
		}
		time.Sleep(time.Millisecond)
	}
}

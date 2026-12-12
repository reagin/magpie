package gateway

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"unsafe"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// mergeTurnsAppended is wire.MergeTurns as it was: each joined message's parts
// appended onto the run's first message's.
func mergeTurnsAppended(msgs []ir.Message) []ir.Message {
	var out []ir.Message
	for _, m := range msgs {
		if n := len(out); n > 0 && out[n-1].Role == m.Role && (m.Role == "user" || m.Role == "assistant") {
			at := len(out[n-1].Parts)
			out[n-1].Parts = append(out[n-1].Parts, m.Parts...)
			if m.Role == "user" && len(m.Parts) > 0 && !slices.ContainsFunc(m.Parts, wire.IsResult) && slices.ContainsFunc(out[n-1].Parts[:at], wire.IsResult) {
				out[n-1].Parts[at].Opens = true
			}
			continue
		}
		out = append(out, m)
	}
	return out
}

// cloneMessages is msgs with every Parts a slice of its own, nil kept nil,
// and spare room past its length so an append onto it can write in place.
func cloneMessages(msgs []ir.Message) []ir.Message {
	if msgs == nil {
		return nil
	}
	out := make([]ir.Message, len(msgs))
	for i, m := range msgs {
		out[i].Role = m.Role
		if m.Parts != nil {
			out[i].Parts = append(make([]ir.Part, 0, len(m.Parts)+2), m.Parts...)
		}
	}
	return out
}

// wire.MergeTurns joins messages as appending them did: the same messages,
// parts and opens marks, for runs of every role, parts nil, empty or
// many, tool results before a user's text or among it, and messages a
// caller left room to append into. And it writes nothing into msgs.
func TestMergeTurnsAsAppended(t *testing.T) {
	roles := []string{"user", "assistant", "system", "developer", "tool"}
	kinds := []ir.Kind{ir.Text, ir.ToolResult, ir.ToolCall, ir.Thinking}
	rng := rand.New(rand.NewPCG(1, 2))
	cases := [][]ir.Message{nil, {}, {{Role: "user"}}, {{Role: "user"}, {Role: "user"}},
		{{Role: "user", Parts: []ir.Part{}}, {Role: "user"}},
		{{Role: "user"}, {Role: "user", Parts: []ir.Part{}}},
		{{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult}}}, {Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: "next"}}}},
		{{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult}}}, {Role: "user"}, {Role: "user", Parts: []ir.Part{{Kind: ir.Text}, {Kind: ir.ToolResult}}}},
	}
	for range 20_000 {
		var msgs []ir.Message
		for range rng.IntN(12) {
			m := ir.Message{Role: roles[rng.IntN(len(roles))]}
			if rng.IntN(3) == 0 {
				m.Role = "user"
			}
			switch rng.IntN(5) {
			case 0:
			case 1:
				m.Parts = []ir.Part{}
			default:
				for k := range rng.IntN(4) + 1 {
					m.Parts = append(m.Parts, ir.Part{Kind: kinds[rng.IntN(len(kinds))], Text: fmt.Sprint(k), Opens: rng.IntN(9) == 0})
				}
			}
			msgs = append(msgs, m)
		}
		cases = append(cases, msgs)
	}
	for _, msgs := range cases {
		want := mergeTurnsAppended(cloneMessages(msgs))
		in := cloneMessages(msgs)
		got := wire.MergeTurns(in)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v\nmerged %+v\nappended %+v", msgs, got, want)
		}
		if !reflect.DeepEqual(in, msgs) {
			t.Fatalf("%+v was written into: %+v", msgs, in)
		}
	}
}

// A long Codex turn's messages, an assistant turn split one part an item,
// are joined into slices made once: what they hold, rounded up to the
// allocator's size classes (appended, it was 2.5 times that).
func TestMergeTurnsCopiesOnce(t *testing.T) {
	msgs := splitTurns(1_000)
	want := uintptr(0)
	for _, m := range wire.MergeTurns(msgs) {
		want += unsafe.Sizeof(ir.Message{}) + uintptr(len(m.Parts))*unsafe.Sizeof(ir.Part{})
	}
	if n := allocatedEach(func() { wire.MergeTurns(msgs) }); n > uint64(want)*5/4+4<<10 {
		t.Fatalf("%d bytes to join turns that hold %d", n, want)
	}
}

// splitTurns is n turns as a Responses client sends them: a user message,
// then the assistant's reasoning, text and three calls an item each, then
// their three outputs.
func splitTurns(n int) []ir.Message {
	var msgs []ir.Message
	for i := range n {
		msgs = append(msgs, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: fmt.Sprint("ask ", i)}}})
		msgs = append(msgs, ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Thinking, Text: "think"}}},
			ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: "doing it"}}})
		for c := range 3 {
			msgs = append(msgs, ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.ToolCall, ID: fmt.Sprint(i, c), Name: "read"}}})
		}
		for c := range 3 {
			msgs = append(msgs, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult, CallID: fmt.Sprint(i, c), Text: "out"}}})
		}
	}
	return msgs
}

func BenchmarkMergeTurns(b *testing.B) {
	msgs := splitTurns(1_000)
	b.ReportAllocs()
	for b.Loop() {
		wire.MergeTurns(msgs)
	}
}

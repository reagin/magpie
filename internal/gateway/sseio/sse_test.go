package sseio

import (
	"slices"
	"strings"
	"testing"
)

func TestReadAliveKeepsEventData(t *testing.T) {
	stream := ": hello\n" +
		"event: message\ndata: first\n\n" +
		"event: alone\n\n" +
		"data:\n\n" +
		"event:  message  \r\ndata: one\r\ndata:\r\ndata:  two\r\nid: 7\r\n\r\n" +
		"data: last"
	type event struct{ name, data string }
	var got []event
	alive := 0
	err := ReadAlive(strings.NewReader(stream), func(name, data string) error {
		got = append(got, event{name, data})
		return nil
	}, func() { alive++ })
	if err != nil {
		t.Fatal(err)
	}
	want := []event{{"message", "first"}, {"", ""}, {"message", "one\n\n two"}, {"", "last"}}
	if !slices.Equal(got, want) {
		t.Errorf("events: got %q, want %q", got, want)
	}
	if alive != len(want)+1 {
		t.Errorf("alive: got %d, want %d", alive, len(want)+1)
	}
}

func BenchmarkRead(b *testing.B) {
	stream := strings.Repeat("event: message\ndata: "+strings.Repeat("x", 180)+"\n\n"+
		"event: multiline\ndata: first\ndata: second\n\n", 4096)
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	for b.Loop() {
		err := Read(strings.NewReader(stream), func(_, _ string) error { return nil })
		if err != nil {
			b.Fatal(err)
		}
	}
}

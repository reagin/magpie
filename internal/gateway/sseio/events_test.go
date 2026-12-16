package sseio

import "testing"

func TestEventDataJoinsAsSSE(t *testing.T) {
	for ev, want := range map[string]string{
		"event: x\ndata: {\"a\":1}\n\n":    `{"a":1}`,
		"data:{\"a\":1}\r\n\r\n":           `{"a":1}`,
		"data: a\ndata:  b\ndata: c\n\n":   "a\n b\nc",
		": ping\n\n":                       "",
		"id: 1\ndata: one\r\nretry: 5\n\n": "one",
	} {
		if got := string(EventData([]byte(ev))); got != want {
			t.Errorf("%q: %q, want %q", ev, got, want)
		}
	}
}

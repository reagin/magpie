package sseio

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
)

const lineBufferSize = 64 << 10

var lineBuffers = sync.Pool{New: func() any { return new([lineBufferSize]byte) }}

// Read walks a server-sent event stream, calling fn with each event's
// name and data. Data lines of one event are joined with newlines.
func Read(r io.Reader, fn func(event, data string) error) error {
	return ReadAlive(r, fn, nil)
}

// ReadAlive is Read that also calls alive, when not nil, after each
// event and each comment: every sign that the stream is alive, a
// keepalive (": keepalive") as much as an answer. An error the upstream
// wrote as a JSON line of its own is read as the data event it means
// (BareErrors).
func ReadAlive(r io.Reader, fn func(event, data string) error, alive func()) error {
	if _, ok := r.(*bareErrorReader); !ok {
		r = BareErrors(r)
	}
	buffer := lineBuffers.Get().(*[lineBufferSize]byte)
	defer lineBuffers.Put(buffer)
	sc := bufio.NewScanner(r)
	sc.Buffer(buffer[:], 32<<20)
	var event string
	var names []string
	var data []byte
	hasData := false
	flush := func() error {
		if !hasData {
			event = ""
			return nil
		}
		// Callers can keep the strings after the next event is read.
		err := fn(event, string(data))
		event, data, hasData = "", data[:0], false
		if err == nil && alive != nil {
			alive()
		}
		return err
	}
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case len(line) == 0:
			if err := flush(); err != nil {
				return err
			}
		case line[0] == ':':
			if alive != nil {
				alive()
			}
		case bytes.HasPrefix(line, []byte("event:")):
			event = eventName(bytes.TrimSpace(line[6:]), &names)
		case bytes.HasPrefix(line, []byte("data:")):
			if hasData {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(line[5:], []byte(" "))...)
			hasData = true
		}
	}
	if err := flush(); err != nil {
		return err
	}
	return sc.Err()
}

// Streams tend to repeat a handful of event names. Keep the cache bounded.
func eventName(name []byte, names *[]string) string {
	for _, known := range *names {
		if known == string(name) {
			return known
		}
	}
	owned := string(name)
	if len(*names) < 16 {
		*names = append(*names, owned)
	}
	return owned
}

// Writer writes events to a client and flushes each one.
type Writer struct {
	w     http.ResponseWriter
	f     http.Flusher
	Begun bool
	wrote time.Time // when the client was last written to
}

func NewWriter(w http.ResponseWriter) *Writer {
	f, _ := w.(http.Flusher)
	return &Writer{w: w, f: f}
}

func (s *Writer) Begin() {
	if s.Begun {
		return
	}
	s.Begun = true
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	if h.Get("Connection") == "" { // a handed-off gateway's close stays (closesWhenHandedOff)
		h.Set("Connection", "keep-alive")
	}
	h.Set("X-Accel-Buffering", "no")
	s.w.WriteHeader(http.StatusOK)
	s.flush()
	s.wrote = time.Now()
}

func (s *Writer) flush() {
	if s.f != nil {
		s.f.Flush()
	}
}

// Quiet is how long the client has had nothing from s; a stream not yet
// begun has been quiet for ever.
func (s *Writer) Quiet() time.Duration {
	if !s.Begun {
		return 1<<63 - 1
	}
	return time.Since(s.wrote)
}

// Comment writes an SSE comment, which every event stream reader skips:
// no event, only the news that the stream is alive. No blank line after
// it: openai-go v2 (Crush) reads a blank line as an event even with no
// data, and fails on it ("unexpected end of JSON input").
func (s *Writer) Comment(text string) {
	s.Begin()
	io.WriteString(s.w, ": "+text+"\n")
	s.flush()
	s.wrote = time.Now()
}

// Event writes one event; a JSON-marshallable value or a raw string.
func (s *Writer) Event(name string, v any) {
	s.Begin()
	s.w.Write(Bytes(name, v))
	s.flush()
	s.wrote = time.Now()
}

// Bytes is one event's bytes as the stream carries them: v is a
// JSON-marshallable value or a raw string.
func Bytes(name string, v any) []byte {
	var b bytes.Buffer
	if name != "" {
		b.WriteString("event: ")
		b.WriteString(name)
		b.WriteByte('\n')
	}
	b.WriteString("data: ")
	switch x := v.(type) {
	case string:
		b.WriteString(x)
	case []byte:
		b.Write(x)
	case json.RawMessage:
		b.Write(x)
	default:
		j, _ := json.Marshal(x)
		b.Write(j)
	}
	b.WriteString("\n\n")
	return b.Bytes()
}

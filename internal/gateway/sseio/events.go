package sseio

import "bytes"

// EventEnd is where the first whole event in b ends, or -1.
func EventEnd(b []byte) int {
	for i := 0; i+1 < len(b); i++ {
		if b[i] != '\n' {
			continue
		}
		if b[i+1] == '\n' {
			return i + 2
		}
		if b[i+1] == '\r' && i+2 < len(b) && b[i+2] == '\n' {
			return i + 3
		}
	}
	return -1
}

// TidyEvents is each whole event in buf through event, and buf's part of
// an event that hasn't ended, moved to buf's front so the next write
// appends into the same bytes. What event gives may be its ev, a slice of
// buf, so it is copied out before buf is written again.
func TidyEvents(buf []byte, event func(ev []byte) []byte) (out, rest []byte) {
	at := 0
	for {
		n := EventEnd(buf[at:])
		if n < 0 {
			break
		}
		if out == nil {
			out = make([]byte, 0, len(buf))
		}
		out = append(out, event(buf[at:at+n])...)
		at += n
	}
	return out, append(buf[:0], buf[at:]...)
}

// EventData is an event's data, joined as SSE joins it. An event of one
// data line, as nearly every upstream's is, gets ev's own bytes, so what
// it gives is only read.
func EventData(ev []byte) []byte {
	var data, first []byte
	n := 0
	for rest := ev; len(rest) > 0; {
		var line []byte
		line, rest, _ = bytes.Cut(rest, []byte("\n"))
		d, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte("data:"))
		if !ok {
			continue
		}
		d = bytes.TrimPrefix(d, []byte(" "))
		switch n {
		case 0:
			first = d
		case 1:
			data = append(append(append([]byte(nil), first...), '\n'), d...)
		default:
			data = append(append(data, '\n'), d...)
		}
		n++
	}
	if n == 1 {
		return first
	}
	return data
}

// WithData is ev with its data lines put back as data.
func WithData(ev, data []byte) []byte {
	var out []byte
	put := false
	for _, line := range bytes.SplitAfter(ev, []byte("\n")) {
		body := bytes.TrimRight(line, "\r\n")
		if bytes.HasPrefix(body, []byte("data:")) {
			if !put {
				out = append(append(append(out, "data: "...), data...), line[len(body):]...)
				put = true
			}
			continue
		}
		out = append(out, line...)
	}
	return out
}

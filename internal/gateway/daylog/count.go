package daylog

import (
	"bufio"
	"bytes"
	"io"
	"os"
)

// Count is what was read of a day's file: its size then, and its lines.
type Count struct {
	Size int64
	N    int
	// a day's .jsonl, still written to: the bytes counted, up to the end
	// of its last whole line, and where each of its lines starts, so a
	// look reads only what was added since and parses only the latest
	// lines (#3383: a busy day's file is 350 MB and was read whole at every
	// look, every 15s while the Routing view was open)
	Off    int64
	Starts []int64
}

// Recount counts a day's .jsonl past what c has counted: only its whole
// lines, a last one without its newline yet maybe half written. A file
// smaller than what was counted was written over, and is counted again
// from its start.
func Recount(d File, c Count) Count {
	if d.Size < c.Off || c.Size > d.Size {
		c = Count{}
	}
	if d.Size == c.Size {
		return c
	}
	f, err := os.Open(d.Path)
	if err != nil {
		return Count{Size: d.Size}
	}
	defer f.Close()
	if _, err := f.Seek(c.Off, io.SeekStart); err != nil {
		return Count{Size: d.Size}
	}
	buf := make([]byte, 256<<10)
	at, start, full := c.Off, c.Off, false
	tail := false
	for {
		k, err := f.Read(buf)
		for i, b := range buf[:k] {
			switch b {
			case '\n':
				if full {
					c.Starts = append(c.Starts, start)
				}
				start, full = at+int64(i)+1, false
				c.Off = start
			case ' ', '\t', '\r':
			default:
				full = true
			}
		}
		at += int64(k)
		if err != nil {
			tail = full
			break
		}
	}
	c.Size, c.N = d.Size, len(c.Starts)
	if tail {
		c.N++ // counted as a line, as Read reads it, but counted again
	}
	return c
}

// ReadWhole calls f with path's whole lines from off, trimmed, and says
// where the first line not read starts: a line still being written
// (another magpie's, say) waits for the next look.
func ReadWhole(path string, off int64, f func([]byte)) int64 {
	file, err := os.Open(path)
	if err != nil {
		return off
	}
	defer file.Close()
	if _, err := file.Seek(off, io.SeekStart); err != nil {
		return off
	}
	br := bufio.NewReaderSize(file, 256<<10)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil { // no newline yet: not a whole line
			return off
		}
		off += int64(len(line))
		if line = bytes.TrimSpace(line); len(line) > 0 {
			f(line)
		}
	}
}

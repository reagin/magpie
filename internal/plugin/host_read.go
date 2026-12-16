package plugin

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"github.com/yetone/magpie/internal/platform/lastgood"
)

// lineLimit is the longest line this host reads from the child.
func (h *host) lineLimit() int {
	if h.maxLine > 0 {
		return h.maxLine
	}
	return maxWireLine
}

// drainStderr logs the child's stderr a line at a time. A line over 4 MiB
// stops the scanner; the rest is read and dropped, so the child is never left
// blocked on a pipe nobody reads, and the log says from where.
func drainStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		log.Printf("plugin: %s", sc.Text())
	}
	if errors.Is(sc.Err(), bufio.ErrTooLong) {
		log.Printf("plugin: a stderr line over 4 MiB; the plugin's stderr is dropped from here on")
	}
	io.Copy(io.Discard, r)
}

// readBuf is the size of the reader on the host's stdout. host.js sends a
// reply's bytes in frames of at most 64 KiB (MAX_FRAME), ~88 KB once in
// base64 and a chunk line, so one ReadSlice holds every frame; a longer
// line is read in parts by readLine. It was 1 MiB, held by every host for
// as long as it ran, and written through by a stream's frames.
const readBuf = 128 << 10

func (h *host) read(out io.Reader) {
	r := bufio.NewReaderSize(out, readBuf)
	for {
		line, err := readLine(r, h.lineLimit())
		if len(line) > 0 {
			if m, ok := chunkFrame(line); ok {
				h.dispatch(m)
			} else if json.Unmarshal(line, &m) == nil {
				h.dispatch(m)
			}
		}
		if errors.Is(err, errLineTooLong) {
			// a child that never ends a line: stop it rather than allocate
			h.fail(fmt.Errorf("the plugin host sent a line longer than %d bytes", h.lineLimit()))
			h.kill()
			break
		}
		if err != nil {
			break
		}
	}
	if h.output != nil {
		h.output.OutRead()
	}
	h.fail(quitErr(h.wait()))
}

var (
	chunkHead = []byte(`{"id":`)
	chunkMid  = []byte(`,"event":"chunk","data":"`)
)

// chunkFrame is the chunk frame in line when it has exactly the shape
// host.js's chunkLine writes, {"id":N,"event":"chunk","data":"…"}, with
// nothing in the data JSON would escape: the reply's bytes come in these,
// and encoding/json scanned every base64 byte of each, several times what
// decoding them costs. Any other line is not one, and is unmarshalled; push
// checks the data is base64 of a frame's size either way.
func chunkFrame(line []byte) (message, bool) {
	line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
	rest, ok := bytes.CutPrefix(line, chunkHead)
	if !ok {
		return message{}, false
	}
	i := bytes.IndexByte(rest, ',')
	if i <= 0 || i > 18 {
		return message{}, false
	}
	var id int64
	for _, c := range rest[:i] {
		if c < '0' || c > '9' {
			return message{}, false
		}
		id = id*10 + int64(c-'0')
	}
	data, ok := bytes.CutPrefix(rest[i:], chunkMid)
	if !ok {
		return message{}, false
	}
	data, ok = bytes.CutSuffix(data, []byte(`"}`))
	if !ok || bytes.IndexByte(data, '"') >= 0 || bytes.IndexByte(data, '\\') >= 0 {
		return message{}, false
	}
	return message{ID: id, Event: "chunk", Data: string(data)}, true
}

// readLine reads one '\n'-terminated line, at most max bytes, so a child that
// never ends a line cannot make the host allocate without bound. It is
// errLineTooLong once max is passed.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > max {
			return nil, errLineTooLong
		}
		line = append(line, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

func (h *host) dispatch(m message) {
	if m.ID == 0 {
		switch m.Event {
		case "auth":
			if m.Again {
				savedAgain(m.Provider, m.Account)
			} else {
				addedOrRemoved(m.Provider, m.Account)
			}
		case "recovered":
			// the host read plugin-auth.json from its last good
			// generation (#1505): the GUI says so
			lastgood.Noted(AuthPath(), m.Said)
		case "renewing":
			h.renewing.Store(int32(m.Count))
		case "signIn":
			onSignInMu.Lock()
			f := onSignIn
			onSignInMu.Unlock()
			if f != nil {
				// counted, so Told waits for it: it writes the
				// account's lapse into logins.json (#1935)
				tell(func() { f(m.Provider, m.Account, m.Said) })
			}
		case "load":
			noteLoads(m.Provider, m.Account, m.Loads, time.Now())
		case "tag":
			noteTags(m.Provider, m.Tags)
		case "usage":
			onUsageMu.Lock()
			f := onUsage
			onUsageMu.Unlock()
			if f != nil && m.Usage != nil && m.Provider != "" {
				u := *m.Usage
				tell(func() { f(m.Provider, m.Account, u) })
			}
		case "toast":
			log.Printf("plugin: %s %s", m.Title, m.Message)
		case "log":
			log.Printf("plugin [%s]: %s", m.Level, m.Message)
		case "heavy":
			log.Printf("plugin: the host holds %d MiB after a collection; a new one takes the next calls", m.Count)
			go h.recycle()
		}
		return
	}
	h.mu.Lock()
	c := h.calls[m.ID]
	h.mu.Unlock()
	if c == nil {
		return
	}
	if m.Event != "" {
		if c.stream {
			c.push(m)
		}
		return
	}
	c.transition(callAnswered, nil, &m)
}

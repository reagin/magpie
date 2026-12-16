package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/provider"
)

// sticksFlushAfter is how long a conversation answered waits before the
// file is written: what is answered meanwhile goes in the same write, so a
// gateway answering many requests a second writes it once in a while, not
// once a request (up to 512 conversations marshalled, written and renamed
// on every answer, each after the last). A crash loses the last moment's;
// flushSticks, as the gateway ends, loses nothing. In a test binary it is
// 0, the file written at once, as it was: a write left waiting would
// outlive the test and write into its temp folder as it is removed.
var sticksFlushAfter = func() time.Duration {
	if testing.Testing() {
		return 0
	}
	return 2 * time.Second
}()

// noteSticks has the file written within sticksFlushAfter: what this
// magpie answered is in memory at once.
func (s *Server) noteSticks() {
	if sticksFlushAfter <= 0 {
		s.saveSticks()
		return
	}
	path := sticksPath()
	s.sticksFlush.Lock()
	if s.sticksFlush.pending && s.sticksFlush.path == path {
		s.sticksFlush.Unlock()
		return
	}
	s.sticksFlush.pending, s.sticksFlush.path = true, path
	s.sticksFlush.Unlock()
	time.AfterFunc(sticksFlushAfter, func() { s.flushSticksAt(path) })
}

// flushSticks writes what noteSticks has waiting: the gateway calls it as
// it ends, so the magpie it hands over to, or the next start, reads it.
// What a group's rules kept of each conversation goes with it.
func (s *Server) flushSticks() {
	s.flushSticksAt(sticksPath())
	s.flushRulesAt(rulesPath())
}

// flushSticksAt writes the file at path when a write for it is waiting:
// one waiting for another (a test's HOME before this one's) is dropped.
func (s *Server) flushSticksAt(path string) {
	s.sticksFlush.Lock()
	if !s.sticksFlush.pending || s.sticksFlush.path != path {
		s.sticksFlush.Unlock()
		return
	}
	s.sticksFlush.pending = false
	s.sticksFlush.Unlock()
	if path == sticksPath() {
		s.saveSticks()
	}
}

// savedStick is a stick as the file has it.
type savedStick struct {
	Rest      string    `json:"rest"`
	Who       string    `json:"who"`
	Model     string    `json:"model,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	Turn      int       `json:"turn,omitempty"`
	At        time.Time `json:"at"`
	CacheRead int       `json:"cacheRead,omitempty"`
	// CacheWrite is absent from a file written before it was kept, and
	// reads as 0: such a stick is judged by what was read, as it was then
	CacheWrite int `json:"cacheWrite,omitempty"`
	// CacheHour and CacheHourAt are its hourCache, absent where none was
	// written for an hour
	CacheHour   int       `json:"cacheHour,omitempty"`
	CacheHourAt time.Time `json:"cacheHourAt,omitzero"`
	// StoodIn is its stoodIn, absent from a file written before it was
	// kept: such a stick is no stand-in, kept by its cache as it was
	StoodIn bool `json:"stoodIn,omitempty"`
	// Pin is its pin, absent where its member pinned no account, and
	// from a file written before it was kept: such a stick is judged as
	// it was, by its key alone
	Pin string `json:"pin,omitempty"`
	// Probed is its probed, absent from a file written before it was
	// kept: such a stick was no probe's, kept by its cache as it was
	Probed bool `json:"probed,omitempty"`
}

func sticksPath() string { return filepath.Join(filepath.Dir(provider.Path()), "affinity.json") }

// stickOf is who answered key last, read from the file again when it isn't
// known here and the file changed since: after a restart, or written by
// the magpie that handed over. Called with sticks held.
func (s *Server) stickOf(key string) (stick, bool) {
	if st, ok := s.sticks.m[key]; ok {
		return st, true
	}
	path := sticksPath()
	fi, err := os.Stat(path)
	if err != nil || path == s.sticks.from && fi.ModTime().Equal(s.sticks.mod) {
		return stick{}, false
	}
	s.sticks.from, s.sticks.mod = path, fi.ModTime()
	b, err := os.ReadFile(path)
	if err != nil {
		return stick{}, false
	}
	var saved map[string]savedStick
	if fastjson.Decode(b, &saved) != nil {
		return stick{}, false
	}
	for k, v := range saved {
		if time.Since(v.At) > stickKeep || v.Who == "" {
			continue
		}
		if st, ok := s.sticks.m[k]; ok && !st.at.Before(v.At) {
			continue
		}
		s.sticks.m[k] = stick{rest: v.Rest, who: v.Who, model: v.Model, effort: v.Effort, turn: v.Turn, at: v.At, cacheRead: v.CacheRead, cacheWrite: v.CacheWrite,
			hour: hourCache{tokens: v.CacheHour, at: v.CacheHourAt}, stoodIn: v.StoodIn, pin: v.Pin, probed: v.Probed}
	}
	st, ok := s.sticks.m[key]
	return st, ok
}

// saveSticks writes the latest conversations' answerers to the file, only
// for this user to read.
func (s *Server) saveSticks() {
	s.sticksSaving.Lock()
	defer s.sticksSaving.Unlock()
	s.sticksFlush.Lock()
	if s.sticksFlush.path == sticksPath() {
		s.sticksFlush.pending = false // this write is the one waiting
	}
	s.sticksFlush.Unlock()
	now := time.Now()
	// only each conversation's key and time are copied to sort by: a
	// whole copy of each, and a map of them for json.Marshal, came to
	// about 4 MB a write (2.7 GB of a live magpie's 111 GB in 10 hours)
	s.sticks.Lock()
	ks := make([]keptStick, 0, len(s.sticks.m))
	for k, st := range s.sticks.m {
		if now.Sub(st.at) <= stickKeep {
			ks = append(ks, keptStick{k, st.at})
		}
	}
	s.sticks.Unlock()
	slices.SortFunc(ks, func(a, b keptStick) int { return b.at.Compare(a.at) })
	ks = ks[:min(len(ks), sticksKept)]
	path := sticksPath()
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	path, err := edit.Target(path) // a symlink stays, its target written
	if err != nil {
		return
	}
	tmp := path + ".magpie-tmp"
	if s.writeSticks(tmp, ks) != nil {
		os.Remove(tmp)
		return
	}
	if steady.Rename(tmp, path) != nil {
		os.Remove(tmp)
		return
	}
	if fi, err := os.Stat(path); err == nil {
		s.sticks.Lock()
		// what this magpie wrote isn't read back as another's
		s.sticks.from, s.sticks.mod = sticksPath(), fi.ModTime()
		s.sticks.Unlock()
	}
}

// keptStick is a conversation a write of the file keeps, and when it was
// answered, to sort by.
type keptStick struct {
	key string
	at  time.Time
}

// writeSticks writes the conversations ks names to path as one JSON
// object, key to savedStick, streamed a conversation at a time: each is
// read as it is now, under sticks a moment, and one gone since is left
// out.
func (s *Server) writeSticks(path string, ks []keptStick) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(f, 64<<10)
	var one bytes.Buffer
	enc := json.NewEncoder(&one)
	// value is one value's JSON, without the newline Encode ends it with
	value := func(v any) ([]byte, error) {
		one.Reset()
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
		return bytes.TrimSuffix(one.Bytes(), []byte{'\n'}), nil
	}
	w.WriteByte('{')
	first := true
	// encoded through pointers: a value put in an any is copied to the
	// heap, each conversation's twice
	var name string
	var sv savedStick
	for _, k := range ks {
		name = k.key
		s.sticks.Lock()
		st, ok := s.sticks.m[name]
		s.sticks.Unlock()
		if !ok {
			continue
		}
		if !first {
			w.WriteByte(',')
		}
		first = false
		b, err := value(&name)
		if err != nil {
			f.Close()
			return err
		}
		w.Write(b)
		w.WriteByte(':')
		sv = savedStick{st.rest, st.who, st.model, st.effort, st.turn, st.at, st.cacheRead, st.cacheWrite, st.hour.tokens, st.hour.at, st.stoodIn, st.pin, st.probed}
		if b, err = value(&sv); err != nil {
			f.Close()
			return err
		}
		w.Write(b)
	}
	w.WriteByte('}')
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

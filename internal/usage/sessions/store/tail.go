package store

import "os"

// Tail is where a reader of a file another agent appends to left off: the
// offset after the last whole line it handled, and enough of the file as it
// was to know it again. A summary kept with one reads on from Off when the
// file has only grown, instead of reading it whole again (dsh's, Grok
// Build's, Droid's and Kimi Code's sessions are kept so). A file that
// shrank, or whose start or sampled prefix is no longer what was read, is
// read whole again: it was rewritten or replaced, not appended to.
//
// A packed file (frames of zstd, frames.go) is read on from the frame at
// Off, Skip bytes into what that frame holds, and Size there is the end of
// that frame: the bytes hashed always take in what is read again.
type Tail struct {
	Off      int64  `json:"off"`
	Skip     int64  `json:"skip,omitempty"`
	Size     int64  `json:"size"`
	Head     Digest `json:"head"`
	HeadSize int    `json:"head_size"`
	Hash     Digest `json:"hash"`
}

// Holds says whether the file at path is still the one t was read from,
// grown or as it was, so it can be read on from t.Off.
func (t *Tail) Holds(path string) bool {
	if t == nil {
		return false
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() < t.Size || t.Off > t.Size {
		return false
	}
	return SameHead(HeadOf(path), t.Head, t.HeadSize) && PrefixHash(path, t.Size) == t.Hash
}

// DropUse takes back what use counted, leaving no model or day it made
// with nothing in it: a summary read on from where it was is then the one
// a whole read makes.
func (s *State) DropUse(date, model string, t Tokens) {
	if t.Zero() {
		return
	}
	s.Unuse(date, model, t)
	if m, ok := s.Models.get(model); ok && m.Zero() {
		s.Models.Del(model)
	}
	if d := s.Days.Of(date); d != nil {
		if m, ok := d.Models.get(model); ok && m.Zero() {
			d.Models.Del(model)
		}
		if len(d.Models) == 0 && d.Active == 0 && d.Hours == nil && d.Prompts == 0 && d.Replies == 0 && d.Tools == nil && d.Skills == nil && d.Peaks == nil {
			s.Days.Del(date)
		}
	}
}

// MarkTail is the tail of a file read up to off, its first size bytes the
// ones read and to be found again.
func MarkTail(path string, off, skip, size int64) *Tail {
	head := HeadOf(path)
	if int64(len(head)) > size {
		head = head[:size]
	}
	h := PrefixHash(path, size)
	if h == (Digest{}) && size > 0 {
		return nil
	}
	return &Tail{Off: off, Skip: skip, Size: size, Head: HeadDigest(head), HeadSize: len(head), Hash: h}
}

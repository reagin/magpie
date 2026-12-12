package store

import "bytes"

// ThinKeep is how much of a string a thinned line keeps. Over the 1024
// bytes claudeLine routes by, so a line's head reads the same thinned.
const ThinKeep = 4 << 10

// Thinner cuts a JSON line's strings, a chunk at a time. Every byte
// outside a string is kept, so every key, number and short string is where
// a search of the whole line finds it: a string can't hold an unescaped
// quote, so no search for a quoted key matches inside a cut one.
type Thinner struct {
	Urls bool // only a data: URL is cut

	in  bool // inside a string
	cut bool // the string is past ThinKeep: the rest of it is dropped
	n   int  // the string's bytes so far
	at  int  // where in dst the string starts
	esc int  // an escape's bytes still to come: -1 just after its backslash
}

// Add appends chunk, thinned, to dst.
func (t *Thinner) Add(dst, c []byte) []byte {
	for i := 0; i < len(c); {
		if !t.in {
			j := bytes.IndexByte(c[i:], '"')
			if j < 0 {
				return append(dst, c[i:]...)
			}
			dst = append(dst, c[i:i+j+1]...)
			i += j + 1
			t.in, t.cut, t.n, t.esc, t.at = true, false, 0, 0, len(dst)
			continue
		}
		if t.esc != 0 {
			b := c[i]
			switch {
			case t.esc > 0:
				t.esc--
			case b == 'u':
				t.esc = 4
			default:
				t.esc = 0
			}
			if !t.cut {
				dst = append(dst, b)
			}
			t.n++
			i++
			continue
		}
		r := c[i:]
		q := bytes.IndexByte(r, '"')
		if q < 0 {
			q = len(r)
		}
		e := bytes.IndexByte(r[:q], '\\')
		if e < 0 {
			e = q
		}
		dst = t.keep(dst, r[:e])
		if i += e; i == len(c) {
			break
		}
		if c[i] == '"' {
			dst = append(dst, '"')
			t.in = false
			i++
			continue
		}
		// an escape is kept whole or not at all
		if !t.cut && t.n >= ThinKeep && t.cuts(dst) {
			t.cut = true
		}
		if !t.cut {
			dst = append(dst, '\\')
		}
		t.n++
		t.esc = -1
		i++
	}
	return dst
}

// keep appends what of s, a run of a string with no quote or backslash,
// is under ThinKeep.
func (t *Thinner) keep(dst, s []byte) []byte {
	if t.cut {
		t.n += len(s)
		return dst
	}
	room := ThinKeep - t.n
	t.n += len(s)
	if len(s) <= room {
		return append(dst, s...)
	}
	if dst = append(dst, s[:max(room, 0)]...); !t.cuts(dst) {
		return append(dst, s[max(room, 0):]...)
	}
	t.cut = true
	return wholeRunes(dst)
}

// cuts says whether the string, kept to ThinKeep bytes in dst, is cut.
func (t *Thinner) cuts(dst []byte) bool {
	return !t.Urls || bytes.HasPrefix(dst[t.at:], dataURL)
}

var dataURL = []byte("data:")

// wholeRunes is b without a UTF-8 rune its end cuts.
func wholeRunes(b []byte) []byte {
	i := len(b) - 1
	for i >= 0 && len(b)-i < 4 && b[i]&0xC0 == 0x80 {
		i--
	}
	if i < 0 || b[i] < 0xC0 {
		return b
	}
	need := 2
	switch {
	case b[i] >= 0xF0:
		need = 4
	case b[i] >= 0xE0:
		need = 3
	}
	if len(b)-i < need {
		return b[:i]
	}
	return b
}

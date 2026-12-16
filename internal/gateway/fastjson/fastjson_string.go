package fastjson

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

// Unquote is the string a valid JSON string literal holds, as
// encoding/json decodes it (unquoteBytes): invalid UTF-8 and lone
// surrogates become U+FFFD.
// StopsPlainASCII reports whether any byte of x is >= 0x80, < 0x20, '"' or '\'.
func StopsPlainASCII(x uint64) bool {
	const ones, highs = 0x0101010101010101, 0x8080808080808080
	quote, slash := x^(ones*'"'), x^(ones*'\\')
	return (x|(x-ones*0x20)|((quote-ones)&^quote)|((slash-ones)&^slash))&highs != 0
}

func Unquote(q []byte) (string, bool) {
	if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		return "", false
	}
	s := q[1 : len(q)-1]
	r := 0
	for r < len(s) {
		for r+8 <= len(s) && !StopsPlainASCII(binary.LittleEndian.Uint64(s[r:])) {
			r += 8
		}
		if r >= len(s) {
			break
		}
		c := s[r]
		if c == '\\' || c == '"' || c < ' ' {
			break
		}
		if c < utf8.RuneSelf {
			r++
			continue
		}
		rr, size := utf8.DecodeRune(s[r:])
		if rr == utf8.RuneError && size == 1 {
			break
		}
		r += size
	}
	if r == len(s) {
		return string(s), true
	}
	b := make([]byte, 0, len(s)+2*utf8.UTFMax)
	b = append(b, s[:r]...)
	for r < len(s) {
		if r+8 <= len(s) && !StopsPlainASCII(binary.LittleEndian.Uint64(s[r:])) {
			start := r
			r += 8
			for r+8 <= len(s) && !StopsPlainASCII(binary.LittleEndian.Uint64(s[r:])) {
				r += 8
			}
			b = append(b, s[start:r]...)
			continue
		}
		switch c := s[r]; {
		case c == '\\':
			r++
			if r >= len(s) {
				return "", false
			}
			switch s[r] {
			default:
				return "", false
			case '"', '\\', '/', '\'':
				b = append(b, s[r])
				r++
			case 'b':
				b = append(b, '\b')
				r++
			case 'f':
				b = append(b, '\f')
				r++
			case 'n':
				b = append(b, '\n')
				r++
			case 'r':
				b = append(b, '\r')
				r++
			case 't':
				b = append(b, '\t')
				r++
			case 'u':
				r--
				rr := Hex4(s[r:])
				if rr < 0 {
					return "", false
				}
				r += 6
				if utf16.IsSurrogate(rr) {
					if dec := utf16.DecodeRune(rr, Hex4(s[r:])); dec != unicode.ReplacementChar {
						r += 6
						b = utf8.AppendRune(b, dec)
						break
					}
					rr = unicode.ReplacementChar
				}
				b = utf8.AppendRune(b, rr)
			}
		case c == '"', c < ' ':
			return "", false
		case c < utf8.RuneSelf:
			b = append(b, c)
			r++
		default:
			rr, size := utf8.DecodeRune(s[r:])
			r += size
			b = utf8.AppendRune(b, rr)
		}
	}
	if cap(b)-len(b) > len(b)/4 {
		// \u escapes came to much less than they were: a copy of its
		// own size, so a string kept long holds no room it doesn't use
		return string(b), true
	}
	// b is this string's own and nothing writes to it again: the string
	// is b, not a second copy of a long text (a turn's text has escapes,
	// its newlines at least, and was copied twice on every request)
	return unsafe.String(unsafe.SliceData(b), len(b)), true
}

// Hex4 is encoding/json's getu4: the rune of the \uXXXX at s, or -1.
func Hex4(s []byte) rune {
	if len(s) < 6 || s[0] != '\\' || s[1] != 'u' {
		return -1
	}
	var r rune
	for _, c := range s[2:6] {
		switch {
		case '0' <= c && c <= '9':
			c = c - '0'
		case 'a' <= c && c <= 'f':
			c = c - 'a' + 10
		case 'A' <= c && c <= 'F':
			c = c - 'A' + 10
		default:
			return -1
		}
		r = r*16 + rune(c)
	}
	return r
}

// StringBytes is the string raw, a valid JSON value, holds, as encoding/json
// decodes it; false for any other kind of value. A plain ASCII string is
// raw's own bytes, nothing copied.
func StringBytes(raw []byte) ([]byte, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return nil, false
	}
	if s := raw[1 : len(raw)-1]; PlainASCII(s) {
		return s, true
	}
	s, ok := Unquote(raw)
	return []byte(s), ok
}

// PlainASCII reports whether s, a JSON string's insides, is printable ASCII
// with no escape: what it decodes to is s itself.
func PlainASCII(s []byte) bool {
	i := 0
	for i+8 <= len(s) {
		if StopsPlainASCII(binary.LittleEndian.Uint64(s[i:])) {
			return false
		}
		i += 8
	}
	for ; i < len(s); i++ {
		if s[i] == '\\' || s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// FactStringView decodes a valid JSON string literal without copying plain
// ASCII bytes. The returned string aliases raw and must not outlive raw.
func FactStringView(raw []byte) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	if s := raw[1 : len(raw)-1]; PlainASCII(s) {
		return unsafe.String(unsafe.SliceData(s), len(s)), true
	}
	if len(raw) >= 1<<10 {
		return heldUnquote(raw)
	}
	return Unquote(raw)
}

// DataNonEmpty reports whether raw, a valid JSON value, is a string whose
// decoded payload is non-empty (and for a data: URL, has non-empty bytes after
// the first comma), without copying large base64 strings.
func DataNonEmpty(raw []byte) bool {
	if len(raw) <= 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false
	}
	s := raw[1 : len(raw)-1]
	if HasPrefix(s, "data:") {
		if at := bytes.IndexByte(s[5:], ','); at >= 0 {
			return 5+at+1 < len(s)
		}
		if bytes.IndexByte(s, '\\') < 0 {
			return false
		}
		u, ok := Unquote(raw)
		if !ok {
			return false
		}
		_, data, found := strings.Cut(strings.TrimPrefix(u, "data:"), ",")
		return found && data != ""
	}
	if (s[0] == 'd' || s[0] == '\\') && bytes.IndexByte(s[:min(len(s), 30)], '\\') >= 0 {
		u, ok := Unquote(raw)
		if !ok || u == "" {
			return false
		}
		if strings.HasPrefix(u, "data:") {
			_, data, found := strings.Cut(strings.TrimPrefix(u, "data:"), ",")
			return found && data != ""
		}
		return true
	}
	return true
}

func StringNonEmpty(raw []byte) bool {
	return len(raw) > 2 && raw[0] == '"' && raw[len(raw)-1] == '"'
}

// IsFoldOnlyKey reports whether a valid JSON key string matches name
// case-insensitively (for falling back when callers send non-canonical casing).
func IsFoldOnlyKey(quoted []byte, name string) bool {
	if len(quoted) == len(name)+2 && bytes.IndexByte(quoted, '\\') < 0 {
		s := string(quoted[1 : len(quoted)-1])
		return s != name && strings.EqualFold(s, name)
	}
	if bytes.IndexByte(quoted, '\\') >= 0 {
		s, ok := Unquote(quoted)
		return ok && s != name && strings.EqualFold(s, name)
	}
	return false
}

// HasPrefix is strings.HasPrefix of b, nothing copied.
func HasPrefix(b []byte, prefix string) bool {
	return len(b) >= len(prefix) && string(b[:len(prefix)]) == prefix
}

// SafeID is safeIDChars.Match of id, nothing allocated.
func SafeID(id []byte) bool {
	for _, c := range id {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return len(id) > 0
}

// StringBody is s as a JSON string's contents, its HTML characters escaped
// as encoding/json does by default or not.
func StringBody(s string, escapeHTML bool) []byte {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(escapeHTML)
	e.Encode(s)
	return bytes.TrimSuffix(bytes.TrimSuffix(bytes.TrimPrefix(buf.Bytes(), []byte(`"`)), []byte("\n")), []byte(`"`))
}

// Inner is s as it is inside a JSON string, without the quotes: the
// pieces of a text, each so, make the text so, cut where they are cut.
func Inner(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// StringIs says whether q, a JSON value, is the string s, unquoting
// only a string with an escape in it.
func StringIs(q []byte, s string) bool {
	if len(q) == len(s)+2 && q[0] == '"' && string(q[1:len(q)-1]) == s {
		return true
	}
	if len(q) == 0 || q[0] != '"' || bytes.IndexByte(q, '\\') < 0 {
		return false
	}
	u, ok := Unquote(q)
	return ok && u == s
}

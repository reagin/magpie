package fastjson

import (
	"bytes"
	"strings"
	"sync/atomic"
	"unsafe"
)

// BodyHas is bytes.Contains(b, sep) for the request path's many "is this
// key in the body at all" checks. Most of their needles begin with a
// quote, the commonest byte in JSON: bytes.Index stops at every quote,
// soon gives up on that, and compares at every byte of the body, ~45
// times a request. A 2 MB body spent ~9 ms a request there, a third of
// the gateway's CPU (BenchmarkLargeRequest). BodyHas looks for the
// needle's rarest byte instead, which the CPU finds many bytes at a
// time, and compares the needle only where that byte is.
func BodyHas(b []byte, sep string) bool { return BodyIndex(b, sep) >= 0 }

// BodyIndex is bytes.Index(b, sep), found as BodyHas finds it.
func BodyIndex(b []byte, sep string) int {
	if len(sep) < 2 || len(b) < 1024 {
		return indexStr(b, sep)
	}
	return bodyIndexAt(b, sep, rarestIn(b, sep))
}

func bodyIndexAt(b []byte, sep string, k int) int {
	if len(b) < 1024 || len(sep) < 2 {
		return indexStr(b, sep)
	}
	c := sep[k]
	outside := -1
	if base64ish[c] {
		for i := range len(sep) {
			if !base64ish[sep[i]] && (outside < 0 || byteRank[sep[i]] <= byteRank[sep[outside]]) {
				outside = i
			}
		}
	}
	misses, base64Stops := 0, 0
	for i := k; i < len(b); {
		j := bytes.IndexByte(b[i:], c)
		if j < 0 {
			return -1
		}
		at := i + j - k
		if at+len(sep) > len(b) {
			return -1
		}
		if string(b[at:at+len(sep)]) == sep {
			return at
		}
		i += j + 1
		if outside >= 0 {
			if inBase64(b, i-1) {
				base64Stops++
			} else {
				base64Stops = 0
			}
			if base64Stops == 4 {
				// Every match after at must have sep[outside] at its own
				// offset. Its next occurrence bounds the next candidate.
				base64Stops = 0
				from := at + 1
				n := bytes.IndexByte(b[from+outside:], sep[outside])
				if n < 0 {
					return -1
				}
				i = from + n + k
				continue
			}
		}
		// a needle of only common bytes stops too often: what is left
		// goes to bytes.Index, which is no slower than before
		if misses++; misses > 64 && misses*64 > i {
			if n := indexStr(b[at+1:], sep); n >= 0 {
				return at + 1 + n
			}
			return -1
		}
	}
	return -1
}

var base64ish = func() (table [256]bool) {
	for _, c := range []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=\\") {
		table[c] = true
	}
	return table
}()

func inBase64(b []byte, offset int) bool {
	for _, c := range b[max(0, offset-8):min(len(b), offset+8)] {
		if !base64ish[c] {
			return false
		}
	}
	return true
}

// indexStr is strings.Index over b, which a []byte(sep) of a long
// needle would have copied to the heap on each call.
func indexStr(b []byte, sep string) int {
	return strings.Index(unsafe.String(unsafe.SliceData(b), len(b)), sep)
}

// commonBytes are the bytes JSON, English and code use most, commonest
// first; a byte not here is rarer than all of them.
const commonBytes = " \"etaoinsrhldcu:,mpf{}gy_wb.\nv/k-x0123456789TISACE\\"

// byteRank is a byte's place in commonBytes counted from the end: higher
// is commoner, 0 is rare.
var byteRank = func() (r [256]uint8) {
	for i := range len(commonBytes) {
		r[commonBytes[i]] = uint8(len(commonBytes) - i)
	}
	return r
}()

// rarestByte is the index of sep's rarest byte, the last of equals.
func rarestByte(sep string) int {
	k := 0
	for i := 1; i < len(sep); i++ {
		if byteRank[sep[i]] <= byteRank[sep[k]] {
			k = i
		}
	}
	return k
}

const (
	sampledBody = 64 << 10
	sampleParts = 32
	samplePart  = 512
)

type bodySample struct {
	address uintptr // Non-owning. This never keeps the request alive.
	length  int
	count   [256]uint16
}

// A stale sample from a reused address or a modified body can affect
// search cost only. The search never relies on its counts to rule out a match.
var (
	samples    [4]atomic.Pointer[bodySample]
	sampleNext atomic.Uint32
)

func rarestIn(body []byte, sep string) int {
	if len(body) < sampledBody {
		return rarestByte(sep)
	}
	counts := &sampleOf(body).count
	k := 0
	for i := 1; i < len(sep); i++ {
		c, best := sep[i], sep[k]
		if counts[c] < counts[best] || counts[c] == counts[best] && byteRank[c] <= byteRank[best] {
			k = i
		}
	}
	return k
}

func sampleOf(body []byte) *bodySample {
	address := uintptr(unsafe.Pointer(unsafe.SliceData(body)))
	for i := range samples {
		if s := samples[i].Load(); s != nil && s.address <= address && address+uintptr(len(body)) <= s.address+uintptr(s.length) {
			return s
		}
	}
	s := &bodySample{address: address, length: len(body)}
	step := len(body) / sampleParts
	for part := range sampleParts {
		start := part * step
		for _, c := range body[start : start+samplePart] {
			s.count[c]++
		}
	}
	samples[sampleNext.Add(1)%uint32(len(samples))].Store(s)
	return s
}

// BodyHasBytes is BodyHas for a needle kept as bytes.
func BodyHasBytes(b, sep []byte) bool { return BodyIndex(b, BytesStr(sep)) >= 0 }

// BodyIndexBytes is BodyIndex for a needle kept as bytes.
func BodyIndexBytes(b, sep []byte) int { return BodyIndex(b, BytesStr(sep)) }

// BytesStr reads b as a string without copying it; b must not change
// while the string is in use.
func BytesStr(b []byte) string { return unsafe.String(unsafe.SliceData(b), len(b)) }

// BodyHasValue says whether b holds key, then spaces, a colon, spaces
// and one of vals: the regexp key\s*:\s*(vals...), \s being regexp's
// [\t\n\f\r ]. Such a regexp ran its machine from every "name" or "type"
// of a body, ~4% of a 2 MB request's CPU (BenchmarkLargeRequest);
// BodyHasValue finds the key as BodyHas does and looks only after it.
func BodyHasValue(b []byte, key string, vals ...string) bool {
	var k int
	if len(key) >= 2 && len(b) >= 1024 {
		k = rarestIn(b, key)
	}
	for i := 0; i < len(b); {
		n := bodyIndexAt(b[i:], key, k)
		if n < 0 {
			return false
		}
		if j := skipRESpace(b, i+n+len(key)); j < len(b) && b[j] == ':' {
			j = skipRESpace(b, j+1)
			for _, v := range vals {
				if len(b)-j >= len(v) && string(b[j:j+len(v)]) == v {
					return true
				}
			}
		}
		i += n + 1
	}
	return false
}

// MayEscapeASCII reports whether a JSON Unicode escape might spell a
// printable ASCII byte. False positives are safe when screening keys or
// type names before parsing.
func MayEscapeASCII(body []byte) bool {
	const lead = `\u00`
	for i := 0; ; {
		j := bytes.Index(body[i:], []byte(lead))
		if j < 0 {
			return false
		}
		i += j + len(lead)
		if i+1 >= len(body) {
			return true
		}
		hi, lo := body[i], body[i+1]
		if hi >= '2' && hi <= '7' && ('0' <= lo && lo <= '9' || 'a' <= lo|0x20 && lo|0x20 <= 'f') {
			return true
		}
	}
}

// skipRESpace is the index of b's first byte from i on that regexp's \s
// doesn't match.
func skipRESpace(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\n', '\f', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

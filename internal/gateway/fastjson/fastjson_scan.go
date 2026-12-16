package fastjson

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
)

func isJSONSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func SkipSpace(data []byte, i int) int {
	const spaces = 0x2020202020202020 // a padded body's runs of spaces, 8 at a time
	for i+8 <= len(data) && binary.LittleEndian.Uint64(data[i:]) == spaces {
		i += 8
	}
	for i < len(data) && isJSONSpace(data[i]) {
		i++
	}
	return i
}

func Trim(data []byte) []byte {
	i := SkipSpace(data, 0)
	j := len(data)
	for j-8 >= i && binary.LittleEndian.Uint64(data[j-8:]) == 0x2020202020202020 {
		j -= 8
	}
	for j > i && isJSONSpace(data[j-1]) {
		j--
	}
	return data[i:j]
}

// EachMember calls f with each member of obj, a valid JSON object, its key
// still quoted, until f returns false.
func EachMember(obj []byte, f func(key, val []byte) bool) {
	EachMemberAt(obj, func(k0, k1, v0, v1 int) bool { return f(obj[k0:k1], obj[v0:v1:v1]) })
}

// eachMemberIn is EachMember, from where its members are when known
// (LongBody), else by splitting obj.
func eachMemberIn(obj []byte, members []Span, f func(key, val []byte) bool) {
	if members == nil {
		if h := TopSplit.Load(); h != nil && len(obj) >= MemoMin {
			(*h)(obj)
		}
		EachMember(obj, f)
		return
	}
	for _, m := range members {
		if !f(obj[m.K0:m.K1], obj[m.V0:m.V1:m.V1]) {
			return
		}
	}
}

// EachMemberAt is EachMember by offsets: the key at [k0, k1), the value
// at [v0, v1).
func EachMemberAt(obj []byte, f func(k0, k1, v0, v1 int) bool) {
	i := SkipSpace(obj, 1)
	if obj[i] == '}' {
		return
	}
	for {
		k := i
		i = SkipString(obj, i)
		k1 := i
		i = SkipSpace(obj, i)
		i = SkipSpace(obj, i+1) // ':'
		s := i
		i = SkipValue(obj, i)
		if !f(k, k1, s, i) {
			return
		}
		i = SkipSpace(obj, i)
		if obj[i] != ',' {
			return
		}
		i = SkipSpace(obj, i+1)
	}
}

// EachElement calls f with each element of arr, a valid JSON array, until
// f returns false.
func EachElement(arr []byte, f func(el []byte) bool) {
	i := SkipSpace(arr, 1)
	if arr[i] == ']' {
		return
	}
	for {
		s := i
		i = SkipValue(arr, i)
		if !f(arr[s:i:i]) {
			return
		}
		i = SkipSpace(arr, i)
		if arr[i] != ',' {
			return
		}
		i = SkipSpace(arr, i+1)
	}
}

// ElementsOf is the elements of raw, a valid JSON value, when it is an array
// (nil otherwise), each a capped slice of raw so an append never writes
// into it. A reader that only looks at a list's items takes them this way
// rather than decoding a []json.RawMessage, which copies each one that
// doesn't share a held body.
func ElementsOf(raw []byte) []json.RawMessage {
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var out []json.RawMessage
	EachElement(raw, func(el []byte) bool {
		out = append(out, el)
		return true
	})
	return out
}

// HasElements says raw, a valid JSON value, is an array with an element:
// what a non-empty ElementsOf says, without listing them.
func HasElements(raw []byte) bool {
	return len(raw) > 0 && raw[0] == '[' && raw[SkipSpace(raw, 1)] != ']'
}

// InputList is a request's input list, raw from a decoded body (so valid
// JSON), for a reader that looks at its items and keeps none past its
// return: ElementsOf, so no item is copied. Decoding it as a
// []json.RawMessage copied every item, since each is under a sixteenth of
// the body (heldShareMost): 3.7 of the 20 MB a 680 KB Codex request
// allocated went to such copies (#3383). ok is what that decode's error
// was: false when the input is missing or neither a list nor null.
func InputList(raw json.RawMessage) ([]json.RawMessage, bool) {
	raw = Trim(raw)
	switch {
	case len(raw) == 0:
		return nil, false
	case raw[0] == '[':
		return ElementsOf(raw), true
	case string(raw) == "null":
		return nil, true
	}
	return nil, false
}

// SkipString is the end of the valid JSON string at i.
func SkipString(data []byte, i int) int {
	i++
	for {
		j := bytes.IndexByte(data[i:], '"')
		if j < 0 {
			return len(data)
		}
		i += j
		n := 0
		for k := i - 1; data[k] == '\\'; k-- {
			n++
		}
		i++
		if n%2 == 0 {
			return i
		}
	}
}

// SkipValue is the end of the valid JSON value at i.
func SkipValue(data []byte, i int) int {
	switch data[i] {
	case '"':
		return SkipString(data, i)
	case '{', '[':
		depth := 0
		for i < len(data) {
			switch data[i] {
			case '"':
				i = SkipString(data, i)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return i
	}
	for i < len(data) {
		switch c := data[i]; {
		case c == ',' || c == '}' || c == ']' || isJSONSpace(c):
			return i
		}
		i++
	}
	return i
}

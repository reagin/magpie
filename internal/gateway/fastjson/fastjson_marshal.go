package fastjson

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/yetone/magpie/internal/platform/jsonstd"
)

// marshalRaw is json.Marshal of v, or MarshalPlain's encoding with
// escapeHTML false, for a map[string]json.RawMessage or a
// []json.RawMessage: a request body split at its members or its items
// and put back together. encoding/json writes each raw value through its
// scanner, a call a byte, so a Codex conversation of 5 MB with one item
// changed cost tens of milliseconds to write back, on every turn and by
// each rewrite (#1532). Here each value is checked by Check and
// copied, its strings whole; the bytes are encoding/json's. ok is false
// for any other type, and for a value encoding/json would refuse, which
// the caller then gives encoding/json to say so.
func marshalRaw(v any, escapeHTML bool) (_ []byte, ok bool) {
	switch v := v.(type) {
	case map[string]json.RawMessage:
		if v == nil {
			return []byte("null"), true
		}
		return appendRawObject(make([]byte, 0, rawObjectSize(v)), v, escapeHTML)
	case []json.RawMessage:
		if v == nil {
			return []byte("null"), true
		}
		n := 2
		for _, raw := range v {
			n += len(raw) + 1
		}
		dst := make([]byte, 0, n)
		dst = append(dst, '[')
		for i, raw := range v {
			if i > 0 {
				dst = append(dst, ',')
			}
			if dst, ok = AppendRaw(dst, raw, escapeHTML); !ok {
				return nil, false
			}
		}
		return append(dst, ']'), true
	case []map[string]json.RawMessage:
		// a message's tool calls, each edited: encoding/json's way with
		// them was its encoder's, each value compacted through a buffer
		if v == nil {
			return []byte("null"), true
		}
		n := 2
		for _, m := range v {
			n += rawObjectSize(m) + 1
		}
		dst := make([]byte, 0, n)
		dst = append(dst, '[')
		for i, m := range v {
			if i > 0 {
				dst = append(dst, ',')
			}
			if m == nil {
				dst = append(dst, "null"...)
			} else if dst, ok = appendRawObject(dst, m, escapeHTML); !ok {
				return nil, false
			}
		}
		return append(dst, ']'), true
	}
	return nil, false
}

// rawObjectSize is about what appendRawObject writes of v.
func rawObjectSize(v map[string]json.RawMessage) int {
	n := 2
	for k, raw := range v {
		n += len(k) + len(raw) + 4
	}
	return n
}

// appendRawObject is v, a map of raw values, written as encoding/json
// writes it: its keys sorted, each value compacted.
func appendRawObject(dst []byte, v map[string]json.RawMessage, escapeHTML bool) (_ []byte, ok bool) {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	dst = append(dst, '{')
	for i, k := range keys {
		if i > 0 {
			dst = append(dst, ',')
		}
		if dst, ok = AppendKey(dst, k, escapeHTML); !ok {
			return nil, false
		}
		dst = append(dst, ':')
		if dst, ok = AppendRaw(dst, v[k], escapeHTML); !ok {
			return nil, false
		}
	}
	return append(dst, '}'), true
}

// AppendKey is key quoted as encoding/json quotes a string: as it is
// when it is printable ASCII with nothing in it to escape, and otherwise
// by encoding/json itself.
func AppendKey(dst []byte, key string, escapeHTML bool) ([]byte, bool) {
	for i := 0; i < len(key); i++ {
		if c := key[i]; c < 0x20 || c >= 0x7f || c == '"' || c == '\\' || escapeHTML && (c == '<' || c == '>' || c == '&') {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(escapeHTML)
			if enc.Encode(key) != nil {
				return dst, false
			}
			return append(dst, bytes.TrimRight(b.Bytes(), "\n")...), true
		}
	}
	dst = append(dst, '"')
	dst = append(dst, key...)
	return append(dst, '"'), true
}

// AppendRaw is what encoding/json writes of raw as a json.RawMessage:
// null for nil, and otherwise raw compacted (appendCompactJSON); false
// when raw isn't valid JSON.
func AppendRaw(dst []byte, raw json.RawMessage, escapeHTML bool) ([]byte, bool) {
	if raw == nil {
		return append(dst, "null"...), true
	}
	if !Check(raw) {
		return dst, false
	}
	return appendCompactJSON(dst, raw, escapeHTML), true
}

// appendCompactJSON is src, a valid JSON value, as encoding/json writes
// it for a json.RawMessage: without the space between its tokens, with
// <, > and & escaped when escapeHTML, and U+2028, U+2029 escaped then or
// whenever jsonstd.RawSepsEscaped. Those are only ever in a string,
// where a valid value's space is too, so strings are copied whole, or
// looked through for those alone.
func appendCompactJSON(dst, src []byte, escapeHTML bool) []byte {
	look := escapeHTML || jsonstd.RawSepsEscaped
	start := 0
	for i := 0; i < len(src); {
		switch c := src[i]; {
		case c == '"':
			j := SkipString(src, i)
			if look {
				dst = append(dst, src[start:i]...)
				dst = appendEscaped(dst, src[i:j], escapeHTML)
				start = j
			}
			i = j
		case isJSONSpace(c):
			dst = append(dst, src[start:i]...)
			i++
			start = i
		default:
			i++
		}
	}
	return append(dst, src[start:]...)
}

// appendEscaped is s with U+2028, U+2029 as \u escapes, and <, > and &
// too when html.
func appendEscaped(dst, s []byte, html bool) []byte {
	const hex = "0123456789abcdef"
	start := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case html && (c == '<' || c == '>' || c == '&'):
			dst = append(dst, s[start:i]...)
			dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xF])
			start = i + 1
		case c == 0xE2 && i+2 < len(s) && s[i+1] == 0x80 && s[i+2]&^1 == 0xA8:
			dst = append(dst, s[start:i]...)
			dst = append(dst, '\\', 'u', '2', '0', '2', hex[s[i+2]&0xF])
			start = i + 3
			i += 2
		}
	}
	return append(dst, s[start:]...)
}

// MarshalPlain is json.Marshal leaving <, > and & as they are.
func MarshalPlain(v any) ([]byte, error) {
	if b, ok := marshalRaw(v, false); ok {
		return b, nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func Text(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// RawOf is v encoded as it is, its < > & left as they are.
func RawOf(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return nil
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

// Marshal is json.Marshal, a request body split at its members or
// items written back without encoding/json's scanner (marshalRaw).
func Marshal(v any) ([]byte, error) {
	if b, ok := marshalRaw(v, true); ok {
		return b, nil
	}
	return json.Marshal(v)
}

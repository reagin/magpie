package fastjson

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/platform/jsonstd"
)

// MarshalBody is json.Marshal of a request body being built, byte for
// byte, its lists (the messages, the input items) written an item at a
// time into a buffer of the size they come to. json.Marshal writes the
// whole body into one buffer that doubles as it fills, then copies it
// out: a 45 MB Codex conversation built for Chat took the heap from 45 to
// 316 MiB, the buffers it outgrew being garbage until the next GC (#4004,
// jihuayu's profile on a 2 GiB server). Here no buffer outgrows the
// largest item. A value json.Marshal refuses gets json.Marshal's answer.
//
// spent names the list the builder made for this body alone (its
// messages, its input items): each of its items is let go once written,
// so the built conversation, strings joined from the request's parts
// among it, is garbage while the body fills instead of held beside it to
// the end (#4004). A value json.Marshal refuses is refused still, and the
// list is then left part spent.
//
// Past BodyKept of them, the written items aren't kept for the body
// either: each is measured, its bytes written to no buffer, and written
// again into the body once that is made. Kept, they were a copy of the
// conversation beside the body at its peak; written twice costs a large
// body's encoding once more, and a body under BodyKept nothing.
func MarshalBody(out map[string]any, spent string) ([]byte, error) {
	keys := make([]string, 0, len(out))
	for k := range out {
		// a key json.Marshal writes another way, before anything is spent
		if _, ok := AppendKey(nil, k, true); !ok {
			return json.Marshal(out)
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	vals := make([][]json.RawMessage, len(keys))
	kept := BodyKept
	n := 2
	for i, k := range keys {
		items, sizes, ok := marshalItems(out[k], k == spent, &kept)
		if !ok {
			return json.Marshal(out)
		}
		vals[i] = items
		n += len(k) + 4 + len(items) + sizes
	}
	dst := make([]byte, 0, n)
	dst = append(dst, '{')
	for i, k := range keys {
		if i > 0 {
			dst = append(dst, ',')
		}
		var ok bool
		if dst, ok = AppendKey(dst, k, true); !ok {
			return json.Marshal(out)
		}
		dst = append(dst, ':')
		items := vals[i]
		vals[i] = nil
		if !isSplitList(out[k]) {
			dst = append(dst, items[0]...)
			continue
		}
		dst = append(dst, '[')
		list := reflect.ValueOf(out[k])
		for j, it := range items {
			if j > 0 {
				dst = append(dst, ',')
			}
			if it != nil {
				dst = append(dst, it...)
				continue
			}
			// measured only: written now, straight into the body
			var err error
			if dst, err = appendJSONValue(dst, list.Index(j).Addr().Interface()); err != nil {
				return nil, err
			}
			if k == spent {
				list.Index(j).SetZero()
			}
		}
		dst = append(dst, ']')
	}
	return append(dst, '}'), nil
}

// isSplitList says whether marshalItems writes v an item at a time: a
// slice of two or more that isn't bytes and doesn't write itself.
func isSplitList(v any) bool {
	if _, ok := v.(json.Marshaler); ok {
		return false
	}
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() != reflect.Uint8 && rv.Len() > 1
}

// marshalItems is v as json.Marshal writes it: its items each on their
// own for a list isSplitList takes, or one piece; false when json.Marshal
// refuses any of it, and the bytes they come to. An item is kept while
// *kept, the bytes left to keep, is above 0; past it an item is only
// measured, nil among the items, and left as it was. spend sets each item
// kept to its zero value.
func marshalItems(v any, spend bool, kept *int) ([]json.RawMessage, int, bool) {
	if !isSplitList(v) {
		b, err := MarshalSized(v)
		*kept -= len(b)
		return []json.RawMessage{b}, len(b), err == nil
	}
	rv := reflect.ValueOf(v)
	items := make([]json.RawMessage, rv.Len())
	size := 0
	for i := range items {
		// by its address, as json.Marshal reaches a slice's items: a
		// MarshalJSON on the pointer is called
		it := rv.Index(i).Addr().Interface()
		if *kept <= 0 {
			n, ok := Size(it)
			if !ok {
				return nil, 0, false
			}
			size += n
			continue
		}
		b, err := MarshalSized(it)
		if err != nil {
			return nil, 0, false
		}
		items[i] = b
		size += len(b)
		*kept -= len(b)
		if spend {
			rv.Index(i).SetZero()
		}
	}
	return items, size, true
}

// MarshalSized is json.Marshal(v), written into one slice of its size.
// json.Marshal grows its buffer by doubling and then copies it out, so a
// long turn's text cost three to four times its size again on every
// request to a Chat upstream. The maps, lists, strings, bools and ints a
// body is built of are written here as encoding/json writes them; any
// other value is json.Marshal's own.
func MarshalSized(v any) ([]byte, error) {
	n, ok := Size(v)
	if !ok {
		return json.Marshal(v)
	}
	return appendJSONValue(make([]byte, 0, n), v)
}

// Size is how long json.Marshal(v) is; false when it fails.
func Size(v any) (int, bool) {
	switch v := v.(type) {
	case nil:
		return 4, true
	case string:
		return jsonStringSize(v), true
	case bool:
		if v {
			return 4, true
		}
		return 5, true
	case int:
		var b [20]byte
		return len(strconv.AppendInt(b[:0], int64(v), 10)), true
	case int64:
		var b [20]byte
		return len(strconv.AppendInt(b[:0], v, 10)), true
	case *any:
		// a []any's item, by its address
		if v == nil {
			return 4, true
		}
		return Size(*v)
	case *map[string]any:
		if v == nil {
			return 4, true
		}
		return Size(*v)
	case map[string]any:
		if v == nil {
			return 4, true
		}
		n := 2 + max(len(v)-1, 0)
		for k, x := range v {
			if !plainJSONKey(k) {
				return 0, false
			}
			m, ok := Size(x)
			if !ok {
				return 0, false
			}
			n += len(k) + 3 + m
		}
		return n, true
	case *[]map[string]any:
		if v == nil {
			return 4, true
		}
		return Size(*v)
	case []map[string]any:
		if v == nil {
			return 4, true
		}
		n := 2 + max(len(v)-1, 0)
		for _, x := range v {
			m, ok := Size(x)
			if !ok {
				return 0, false
			}
			n += m
		}
		return n, true
	case *[]any:
		if v == nil {
			return 4, true
		}
		return Size(*v)
	case []any:
		if v == nil {
			return 4, true
		}
		n := 2 + max(len(v)-1, 0)
		for _, x := range v {
			m, ok := Size(x)
			if !ok {
				return 0, false
			}
			n += m
		}
		return n, true
	}
	b, err := json.Marshal(v)
	return len(b), err == nil
}

// appendJSONValue appends json.Marshal(v) to dst (Size's values).
func appendJSONValue(dst []byte, v any) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return append(dst, "null"...), nil
	case string:
		return appendJSONString(dst, v), nil
	case bool:
		return strconv.AppendBool(dst, v), nil
	case int:
		return strconv.AppendInt(dst, int64(v), 10), nil
	case int64:
		return strconv.AppendInt(dst, v, 10), nil
	case *any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		return appendJSONValue(dst, *v)
	case *map[string]any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		return appendJSONValue(dst, *v)
	case map[string]any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			if !plainJSONKey(k) {
				return appendMarshalled(dst, v)
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		dst = append(dst, '{')
		for i, k := range keys {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = append(dst, '"')
			dst = append(dst, k...)
			dst = append(dst, '"', ':')
			var err error
			if dst, err = appendJSONValue(dst, v[k]); err != nil {
				return dst, err
			}
		}
		return append(dst, '}'), nil
	case *[]map[string]any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		return appendJSONValue(dst, *v)
	case []map[string]any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		dst = append(dst, '[')
		for i, x := range v {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			if dst, err = appendJSONValue(dst, x); err != nil {
				return dst, err
			}
		}
		return append(dst, ']'), nil
	case *[]any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		return appendJSONValue(dst, *v)
	case []any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		dst = append(dst, '[')
		for i, x := range v {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			if dst, err = appendJSONValue(dst, x); err != nil {
				return dst, err
			}
		}
		return append(dst, ']'), nil
	}
	return appendMarshalled(dst, v)
}

func appendMarshalled(dst []byte, v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return dst, err
	}
	return append(dst, b...), nil
}

// plainJSONKey is a key json.Marshal writes as it is, between quotes.
func plainJSONKey(k string) bool {
	for i := 0; i < len(k); i++ {
		if c := k[i]; c < 0x20 || c >= 0x7f || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return false
		}
	}
	return true
}

// jsonStringSize is how long json.Marshal(s) is.
func jsonStringSize(s string) int {
	n := 2
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"', c == '\\', c == '\b', c == '\f', c == '\n', c == '\r', c == '\t':
				n += 2
			case c < 0x20, c == '<', c == '>', c == '&':
				n += 6
			default:
				n++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			n += len(jsonstd.BadByte)
		case r == '\u2028' || r == '\u2029':
			n += 6
		default:
			n += size
		}
		i += size
	}
	return n
}

// appendJSONString appends s as encoding/json writes a string, its HTML
// characters escaped: each byte that isn't UTF-8 as jsonstd.BadByte, and
// U+2028 and U+2029 escaped.
func appendJSONString(dst []byte, s string) []byte {
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c >= 0x20 && c != '"' && c != '\\' && c != '<' && c != '>' && c != '&' {
				i++
				continue
			}
			dst = append(dst, s[start:i]...)
			switch c {
			case '"', '\\':
				dst = append(dst, '\\', c)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, s[start:i]...)
			dst = append(dst, jsonstd.BadByte...)
			i += size
			start = i
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			dst = append(dst, s[start:i]...)
			dst = append(dst, '\\', 'u', '2', '0', '2', hex[r&0xF])
			i += size
			start = i
			continue
		}
		i += size
	}
	dst = append(dst, s[start:]...)
	return append(dst, '"')
}

// BodyKept is how many bytes of a body's written items MarshalBody keeps
// to put in the body; past it they are measured and written again.
var BodyKept = 4 << 20

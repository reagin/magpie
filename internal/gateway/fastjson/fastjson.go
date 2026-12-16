package fastjson

import (
	"bytes"
	"encoding/json"
	"reflect"
)

// Decode is json.Unmarshal(data, dst), made for a request body: one
// field of a body of several megabytes is read without decoding the rest.
// encoding/json checks the whole input before decoding any of it, and
// steps through every byte of every string a byte at a time, so each read
// of a field of a long conversation cost as much as decoding all of it,
// and a request was read so a dozen times or more on its way (#1532,
// #1654: 0.1–0.3s of CPU at ~300k tokens).
//
// Here data is checked once (Valid, the same grammar as json.Valid),
// split at its members and elements without decoding them, and only the
// values dst has a place for are decoded: strings and booleans here,
// json.RawMessage as their bytes, structs, pointers, slices and maps of
// strings by their parts, and every other value by encoding/json itself.
// dst gets what json.Unmarshal gives it. Whatever this doesn't take on as
// json.Unmarshal would — data that isn't valid JSON, a type that decodes
// itself, an embedded field, a ",string" option, a key given twice, a value
// of the wrong type — goes to json.Unmarshal, dst zeroed first, so its
// error, and what it leaves in dst, are encoding/json's own. So does a dst
// that already holds something, which encoding/json decodes into in ways
// of its own (a slice's old elements are decoded over, not replaced).
func Decode(data []byte, dst any) error { return decodeJSONIn(data, dst, copyAll) }

// DecodeView is Decode for a reader that keeps nothing it decodes
// past its return and writes none of it: every raw value shares data's
// bytes, capped, where Decode copies what isn't a big share of a held
// body. A body a route has rewritten is held by nobody, so each reader of
// a rewritten Codex request copied its whole input to look at it: 1.4 of
// the 16.4 MB a 680 KB request allocated (#3383).
func DecodeView(data []byte, dst any) error { return decodeJSONIn(data, dst, shareRaw) }

// DecodeFacts is DecodeView for a reader that keeps nothing at all
// of what it decodes, not a string either: a string of plain ASCII is
// data's own bytes too, as FactStringView reads one. readFacts' parse is
// dropped as soon as its few facts are read (cloned), and copying every
// tool's description, every message's role and the system prompt was most
// of what it allocated.
func DecodeFacts(data []byte, dst any) error { return decodeJSONIn(data, dst, shareText) }

// jsonShare is how much of the bytes it decodes a Decode shares.
type jsonShare uint8

const (
	copyAll   jsonShare = iota // Decode: a copy, but of a held body
	shareRaw                   // DecodeView: raw values shared
	shareText                  // DecodeFacts: plain ASCII strings too
)

func decodeJSONIn(data []byte, dst any, share jsonShare) error {
	v := reflect.ValueOf(dst)
	if v.Kind() != reflect.Pointer || v.IsNil() || !v.Elem().IsZero() {
		return json.Unmarshal(data, dst)
	}
	var members []Span
	if len(data) >= MemoMin {
		var valid bool
		if valid, members = LongBody(data); !valid {
			return json.Unmarshal(data, dst)
		}
	} else if !Check(data) {
		return json.Unmarshal(data, dst)
	}
	return decodeValid(data, dst, v, members, share)
}

func decodeValid(data []byte, dst any, v reflect.Value, members []Span, share jsonShare) error {
	start := SkipSpace(data, 0)
	elemType := v.Type().Elem()
	if close := misfit(data[start], elemType); close != 0 {
		// An array or object where dst can't take one, as a caller trying
		// a string first and then a list of parts: return encoding/json's
		// exact UnmarshalTypeError without allocating a decodeState/scanner.
		if elemType.Kind() != reflect.Pointer {
			val := "array"
			if data[start] == '{' {
				val = "object"
			}
			return &json.UnmarshalTypeError{Value: val, Type: elemType, Offset: int64(start + 1)}
		}
		return json.Unmarshal(append(data[:start+1:start+1], close), dst)
	}
	if err := fillJSONIn(Trim(data), v.Elem(), members, share); err != nil {
		v.Elem().SetZero()
		return json.Unmarshal(data, dst)
	}
	return nil
}

// misfit is the closing bracket of the array or object that open starts
// when a value of type t can't hold it, or 0.
func misfit(open byte, t reflect.Type) byte {
	for {
		if t == rawMessageType || t.Implements(jsonUnmarshalerType) || t.Implements(textUnmarshalerType) ||
			reflect.PointerTo(t).Implements(jsonUnmarshalerType) || reflect.PointerTo(t).Implements(textUnmarshalerType) {
			return 0
		}
		if t.Kind() != reflect.Pointer {
			break
		}
		t = t.Elem()
	}
	switch k := t.Kind(); {
	case k == reflect.Interface:
	case open == '[' && k != reflect.Slice && k != reflect.Array:
		return ']'
	case open == '{' && k != reflect.Struct && k != reflect.Map:
		return '}'
	}
	return 0
}

// RawObject is json.Unmarshal(data, &m) for m a map[string]json.RawMessage.
func RawObject(data []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	err := Decode(data, &m)
	return m, err
}

// RawArray is json.Unmarshal(data, &a) for a a []json.RawMessage.
func RawArray(data []byte) ([]json.RawMessage, error) {
	var a []json.RawMessage
	err := Decode(data, &a)
	return a, err
}

// Member is one member of a JSON object, its value as it was written.
type Member struct {
	Key string
	Raw json.RawMessage
}

// Members is the members of the JSON object b, in its order.
func Members(b []byte) ([]Member, bool) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []Member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, false
		}
		k, _ := t.(string)
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil, false
		}
		out = append(out, Member{k, raw})
	}
	return out, true
}

func DecodeNumbers(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode(v)
}

// DecodeAny is raw, a valid JSON value, decoded as encoding/json decodes
// into an any, its numbers as they were written; nil when it doesn't
// decode.
func DecodeAny(raw []byte) any {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil
	}
	return v
}

// Carries says whether a JSON value is there and not null.
func Carries(raw json.RawMessage) bool {
	s := bytes.TrimSpace(raw)
	return len(s) > 0 && string(s) != "null"
}

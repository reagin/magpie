package fastjson

import (
	"encoding/json"
	"reflect"
)

// DecodePart is Decode for a value obtained from a successful JSON decode
// or extracted from a body already checked for validity.
func DecodePart(data json.RawMessage, dst any) error {
	return decodePart(data, dst, copyAll, nil)
}

// DecodePartView is DecodePart with the raw sharing behavior of DecodeView.
// It can reuse top-level member spans previously returned by LongBody(data).
func DecodePartView(data json.RawMessage, dst any, members ...Span) error {
	return decodePart(data, dst, shareRaw, members)
}

func decodePart(data json.RawMessage, dst any, share jsonShare, members []Span) error {
	v := reflect.ValueOf(dst)
	if SkipSpace(data, 0) >= len(data) || v.Kind() != reflect.Pointer || v.IsNil() || !v.Elem().IsZero() {
		return json.Unmarshal(data, dst)
	}
	return decodeValid(data, dst, v, members, share)
}

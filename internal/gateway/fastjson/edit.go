package fastjson

import (
	"bytes"

	"github.com/tidwall/gjson"
)

// RewriteTopMember calls rewrite with the last value named key in a valid
// JSON object. If rewrite accepts it, every occurrence gets the new value.
// The other bytes, including the original key spellings, are kept.
func RewriteTopMember(body []byte, key string, rewrite func([]byte) ([]byte, bool)) []byte {
	var members []Span
	if len(body) >= MemoMin {
		var valid bool
		if valid, members = LongBody(body); !valid {
			return body
		}
	} else if !Check(body) {
		return body
	}
	lead := SkipSpace(body, 0)
	raw := body[lead:]
	if raw[0] != '{' {
		return body
	}
	each := func(f func(int, int, int, int) bool) {
		if members == nil {
			EachMemberAt(raw, f)
			return
		}
		for _, m := range members {
			if !f(m.K0, m.K1, m.V0, m.V1) {
				return
			}
		}
	}
	var last []byte
	count, oldSize := 0, 0
	allEqual := true
	each(func(k0, k1, v0, v1 int) bool {
		if KeyIs(raw[k0:k1], key) {
			value := raw[v0:v1:v1]
			allEqual = allEqual && (last == nil || bytes.Equal(last, value))
			last = value
			count++
			oldSize += len(value)
		}
		return true
	})
	if last == nil {
		return body
	}
	value, ok := rewrite(last)
	if !ok || allEqual && bytes.Equal(last, value) {
		return body
	}
	out := make([]byte, 0, len(body)-oldSize+count*len(value))
	out = append(out, body[:lead]...)
	at := 0
	each(func(k0, k1, v0, v1 int) bool {
		if KeyIs(raw[k0:k1], key) {
			out = append(out, raw[at:v0]...)
			out = append(out, value...)
			at = v1
		}
		return true
	})
	return append(out, raw[at:]...)
}

// Editing a JSON body where gjson found a value: replacing the value, or
// adding to the end of an array, leaving every other byte as it was.

// at says whether r's raw text is where its Index says in body: gjson
// sets no Index for a value it can't place.
func Located(body []byte, r gjson.Result) bool {
	return r.Index > 0 && r.Index+len(r.Raw) <= len(body) && string(body[r.Index:r.Index+len(r.Raw)]) == r.Raw
}

// Spliced is body with r's value replaced by v.
func Spliced(body []byte, r gjson.Result, v []byte) []byte {
	if !Located(body, r) {
		return body
	}
	out := make([]byte, 0, len(body)+len(v))
	out = append(out, body[:r.Index]...)
	out = append(out, v...)
	return append(out, body[r.Index+len(r.Raw):]...)
}

// Appended is body with item added at the end of the array r.
func Appended(body []byte, r gjson.Result, item []byte) []byte {
	if !Located(body, r) {
		return body
	}
	end := r.Index + len(r.Raw) - 1 // its ]
	sep := ","
	if len(r.Array()) == 0 {
		sep = ""
	}
	return InsertAt(body, end, sep+string(item))
}

func InsertAt(body []byte, i int, s string) []byte {
	out := make([]byte, 0, len(body)+len(s))
	out = append(out, body[:i]...)
	out = append(out, s...)
	return append(out, body[i:]...)
}

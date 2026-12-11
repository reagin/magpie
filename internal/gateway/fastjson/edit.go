package fastjson

import "github.com/tidwall/gjson"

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

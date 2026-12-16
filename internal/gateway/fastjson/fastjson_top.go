package fastjson

import (
	"bytes"
	"strings"
	"unsafe"

	"github.com/tidwall/gjson"
)

// TopMember is the value of the member named key of body's top-level
// object, as decoding body into a map[string]json.RawMessage has it: the
// last of that name, the name read with its escapes. ok is false when
// body isn't a valid JSON object, found false when it has no such member.
// A long body is checked and split once (LongBody), so a rewrite asking
// whether it has anything to do costs no walk over the conversation.
func TopMember(body []byte, key string) (val []byte, found, ok bool) {
	var members []Span
	if len(body) >= MemoMin {
		var valid bool
		if valid, members = LongBody(body); !valid {
			return nil, false, false
		}
	} else if !Check(body) {
		return nil, false, false
	}
	raw := Trim(body)
	if raw[0] != '{' {
		return nil, false, false
	}
	eachMemberIn(raw, members, func(k, v []byte) bool {
		if KeyIs(k, key) {
			val, found = v, true
		}
		return true
	})
	return val, found, true
}

// TopGet is gjson.GetBytes(body, key) for key a plain top-level name (no
// path syntax): the first member of that name, its Index into body. A long
// body's members are found once (LongBody) and kept, where gjson walked
// the whole conversation again for each of the dozen fields a request is
// asked of on its way (model, thinking, temperature, tools…), and every
// byte of it for a field it doesn't have. A short body, or one that isn't
// a valid object, is gjson's.
func TopGet(body []byte, key string) gjson.Result {
	at, v, long := TopRaw(body, key)
	if !long {
		return gjson.GetBytes(body, key)
	}
	if v == nil {
		return gjson.Result{}
	}
	r := gjson.Parse(string(v))
	r.Index = at
	return r
}

// TopView is TopGet read in place: the result's strings are body's own
// bytes, so it is only for a reader that copies whatever it keeps and
// returns before body can change. TopGet copies the member whole, the
// messages of a relayed agent turn (precis1onz on X: a 512 MiB container
// went over with a few 10 MB turns at once).
func TopView(body []byte, key string) gjson.Result {
	at, v, long := TopRaw(body, key)
	if !long {
		return gjson.GetBytes(body, key)
	}
	if v == nil {
		return gjson.Result{}
	}
	r := gjson.Parse(BytesStr(v))
	r.Index = at
	return r
}

// TopRaw is TopGet's value as body's own bytes, nothing copied, and where
// it starts; long is false when body is short or not a valid object, and
// so not looked into.
func TopRaw(body []byte, key string) (at int, val []byte, long bool) {
	if len(body) < MemoMin {
		return 0, nil, false
	}
	valid, members := LongBody(body)
	if !valid || members == nil {
		return 0, nil, false
	}
	lead := SkipSpace(body, 0)
	raw := body[lead:]
	for _, m := range members {
		if KeyIs(raw[m.K0:m.K1], key) {
			return lead + m.V0, raw[m.V0:m.V1:m.V1], true
		}
	}
	return 0, nil, true
}

// WithoutTopMember is body without its top-level members named key (every
// one, as a body may name a key twice), every other byte as it came, the
// comma and spaces of a member taken out going with it. A body that isn't a
// valid JSON object, or has no such member, is returned as it is: a body
// that can't be read is not rewritten.
func WithoutTopMember(body []byte, key string) []byte {
	var members []Span
	if len(body) >= MemoMin {
		var valid bool
		if valid, members = LongBody(body); !valid {
			return body
		}
	} else if !Check(body) {
		return body
	}
	start := SkipSpace(body, 0)
	raw := Trim(body)
	if raw[0] != '{' {
		return body
	}
	if members == nil {
		EachMemberAt(raw, func(k0, k1, v0, v1 int) bool {
			members = append(members, Span{k0, k1, v0, v1})
			return true
		})
	}
	// each run of members named key is cut from its first key to the next
	// member's key, or, when it ends the object, from the end of the member
	// before it (its comma with it) to the end of its last value
	var cuts [][2]int
	for i := 0; i < len(members); {
		if !KeyIs(raw[members[i].K0:members[i].K1], key) {
			i++
			continue
		}
		j := i + 1
		for j < len(members) && KeyIs(raw[members[j].K0:members[j].K1], key) {
			j++
		}
		switch {
		case j < len(members):
			cuts = append(cuts, [2]int{members[i].K0, members[j].K0})
		case i > 0:
			cuts = append(cuts, [2]int{members[i-1].V1, members[j-1].V1})
		default:
			cuts = append(cuts, [2]int{1, len(raw) - 1})
		}
		i = j
	}
	if len(cuts) == 0 {
		return body
	}
	out := make([]byte, 0, len(body))
	out = append(out, body[:start]...)
	last := 0
	for _, c := range cuts {
		out = append(out, raw[last:c[0]]...)
		last = c[1]
	}
	out = append(out, raw[last:]...)
	return append(out, body[start+len(raw):]...)
}

// MemberOf is TopMember of obj, a valid JSON object.
func MemberOf(obj []byte, key string) (val []byte, found bool) {
	EachMember(obj, func(k, v []byte) bool {
		if KeyIs(k, key) {
			val, found = v, true
		}
		return true
	})
	return val, found
}

// KeyIs reports whether quoted, a valid JSON string, is key.
func KeyIs(quoted []byte, key string) bool {
	if len(quoted) == len(key)+2 && string(quoted[1:len(quoted)-1]) == key {
		return true
	}
	if bytes.IndexByte(quoted, '\\') < 0 {
		return false
	}
	s, _ := Unquote(quoted)
	return s == key
}

// InputItems calls f with each item of a Responses body's input, as
// decoding the body into a map[string]json.RawMessage and its input into
// a []json.RawMessage has them, until f returns false. ok is false when
// the body isn't a valid object or its input isn't an array (nor null,
// which has no items).
func InputItems(body []byte, f func(item []byte) bool) (ok bool) {
	in, found, ok := TopMember(body, "input")
	if !ok {
		return false
	}
	if !found || string(in) == "null" {
		return true
	}
	if in[0] != '[' {
		return false
	}
	EachElement(in, f)
	return true
}

// AnyInputItem reports whether any of a Responses body's input items
// (InputItems) is one f is looking for: whether a rewrite of them has
// anything to do, told without decoding the conversation. Most turns it
// hasn't, and each rewrite decoded all of it and the decoding was most
// of the CPU of a long Codex session's turn (#1532, #2354).
func AnyInputItem(body []byte, f func(item []byte) bool) (found bool) {
	InputItems(body, func(it []byte) bool {
		found = f(it)
		return !found
	})
	return found
}

// MemberOrNil is MemberOf of it when it is an object, as decoding it into
// a map[string]json.RawMessage reads it, and nil for any other value.
func MemberOrNil(it []byte, key string) []byte {
	if len(it) == 0 || it[0] != '{' {
		return nil
	}
	v, _ := MemberOf(it, key)
	return v
}

// GJSONList is the items of the list a gjson reader of body finds at its
// top-level member key, read in place: the first member of that name, as
// gjson takes it. ok is false where such a reader isn't told apart from
// gjson's by these helpers alone: body not a valid JSON object, the name
// given twice (a decode takes the last, gjson the first), or a value that
// isn't a list or null, which gjson's Array reads as a list of itself. A
// caller then asks gjson itself.
func GJSONList(body []byte, key string, f func(item []byte) bool) (ok bool) {
	var members []Span
	if len(body) >= MemoMin {
		var valid bool
		if valid, members = LongBody(body); !valid {
			return false
		}
	} else if !Check(body) {
		return false
	}
	raw := Trim(body)
	if raw[0] != '{' {
		return false
	}
	var val []byte
	n := 0
	eachMemberIn(raw, members, func(k, v []byte) bool {
		if KeyIs(k, key) {
			val, n = v, n+1
		}
		return n < 2
	})
	switch {
	case n == 0 || n == 1 && string(val) == "null":
		return true
	case n > 1 || val[0] != '[':
		return false
	}
	EachElement(val, f)
	return true
}

// GJSONMember is the first member named key of it, a valid JSON value,
// as gjson's Get reads it; nil when it is not an object or has none.
func GJSONMember(it []byte, key string) (val []byte) {
	if len(it) == 0 || it[0] != '{' {
		return nil
	}
	EachMember(it, func(k, v []byte) bool {
		if KeyIs(k, key) {
			val = v
			return false
		}
		return true
	})
	return val
}

// GJSONStr is gjson's Result.Str of raw, a valid JSON value: a string's
// insides as they are when it has no escape, gjson's reading of them when
// it has, and "" for any other kind of value. Nothing is copied for a
// plain string: it points into raw.
func GJSONStr(raw []byte) string {
	if len(raw) < 2 || raw[0] != '"' {
		return ""
	}
	if in := raw[1 : len(raw)-1]; bytes.IndexByte(in, '\\') < 0 {
		return unsafe.String(unsafe.SliceData(in), len(in))
	}
	return gjson.ParseBytes(raw).Str
}

// GJSONString is gjson's Result.String() of raw, a valid JSON value or
// nil for none: a string's GJSONStr, a number's or a list's or an
// object's own text, "true" or "false", and "" for null and none.
func GJSONString(raw []byte) string {
	if len(raw) > 0 && raw[0] == '"' {
		return GJSONStr(raw)
	}
	return gjson.ParseBytes(raw).String()
}

// GetIn is gjson.GetBytes read in place: what it finds points into body
// rather than into a copy. GetBytes copies the value it finds, and for a
// conversation's list that is the conversation, 45 MiB of a Codex turn
// for one look at its items (#4004). A string kept from the result keeps
// all of body: clone one that outlives the request, and never change body
// while one is held.
func plainGJSONSeg(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		switch s[i] {
		case '.', '#', '|', '@', '*', '?', '\\', '[', '{', ',', '!', '~', ':', '(', ')':
			return false
		}
	}
	return true
}

func GetIn(body []byte, path string) gjson.Result {
	if len(body) >= MemoMin && path != "" {
		top, rest, hasDot := strings.Cut(path, ".")
		if plainGJSONSeg(top) && (!hasDot || rest != "") && strings.IndexAny(rest, "|@#") < 0 {
			if valid, members := LongBody(body); valid && members != nil {
				lead := SkipSpace(body, 0)
				raw := Trim(body)
				for _, m := range members {
					k := raw[m.K0:m.K1]
					if bytes.IndexByte(k, '\\') >= 0 {
						return gjson.Get(unsafe.String(unsafe.SliceData(body), len(body)), path)
					}
					if len(k) == len(top)+2 && string(k[1:len(k)-1]) == top {
						val := raw[m.V0:m.V1]
						valStr := unsafe.String(unsafe.SliceData(val), len(val))
						if !hasDot {
							res := gjson.Parse(valStr)
							res.Index = lead + m.V0
							return res
						}
						res := gjson.Get(valStr, rest)
						if res.Index > 0 {
							res.Index += lead + m.V0
						}
						return res
					}
				}
				return gjson.Result{}
			}
		}
	}
	return gjson.Get(unsafe.String(unsafe.SliceData(body), len(body)), path)
}

// WithTopValue is obj, a valid JSON object, with the value of its last
// member named key put as val, every other byte as it came. An obj with
// no such member comes back as it is.
func WithTopValue(obj []byte, key string, val []byte) []byte {
	start := SkipSpace(obj, 0)
	raw := Trim(obj)
	if len(raw) == 0 || raw[0] != '{' {
		return obj
	}
	v0, v1 := -1, -1
	EachMemberAt(raw, func(k0, k1, s, e int) bool {
		if KeyIs(raw[k0:k1], key) {
			v0, v1 = s, e
		}
		return true
	})
	if v0 < 0 {
		return obj
	}
	out := make([]byte, 0, len(obj)-(v1-v0)+len(val))
	out = append(out, obj[:start+v0]...)
	out = append(out, val...)
	return append(out, obj[start+v1:]...)
}

// TopValue is gjson's value of body's top-level member key. A long body is
// asked through its split (TopMember), made once a request: gjson walked
// the whole conversation for a member Codex sends after it (#3394).
func TopValue(body []byte, key string) gjson.Result {
	if len(body) >= MemoMin {
		if v, found, ok := TopMember(body, key); ok {
			if !found {
				return gjson.Result{}
			}
			return gjson.ParseBytes(v)
		}
	}
	return gjson.GetBytes(body, key)
}

// Field is a short string field of a small JSON object, "" when it
// has none: a Chat image_url's detail, read past its url.
func Field(obj []byte, key string) string {
	if len(obj) == 0 || obj[0] != '{' {
		return ""
	}
	q := []byte(`"` + key + `"`)
	i := bytes.LastIndex(obj, q)
	if i < 0 {
		return ""
	}
	s := bytes.TrimLeft(obj[i+len(q):], " \t\r\n:")
	if len(s) < 2 || s[0] != '"' {
		return ""
	}
	end := bytes.IndexByte(s[1:], '"')
	if end < 0 || end > 16 {
		return ""
	}
	return string(s[1 : 1+end])
}

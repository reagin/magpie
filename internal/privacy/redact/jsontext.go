package redact

import (
	"encoding/json"
	"slices"
	"strings"
	"unsafe"
)

// unescapedView is s, JSON text, as long as s and read as the vendor reads
// it once unescaped, as far as the finders tell: an escape that stands for
// a newline, a tab or another control character has its letter read as
// one (\n as \ and a newline), and a \u escape's u and digits as line
// breaks, so neither starts or ends a word. A backslash, a quote and a
// slash escaped stay as written: the rules read \" as a quote and C:\\Users
// as a Windows path.
func unescapedView(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	b := []byte(s)
	for i := 0; i+1 < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		i++
		switch b[i] {
		case 'n', 'b', 'f':
			b[i] = '\n'
		case 'r':
			b[i] = '\r'
		case 't':
			b[i] = '\t'
		case 'u':
			for j := i; j < i+5 && j < len(b); j++ {
				b[j] = '\n'
			}
			i += 4
		}
	}
	return string(b)
}

// unescapedPut is put given each value unescaped, as the vendor and the
// agent read it: a private key's \n are newlines. A value that isn't a
// JSON string's text goes as it is.
func unescapedPut(put func(kind, v string) string) func(kind, v string) string {
	return func(kind, v string) string {
		if strings.IndexByte(v, '\\') >= 0 {
			var u string
			if json.Unmarshal([]byte(`"`+v+`"`), &u) == nil {
				v = u
			}
		}
		return put(kind, v)
	}
}

// outsideEscapes is found with no value starting or ending inside one of
// the escapes of s, JSON text: after an escape's backslash, as the n of
// \n, or among a \u00e9's digits. Masked there, it would leave a
// backslash before the placeholder or cut one off from its letter, and s
// would be JSON no longer (#3022). A value is cut back to the escapes'
// edges instead, so what it holds is still masked: the zoe@quill.dev of a
// model's "nzoe@quill.dev" read in \nzoe@quill.dev, a user's rule that
// reads up to the backslash of \". One left with nothing goes. Every
// finder's values go through here: the rules', the user's words, the
// model's and those known before.
// escapeAt reports whether pos (0 <= pos <= len(s)) falls strictly inside a
// JSON escape sequence (start < pos < end) of length 2 (\x) or 6 (\uXXXX,
// clamped to len(s)). Because no escape exceeds 6 bytes, a gap of 5 consecutive
// non-backslash bytes guarantees a fresh scan boundary, making the lookup O(1)
// in normal text. ok=false when the backward chain exceeds maxBack bytes, in
// which case the caller falls back to a linear single pass.
func escapeAt(s string, pos int) (from, to int, inside, ok bool) {
	if pos <= 0 {
		return 0, 0, false, true
	}
	lo := max(0, pos-5)
	if strings.LastIndexByte(s[lo:pos], '\\') < 0 {
		return 0, 0, false, true
	}
	const maxBack = 1024
	cur := lo
	for cur > 0 {
		if pos-cur > maxBack {
			return 0, 0, false, false
		}
		w := max(0, cur-5)
		k := strings.LastIndexByte(s[w:cur], '\\')
		if k < 0 {
			break
		}
		cur = w + k
	}
	for i := cur; i < pos; {
		k := strings.IndexByte(s[i:pos], '\\')
		if k < 0 {
			return 0, 0, false, true
		}
		i += k
		n := 2
		if i+1 < len(s) && s[i+1] == 'u' {
			n = 6
		}
		end := min(i+n, len(s))
		if pos < end {
			return i, end, true, true
		}
		i = end
	}
	return 0, 0, false, true
}

func outsideEscapesLinear(s string, found []span) []span {
	type endPt struct {
		pos   int
		idx   int
		isEnd bool
	}
	var stack [64]endPt
	var pts []endPt
	if len(found)*2 <= len(stack) {
		pts = stack[:0]
	} else {
		pts = make([]endPt, 0, len(found)*2)
	}
	maxPos := 0
	for i, f := range found {
		pts = append(pts, endPt{f.start, i, false}, endPt{f.end, i, true})
		maxPos = max(maxPos, f.start, f.end)
	}
	slices.SortFunc(pts, func(a, b endPt) int { return a.pos - b.pos })
	p := 0
	for i := 0; i < maxPos && p < len(pts); {
		k := strings.IndexByte(s[i:maxPos], '\\')
		if k < 0 {
			break
		}
		i += k
		n := 2
		if i+1 < len(s) && s[i+1] == 'u' {
			n = 6
		}
		end := min(i+n, len(s))
		for p < len(pts) && pts[p].pos <= i {
			p++
		}
		for p < len(pts) && pts[p].pos < end {
			if pts[p].isEnd {
				found[pts[p].idx].end = i
			} else {
				found[pts[p].idx].start = end
			}
			p++
		}
		i = end
	}
	out := found[:0]
	for _, f := range found {
		if f.start < f.end {
			out = append(out, f)
		}
	}
	return out
}

func outsideEscapes(s string, found []span) []span {
	if len(found) == 0 {
		return found
	}
	out := found[:0]
	for i := range found {
		f := found[i]
		_, to, inS, okS := escapeAt(s, f.start)
		if !okS {
			return append(out, outsideEscapesLinear(s, found[i:])...)
		}
		from, _, inE, okE := escapeAt(s, f.end)
		if !okE {
			return append(out, outsideEscapesLinear(s, found[i:])...)
		}
		if inS {
			f.start = to
		}
		if inE {
			f.end = from
		}
		if f.start < f.end || (!inS && !inE && strings.IndexByte(s, '\\') < 0) {
			out = append(out, f)
		}
	}
	return out
}

// inStrings is found, for s JSON text (a tool call's arguments), with
// each value inside the one string it starts in: cut at that string's
// closing quote, or started at the first string inside it. A value that
// is a whole bare value (a number under "password":) is kept, and its
// placeholder goes in quoted (span.bare); one in nothing else, across a
// key's quotes, a colon or a brace, goes. Masked over the quote, the
// arguments were JSON no longer: the local model reads a password's ! and
// the "} after it as one token, and {"cmd":"export DB_PASSWORD=Hunt3r!"}
// went as {"cmd":"export DB_PASSWORD={{SECRET_…}}}; a user's rule
// tok-\S+ took the "} too. The vendor turned away every turn that
// replayed the call, and Codex reconnected over and over
// (xiaojiang091499 on X). Every finder's values go through here, as
// through outsideEscapes. Text that isn't JSON is left as it is.
func inStrings(s string, found []span) []span {
	if len(found) == 0 || !json.Valid(unsafe.Slice(unsafe.StringData(s), len(s))) {
		return found
	}
	n := len(found)
	var orderStack [32]int
	var order []int
	if n <= len(orderStack) {
		order = orderStack[:n]
	} else {
		order = make([]int, n)
	}
	for i := range n {
		order[i] = i
	}
	// Insertion sort keeps small span lists allocation-free; slices.SortFunc
	// handles larger slices in O(n log n).
	if n <= 32 {
		for i := 1; i < n; i++ {
			v := order[i]
			sv := found[v].start
			j := i - 1
			for j >= 0 && found[order[j]].start > sv {
				order[j+1] = order[j]
				j--
			}
			order[j+1] = v
		}
	} else {
		slices.SortFunc(order, func(a, b int) int { return found[a].start - found[b].start })
	}
	var keepMask uint64
	var keepSlice []bool
	if n > 64 {
		keepSlice = make([]bool, n)
	}
	setKeep := func(idx int) {
		if n <= 64 {
			keepMask |= 1 << uint(idx)
		} else {
			keepSlice[idx] = true
		}
	}
	isKept := func(idx int) bool {
		if n <= 64 {
			return keepMask&(1<<uint(idx)) != 0
		}
		return keepSlice[idx]
	}
	// Sweep non-empty string literal interiors [strA, strB) using SIMD
	// strings.IndexByte, advancing only as far as needed by sorted starts.
	scanPos := 0
	strA, strB := 0, 0
	hasStr := false
	nextStr := func() bool {
		for scanPos < len(s) {
			k := strings.IndexByte(s[scanPos:], '"')
			if k < 0 {
				scanPos = len(s)
				return false
			}
			open := scanPos + k
			j := open + 1
			for j < len(s) {
				q := strings.IndexByte(s[j:], '"')
				if q < 0 {
					scanPos = len(s)
					return false
				}
				closeQ := j + q
				bs := 0
				for p := closeQ - 1; p > open && s[p] == '\\'; p-- {
					bs++
				}
				if bs%2 == 0 {
					scanPos = closeQ + 1
					if closeQ > open+1 {
						strA, strB = open+1, closeQ
						return true
					}
					break
				}
				j = closeQ + 1
			}
		}
		return false
	}
	for _, idx := range order {
		f := found[idx]
		for !hasStr || strB <= f.start {
			if !nextStr() {
				hasStr = false
				break
			}
			hasStr = true
		}
		if hasStr && strA < f.end {
			found[idx].start = max(f.start, strA)
			found[idx].end = min(f.end, strB)
			setKeep(idx)
		} else if bareValue(s, f.start, f.end) {
			found[idx].bare = true
			setKeep(idx)
		}
	}
	out := found[:0]
	for i := range n {
		if isKept(i) {
			out = append(out, found[i])
		}
	}
	return out
}

// bareValue says s[a:b], JSON text outside its strings, is all of one
// bare value: an object's (after :) or an array's (after [ or ,), with
// the , } or ] that ends it after it.
func bareValue(s string, a, b int) bool {
	if a >= b || strings.ContainsAny(s[a:b], " \t\r\n{}[]\",:") {
		return false
	}
	i := a - 1
	for i >= 0 && isSpace(s[i]) {
		i--
	}
	k := b
	for k < len(s) && isSpace(s[k]) {
		k++
	}
	return i >= 0 && strings.IndexByte(":[,", s[i]) >= 0 && (k == len(s) || strings.IndexByte(",}]", s[k]) >= 0)
}

// noNumbers is found without what is a piece of a decimal number of s:
// digits right after the point of 5.13800138000, or right before the
// point of 13800138000.5. A number is judged whole, and the fraction of
// a height, a price or a coordinate is not a phone or a card number
// because its digits happen to check (willz on Discord). Nor is a number
// that stands bare as a JSON value: "timestamp": 17929036837 in a session
// file is a count or a time, and a phone, a card or an ID number in JSON
// is a string (id.null on Discord). Only personal data's kinds, whoever
// found them (a rule, the model, a value known before): a secret is
// masked wherever it is, and what the user chose (their words, their
// rules) stays theirs.
func noNumbers(s string, found []span) []span {
	return slices.DeleteFunc(found, func(f span) bool {
		_, personal := kindCats[f.kind]
		return personal && f.by != ByWord && f.by != ByYours && (inDecimal(s, f.start, f.end) || jsonNumber(s, f.start, f.end))
	})
}

// jsonNumber says s[a:b] is all of a bare JSON number, by where it sits:
// digits only, an object's value ("key": …) or an element of an array of
// numbers ([…, …]), and nothing after it but the , } or ] that ends a
// value. "phone": "13800138000" is a string, and phone:13800138000 and
// "call 13800138000, thanks" are text, so each is still masked.
func jsonNumber(s string, a, b int) bool {
	if a >= b || strings.Trim(s[a:b], digits) != "" {
		return false
	}
	space := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
	k := b
	for k < len(s) && space(s[k]) {
		k++
	}
	if k < len(s) && strings.IndexByte(",}]", s[k]) < 0 {
		return false
	}
	i := a - 1
	for i >= 0 && space(s[i]) {
		i--
	}
	if i < 0 {
		return false
	}
	switch s[i] {
	case ':':
		for i--; i >= 0 && space(s[i]); i-- {
		}
		return i >= 0 && s[i] == '"'
	case '[', ',':
		// back over the numbers before it to the array's [
		for ; i >= 0; i-- {
			if s[i] == '[' {
				return true
			}
			if strings.IndexByte(digits+",.-+eE", s[i]) < 0 && !space(s[i]) {
				return false
			}
		}
	}
	return false
}

// inDecimal says s[a:b] starts with a digit that is a decimal's fraction
// (a digit and a point before it) or ends with a digit that is its whole
// part (a point and a digit after it).
func inDecimal(s string, a, b int) bool {
	isDigit := func(i int) bool { return i >= 0 && i < len(s) && s[i] >= '0' && s[i] <= '9' }
	return isDigit(a) && a >= 2 && s[a-1] == '.' && isDigit(a-2) ||
		isDigit(b-1) && b+1 < len(s) && s[b] == '.' && isDigit(b+1)
}

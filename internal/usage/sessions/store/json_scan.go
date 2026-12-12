package store

import (
	"bytes"
	"encoding/json"
	"math"
	"unicode/utf8"
)

func EqFoldASCIIStr(b []byte, lit string) bool {
	if len(b) != len(lit) {
		return false
	}
	for i := range len(b) {
		c, d := b[i], lit[i]
		if c == d {
			continue
		}
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if 'A' <= d && d <= 'Z' {
			d += 'a' - 'A'
		}
		if c != d {
			return false
		}
	}
	return true
}

func ScanPlainJSONKey(b []byte, i int) (key []byte, next int, ok bool) {
	if i >= len(b) || b[i] != '"' {
		return nil, i, false
	}
	start := i + 1
	end := bytes.IndexByte(b[start:], '"')
	if end < 0 {
		return nil, i, false
	}
	key = b[start : start+end]
	for _, c := range key {
		if c == '\\' || c < ' ' {
			return nil, i, false
		}
	}
	return key, start + end + 1, true
}

func skipStrictJSONString(b []byte, i int) (int, bool) {
	if i >= len(b) || b[i] != '"' {
		return i, false
	}
	j := i + 1
	for j < len(b) {
		k := bytes.IndexByte(b[j:], '"')
		if k < 0 {
			return i, false
		}
		q := j + k
		bs := 0
		for p := q - 1; p > i && b[p] == '\\'; p-- {
			bs++
		}
		if bs%2 == 0 {
			for p := i + 1; p < q; p++ {
				c := b[p]
				if c < ' ' {
					return i, false
				}
				if c == '\\' {
					p++
					if p >= q {
						return i, false
					}
					switch b[p] {
					case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
					case 'u':
						if p+4 >= q {
							return i, false
						}
						for _, h := range b[p+1 : p+5] {
							if !('0' <= h && h <= '9' || 'a' <= h && h <= 'f' || 'A' <= h && h <= 'F') {
								return i, false
							}
						}
						p += 4
					default:
						return i, false
					}
				}
			}
			return q + 1, true
		}
		j = q + 1
	}
	return i, false
}

func SkipStrictJSONNumber(b []byte, i int) (int, bool) {
	if i < len(b) && b[i] == '-' {
		i++
	}
	if i >= len(b) {
		return i, false
	}
	if b[i] == '0' {
		i++
	} else if '1' <= b[i] && b[i] <= '9' {
		i++
		for i < len(b) && '0' <= b[i] && b[i] <= '9' {
			i++
		}
	} else {
		return i, false
	}
	if i < len(b) && b[i] == '.' {
		i++
		if i >= len(b) || b[i] < '0' || b[i] > '9' {
			return i, false
		}
		for i < len(b) && '0' <= b[i] && b[i] <= '9' {
			i++
		}
	}
	if i < len(b) && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < len(b) && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if i >= len(b) || b[i] < '0' || b[i] > '9' {
			return i, false
		}
		for i < len(b) && '0' <= b[i] && b[i] <= '9' {
			i++
		}
	}
	return i, true
}

func SkipStrictJSONVal(b []byte, i, depth int) (int, bool) {
	if i >= len(b) || depth > 256 {
		return i, false
	}
	switch b[i] {
	case '"':
		return skipStrictJSONString(b, i)
	case '{':
		i = SkipJSONSpace(b, i+1)
		if i < len(b) && b[i] == '}' {
			return i + 1, true
		}
		for {
			var ok bool
			i, ok = skipStrictJSONString(b, i)
			if !ok {
				return i, false
			}
			i = SkipJSONSpace(b, i)
			if i >= len(b) || b[i] != ':' {
				return i, false
			}
			i, ok = SkipStrictJSONVal(b, SkipJSONSpace(b, i+1), depth+1)
			if !ok {
				return i, false
			}
			i = SkipJSONSpace(b, i)
			if i >= len(b) {
				return i, false
			}
			if b[i] == ',' {
				i = SkipJSONSpace(b, i+1)
				continue
			}
			if b[i] == '}' {
				return i + 1, true
			}
			return i, false
		}
	case '[':
		i = SkipJSONSpace(b, i+1)
		if i < len(b) && b[i] == ']' {
			return i + 1, true
		}
		for {
			var ok bool
			i, ok = SkipStrictJSONVal(b, i, depth+1)
			if !ok {
				return i, false
			}
			i = SkipJSONSpace(b, i)
			if i >= len(b) {
				return i, false
			}
			if b[i] == ',' {
				i = SkipJSONSpace(b, i+1)
				continue
			}
			if b[i] == ']' {
				return i + 1, true
			}
			return i, false
		}
	case 't':
		if i+4 <= len(b) && string(b[i:i+4]) == "true" {
			return i + 4, true
		}
		return i, false
	case 'f':
		if i+5 <= len(b) && string(b[i:i+5]) == "false" {
			return i + 5, true
		}
		return i, false
	case 'n':
		if i+4 <= len(b) && string(b[i:i+4]) == "null" {
			return i + 4, true
		}
		return i, false
	default:
		return SkipStrictJSONNumber(b, i)
	}
}

func ParseJSONPlainInt(b []byte, i int, dst *int) (int, bool) {
	if i >= len(b) {
		return i, false
	}
	if b[i] == 'n' {
		if i+4 <= len(b) && string(b[i:i+4]) == "null" {
			return i + 4, true
		}
		return i, false
	}
	neg := false
	if b[i] == '-' {
		neg = true
		i++
		if i >= len(b) {
			return i, false
		}
	}
	if b[i] == '0' {
		i++
		if i < len(b) && (b[i] >= '0' && b[i] <= '9' || b[i] == '.' || b[i] == 'e' || b[i] == 'E') {
			return i, false
		}
		*dst = 0
		return i, true
	}
	if b[i] < '1' || b[i] > '9' {
		return i, false
	}
	var acc uint64
	limit := uint64(math.MaxInt)
	if neg {
		limit++
	}
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		d := uint64(b[i] - '0')
		if acc > (limit-d)/10 {
			return i, false
		}
		acc = acc*10 + d
		i++
	}
	if i < len(b) && (b[i] == '.' || b[i] == 'e' || b[i] == 'E') {
		return i, false
	}
	if neg {
		*dst = -int(acc)
	} else {
		*dst = int(acc)
	}
	return i, true
}

func ParseStrictJSONString(b []byte, i int, isCCStr bool, dst *string) (int, bool) {
	if i >= len(b) {
		return i, false
	}
	if b[i] == 'n' {
		if i+4 <= len(b) && string(b[i:i+4]) == "null" {
			if isCCStr {
				*dst = ""
			}
			return i + 4, true
		}
		return i, false
	}
	if b[i] != '"' {
		return i, false
	}
	start := i + 1
	end := bytes.IndexByte(b[start:], '"')
	if end >= 0 {
		inner := b[start : start+end]
		if bytes.IndexByte(inner, '\\') < 0 {
			for _, c := range inner {
				if c < ' ' {
					return i, false
				}
			}
			if !utf8.Valid(inner) {
				return i, false
			}
			*dst = string(inner)
			return start + end + 1, true
		}
	}
	qEnd, ok := skipStrictJSONString(b, i)
	if !ok {
		return i, false
	}
	var s string
	if json.Unmarshal(b[i:qEnd], &s) != nil {
		return i, false
	}
	*dst = s
	return qEnd, true
}

func SkipJSONSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\r' || b[i] == '\n') {
		i++
	}
	return i
}

func SkipJSONString(b []byte, i int) (int, bool) {
	i++
	for i < len(b) {
		j := bytes.IndexByte(b[i:], '"')
		if j < 0 {
			return 0, false
		}
		i += j
		bs := 0
		for k := i - 1; k >= 0 && b[k] == '\\'; k-- {
			bs++
		}
		i++
		if bs%2 == 0 {
			return i, true
		}
	}
	return 0, false
}

func SkipJSONValue(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '"':
		return SkipJSONString(b, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				var ok bool
				i, ok = SkipJSONString(b, i)
				if !ok {
					return 0, false
				}
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return 0, false
	default:
		start := i
		for i < len(b) {
			c := b[i]
			if c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				break
			}
			i++
		}
		return i, i > start
	}
}

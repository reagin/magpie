package redact

import (
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// anyCases are the patterns that find a user's word in any case, by word.
// Capped at maxAnyCases so dynamic caller input cannot grow memory without bound.
var anyCases struct {
	sync.Mutex
	m map[string]*regexp.Regexp
}

const maxAnyCases = 4096

// anyCase finds w as written but in any case (Unicode's simple folding, so
// a word whose case changes its length in bytes is still found whole).
func anyCase(w string) *regexp.Regexp {
	anyCases.Lock()
	re, ok := anyCases.m[w]
	anyCases.Unlock()
	if ok {
		return re
	}
	re = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(w))
	anyCases.Lock()
	if anyCases.m == nil || len(anyCases.m) >= maxAnyCases {
		anyCases.m = make(map[string]*regexp.Regexp)
	}
	anyCases.m[w] = re
	anyCases.Unlock()
	return re
}

func isASCIIBytes(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// hasCrossScriptASCIIFold reports whether ASCII w contains 'k'/'K' (folds to
// Kelvin sign U+212A) or 's'/'S' (folds to Latin small letter long s U+017F)
// under Unicode simple case folding used by Go's RE2 (?i).
func hasCrossScriptASCIIFold(w string) bool {
	for i := 0; i < len(w); i++ {
		switch w[i] {
		case 'k', 'K', 's', 'S':
			return true
		}
	}
	return false
}

// indexFoldASCII finds the first ASCII case-insensitive match of lowerW (which
// must be pure ASCII and already lowercased, len >= 1) in s, scanning in L1-
// friendly chunks with SIMD strings.IndexByte.
func indexFoldASCII(s string, lowerW []byte) int {
	n := len(lowerW)
	if n == 0 {
		return 0
	}
	if len(s) < n {
		return -1
	}
	c0lo := lowerW[0]
	c0hi := c0lo
	if c0lo >= 'a' && c0lo <= 'z' {
		c0hi = c0lo - ('a' - 'A')
	}
	limit := len(s) - n + 1
	if c0lo == c0hi {
		for off := 0; off < limit; {
			k := strings.IndexByte(s[off:limit], c0lo)
			if k < 0 {
				return -1
			}
			pos := off + k
			if matchFoldASCIITail(s[pos+1:pos+n], lowerW[1:]) {
				return pos
			}
			off = pos + 1
		}
		return -1
	}
	const chunk = 4096
	for off := 0; off < limit; {
		end := min(off+chunk, limit)
		sub := s[off:end]
		a := strings.IndexByte(sub, c0lo)
		bLim := len(sub)
		if a >= 0 {
			bLim = a
		}
		b := strings.IndexByte(sub[:bLim], c0hi)
		hit := a
		if b >= 0 {
			hit = b
		}
		if hit < 0 {
			off = end
			continue
		}
		pos := off + hit
		if matchFoldASCIITail(s[pos+1:pos+n], lowerW[1:]) {
			return pos
		}
		off = pos + 1
	}
	return -1
}

func matchFoldASCIITail(s string, lowerTail []byte) bool {
	for i, want := range lowerTail {
		c := s[i]
		if c == want {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != want {
			return false
		}
	}
	return true
}

// wordRune says r is a letter, a digit or _ of a script that puts spaces
// between words. Chinese and Japanese don't, so a word of theirs is found
// inside their text, and a Latin word right beside a Chinese letter
// ("用ABC做") is still whole.
func wordRune(r rune) bool {
	if r == '_' {
		return true
	}
	if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
		return false
	}
	return !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
}

// wholeWord says s[a:b], a word the user asked to mask, is a word of its
// own in s: where its first or last letter is a wordRune, the letter
// beside it in s isn't one. A number is one with its decimals, so a digit
// at its edge also has no "." and digit beside it: 123456 is not whole in
// 0.123456 or 123456.78, while "v1." ends a sentence.
func wholeWord(s string, a, b int) bool {
	first, _ := utf8.DecodeRuneInString(s[a:b])
	last, _ := utf8.DecodeLastRuneInString(s[a:b])
	if wordRune(first) && a > 0 {
		r, n := utf8.DecodeLastRuneInString(s[:a])
		if wordRune(r) {
			return false
		}
		if unicode.IsDigit(first) && r == '.' {
			if p, _ := utf8.DecodeLastRuneInString(s[:a-n]); unicode.IsDigit(p) {
				return false
			}
		}
	}
	if wordRune(last) && b < len(s) {
		r, n := utf8.DecodeRuneInString(s[b:])
		if wordRune(r) {
			return false
		}
		if unicode.IsDigit(last) && r == '.' {
			if f, _ := utf8.DecodeRuneInString(s[b+n:]); unicode.IsDigit(f) {
				return false
			}
		}
	}
	return true
}

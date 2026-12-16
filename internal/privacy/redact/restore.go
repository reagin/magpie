package redact

import (
	"html"
	"net/url"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// placeholderBody is a placeholder without its braces, as a model may write
// one back: API_KEY_k3v9x2mq, phone_b5puzbfv, PHONE_B5PUZBFV.
var placeholderBody = lazyre.New(`[A-Za-z][A-Za-z0-9_]*_[A-Za-z2-7]{8}`)

// The ways a model writes a placeholder's braces and the spaces in them
// back: as given; percent-encoded, in a link's target; as an HTML page's
// entities; escaped, as Markdown has a brace.
var (
	openBraces  = []string{`\{`, "{", "%7B", "%7b", "&#123;", "&#x7b;", "&#x7B;", "&lbrace;", "&lcub;"}
	closeBraces = []string{`\}`, "}", "%7D", "%7d", "&#125;", "&#x7d;", "&#x7D;", "&rbrace;", "&rcub;"}
	braceSpaces = []string{" ", "\t", "%20"}
)

// Restore puts the values back in s. escaped is for text that is itself
// JSON (a tool call's arguments), where a value goes in escaped.
//
// A model doesn't always write a placeholder back as it was given: it
// writes {{ PHONE_b5puzbfv }} as a template has it, drops a brace, or the
// braces, or changes the case. Any of those is put back too when what is
// left names a placeholder this magpie made: its kind and the 8 of its
// hash, which no other text has by chance (shensmart on Discord).
func Restore(s string, escaped bool) string { return restore(s, escaped, nil, nil) }

// restore is Restore, counting in put, when it isn't nil, each
// placeholder it put a value back for, and in unresolved each placeholder
// it no longer has a value for.
func restore(s string, escaped bool, put map[string]int, unresolved *int) string {
	mu.RLock()
	defer mu.RUnlock()
	if unresolved != nil {
		*unresolved += unresolvedIn(s)
	}
	if len(values) == 0 {
		return s
	}
	s = restoreShapes(s, put)
	if !strings.Contains(s, "_") {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range placeholderBody.FindAllStringIndex(s, -1) {
		a, z := m[0], m[1]
		if a >= 2 && s[a-2] == '%' && s[a-1] == '7' && (s[a] == 'B' || s[a] == 'b') && a+1 < z && isLetter(s[a+1]) {
			a++ // found from the B of a link's %7B
		}
		if a < last || a > 0 && isWordByte(s[a-1]) && !encodedBefore(s[:a]) || z < len(s) && isWordByte(s[z]) {
			continue
		}
		p := canonical(s[a:z])
		v, ok := values[p]
		if !ok {
			continue
		}
		a, z, enc := braces(s, a, z)
		if a < last {
			continue
		}
		if put != nil {
			put[p]++
		}
		b.WriteString(s[last:a])
		switch enc {
		case '%':
			v = url.PathEscape(v)
		case '&':
			v = html.EscapeString(v)
		}
		if escaped {
			v = jsonEscape(v)
		}
		b.WriteString(v)
		last = z
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// unresolvedIn counts placeholders in s that values has no value for.
// A canonical placeholder is enough to know magpie made one: its kind and
// eight-letter hash are not ordinary text (canonical).
func unresolvedIn(s string) int {
	if !strings.Contains(s, "{{") || !strings.Contains(s, "_") {
		return 0
	}
	n := 0
	for _, p := range placeholderRe.FindAllString(s, -1) {
		if _, ok := values[p]; !ok {
			n++
		}
	}
	return n
}

// canonical is the placeholder Mask wrote for body, whatever its case.
func canonical(body string) string {
	cut := len(body) - 8
	return "{{" + strings.ToUpper(body[:cut]) + strings.ToLower(body[cut:]) + "}}"
}

func isWordByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
}

// encodedBefore says pre, the text before a placeholder's body, ends in
// a percent-encoded brace, and the spaces after it, as a link's target
// has them (%7B%7B%20): they end in a word's letters and digits, and the
// body after them is a word of its own all the same.
func encodedBefore(pre string) bool {
	for strings.HasSuffix(pre, "%20") {
		pre = pre[:len(pre)-3]
	}
	return len(pre) >= 3 && strings.EqualFold(pre[len(pre)-3:], "%7B")
}

// braces widens s[a:z], a placeholder's body, over the braces the model
// wrote around it, and the spaces inside them: both of {{ and }}, or one
// of them dropped ({{X} or {X}}), or just {{ or just }}. A single brace
// on one side alone is the text's own ({X as in code) and stays. A brace
// may be written in any of openBraces' and closeBraces' ways, Markdown's
// \{ only with a \} on the other side: alone, its backslash is a Windows
// path's (C:\dir\{{X}}). enc is how the braces widened over were
// encoded: '%' percent-encoded, '&' as HTML, so the value goes in the
// same way, or 0.
func braces(s string, a, z int) (int, int, byte) {
	la, l, lenc, lmd := widen(s, a, -1, openBraces)
	rz, r, renc, rmd := widen(s, z, 1, closeBraces)
	if lmd && !rmd {
		la, l, lenc, _ = widen(s, a, -1, openBraces[1:])
	}
	if rmd && !lmd {
		rz, r, renc, _ = widen(s, z, 1, closeBraces[1:])
	}
	var enc byte
	if l == 2 || l == 1 && r >= 1 {
		a, enc = la, lenc
	}
	if r == 2 || r == 1 && l >= 1 {
		z, enc = rz, max(enc, renc)
	}
	return a, z, enc
}

// widen goes from i in s, back (dir -1) or on (1), over the spaces
// inside a placeholder's braces and then up to two of the braces in bs.
// It says where it ended, how many braces it went over, how they were
// encoded (encodedAs) and whether one was Markdown's (bs[0]).
func widen(s string, i, dir int, bs []string) (end, n int, enc byte, md bool) {
	next := func(ts []string) string {
		for _, t := range ts {
			if dir < 0 && strings.HasSuffix(s[:i], t) || dir > 0 && strings.HasPrefix(s[i:], t) {
				return t
			}
		}
		return ""
	}
	for t := next(braceSpaces); t != ""; t = next(braceSpaces) {
		i += dir * len(t)
		if len(t) > 1 {
			enc = '%'
		}
	}
	for ; n < 2; n++ {
		t := next(bs)
		if t == "" {
			break
		}
		i += dir * len(t)
		enc = max(enc, encodedAs(t))
		md = md || t[0] == '\\'
	}
	return i, n, enc, md
}

// encodedAs is how a brace written as t is encoded: '%', '&' or 0.
func encodedAs(t string) byte {
	switch t[0] {
	case '%', '&':
		return t[0]
	}
	return 0
}

// maxPlaceholder is the longest placeholder Mask writes: {{, a kind (a
// user's rule may name one up to maxKind long), _, the 8 of the hash, }}.
const maxPlaceholder = len("{{") + maxKind + len("_") + 8 + len("}}")

// partialTail is how much of the end of s may be the start of a
// placeholder the next piece of a stream finishes, in any of the ways
// Restore takes one back: {{API_, {{ phone_b5, PHONE_b5puzbfv} — or, with
// no brace before it, a last word that starts as a placeholder this magpie
// made does (PHO, PHONE_b5pu), or is one whose }} may still come.
func partialTail(s string) int {
	if n := max(braceTail(s), encodedTail(s)); n > 0 {
		return n
	}
	return max(wordTail(s), shapeTail(s))
}

// encodedTail is braceTail for braces written in another of openBraces'
// and closeBraces' ways (%7B%7BAPI_, SECRET_k3v9x2mq%7D), read as the
// braces they are, and for the start of one such brace the next piece
// finishes (%7, &#12).
func encodedTail(s string) int {
	w := s[max(0, len(s)-3*maxPlaceholder-16):]
	if !strings.ContainsAny(w, `%&\`) {
		return 0
	}
	var plain []byte
	var at []int // where each byte of plain starts in w
	part := -1   // where the start of a brace the next piece finishes is
	tokens := [][]string{openBraces, closeBraces, braceSpaces}
	for j := 0; j < len(w); {
		var c byte
		n := 0
		for k, ts := range tokens {
			for _, t := range ts {
				if len(t) > 1 && strings.HasPrefix(w[j:], t) {
					c, n = "{} "[k], len(t)
					break
				}
			}
			if n > 0 {
				break
			}
		}
		if n == 0 {
			for _, ts := range tokens[:2] {
				for _, t := range ts {
					if len(t) > len(w)-j && strings.HasPrefix(t, w[j:]) {
						part = j
					}
				}
			}
			if part >= 0 {
				break
			}
			c, n = w[j], 1
		}
		plain = append(plain, c)
		at = append(at, j)
		j += n
	}
	if part < 0 {
		if n := braceTail(string(plain)); n > 0 {
			return len(w) - at[len(plain)-n]
		}
		return 0
	}
	// the start of a brace held, and what is before it as braceTail
	// would hold it: {{X} with %7 to come, which may be its last brace
	hold := len(w) - part
	if n := braceTail(string(plain)); n > 0 {
		hold = len(w) - at[len(plain)-n]
	}
	at = append(at, part)
	for _, c := range []byte("{} ") {
		if n := braceTail(string(append(plain, c))); n > 0 {
			hold = max(hold, len(w)-at[len(plain)+1-n])
		}
	}
	return hold
}

// braceTail is a tail from {, or {{, on: then spaces, a placeholder's body
// or the start of one, then spaces and one } at most.
func braceTail(s string) int {
	i := strings.LastIndexByte(s, '{')
	if i < 0 {
		return 0
	}
	if i > 0 && s[i-1] == '{' {
		i--
	}
	t := s[i:]
	if len(t) >= maxPlaceholder+4 || strings.Contains(t, "}}") {
		return 0
	}
	body := strings.TrimLeft(t, "{")
	body = strings.TrimLeft(body, " \t")
	if body == "" {
		return len(t) // {, {{, {{␠
	}
	if c := body[0]; !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
		return 0
	}
	j := 0
	for j < len(body) && isWordByte(body[j]) {
		j++
	}
	rest := strings.TrimLeft(body[j:], " \t")
	if rest != "" && rest != "}" {
		return 0
	}
	if j < len(body) && placeholderBody.FindString(body[:j]) != body[:j] {
		return 0 // a space or a brace after something that is no placeholder
	}
	return len(t)
}

// wordTail is the last word of s, where it may be a placeholder's body as
// a model writes one without braces: the start of one of the kinds this
// magpie has made placeholders of, up to the 8 of its hash. A word of
// text that only starts like a kind is held for an event and then goes
// on, unchanged.
func wordTail(s string) int {
	i := len(s)
	for i > 0 && isWordByte(s[i-1]) {
		i--
	}
	w := s[i:]
	if w == "" || len(w) > maxKind+9 || !(w[0] >= 'A' && w[0] <= 'Z') {
		return 0
	}
	u := strings.ToUpper(w)
	mu.RLock()
	defer mu.RUnlock()
	for k := range kinds {
		k += "_"
		if strings.HasPrefix(k, u) {
			return len(w)
		}
		if strings.HasPrefix(u, k) && len(u)-len(k) <= 8 && strings.Trim(strings.ToLower(u[len(k):]), "abcdefghijklmnopqrstuvwxyz234567") == "" {
			return len(w)
		}
	}
	return 0
}

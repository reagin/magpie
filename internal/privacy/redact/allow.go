package redact

import (
	"strings"
)

// allows says the user lets v, found as kind, go as written
// (Options.Allow): one value in full, in any case, or a pattern with * in
// it for a kind of host or route name met as it comes (*-singapore-*,
// binedge-*; StringKe, #7973). A pattern needs minLiteral characters
// besides its stars, or it is only the value it is written as: * alone
// would let everything go. Nor does a pattern let a vendor's key or token
// go (a rule's kind other than SECRET, a crypto wallet's, the user's own
// rules'): a pattern meant for host names can match one by chance, so
// only the key written out in full lets it go.
func (o Options) allows(kind, v string) bool {
	for _, a := range o.Allow {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if strings.EqualFold(a, v) {
			return true
		}
		if wildcard(a) && wildKind(kind) && wildcardEqual(a, v) {
			return true
		}
	}
	return false
}

// allowsWhole says v is on Never mask written out in full: all of it goes
// as written, whatever is found inside it. A value a pattern lets go keeps
// what no pattern lets go masked inside it (keyInPattern).
func (o Options) allowsWhole(v string) bool {
	for _, a := range o.Allow {
		if a = strings.TrimSpace(a); a != "" && strings.EqualFold(a, v) {
			return true
		}
	}
	return false
}

// keyInPattern says f, found inside a value a Never mask pattern let go,
// is masked still: a value no pattern lets go on its own (a vendor's key,
// a rule of the user's own; wildKind), as it would be with the pattern
// taken out. "deploy*" for a deploy name the local model found let the
// GitHub key in deploy.ghp_… go as written.
func keyInPattern(f span) bool {
	kind := f.kind
	if f.by == ByYours {
		kind = ""
	}
	return !wildKind(kind)
}

// minLiteral is how many characters other than * a pattern on the Never
// mask list has at least.
const minLiteral = 4

// wildcard says the Never mask value a is a pattern.
func wildcard(a string) bool {
	return strings.Contains(a, "*") && len(a)-strings.Count(a, "*") >= minLiteral
}

// wildKind says a pattern may let a value of kind go: personal data, a
// network's names (kindCats), or a value the local model or a secret's
// name found (SECRET).
func wildKind(kind string) bool {
	_, ok := kindCats[kind]
	return ok || kind == "SECRET"
}

// wildcardEqual matches pattern, in which * stands for any run of
// characters (none too), against v, ignoring case.
func wildcardEqual(pattern, v string) bool {
	parts := strings.Split(strings.ToLower(pattern), "*")
	v = strings.ToLower(v)
	if len(v) < len(parts[0])+len(parts[len(parts)-1]) || !strings.HasPrefix(v, parts[0]) || !strings.HasSuffix(v, parts[len(parts)-1]) {
		return false
	}
	v = v[len(parts[0]) : len(v)-len(parts[len(parts)-1])]
	for _, p := range parts[1 : len(parts)-1] {
		k := strings.Index(v, p)
		if k < 0 {
			return false
		}
		v = v[k+len(p):]
	}
	return true
}

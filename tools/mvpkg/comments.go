package main

import (
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// rewriteComments puts the new names in the comments that name the old
// ones. A moved name old=New reads New inside the new package, sub.New in
// the old one and parent.Old as sub.New in the importers' dirs (in). A
// staying name exported for -up, ^old=New, reads New in the old package
// and parent.New inside the new one. Only names that read as identifiers
// (camelCase, or with a digit) are rewritten bare, never an English word.
func rewriteComments(dir, sub string, mapping map[string]string, in []string) int {
	absDir, _ := filepath.Abs(dir)
	parent := filepath.Base(absDir)
	inside := filepath.Join(dir, sub)
	sub = filepath.Base(sub)
	moved, ups, qualified := map[string]string{}, map[string]string{}, map[string]string{}
	for o, n := range mapping {
		if strings.HasPrefix(o, "^") {
			ups[o[1:]] = n
			continue
		}
		moved[o] = n
		qualified[parent+"."+o] = sub + "." + n
	}
	changed := rewriteWith(dir, identifiers(moved), func(n string) string { return sub + "." + n })
	changed += rewriteWith(inside, identifiers(moved), func(n string) string { return n })
	changed += rewriteWith(dir, identifiers(ups), func(n string) string { return n })
	changed += rewriteWith(inside, identifiers(ups), func(n string) string { return parent + "." + n })
	for _, d := range in {
		changed += rewriteWith(d, qualified, func(n string) string { return n })
	}
	return changed
}

// humps counts the capitals and digits of name after its first letter.
func humps(name string) int {
	n := 0
	for _, r := range name[1:] {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			n++
		}
	}
	return n
}

// identifiers is mapping without the names that could be English words.
func identifiers(mapping map[string]string) map[string]string {
	out := map[string]string{}
	for o, n := range mapping {
		if len(o) > 1 && strings.IndexFunc(o[1:], func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' }) >= 0 {
			out[o] = n
		}
	}
	return out
}

// rewriteWith rewrites, in the comments of dir's files, each name of
// mapping to as(its new name), and says how many files changed.
func rewriteWith(dir string, mapping map[string]string, as func(string) string) int {
	if len(mapping) == 0 {
		return 0
	}
	var olds []string
	for o := range mapping {
		olds = append(olds, regexp.QuoteMeta(o))
	}
	sort.Slice(olds, func(i, j int) bool { return len(olds[i]) > len(olds[j]) })
	re := regexp.MustCompile(`\b(` + strings.Join(olds, "|") + `)\b`)
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	changed := 0
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			fail("%v", err)
		}
		fset := token.NewFileSet()
		file := fset.AddFile(path, -1, len(src))
		var s scanner.Scanner
		s.Init(file, src, nil, scanner.ScanComments)
		type span struct {
			off       int
			text, new string
		}
		var spans []span
		var comments []span
		code := map[string]bool{} // the identifiers the file's code has
		for {
			pos, tok, lit := s.Scan()
			if tok == token.EOF {
				break
			}
			switch tok {
			case token.IDENT:
				code[lit] = true
			case token.COMMENT:
				comments = append(comments, span{off: file.Offset(pos), text: lit})
			}
		}
		for _, c := range comments {
			repl := re.ReplaceAllStringFunc(c.text, func(old string) string {
				// the old name still in the file's code is another thing's
				// (a field, a method, a local, a setting): the comment may
				// be about that, so it is left as it is
				if code[old] {
					return old
				}
				// a name with one hump (apiKey) may be another thing's, a
				// field of a file format, say: it is rewritten only where
				// the code uses what it names
				if humps(old) < 2 && !code[mapping[old]] {
					return old
				}
				return as(mapping[old])
			})
			if repl != c.text {
				spans = append(spans, span{c.off, c.text, repl})
			}
		}
		if len(spans) == 0 {
			continue
		}
		for i := len(spans) - 1; i >= 0; i-- {
			sp := spans[i]
			src = append(src[:sp.off], append([]byte(sp.new), src[sp.off+len(sp.text):]...)...)
		}
		os.WriteFile(path, src, 0o644)
		changed++
	}
	return changed
}

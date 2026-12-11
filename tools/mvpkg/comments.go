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

// rewriteComments puts the moved declarations' new names in the comments
// that name them: the new name inside the new package, pkg.Name in the old
// one. Only names that read as identifiers (camelCase, or with a digit) are
// rewritten, never an English word.
func rewriteComments(dir, sub string, mapping map[string]string) int {
	var olds []string
	for o := range mapping {
		if strings.IndexFunc(o, func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' }) > 0 {
			olds = append(olds, o)
		}
	}
	sort.Slice(olds, func(i, j int) bool { return len(olds[i]) > len(olds[j]) })
	if len(olds) == 0 {
		return 0
	}
	re := regexp.MustCompile(`\b(` + strings.Join(olds, "|") + `)\b`)
	changed := 0
	for _, d := range []string{dir, filepath.Join(dir, sub)} {
		files, _ := filepath.Glob(filepath.Join(d, "*.go"))
		inside := d != dir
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
				off  int
				text string
				new  string
			}
			var spans []span
			for {
				pos, tok, lit := s.Scan()
				if tok == token.EOF {
					break
				}
				if tok != token.COMMENT {
					continue
				}
				repl := re.ReplaceAllStringFunc(lit, func(old string) string {
					if inside {
						return mapping[old]
					}
					return sub + "." + mapping[old]
				})
				if repl != lit {
					spans = append(spans, span{file.Offset(pos), lit, repl})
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
	}
	return changed
}

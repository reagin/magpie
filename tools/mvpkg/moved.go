package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// checkMoved says whether a file split within dir only moved code: each
// top-level declaration of old (with its doc comment) and each line of its
// comments is found, as written, in dir's files as many times. A comment
// line's indentation is left out, so a long function split into steps
// (steps) keeps the comments of the code that moved out of its blocks; the
// function itself is then the one declaration not found. old is the file
// before the split, outside dir (git show HEAD:path > old.go). What is
// missing or was changed is listed, and the run fails.
func checkMoved(dir, old string) {
	oldDecls, oldComments := map[string]int{}, map[string]int{}
	readDecls(old, oldDecls, oldComments)
	tests := strings.HasSuffix(old, "_test.go")
	newDecls, newComments := map[string]int{}, map[string]int{}
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") == tests {
			readDecls(f, newDecls, newComments)
		}
	}
	var lost []string
	for _, c := range []struct {
		what     string
		old, new map[string]int
	}{{"declaration", oldDecls, newDecls}, {"comment", oldComments, newComments}} {
		for text, n := range c.old {
			if c.new[text] < n {
				first, _, _ := strings.Cut(text, "\n")
				lost = append(lost, fmt.Sprintf("%s not found as written: %s", c.what, first))
			}
		}
	}
	sort.Strings(lost)
	for _, l := range lost {
		fmt.Println(l)
	}
	fmt.Printf("%d declarations and %d comments of %s: %d not found\n", len(oldDecls), len(oldComments), old, len(lost))
	if len(lost) > 0 {
		os.Exit(1)
	}
}

// readDecls counts path's top-level declarations, each from its doc
// comment, and its comments, by their text. Imports are left out: a split
// gives each file its own.
func readDecls(path string, decls, comments map[string]int) {
	src, err := os.ReadFile(path)
	if err != nil {
		fail("%v", err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		fail("%v", err)
	}
	text := func(from, to token.Pos) string {
		return string(src[fset.Position(from).Offset:fset.Position(to).Offset])
	}
	for _, d := range f.Decls {
		start := d.Pos()
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Doc != nil {
				start = d.Doc.Pos()
			}
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			if d.Doc != nil {
				start = d.Doc.Pos()
			}
		}
		decls[text(start, d.End())]++
	}
	for _, c := range f.Comments {
		for _, l := range strings.Split(text(c.Pos(), c.End()), "\n") {
			comments[strings.TrimSpace(l)]++
		}
	}
}

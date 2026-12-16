package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/imports"
)

// relocate moves the top-level declarations named (funcs, methods as
// Type.method, and single-spec types, vars and consts) from wherever they
// are in dir into the file into, made when missing: a step within one
// package, which needs no rewriting of uses. A declaration takes along
// the comments standing apart above it (a section's heading), and into
// is given the imports of every file a declaration left, so none has to
// be guessed: a package imported under another name, or one of two
// packages of the same name, keeps the one its file imported. The
// imports a file no longer uses are dropped.
func relocate(dir, namesFlag, into string) {
	want := map[string]bool{}
	for _, n := range strings.Split(namesFlag, ",") {
		if n = strings.TrimSpace(n); n != "" {
			want[n] = true
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	target := filepath.Join(dir, into)
	type cut struct{ start, end int }
	var moved []string
	found := map[string]bool{}
	pkgName := ""
	touched := map[string][]byte{}
	var specs []*ast.ImportSpec
	for _, path := range files {
		if path == target {
			continue
		}
		// a test's declarations go to a test file, the rest to a file
		if strings.HasSuffix(path, "_test.go") != strings.HasSuffix(into, "_test.go") {
			continue
		}
		src, _ := os.ReadFile(path)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
		if err != nil {
			fail("%v", err)
		}
		pkgName = f.Name.Name
		var cuts []cut
		line := func(p token.Pos) int { return fset.Position(p).Line }
		prevEnd := f.Name.End()
		for _, d := range f.Decls {
			from := prevEnd
			// a comment on the declaration's last line is its own
			end := d.End()
			for _, c := range f.Comments {
				if c.Pos() >= end && line(c.Pos()) == line(d.End()) {
					end = c.End()
				}
			}
			prevEnd = end
			name := ""
			var doc *ast.CommentGroup
			switch d := d.(type) {
			case *ast.FuncDecl:
				name, doc = d.Name.Name, d.Doc
				if d.Recv != nil && len(d.Recv.List) == 1 {
					t := d.Recv.List[0].Type
					if s, ok := t.(*ast.StarExpr); ok {
						t = s.X
					}
					// a generic type's receiver names its parameters
					switch g := t.(type) {
					case *ast.IndexExpr:
						t = g.X
					case *ast.IndexListExpr:
						t = g.X
					}
					if id, ok := t.(*ast.Ident); ok {
						name = id.Name + "." + name
					}
				}
			case *ast.GenDecl:
				// a group goes whole, named by its first name
				if d.Tok == token.IMPORT || len(d.Specs) == 0 {
					continue
				}
				doc = d.Doc
				switch s := d.Specs[0].(type) {
				case *ast.TypeSpec:
					name = s.Name.Name
				case *ast.ValueSpec:
					if len(s.Names) >= 1 {
						name = s.Names[0].Name
					}
				}
			}
			if !want[name] {
				continue
			}
			start := d.Pos()
			if doc != nil {
				start = doc.Pos()
			}
			// comments between the declaration before and this one go
			// with this one
			for _, c := range f.Comments {
				if c.Pos() > from && c.End() <= start {
					start = c.Pos()
					break
				}
			}
			cuts = append(cuts, cut{fset.Position(start).Offset, fset.Position(end).Offset})
			found[name] = true
		}
		if len(cuts) == 0 {
			continue
		}
		specs = append(specs, f.Imports...)
		sort.Slice(cuts, func(i, j int) bool { return cuts[i].start > cuts[j].start })
		for _, c := range cuts {
			end := c.end
			for end < len(src) && src[end] == '\n' {
				end++
			}
			moved = append(moved, string(src[c.start:c.end]))
			src = append(src[:c.start], src[end:]...)
		}
		touched[path] = src
	}
	for n := range want {
		if !found[n] {
			fail("no declaration %s", n)
		}
	}
	dst, err := os.ReadFile(target)
	if err != nil {
		dst = []byte("package " + pkgName + "\n")
	}
	for i := len(moved) - 1; i >= 0; i-- {
		dst = append(append(dst, '\n'), moved[i]...)
		dst = append(dst, '\n')
	}
	dst = withImports(target, dst, specs)
	touched[target] = dst
	for path, src := range touched {
		out, err := imports.Process(path, src, &imports.Options{Comments: true, TabIndent: true, TabWidth: 8})
		if err != nil {
			fail("%s: %v", path, err)
		}
		if err := os.WriteFile(path, out, 0o644); err != nil {
			fail("%v", err)
		}
	}
	fmt.Printf("relocated %d declarations into %s\n", len(moved), into)
}

// withImports adds to the file src the imports in specs it lacks, by the
// names they had; imports.Process then drops those it does not use.
// Blank and dot imports are a file's own and are not carried over.
func withImports(path string, src []byte, specs []*ast.ImportSpec) []byte {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		fail("%s: %v", path, err)
	}
	for _, sp := range specs {
		name := ""
		if sp.Name != nil {
			name = sp.Name.Name
		}
		if name == "_" || name == "." {
			continue
		}
		p, err := strconv.Unquote(sp.Path.Value)
		if err != nil {
			fail("%s: %v", path, err)
		}
		astutil.AddNamedImport(fset, f, name, p)
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, f); err != nil {
		fail("%s: %v", path, err)
	}
	return b.Bytes()
}

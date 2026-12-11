package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// fixDocNames makes each doc comment that begins with its declaration's
// name in another case (left by an export) begin with the name as
// declared, in the .go files of dirs.
func fixDocNames(dirs []string) {
	n := 0
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, path := range files {
			src, err := os.ReadFile(path)
			if err != nil {
				fail("%v", err)
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
			if err != nil {
				fail("%v", err)
			}
			var es []edit
			check := func(doc *ast.CommentGroup, name string) {
				if doc == nil || len(doc.List) == 0 || name == "_" {
					return
				}
				c := doc.List[0]
				word, _, _ := strings.Cut(strings.TrimPrefix(c.Text, "// "), " ")
				if strings.HasPrefix(c.Text, "// ") && word != name && strings.EqualFold(word, name) {
					es = append(es, edit{fset.Position(c.Pos()).Offset + 3, len(word), name})
				}
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					check(d.Doc, d.Name.Name)
				case *ast.GenDecl:
					for _, s := range d.Specs {
						var names []*ast.Ident
						doc := d.Doc
						switch s := s.(type) {
						case *ast.TypeSpec:
							names = []*ast.Ident{s.Name}
							if s.Doc != nil {
								doc = s.Doc
							}
						case *ast.ValueSpec:
							names = s.Names
							if s.Doc != nil {
								doc = s.Doc
							}
						}
						if len(names) > 0 && (len(d.Specs) == 1 || doc != d.Doc) {
							check(doc, names[0].Name)
						}
					}
				}
			}
			if len(es) > 0 {
				os.WriteFile(path, applyEdits(src, es), 0o644)
				n += len(es)
			}
		}
	}
	fmt.Printf("doc comments fixed: %d\n", n)
}

package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

// renameInPackage renames package-level declarations and every use of
// them, by type information, never a local of the same name: specs are
// old=new.
func renameInPackage(dir string, specs []string) {
	pkg := load(dir)
	fset, info, scope := pkg.Fset, pkg.TypesInfo, pkg.Types.Scope()
	edits := map[string][]edit{}
	for _, spec := range specs {
		old, nw, ok := strings.Cut(spec, "=")
		if !ok {
			fail("bad spec %q", spec)
		}
		var obj types.Object
		if tname, member, ok := strings.Cut(old, "."); ok {
			// T.member: a field or method of T, by object
			tn, _ := scope.Lookup(tname).(*types.TypeName)
			if tn == nil {
				fail("no type %s", tname)
			}
			if o, _, _ := types.LookupFieldOrMethod(tn.Type(), true, pkg.Types, member); o != nil {
				obj = o
			}
			if o, _, _ := types.LookupFieldOrMethod(tn.Type(), true, pkg.Types, nw); o != nil {
				fail("%s.%s is taken", tname, nw)
			}
			old = member
		} else {
			obj = scope.Lookup(old)
			if scope.Lookup(nw) != nil {
				fail("%s is taken", nw)
			}
		}
		if obj == nil {
			fail("no declaration %s", old)
		}
		n := 0
		visit := func(id *ast.Ident) {
			p := fset.Position(id.Pos())
			edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, len(id.Name), nw})
			n++
		}
		for id, o := range info.Defs {
			if o == obj {
				visit(id)
			}
		}
		for id, o := range info.Uses {
			if o == obj || originOf(o) == obj {
				visit(id)
			}
		}
		// a doc comment that begins with the old name
		for _, f := range pkg.Syntax {
			for _, d := range f.Decls {
				var doc *ast.CommentGroup
				var name *ast.Ident
				switch d := d.(type) {
				case *ast.FuncDecl:
					doc, name = d.Doc, d.Name
				}
				if doc != nil && name != nil && info.Defs[name] == obj && strings.HasPrefix(doc.List[0].Text, "// "+old+" ") {
					p := fset.Position(doc.List[0].Pos() + 3)
					edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, len(old), nw})
				}
			}
		}
		fmt.Printf("%s → %s: %d places\n", old, nw, n)
	}
	_ = token.NoPos
	writeEdits(fset, edits)
}

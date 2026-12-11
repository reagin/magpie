package main

import (
	"fmt"
	"os"
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/packages"
)

// renameInPackage renames package-level declarations and every use of
// them, by type information, never a local of the same name: specs are
// old=new.
func renameInPackage(dir string, specs []string) {
	pkg := load(dir)
	fset, info, scope := pkg.Fset, pkg.TypesInfo, pkg.Types.Scope()
	edits := map[string][]edit{}
	outside := map[string]string{} // declKey of a renamed exported object -> its new name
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
		// a package-level name is found by its new name wherever it is
		// used: no local, import or builtin of that name may be in scope
		if !strings.Contains(spec[:strings.Index(spec, "=")], ".") {
			if why := renameShadowed(pkg, obj, nw); why != "" {
				if os.Getenv("MVPKG_SKIP") != "" {
					fmt.Printf("skip %s: %s\n", old, why)
					continue
				}
				fail("%s → %s: %s", old, nw, why)
			}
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
		if obj.Exported() {
			outside[declKey(fset, obj.Pos())] = nw
		}
		// a doc comment that begins with the old name
		for _, f := range pkg.Syntax {
			for _, d := range f.Decls {
				var doc *ast.CommentGroup
				var name *ast.Ident
				switch d := d.(type) {
				case *ast.FuncDecl:
					doc, name = d.Doc, d.Name
				case *ast.GenDecl:
					if len(d.Specs) == 1 {
						switch sp := d.Specs[0].(type) {
						case *ast.TypeSpec:
							doc, name = d.Doc, sp.Name
						case *ast.ValueSpec:
							if len(sp.Names) == 1 {
								doc, name = d.Doc, sp.Names[0]
							}
						}
					}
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
	// the other packages first: their load reads this one as it was
	if len(outside) > 0 {
		n := renameOutside(pkg, outside)
		fmt.Printf("%d places in other packages\n", n)
	}
	writeEdits(fset, edits)
}

// renameOutside renames, in every other package of the module that
// imports pkg (tests too), the uses of pkg's exported objects whose
// declKey renames maps to a new name.
func renameOutside(pkg *packages.Package, renames map[string]string) int {
	all, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedImports, Dir: pkg.Module.Dir, Tests: true}, "./...")
	if err != nil {
		fail("%v", err)
	}
	var paths []string
	seen := map[string]bool{}
	for _, p := range all {
		if _, ok := p.Imports[pkg.PkgPath]; ok && !seen[p.PkgPath] && p.PkgPath != pkg.PkgPath {
			seen[p.PkgPath] = true
			paths = append(paths, p.PkgPath)
		}
	}
	if len(paths) == 0 {
		return 0
	}
	mode := packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedDeps
	pkgs, err := packages.Load(&packages.Config{Mode: mode, Dir: pkg.Module.Dir, Tests: true}, paths...)
	if err != nil {
		fail("%v", err)
	}
	edits := map[string][]edit{}
	done := map[string]bool{}
	n := 0
	var fset *token.FileSet
	for _, q := range pkgs {
		if q.PkgPath == pkg.PkgPath || strings.HasSuffix(q.ID, ".test]") && q.Name == pkg.Name {
			continue
		}
		fset = q.Fset
		for id, o := range q.TypesInfo.Uses {
			if o.Pkg() == nil {
				continue
			}
			if v, isVar := o.(*types.Var); !(isVar && v.Embedded()) && o.Pkg().Path() != pkg.PkgPath {
				continue
			}
			nw, ok := renames[declKey(q.Fset, originOf(o).Pos())]
			if !ok {
				// a field that embeds a renamed type is named by it
				if v, isVar := o.(*types.Var); isVar && v.Embedded() {
					t := v.Type()
					if p, isPtr := t.(*types.Pointer); isPtr {
						t = p.Elem()
					}
					if n, isNamed := t.(*types.Named); isNamed {
						nw, ok = renames[declKey(q.Fset, n.Obj().Pos())]
					}
				}
				if !ok || id.Name == nw {
					continue
				}
			}
			p := q.Fset.Position(id.Pos())
			if done[p.Filename+":"+fmt.Sprint(p.Offset)] {
				continue
			}
			done[p.Filename+":"+fmt.Sprint(p.Offset)] = true
			edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, len(id.Name), nw})
			n++
		}
	}
	if fset != nil {
		writeEdits(fset, edits)
	}
	return n
}

// renameShadowed says why obj can't take the name nw in pkg: a use of it
// in a scope where nw already means something else, an import of that
// name in a file, or a builtin of that name. "" when it can.
func renameShadowed(pkg *packages.Package, obj types.Object, nw string) string {
	if types.Universe.Lookup(nw) != nil {
		return "a builtin is named " + nw
	}
	top := pkg.Types.Scope()
	for i := 0; i < top.NumChildren(); i++ {
		if top.Child(i).Lookup(nw) != nil {
			return "a file imports " + nw
		}
	}
	for id, o := range pkg.TypesInfo.Uses {
		if o != obj && originOf(o) != obj {
			continue
		}
		in := top.Innermost(id.Pos())
		if in == nil {
			continue
		}
		if _, there := in.LookupParent(nw, id.Pos()); there != nil && there.Parent() != top {
			return fmt.Sprintf("%s is a local where it is used at %s", nw, pkg.Fset.Position(id.Pos()))
		}
	}
	return ""
}

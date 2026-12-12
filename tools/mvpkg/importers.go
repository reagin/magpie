package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"strconv"

	"golang.org/x/tools/go/packages"
)

// movedName is a moved declaration's name in its new package, and whether
// it is package-level (used as pkg.Name) or a field or method.
type movedName struct {
	name     string
	pkgLevel bool
}

// declKey is a declaration's place, the same across separate loads.
func declKey(fset *token.FileSet, pos token.Pos) string {
	p := fset.Position(pos)
	return p.Filename + ":" + strconv.Itoa(p.Offset)
}

// importers are the edits to every other package of the module, tests too,
// that uses what moves: old.Name becomes sub.New, a renamed member its new
// name. In a file that imports another package named sub, the new one is
// imported as <old><sub> (providercodex), whose name aliases says.
func importers(src *packages.Package, sub, newPath string, moved map[string]movedName) (map[string][]edit, map[string]string) {
	all, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedImports, Dir: src.Module.Dir, Tests: true}, "./...")
	if err != nil {
		fail("%v", err)
	}
	var paths []string
	seen := map[string]bool{}
	for _, p := range all {
		if _, ok := p.Imports[src.PkgPath]; ok && !seen[p.PkgPath] {
			seen[p.PkgPath] = true
			paths = append(paths, p.PkgPath)
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	mode := packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedDeps
	pkgs, err := packages.Load(&packages.Config{Mode: mode, Dir: src.Module.Dir, Tests: true}, paths...)
	if err != nil {
		fail("%v", err)
	}
	edits := map[string][]edit{}
	aliases := map[string]string{}
	done := map[string]bool{}
	for _, q := range pkgs {
		if q.PkgPath == src.PkgPath {
			continue
		}
		for _, f := range q.Syntax {
			name := q.Fset.Position(f.Pos()).Filename
			if done[name] {
				continue
			}
			done[name] = true
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					id, ok := n.X.(*ast.Ident)
					if !ok {
						return true
					}
					pn, ok := q.TypesInfo.Uses[id].(*types.PkgName)
					if !ok || pn.Imported().Path() != src.PkgPath {
						return true
					}
					if o := q.TypesInfo.Uses[n.Sel]; o != nil {
						if m, ok := moved[declKey(q.Fset, originOf(o).Pos())]; ok && m.pkgLevel {
							qual := sub
							if inner := q.Types.Scope().Innermost(id.Pos()); inner != nil {
								if _, hide := inner.LookupParent(sub, id.Pos()); hide != nil && !isImportOf(hide, newPath) {
									if _, other := hide.(*types.PkgName); !other {
										fail("%s: %s hides the package %s is qualified with", q.Fset.Position(hide.Pos()), sub, m.name)
									}
									qual = src.Name + sub
									if _, taken := inner.LookupParent(qual, id.Pos()); taken != nil {
										fail("%s: %s and %s are both taken", q.Fset.Position(id.Pos()), sub, qual)
									}
									aliases[name] = qual
								}
							}
							p := q.Fset.Position(id.Pos())
							end := q.Fset.Position(n.Sel.End())
							edits[name] = append(edits[name], edit{p.Offset, end.Offset - p.Offset, qual + "." + m.name})
						}
					}
					return false
				case *ast.Ident:
					o := q.TypesInfo.Uses[n]
					if o == nil || !isMember(o) {
						return true
					}
					if m, ok := moved[declKey(q.Fset, originOf(o).Pos())]; ok && !m.pkgLevel && m.name != n.Name {
						p := q.Fset.Position(n.Pos())
						edits[name] = append(edits[name], edit{p.Offset, len(n.Name), m.name})
					}
				}
				return true
			})
		}
	}
	return edits, aliases
}

// originOf is the generic declaration o is an instance of.
func originOf(o types.Object) types.Object {
	switch o := o.(type) {
	case *types.Func:
		return o.Origin()
	case *types.Var:
		return o.Origin()
	}
	return o
}

// isImportOf says whether o is the import of path: a file that imports
// the package moved into already is qualified with that import's name.
func isImportOf(o types.Object, path string) bool {
	pn, ok := o.(*types.PkgName)
	return ok && pn.Imported().Path() == path
}

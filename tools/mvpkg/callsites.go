package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"
	"strings"
)

// callsites lists where each package-level function named is called, and
// whether a *T is in scope there and by what name: a function that is to
// become a method of T, or to be handed T's state, needs one at each of
// its callers. A call with none in scope is marked "-"; the functions
// calling it are then the next to look at.
func callsites(dir, typ string, names []string) {
	pkg := load(dir)
	tn, ok := pkg.Types.Scope().Lookup(typ).(*types.TypeName)
	if !ok {
		fail("no type %s", typ)
	}
	ptr := types.NewPointer(tn.Type())
	want := map[types.Object]string{}
	for _, n := range names {
		o, ok := pkg.Types.Scope().Lookup(n).(*types.Func)
		if !ok {
			fail("%s is no package-level function", n)
		}
		want[o] = n
	}
	type site struct{ where, in string }
	sites := map[string][]site{}
	for _, f := range pkg.Syntax {
		file := pkg.Fset.File(f.Pos()).Name()
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			who := fd.Name.Name
			if fd.Recv != nil {
				who = "(" + recvName(fd) + ")." + who
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				id, ok := ast.Unparen(c.Fun).(*ast.Ident)
				if !ok {
					return true
				}
				name := want[pkg.TypesInfo.Uses[id]]
				if name == "" {
					return true
				}
				// a *T in scope: a variable of that type, or one with a
				// field of it
				in := "-"
				scope := pkg.Types.Scope().Innermost(c.Pos())
				for sc := scope; sc != nil && sc != pkg.Types.Scope(); sc = sc.Parent() {
					for _, vn := range sc.Names() {
						v, ok := sc.Lookup(vn).(*types.Var)
						if !ok || v.Pos() > c.Pos() {
							continue
						}
						if types.Identical(v.Type(), ptr) {
							in = vn
						} else if p, ok := v.Type().(*types.Pointer); ok && in == "-" {
							if st, ok := p.Elem().Underlying().(*types.Struct); ok {
								for i := 0; i < st.NumFields(); i++ {
									if types.Identical(st.Field(i).Type(), ptr) {
										in = vn + "." + st.Field(i).Name()
									}
								}
							}
						}
					}
					if in != "-" && !strings.Contains(in, ".") {
						break
					}
				}
				pos := pkg.Fset.Position(c.Pos())
				_ = file
				sites[name] = append(sites[name], site{fmt.Sprintf("%s:%d", shortName(pos.Filename), pos.Line), who + " " + in})
				return true
			})
		}
	}
	for _, n := range names {
		fmt.Printf("%s: %d calls\n", n, len(sites[n]))
		sort.Slice(sites[n], func(i, j int) bool { return sites[n][i].where < sites[n][j].where })
		for _, s := range sites[n] {
			fmt.Printf("  %-32s %s\n", s.where, s.in)
		}
	}
}

func shortName(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"
	"strings"
)

// holders lists, for each package-level variable named, the functions
// that use it: a method by its receiver's type, a function by its name,
// and a test's by its file. A variable whose every user is a method of
// one type can become a field of that type; a plain function among its
// users has to be given the value, or become a method, first. With no
// names, every package-level variable is listed, one a line: the types
// whose methods use it, then the plain functions that do.
func holders(dir string, names []string) {
	pkg := load(dir)
	all := len(names) == 0
	if all {
		for _, n := range pkg.Types.Scope().Names() {
			if v, ok := pkg.Types.Scope().Lookup(n).(*types.Var); ok && !strings.HasSuffix(pkg.Fset.File(v.Pos()).Name(), "_test.go") {
				names = append(names, n)
			}
		}
	}
	want := map[types.Object]string{}
	for _, n := range names {
		o := pkg.Types.Scope().Lookup(n)
		if _, ok := o.(*types.Var); !ok {
			fail("%s is no package-level variable", n)
		}
		want[o] = n
	}
	users := map[string]map[string]int{}
	for _, f := range pkg.Syntax {
		file := pkg.Fset.File(f.Pos()).Name()
		test := strings.HasSuffix(file, "_test.go")
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			who := fd.Name.Name
			if fd.Recv != nil {
				who = "(" + recvName(fd) + ")." + who
			}
			if test {
				who = "test " + who
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					if v := want[pkg.TypesInfo.Uses[id]]; v != "" {
						if users[v] == nil {
							users[v] = map[string]int{}
						}
						users[v][who]++
					}
				}
				return true
			})
		}
	}
	for _, n := range names {
		var ws []string
		plain := 0
		for w := range users[n] {
			ws = append(ws, w)
			if !strings.HasPrefix(w, "(") && !strings.HasPrefix(w, "test ") {
				plain++
			}
		}
		sort.Strings(ws)
		if all {
			// one line each: the types whose methods use it, and the
			// plain functions
			types := map[string]bool{}
			var fns []string
			for _, w := range ws {
				if strings.HasPrefix(w, "test ") {
					continue
				}
				if t, _, ok := strings.Cut(w, ")."); ok && strings.HasPrefix(w, "(") {
					types[t[1:]] = true
				} else {
					fns = append(fns, w)
				}
			}
			var ts []string
			for t := range types {
				ts = append(ts, t)
			}
			sort.Strings(ts)
			fmt.Printf("%s\t%s\t%s\n", n, strings.Join(ts, ","), strings.Join(fns, ","))
			continue
		}
		fmt.Printf("%s: %d users, %d plain functions\n", n, len(ws), plain)
		for _, w := range ws {
			fmt.Printf("  %s ×%d\n", w, users[n][w])
		}
	}
}

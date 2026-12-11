package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"sort"
	"strings"
)

// keyLiterals names the fields of every unkeyed literal of the named
// struct types of dir, its tests' too, so the types can move to another
// package, where an unkeyed literal of them would not compile.
func keyLiterals(dir string, names []string) {
	pkg := load(dir)
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	type edit struct {
		at   int
		text string
	}
	edits := map[string][]edit{}
	for _, f := range pkg.Syntax {
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || len(lit.Elts) == 0 {
				return true
			}
			if _, keyed := lit.Elts[0].(*ast.KeyValueExpr); keyed {
				return true
			}
			t := pkg.TypesInfo.TypeOf(lit)
			if t == nil {
				return true
			}
			named, ok := types.Unalias(t).(*types.Named)
			if !ok || named.Obj().Pkg() != pkg.Types || !want[named.Obj().Name()] {
				return true
			}
			st, ok := named.Underlying().(*types.Struct)
			if !ok || st.NumFields() != len(lit.Elts) {
				return true
			}
			file := pkg.Fset.Position(lit.Pos()).Filename
			for i, e := range lit.Elts {
				edits[file] = append(edits[file], edit{pkg.Fset.Position(e.Pos()).Offset, st.Field(i).Name() + ": "})
			}
			return true
		})
	}
	var files []string
	for f := range edits {
		files = append(files, f)
	}
	sort.Strings(files)
	total := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			fail("%v", err)
		}
		es := edits[f]
		sort.Slice(es, func(i, j int) bool { return es[i].at > es[j].at })
		s := string(b)
		for _, e := range es {
			s = s[:e.at] + e.text + s[e.at:]
		}
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			fail("%v", err)
		}
		total += len(es)
	}
	fmt.Printf("keyed %d fields in %d files (%s)\n", total, len(files), strings.Join(names, " "))
}

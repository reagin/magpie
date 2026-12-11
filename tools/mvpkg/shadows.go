package main

import (
	"fmt"
	"go/types"
	"sort"

	"golang.org/x/tools/go/packages"
)

// promotedShadows lists, in the packages of patterns, the struct fields
// and methods that hide a field or method of the same name promoted from
// an embedded type: legal Go, and a move that exports a field can make
// one without a compile error.
func promotedShadows(dir string, patterns []string) {
	cfg := &packages.Config{Mode: packages.NeedTypes | packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypesInfo, Tests: true, Dir: dir}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		panic(err)
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range pkgs {
		if p.Types == nil {
			continue
		}
		sc := p.Types.Scope()
		for _, n := range sc.Names() {
			tn, ok := sc.Lookup(n).(*types.TypeName)
			if !ok {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			st, ok := named.Underlying().(*types.Struct)
			if !ok {
				continue
			}
			own := map[string]string{}
			for i := range st.NumFields() {
				f := st.Field(i)
				if !f.Embedded() {
					own[f.Name()] = "field"
				}
			}
			for i := range named.NumMethods() {
				own[named.Method(i).Name()] = "method"
			}
			for i := range st.NumFields() {
				f := st.Field(i)
				if !f.Embedded() {
					continue
				}
				ms := types.NewMethodSet(types.NewPointer(f.Type()))
				names := map[string]bool{}
				for j := range ms.Len() {
					names[ms.At(j).Obj().Name()] = true
				}
				if es, ok := f.Type().Underlying().(*types.Struct); ok {
					for j := range es.NumFields() {
						names[es.Field(j).Name()] = true
					}
				}
				if ptr, ok := f.Type().(*types.Pointer); ok {
					if es, ok := ptr.Elem().Underlying().(*types.Struct); ok {
						for j := range es.NumFields() {
							names[es.Field(j).Name()] = true
						}
					}
				}
				for nm := range names {
					if kind, ok := own[nm]; ok {
						k := fmt.Sprintf("%s.%s: %s %s hides %s's", p.PkgPath, n, kind, nm, f.Name())
						if !seen[k] {
							seen[k] = true
							out = append(out, k)
						}
					}
				}
			}
		}
	}
	sort.Strings(out)
	for _, l := range out {
		fmt.Println(l)
	}
}

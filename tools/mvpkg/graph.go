package main

import (
	"fmt"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// graph prints, for each non-test file of the package at dir, the other
// files whose declarations it uses: what a file would take with it, or
// need from the package, if it moved. With prefixes, only files whose
// names start with one of them, and how many of their uses stay inside
// that group.
func graph(dir string, prefixes []string) {
	pkg := load(dir)
	fset, info := pkg.Fset, pkg.TypesInfo
	scope := pkg.Types.Scope()
	fileOf := func(o types.Object) string { return filepath.Base(fset.Position(o.Pos()).Filename) }
	in := func(f string) bool {
		if strings.HasSuffix(f, "_test.go") {
			return false
		}
		if len(prefixes) == 0 {
			return true
		}
		for _, p := range prefixes {
			if strings.HasPrefix(f, p) {
				return true
			}
		}
		return false
	}
	deps := map[string]map[string]int{}
	for id, o := range info.Uses {
		o = originOf(o)
		if o.Pkg() != pkg.Types || !o.Pos().IsValid() || o.Parent() != scope && !isMember(o) {
			continue
		}
		from, home := filepath.Base(fset.Position(id.Pos()).Filename), fileOf(o)
		if from == home || !in(from) || strings.HasSuffix(home, "_test.go") {
			continue
		}
		if deps[from] == nil {
			deps[from] = map[string]int{}
		}
		deps[from][home]++
	}
	var files []string
	for _, f := range pkg.Syntax {
		if n := filepath.Base(fset.Position(f.Pos()).Filename); in(n) {
			files = append(files, n)
		}
	}
	sort.Slice(files, func(i, j int) bool { return len(deps[files[i]]) < len(deps[files[j]]) })
	for _, f := range files {
		var out []string
		inside := 0
		for h, n := range deps[f] {
			if in(h) && len(prefixes) > 0 {
				inside += n
				continue
			}
			out = append(out, fmt.Sprintf("%s:%d", strings.TrimSuffix(h, ".go"), n))
		}
		sort.Strings(out)
		fmt.Fprintf(os.Stdout, "%-28s out %-3d %s\n", f, len(out), strings.Join(out, " "))
	}
}

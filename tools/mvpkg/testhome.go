package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"math"
	"path/filepath"
	"sort"
	"strings"
)

// testHomes says, for each test file of dir, the source file it tests
// most: the one whose declarations it uses most, each use weighted by how
// few test files use that declaration, so New and Handler, which every
// server test uses, count for little.
func testHomes(dir string) map[string]string {
	pkg := load(dir)
	info := pkg.TypesInfo
	fileOf := func(o types.Object) string { return filepath.Base(pkg.Fset.Position(o.Pos()).Filename) }
	uses := map[string]map[types.Object]int{} // test file -> source decl -> count
	users := map[types.Object]int{}            // source decl -> test files using it
	for _, f := range pkg.Syntax {
		name := filepath.Base(pkg.Fset.Position(f.Pos()).Filename)
		if !strings.HasSuffix(name, "_test.go") {
			continue
		}
		m := map[types.Object]int{}
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			o := info.Uses[id]
			if o == nil || o.Pkg() != pkg.Types || !o.Pos().IsValid() {
				return true
			}
			if strings.HasSuffix(fileOf(o), "_test.go") {
				return true
			}
			if o.Parent() != pkg.Types.Scope() && !isMember(o) {
				return true
			}
			m[originOf(o)]++
			return true
		})
		uses[name] = m
		for o := range m {
			users[o]++
		}
	}
	total := float64(len(uses))
	homes := map[string]string{}
	for t, m := range uses {
		score := map[string]float64{}
		for o, c := range m {
			score[fileOf(o)] += math.Log1p(float64(c)) * math.Log(total/float64(users[o]))
		}
		best, bestScore := "", 0.0
		for f, s := range score {
			if s > bestScore || s == bestScore && f < best {
				best, bestScore = f, s
			}
		}
		homes[t] = best
	}
	return homes
}

func printTestHomes(dir string) {
	homes := testHomes(dir)
	var ts []string
	for t := range homes {
		ts = append(ts, t)
	}
	sort.Strings(ts)
	for _, t := range ts {
		fmt.Printf("%s %s\n", t, homes[t])
	}
}

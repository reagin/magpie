package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/imports"
)

// moveTests moves into the package at dir/sub each test file of dir that
// tests sub alone: it uses sub and nothing declared in dir outside the file
// itself, and nothing else in dir uses what it declares. The file's uses of
// sub lose their qualifier.
func moveTests(dir, sub string, apply bool) {
	pkg := load(dir)
	fset, info := pkg.Fset, pkg.TypesInfo
	target := pkg.PkgPath + "/" + sub
	fileOf := func(o types.Object) string { return fset.Position(o.Pos()).Filename }
	type use struct {
		target int
		out    map[string]bool
	}
	uses := map[string]*use{}
	usedFrom := map[string]map[string]bool{} // test file → files using its declarations
	for id, o := range info.Uses {
		f := fset.Position(id.Pos()).Filename
		if pn, ok := o.(*types.PkgName); ok {
			if strings.HasSuffix(f, "_test.go") && pn.Imported().Path() == target {
				if uses[f] == nil {
					uses[f] = &use{out: map[string]bool{}}
				}
				uses[f].target++
			}
			continue
		}
		if o.Pkg() != pkg.Types || !o.Pos().IsValid() {
			continue
		}
		home := fileOf(o)
		if home == f {
			continue
		}
		if o.Parent() != pkg.Types.Scope() && !isMember(o) {
			continue
		}
		if strings.HasSuffix(f, "_test.go") {
			if uses[f] == nil {
				uses[f] = &use{out: map[string]bool{}}
			}
			uses[f].out[o.Name()] = true
		}
		if strings.HasSuffix(home, "_test.go") {
			if usedFrom[home] == nil {
				usedFrom[home] = map[string]bool{}
			}
			usedFrom[home][f] = true
		}
	}
	var movable []string
	for f, u := range uses {
		if u.target > 0 && len(u.out) == 0 && len(usedFrom[f]) == 0 && filepath.Base(f) != "main_test.go" {
			movable = append(movable, f)
		}
	}
	if os.Getenv("MVPKG_WHY") != "" {
		for f, u := range uses {
			if u.target > 0 && (len(u.out) > 0 || len(usedFrom[f]) > 0) {
				var outs []string
				for n := range u.out {
					outs = append(outs, n)
				}
				sort.Strings(outs)
				if len(outs) > 6 {
					outs = append(outs[:6], "…")
				}
				fmt.Printf("  stays %s: uses %s; used by %d files\n", filepath.Base(f), strings.Join(outs, " "), len(usedFrom[f]))
			}
		}
	}
	sort.Strings(movable)
	for _, f := range movable {
		fmt.Println("  " + filepath.Base(f))
	}
	fmt.Printf("%d test files test %s alone\n", len(movable), sub)
	if !apply {
		return
	}
	abs, _ := filepath.Abs(dir)
	short := filepath.Base(sub)
	for _, f := range pkg.Syntax {
		name := fset.Position(f.Pos()).Filename
		if !contains(movable, name) {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			fail("%v", err)
		}
		var es []edit
		p := fset.Position(f.Name.Pos())
		es = append(es, edit{p.Offset, len(f.Name.Name), short})
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if pn, ok := info.Uses[id].(*types.PkgName); ok && pn.Imported().Path() == target {
				p := fset.Position(id.Pos())
				es = append(es, edit{p.Offset, fset.Position(sel.Sel.Pos()).Offset - p.Offset, ""})
			}
			return true
		})
		dest := filepath.Join(abs, sub, filepath.Base(name))
		if _, err := os.Stat(dest); err == nil {
			dest = strings.TrimSuffix(dest, "_test.go") + "_moved_test.go"
		}
		out, err := imports.Process(dest, applyEdits(src, es), &imports.Options{Comments: true, TabIndent: true, TabWidth: 8})
		if err != nil {
			fail("%s: %v", name, err)
		}
		rel, _ := filepath.Rel(abs, dest)
		if _, err := exec.Command("git", "-C", abs, "ls-files", "--error-unmatch", filepath.Base(name)).CombinedOutput(); err == nil {
			if o, err := exec.Command("git", "-C", abs, "mv", filepath.Base(name), rel).CombinedOutput(); err != nil {
				fail("git mv %s: %v %s", name, err, o)
			}
		} else if err := os.Rename(name, dest); err != nil {
			fail("%v", err)
		}
		if err := os.WriteFile(dest, out, 0o644); err != nil {
			fail("%v", err)
		}
	}
	fmt.Printf("moved %d test files\n", len(movable))
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

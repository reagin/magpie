package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strings"
)

// testSplit finds, in the test files of dir, the declarations that test
// the files that move alone: each uses what moves, or is used by such a
// declaration, and uses nothing else of dir but other such declarations,
// and nothing that stays uses it. With apply, each test file's are
// gathered into <file>_<sub>_test.go, which the move then takes along.
func testSplit(dir, sub string, files []string, apply bool) {
	pkg := load(dir)
	fset, info, scope := pkg.Fset, pkg.TypesInfo, pkg.Types.Scope()
	abs, _ := filepath.Abs(dir)
	moving := map[string]bool{}
	for _, f := range files {
		moving[filepath.Join(abs, f)] = true
	}
	fileOf := func(pos token.Pos) string { return fset.Position(pos).Filename }
	isTest := func(f string) bool { return strings.HasSuffix(f, "_test.go") }
	type decl struct {
		file, name string
		uses       map[types.Object]bool
		defs       []types.Object
	}
	var decls []*decl
	declOf := map[types.Object]*decl{}
	for _, f := range pkg.Syntax {
		name := fileOf(f.Pos())
		if !isTest(name) || moving[name] {
			continue
		}
		for _, d := range f.Decls {
			dd := &decl{file: name, uses: map[types.Object]bool{}}
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv != nil || d.Name.Name == "TestMain" || d.Name.Name == "init" {
					continue
				}
				dd.name = d.Name.Name
				dd.defs = append(dd.defs, info.Defs[d.Name])
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				var names []string
				for _, sp := range d.Specs {
					switch sp := sp.(type) {
					case *ast.TypeSpec:
						names = append(names, sp.Name.Name)
						dd.defs = append(dd.defs, info.Defs[sp.Name])
					case *ast.ValueSpec:
						for _, n := range sp.Names {
							names = append(names, n.Name)
							if o := info.Defs[n]; o != nil {
								dd.defs = append(dd.defs, o)
							}
						}
					}
				}
				if len(names) != 1 || names[0] == "_" {
					continue // a group is left as it is
				}
				dd.name = names[0]
			}
			ast.Inspect(d, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					if o := info.Uses[id]; o != nil {
						o = originOf(o)
						if o.Pkg() == pkg.Types && o.Pos().IsValid() && (o.Parent() == scope || isMember(o)) {
							dd.uses[o] = true
						}
					}
				}
				return true
			})
			for _, o := range dd.defs {
				declOf[o] = dd
			}
			decls = append(decls, dd)
		}
	}
	// a declaration's own fields are its own
	fieldOwner := map[*types.Var]*decl{}
	for t, d := range declOf {
		if tn, ok := t.(*types.TypeName); ok {
			if st, ok := tn.Type().Underlying().(*types.Struct); ok {
				for i := range st.NumFields() {
					fieldOwner[st.Field(i)] = d
				}
			}
		}
	}
	home := func(o types.Object) *decl {
		if d, ok := declOf[o]; ok {
			return d
		}
		if v, ok := o.(*types.Var); ok && v.IsField() {
			return fieldOwner[v]
		}
		return nil
	}
	// test declarations linked by a use, either way, move or stay
	// together: a group moves when one of it uses what moves and none of
	// it uses anything else of dir
	parent := map[*decl]*decl{}
	var find func(d *decl) *decl
	find = func(d *decl) *decl {
		if p, ok := parent[d]; ok && p != d {
			r := find(p)
			parent[d] = r
			return r
		}
		parent[d] = d
		return d
	}
	for _, d := range decls {
		for o := range d.uses {
			if h := home(o); h != nil && h != d {
				parent[find(d)] = find(h)
			}
		}
	}
	touches, blocked := map[*decl]bool{}, map[*decl]bool{}
	for _, d := range decls {
		r := find(d)
		for o := range d.uses {
			f := fileOf(o.Pos())
			switch {
			case moving[f]:
				touches[r] = true
			case !isTest(f):
				blocked[r] = true
			case home(o) == nil && !moving[f]:
				blocked[r] = true // a declaration of a test file left out of decls
			}
		}
	}
	movable := map[*decl]bool{}
	for _, d := range decls {
		if r := find(d); touches[r] && !blocked[r] {
			movable[d] = true
		}
	}
	byFile := map[string][]string{}
	for d := range movable {
		byFile[d.file] = append(byFile[d.file], d.name)
	}
	var names []string
	for f := range byFile {
		names = append(names, f)
	}
	sort.Strings(names)
	short := filepath.Base(sub)
	total := 0
	for _, f := range names {
		sort.Strings(byFile[f])
		total += len(byFile[f])
		fmt.Printf("  %s: %s\n", filepath.Base(f), strings.Join(byFile[f], " "))
		if apply {
			into := strings.TrimSuffix(filepath.Base(f), "_test.go") + "_" + short + "_test.go"
			relocate(dir, strings.Join(byFile[f], ","), into)
		}
	}
	fmt.Printf("%d test declarations test what moves to %s alone\n", total, sub)
}

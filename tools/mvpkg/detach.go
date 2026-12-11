package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/imports"
)

// load type-checks the package in dir with its tests.
func load(dir string) *packages.Package {
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedDeps | packages.NeedModule, Dir: dir, Tests: true}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		fail("%v", err)
	}
	var pkg *packages.Package
	for _, p := range pkgs {
		if strings.HasSuffix(p.ID, ".test]") && !strings.HasSuffix(p.PkgPath, "_test") {
			pkg = p
		}
	}
	if pkg == nil {
		for _, p := range pkgs {
			if !strings.HasSuffix(p.PkgPath, ".test") && !strings.HasSuffix(p.PkgPath, "_test") {
				pkg = p
			}
		}
	}
	if len(pkg.Errors) > 0 {
		for i, e := range pkg.Errors {
			if i == 20 {
				break
			}
			fmt.Fprintln(os.Stderr, e)
		}
		fail("the package doesn't type-check")
	}
	return pkg
}

// writeEdits applies each file's edits, last first, and formats it.
func writeEdits(fset *token.FileSet, edits map[string][]edit) {
	for name, es := range edits {
		src, err := os.ReadFile(name)
		if err != nil {
			fail("%v", err)
		}
		sort.Slice(es, func(i, j int) bool { return es[i].off > es[j].off })
		for i, e := range es {
			if i > 0 && e.off+e.n > es[i-1].off {
				fail("%s: overlapping edits at %d", name, e.off)
			}
			src = append(src[:e.off], append([]byte(e.text), src[e.off+e.n:]...)...)
		}
		out, err := imports.Process(name, src, &imports.Options{Comments: true, TabIndent: true, TabWidth: 8})
		if err != nil {
			fail("%s: %v\n%s", name, err, src)
		}
		os.WriteFile(name, out, 0o644)
	}
}

// detach turns methods into functions of the same package, the receiver
// their first parameter, and rewrites every call: a method a type in
// another package can't keep (Usage's anthropic rendering, once Usage is
// ir's). specs are Type.method=function.
func detach(dir, specsFlag string) {
	pkg := load(dir)
	fset, info, scope := pkg.Fset, pkg.TypesInfo, pkg.Types.Scope()
	src := func(n ast.Node) string {
		p, e := fset.Position(n.Pos()), fset.Position(n.End())
		b, _ := os.ReadFile(p.Filename)
		return string(b[p.Offset:e.Offset])
	}
	targets := map[*types.Func]string{}
	for _, spec := range strings.Split(specsFlag, ",") {
		lhs, fn, ok := strings.Cut(strings.TrimSpace(spec), "=")
		tname, mname, ok2 := strings.Cut(lhs, ".")
		if !ok || !ok2 {
			fail("bad spec %q", spec)
		}
		tn, _ := scope.Lookup(tname).(*types.TypeName)
		if tn == nil {
			fail("no type %s", tname)
		}
		named := tn.Type().(*types.Named)
		var m *types.Func
		for i := range named.NumMethods() {
			if named.Method(i).Name() == mname {
				m = named.Method(i)
			}
		}
		if m == nil {
			fail("no method %s", lhs)
		}
		if scope.Lookup(fn) != nil {
			fail("%s is taken", fn)
		}
		targets[m] = fn
	}
	edits := map[string][]edit{}
	add := func(pos, end token.Pos, text string) {
		p := fset.Position(pos)
		edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, fset.Position(end).Offset - p.Offset, text})
	}
	// the calls: X.m(args) → fn(X, args), with & or * as the receiver
	// asks; a call inside another's receiver or arguments is rendered
	// into the outer one's text
	var calls []*ast.CallExpr
	callOf := map[*ast.CallExpr]*ast.SelectorExpr{}
	fileOfCall := map[*ast.CallExpr][]byte{}
	for _, f := range pkg.Syntax {
		name := fset.Position(f.Pos()).Filename
		body, _ := os.ReadFile(name)
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if m, ok := info.Uses[sel.Sel].(*types.Func); ok {
					if _, hit := targets[m.Origin()]; hit {
						if !isCallee(f, sel) {
							fail("%s: %s is used as a value, not called", fset.Position(sel.Pos()), sel.Sel.Name)
						}
					}
				}
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
				if m, ok := info.Uses[sel.Sel].(*types.Func); ok {
					if _, hit := targets[m.Origin()]; hit {
						calls = append(calls, call)
						callOf[call] = sel
						fileOfCall[call] = body
					}
				}
			}
			return true
		})
	}
	var renderCall func(call *ast.CallExpr) string
	// renderRange is the source from start to end with the target calls
	// in it rendered
	renderRange := func(body []byte, start, end token.Pos) string {
		var inner []*ast.CallExpr
		for _, c := range calls {
			if c.Pos() >= start && c.End() <= end {
				outer := true
				for _, o := range calls {
					if o != c && o.Pos() >= start && o.End() <= end && o.Pos() <= c.Pos() && c.End() <= o.End() {
						outer = false
					}
				}
				if outer {
					inner = append(inner, c)
				}
			}
		}
		sort.Slice(inner, func(i, j int) bool { return inner[i].Pos() < inner[j].Pos() })
		off := func(p token.Pos) int { return fset.Position(p).Offset }
		var b strings.Builder
		at := off(start)
		for _, c := range inner {
			b.Write(body[at:off(c.Pos())])
			b.WriteString(renderCall(c))
			at = off(c.End())
		}
		b.Write(body[at:off(end)])
		return b.String()
	}
	renderCall = func(call *ast.CallExpr) string {
		body := fileOfCall[call]
		sel := callOf[call]
		m := info.Uses[sel.Sel].(*types.Func).Origin()
		s := info.Selections[sel]
		x := renderRange(body, sel.X.Pos(), sel.X.End())
		t := info.TypeOf(sel.X)
		promoted := s != nil && len(s.Index()) > 1
		if promoted {
			for _, i := range s.Index()[:len(s.Index())-1] {
				st := t
				if p, ok := st.Underlying().(*types.Pointer); ok {
					st = p.Elem()
				}
				fld := st.Underlying().(*types.Struct).Field(i)
				x += "." + fld.Name()
				t = fld.Type()
			}
		}
		_, recvPtr := m.Type().(*types.Signature).Recv().Type().(*types.Pointer)
		_, xPtr := t.Underlying().(*types.Pointer)
		_, simple := sel.X.(*ast.Ident)
		wrap := func(op string) string {
			if simple && !promoted {
				return op + x
			}
			return op + "(" + x + ")"
		}
		switch {
		case recvPtr && !xPtr:
			x = wrap("&")
		case !recvPtr && xPtr:
			x = wrap("*")
		}
		text := targets[m] + "(" + x
		if len(call.Args) > 0 {
			text += ", " + renderRange(body, call.Lparen+1, call.Rparen)
		}
		return text + ")"
	}
	for _, call := range calls {
		outer := true
		for _, o := range calls {
			if o != call && o.Pos() <= call.Pos() && call.End() <= o.End() {
				outer = false
			}
		}
		if outer {
			add(call.Pos(), call.End(), renderCall(call))
		}
	}
	// the declarations
	for _, f := range pkg.Syntax {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil {
				continue
			}
			m := info.Defs[fd.Name].(*types.Func)
			fn, hit := targets[m]
			if !hit {
				continue
			}
			r := fd.Recv.List[0]
			recv := src(r.Type)
			name := "_"
			if len(r.Names) > 0 {
				name = r.Names[0].Name
			}
			text := fn + "(" + name + " " + recv
			if fd.Type.Params.NumFields() > 0 {
				text += ", "
			}
			add(fd.Recv.Pos(), fd.Type.Params.Opening+1, text)
			if fd.Doc != nil {
				first := fd.Doc.List[0]
				if strings.HasPrefix(first.Text, "// "+fd.Name.Name+" ") {
					add(first.Pos()+3, first.Pos()+3+token.Pos(len(fd.Name.Name)), fn)
				}
			}
		}
	}
	writeEdits(fset, edits)
	fmt.Printf("detached %d methods, rewrote %d calls\n", len(targets), len(calls))
}

// isCallee is whether sel is the function a call in f calls.
func isCallee(f *ast.File, sel *ast.SelectorExpr) bool {
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && ast.Unparen(c.Fun) == sel {
			found = true
		}
		return !found
	})
	return found
}

package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
)

// hold makes package-level variables fields of the struct type typ, and
// the plain functions named its methods (receiver s), so the state is the
// value's own rather than the package's. Each variable must be declared
// alone, as var v = T{f: x, …} or var v T: its doc comment goes with it
// to the field, and its initial fields are set in New (func New() *typ,
// whose s := &typ{…} they follow). Every use of a variable or a function,
// tests included, is written as x.v or x.f, x being the *typ in scope
// there: the receiver of a function made a method, else a variable of
// type *typ, or of a pointer to a struct with a *typ field (rq.s); in a
// test, where the package keeps one *typ a test (func serverOf(testing.TB)
// *typ), serverOf(t). A use with none in scope is listed, and nothing is
// written; so is a function that declares or uses a name s of its own.
func hold(dir, typ string, vars, funcs []string) {
	pkg := load(dir)
	scope := pkg.Types.Scope()
	tn, ok := scope.Lookup(typ).(*types.TypeName)
	if !ok {
		fail("no type %s", typ)
	}
	ptr := types.NewPointer(tn.Type())
	isVar, isFunc := map[types.Object]string{}, map[types.Object]string{}
	for _, n := range vars {
		v, ok := scope.Lookup(n).(*types.Var)
		if !ok {
			fail("%s is no package-level variable", n)
		}
		isVar[v] = n
	}
	for _, n := range funcs {
		f, ok := scope.Lookup(n).(*types.Func)
		if !ok {
			fail("%s is no package-level function", n)
		}
		isFunc[f] = n
	}
	for _, n := range append(append([]string{}, vars...), funcs...) {
		if o, _, _ := types.LookupFieldOrMethod(ptr, true, pkg.Types, n); o != nil {
			fail("%s already has a field or method %s: rename the function or variable first", typ, n)
		}
	}
	srcs := map[string][]byte{}
	src := func(name string) []byte {
		if b, ok := srcs[name]; ok {
			return b
		}
		b, err := os.ReadFile(name)
		if err != nil {
			fail("%v", err)
		}
		srcs[name] = b
		return b
	}
	off := func(p token.Pos) (string, int) {
		pos := pkg.Fset.Position(p)
		return pos.Filename, pos.Offset
	}
	text := func(from, to token.Pos) string {
		name, a := off(from)
		_, b := off(to)
		return string(src(name)[a:b])
	}
	edits := map[string][]stepEdit{}
	add := func(from, to token.Pos, s string) {
		name, a := off(from)
		_, b := off(to)
		edits[name] = append(edits[name], stepEdit{off: a, end: b, text: s})
	}
	var problems []string
	// the struct to add the fields to, and New's s := &typ{…}
	var closing, newAt token.Pos
	var structFile string
	var fields, inits []string
	converted := map[*ast.FuncDecl]bool{}
	for _, f := range pkg.Syntax {
		if strings.HasSuffix(pkg.Fset.File(f.Pos()).Name(), "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				if d.Tok == token.TYPE {
					for _, sp := range d.Specs {
						if ts := sp.(*ast.TypeSpec); ts.Name.Name == typ {
							if st, ok := ts.Type.(*ast.StructType); ok {
								closing = st.Fields.Closing
								structFile = pkg.Fset.File(st.Pos()).Name()
							}
						}
					}
				}
				if d.Tok != token.VAR {
					continue
				}
				for _, sp := range d.Specs {
					vs := sp.(*ast.ValueSpec)
					for _, id := range vs.Names {
						n := isVar[pkg.TypesInfo.Defs[id]]
						if n == "" {
							continue
						}
						if len(d.Specs) > 1 || len(vs.Names) > 1 || d.Lparen.IsValid() {
							problems = append(problems, fmt.Sprintf("%s: %s isn't declared alone", pkg.Fset.Position(id.Pos()), n))
							continue
						}
						field := ""
						if d.Doc != nil {
							for _, c := range d.Doc.List {
								field += "\t" + c.Text + "\n"
							}
						}
						var t string
						switch {
						case vs.Type != nil && len(vs.Values) == 0:
							t = text(vs.Type.Pos(), vs.Type.End())
						case len(vs.Values) == 1:
							cl, ok := vs.Values[0].(*ast.CompositeLit)
							if !ok || cl.Type == nil || vs.Type != nil {
								problems = append(problems, fmt.Sprintf("%s: %s isn't set to a composite literal of its type", pkg.Fset.Position(id.Pos()), n))
								continue
							}
							t = text(cl.Type.Pos(), cl.Type.End())
							for _, e := range cl.Elts {
								kv, ok := e.(*ast.KeyValueExpr)
								if !ok {
									problems = append(problems, fmt.Sprintf("%s: %s's literal has a value with no field name", pkg.Fset.Position(id.Pos()), n))
									continue
								}
								inits = append(inits, fmt.Sprintf("\ts.%s.%s = %s\n", n, text(kv.Key.Pos(), kv.Key.End()), text(kv.Value.Pos(), kv.Value.End())))
							}
						default:
							problems = append(problems, fmt.Sprintf("%s: %s's declaration isn't one hold reads", pkg.Fset.Position(id.Pos()), n))
							continue
						}
						var typeExpr ast.Expr = vs.Type
						if typeExpr == nil {
							typeExpr = vs.Values[0].(*ast.CompositeLit).Type
						}
						ast.Inspect(typeExpr, func(n ast.Node) bool {
							if sel, ok := n.(*ast.SelectorExpr); ok {
								if x, ok := sel.X.(*ast.Ident); ok {
									if pn, ok := pkg.TypesInfo.Uses[x].(*types.PkgName); ok {
										needImports[pn.Imported().Path()] = pn.Name()
									}
								}
							}
							return true
						})
						if vs.Comment != nil {
							t += " " + vs.Comment.Text()
							t = strings.TrimRight(t, "\n")
						}
						fields = append(fields, field+"\t"+n+" "+t+"\n")
						// the declaration goes, with its doc and the line it
						// leaves
						from := d.Pos()
						if d.Doc != nil {
							from = d.Doc.Pos()
						}
						name, a := off(from)
						_, b := off(d.End())
						b0 := src(name)
						for b < len(b0) && b0[b] == '\n' {
							b++
							if b < len(b0) && b0[b] == '\n' {
								b++
								break
							}
						}
						edits[name] = append(edits[name], stepEdit{off: a, end: b})
					}
				}
			case *ast.FuncDecl:
				if d.Name.Name == "New" && d.Recv == nil {
					for _, st := range d.Body.List {
						if as, ok := st.(*ast.AssignStmt); ok && len(as.Lhs) == 1 {
							if id, ok := as.Lhs[0].(*ast.Ident); ok && id.Name == "s" {
								newAt = as.End()
								break
							}
						}
					}
				}
				if d.Recv != nil || isFunc[pkg.TypesInfo.Defs[d.Name]] == "" {
					continue
				}
				converted[d] = true
				ast.Inspect(d, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok && id.Name == "s" {
						problems = append(problems, fmt.Sprintf("%s: %s has a name s of its own", pkg.Fset.Position(id.Pos()), d.Name.Name))
					}
					return true
				})
				add(d.Name.Pos(), d.Name.Pos(), "(s *"+typ+") ")
			}
		}
	}
	if !closing.IsValid() {
		fail("%s is no struct type of the package", typ)
	}
	if len(inits) > 0 && !newAt.IsValid() {
		fail("no s := &%s{…} in func New to set the fields after", typ)
	}
	add(closing, closing, "\n"+strings.Join(fields, "\n"))
	if len(inits) > 0 {
		add(newAt, newAt, "\n"+strings.TrimRight(strings.Join(inits, ""), "\n"))
	}
	// a test's own Server, where the tests keep one (serverOf)
	sf, _ := scope.Lookup("serverOf").(*types.Func)
	testServer := sf != nil && sf.Type().(*types.Signature).Results().Len() == 1 && types.Identical(sf.Type().(*types.Signature).Results().At(0).Type(), ptr)
	// every use, written x.name
	for _, f := range pkg.Syntax {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				o := pkg.TypesInfo.Uses[id]
				if isVar[o] == "" && isFunc[o] == "" {
					return true
				}
				x := ""
				if converted[fd] {
					x = "s"
				} else {
					x = holderIn(pkg.Types.Scope(), ptr, id.Pos())
				}
				if x == "" && testServer && strings.HasSuffix(pkg.Fset.File(f.Pos()).Name(), "_test.go") {
					if tb := testIn(pkg.Types.Scope(), id.Pos()); tb != "" {
						x = "serverOf(" + tb + ")"
					}
				}
				if x == "" {
					problems = append(problems, fmt.Sprintf("%s: no *%s in %s for %s", pkg.Fset.Position(id.Pos()), typ, fd.Name.Name, id.Name))
					return true
				}
				add(id.Pos(), id.Pos(), x+".")
				return true
			})
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		for _, p := range problems {
			fmt.Println(p)
		}
		fail("%d uses can't be written; nothing was", len(problems))
	}
	var names []string
	for name := range edits {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		es := edits[name]
		sort.SliceStable(es, func(i, j int) bool { return es[i].off > es[j].off })
		b := append([]byte(nil), src(name)...)
		for _, e := range es {
			b = append(b[:e.off], append([]byte(e.text), b[e.end:]...)...)
		}
		b = holdImports(name, b, name == structFile)
		if err := os.WriteFile(name, b, 0o644); err != nil {
			fail("%v", err)
		}
		fmt.Printf("wrote %s (%d edits)\n", shortName(name), len(es))
	}
}

// holderIn is the *typ in scope at pos, as an expression: the nearest
// variable of that type, else a field of that type of a variable pointing
// to a struct (rq.s); "" when there is none.
func holderIn(pkgScope *types.Scope, ptr types.Type, pos token.Pos) string {
	field := ""
	for sc := pkgScope.Innermost(pos); sc != nil && sc != pkgScope; sc = sc.Parent() {
		for _, vn := range sc.Names() {
			v, ok := sc.Lookup(vn).(*types.Var)
			if !ok || v.Pos() > pos {
				continue
			}
			if types.Identical(v.Type(), ptr) {
				return vn
			}
			if p, ok := v.Type().(*types.Pointer); ok && field == "" {
				if st, ok := p.Elem().Underlying().(*types.Struct); ok {
					for i := 0; i < st.NumFields(); i++ {
						if types.Identical(st.Field(i).Type(), ptr) {
							field = vn + "." + st.Field(i).Name()
						}
					}
				}
			}
		}
	}
	return field
}

// testIn is the nearest *testing.T, *testing.B or testing.TB in scope at
// pos, "" when there is none.
func testIn(pkgScope *types.Scope, pos token.Pos) string {
	for sc := pkgScope.Innermost(pos); sc != nil && sc != pkgScope; sc = sc.Parent() {
		for _, vn := range sc.Names() {
			v, ok := sc.Lookup(vn).(*types.Var)
			if !ok || v.Pos() > pos {
				continue
			}
			switch v.Type().String() {
			case "*testing.T", "*testing.B", "testing.TB":
				return vn
			}
		}
	}
	return ""
}

// usesImport is whether f uses the import of path p, named n or, when n
// is empty, by its package's name: the last element of p, or the one before
// a major version's (math/rand/v2 is rand), which astutil.UsesImport takes
// for v2.
func usesImport(f *ast.File, p, n string) bool {
	if n == "" {
		n = path.Base(p)
		if len(n) > 1 && n[0] == 'v' && strings.Trim(n[1:], "0123456789") == "" {
			n = path.Base(path.Dir(p))
		}
	}
	used := false
	ast.Inspect(f, func(x ast.Node) bool {
		if sel, ok := x.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == n && id.Obj == nil {
				used = true
			}
		}
		return !used
	})
	return used
}

// holdImports adds needImports to the file when add is set, drops the
// imports the file no longer uses, and formats it.
func holdImports(name string, src []byte, add bool) []byte {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		os.WriteFile(name+".broken", src, 0o644)
		fail("%s: %v (written to %s.broken)", name, err, name)
	}
	if add {
		for p, n := range needImports {
			if path.Base(p) == n {
				astutil.AddImport(fset, f, p)
			} else {
				astutil.AddNamedImport(fset, f, n, p)
			}
		}
	}
	var unused [][2]string // name, path
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		n := ""
		if im.Name != nil {
			n = im.Name.Name
		}
		if n != "_" && n != "." && !usesImport(f, p, n) {
			unused = append(unused, [2]string{n, p})
		}
	}
	for _, u := range unused {
		if u[0] != "" {
			astutil.DeleteNamedImport(fset, f, u[0], u[1])
		} else {
			astutil.DeleteImport(fset, f, u[1])
		}
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, f); err != nil {
		fail("%v", err)
	}
	return b.Bytes()
}

package main

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"os"
	"sort"
	"strconv"
	"strings"
)

// closuresToMethods makes the closures a function declares at its top
// level methods of a new type: each `name := func(…) … {…}`, or `var name
// func(…)` then `name = func(…) … {…}` for a recursive one, becomes `func
// (recv *typ) name(…) … {…}`, and every other local of the function's top
// level that a closure uses becomes a field. The function makes the value
// first (recv := &typ{}), and its uses of the fields and closures are
// written recv.name, as the methods' are. A closure assigned more than
// once, used other than called, or with a name recv of its own is refused.
// doc is the type's doc comment.
func closuresToMethods(dir, fn, typ, recv, doc string) {
	pkg := load(dir)
	fset, info := pkg.Fset, pkg.TypesInfo
	recvType, fnName, _ := strings.Cut(fn, ".")
	if fnName == "" {
		recvType, fnName = "", fn
	}
	var file *ast.File
	var decl *ast.FuncDecl
	for _, f := range pkg.Syntax {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Name.Name != fnName || fd.Body == nil || (recvType == "") != (fd.Recv == nil) {
				continue
			}
			if recvType != "" && recvName(fd) != recvType {
				continue
			}
			file, decl = f, fd
		}
	}
	if decl == nil {
		fail("no function %s", fn)
	}
	tf := fset.File(file.Pos())
	src, err := os.ReadFile(tf.Name())
	if err != nil {
		fail("%v", err)
	}
	off := func(p token.Pos) int { return tf.Offset(p) }
	line := func(p token.Pos) int { return tf.Line(p) }
	lineStart := func(l int) int { return tf.Offset(tf.LineStart(l)) }
	qual := func(p *types.Package) string {
		if p == pkg.Types {
			return ""
		}
		for _, im := range file.Imports {
			ip, _ := strconv.Unquote(im.Path.Value)
			if ip == p.Path() && im.Name != nil && im.Name.Name != "_" && im.Name.Name != "." {
				return im.Name.Name
			}
		}
		return p.Name()
	}

	// the closures, and the statements that make them
	type closure struct {
		obj  types.Object
		lit  *ast.FuncLit
		stmt ast.Stmt // its assignment
		decl ast.Stmt // a var declaration before it, for a recursive one
	}
	closures := map[types.Object]*closure{}
	var order []*closure
	declOf := map[types.Object]ast.Stmt{}
	for _, s := range decl.Body.List {
		switch s := s.(type) {
		case *ast.DeclStmt:
			g := s.Decl.(*ast.GenDecl)
			if len(g.Specs) == 1 {
				vs, ok := g.Specs[0].(*ast.ValueSpec)
				if ok && len(vs.Names) == 1 && len(vs.Values) == 0 {
					if _, isFunc := info.Defs[vs.Names[0]].Type().Underlying().(*types.Signature); isFunc {
						declOf[info.Defs[vs.Names[0]]] = s
					}
				}
			}
		case *ast.AssignStmt:
			if len(s.Lhs) != 1 || len(s.Rhs) != 1 {
				continue
			}
			lit, ok := s.Rhs[0].(*ast.FuncLit)
			if !ok {
				continue
			}
			id := s.Lhs[0].(*ast.Ident)
			o := info.Defs[id]
			if o == nil {
				o = info.Uses[id]
				if declOf[o] == nil {
					continue
				}
			} else if s.Tok != token.DEFINE {
				continue
			}
			if closures[o] != nil {
				fail("%s is assigned twice", id.Name)
			}
			c := &closure{obj: o, lit: lit, stmt: s, decl: declOf[o]}
			closures[o] = c
			order = append(order, c)
		}
	}
	if len(order) == 0 {
		fail("%s declares no closure at its top level", fn)
	}

	// the top-level locals the closures use: fields
	topLocal := map[types.Object]bool{}
	for _, s := range decl.Body.List {
		ast.Inspect(s, func(n ast.Node) bool {
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
			if id, ok := n.(*ast.Ident); ok {
				if v, ok := info.Defs[id].(*types.Var); ok && closures[v] == nil {
					topLocal[v] = true
				}
			}
			return true
		})
	}
	params := map[types.Object]bool{}
	sig := info.Defs[decl.Name].Type().(*types.Signature)
	for i := 0; i < sig.Params().Len(); i++ {
		params[sig.Params().At(i)] = true
	}
	if sig.Recv() != nil {
		params[sig.Recv()] = true
	}
	fields := map[types.Object]bool{}
	var fieldOrder []types.Object
	for _, c := range order {
		ast.Inspect(c.lit.Body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			if id.Name == recv && (info.Defs[id] != nil || info.Uses[id] != nil) {
				fail("line %d: %s is a name the closures use: pick another receiver", line(id.Pos()), recv)
			}
			o := info.Uses[id]
			if (topLocal[o] || params[o]) && !fields[o] {
				fields[o] = true
				fieldOrder = append(fieldOrder, o)
			}
			return true
		})
	}
	sort.Slice(fieldOrder, func(i, j int) bool { return fieldOrder[i].Pos() < fieldOrder[j].Pos() })
	// a parameter is copied into its field as the value is made: one
	// written after would part from it
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		var lhs []ast.Expr
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				lhs = n.Lhs
			}
		case *ast.IncDecStmt:
			lhs = []ast.Expr{n.X}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				lhs = []ast.Expr{n.X}
			}
		}
		for _, e := range lhs {
			if id, ok := ast.Unparen(e).(*ast.Ident); ok && params[info.Uses[id]] && fields[info.Uses[id]] {
				fail("line %d: the parameter %s is written", line(id.Pos()), id.Name)
			}
		}
		return true
	})
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == recv && info.Defs[id] != nil {
			fail("line %d: %s is declared in %s: pick another receiver", line(id.Pos()), recv, fnName)
		}
		return true
	})

	// the edits: every use of a field or a closure written recv.name; a
	// closure's statements go, its declaration's comments with it
	var edits []stepEdit
	inLit := func(p token.Pos) *closure {
		for _, c := range order {
			if p >= c.lit.Pos() && p < c.lit.End() {
				return c
			}
		}
		return nil
	}
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		o := info.Uses[id]
		if o == nil {
			o = info.Defs[id]
		}
		if c := closures[o]; c != nil {
			if c.stmt.Pos() <= id.Pos() && id.Pos() < c.lit.Pos() || c.decl != nil && c.decl.Pos() <= id.Pos() && id.Pos() < c.decl.End() {
				return true // its own declaration
			}
			edits = append(edits, stepEdit{off: off(id.Pos()), end: off(id.Pos()), text: recv + "."})
			return true
		}
		if !fields[o] {
			return true
		}
		if params[o] && inLit(id.Pos()) == nil {
			return true // the parameter itself, in the function
		}
		if info.Defs[id] != nil {
			// a declaration of a field at the top level: := becomes =
			for _, s := range decl.Body.List {
				a, ok := s.(*ast.AssignStmt)
				if !ok || a.Tok != token.DEFINE {
					continue
				}
				for _, e := range a.Lhs {
					if e == ast.Expr(id) {
						for _, e2 := range a.Lhs {
							if o2 := info.Defs[e2.(*ast.Ident)]; o2 != nil && !fields[o2] {
								fail("line %d: %s is declared beside a field", line(a.Pos()), e2.(*ast.Ident).Name)
							}
						}
						edits = append(edits, stepEdit{off: off(a.TokPos), end: off(a.TokPos) + 2, text: "="})
					}
				}
			}
			if d := declStmtOf(decl.Body.List, id); d != nil {
				// var x T at the top level: the field starts at it
				vs := d.Decl.(*ast.GenDecl).Specs[0].(*ast.ValueSpec)
				if len(vs.Values) > 0 {
					edits = append(edits, stepEdit{off: off(d.Pos()), end: off(vs.Values[0].Pos()), text: recv + "." + id.Name + " = "})
				} else {
					edits = append(edits, stepEdit{off: lineStart(line(d.Pos())), end: lineStart(line(d.End()) + 1)})
				}
				return true
			}
		}
		edits = append(edits, stepEdit{off: off(id.Pos()), end: off(id.Pos()), text: recv + "."})
		return true
	})
	for _, c := range order {
		from := lineStart(line(c.stmt.Pos()))
		l := line(c.stmt.Pos()) - 1
		for l >= 1 && strings.HasPrefix(strings.TrimSpace(string(src[lineStart(l):lineStart(l+1)])), "//") {
			l--
		}
		from = lineStart(l + 1)
		edits = append(edits, stepEdit{off: from, end: lineStart(line(c.stmt.End()) + 1), span: true})
		if c.decl != nil {
			edits = append(edits, stepEdit{off: lineStart(line(c.decl.Pos())), end: lineStart(line(c.decl.End()) + 1), span: true})
		}
	}

	// the methods, each from its closure's doc and literal
	var methods strings.Builder
	for _, c := range order {
		l := line(c.stmt.Pos()) - 1
		var docs []string
		for l >= 1 && strings.HasPrefix(strings.TrimSpace(string(src[lineStart(l):lineStart(l+1)])), "//") {
			docs = append([]string{strings.TrimSpace(string(src[lineStart(l):lineStart(l+1)]))}, docs...)
			l--
		}
		if c.decl != nil {
			l := line(c.decl.Pos()) - 1
			for l >= 1 && strings.HasPrefix(strings.TrimSpace(string(src[lineStart(l):lineStart(l+1)])), "//") {
				docs = append([]string{strings.TrimSpace(string(src[lineStart(l):lineStart(l+1)]))}, docs...)
				l--
			}
		}
		sigText := string(src[off(c.lit.Type.Params.Pos()):off(c.lit.Type.End())])
		body := freeEdits(src, off(c.lit.Body.Pos()), off(c.lit.Body.End()), edits)
		methods.WriteString("\n")
		for _, d := range docs {
			methods.WriteString(d + "\n")
		}
		methods.WriteString("func (" + recv + " *" + typ + ") " + c.obj.Name() + sigText + " " + body + "\n")
	}
	// the type
	var tb strings.Builder
	if doc != "" {
		tb.WriteString(docOf(doc))
	}
	tb.WriteString("type " + typ + " struct {\n")
	for _, o := range fieldOrder {
		tb.WriteString(o.Name() + " " + types.TypeString(o.Type(), qual) + "\n")
	}
	tb.WriteString("}\n\n")

	// the function: the value made first, the closures gone
	bodyStart := off(decl.Body.Lbrace) + 1
	var init []string
	for _, o := range fieldOrder {
		if params[o] {
			init = append(init, o.Name()+": "+o.Name())
		}
	}
	edits = append(edits, stepEdit{off: bodyStart, end: bodyStart, text: "\n" + recv + " := &" + typ + "{" + strings.Join(init, ", ") + "}"})
	start := off(decl.Pos())
	if decl.Doc != nil {
		start = off(decl.Doc.Pos())
	}
	end := off(decl.End())
	out := string(src[:start]) + tb.String() + freeEdits(src, start, end, edits) + "\n" + methods.String() + string(src[end:])
	b, err := format.Source([]byte(out))
	if err != nil {
		os.WriteFile(tf.Name()+".broken", []byte(out), 0o644)
		fail("%v (written to %s.broken)", err, tf.Name())
	}
	if err := os.WriteFile(tf.Name(), b, 0o644); err != nil {
		fail("%v", err)
	}
	fmt.Printf("%s: %d closures made methods of %s, %d fields\n", fn, len(order), typ, len(fieldOrder))
}

// declStmtOf is the top-level var declaration of id, if that is how it is
// declared.
func declStmtOf(list []ast.Stmt, id *ast.Ident) *ast.DeclStmt {
	for _, s := range list {
		d, ok := s.(*ast.DeclStmt)
		if !ok {
			continue
		}
		g := d.Decl.(*ast.GenDecl)
		if len(g.Specs) != 1 {
			continue
		}
		if vs, ok := g.Specs[0].(*ast.ValueSpec); ok && len(vs.Names) == 1 && vs.Names[0] == id {
			return d
		}
	}
	return nil
}

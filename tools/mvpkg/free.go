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

// splitFree applies a plan with no type: each step's parts share no locals
// of the function, so a step becomes a function of its own, given the
// parameters it uses (the receiver too, when it uses it, as a method of
// the same type), and the function calls them in order. A step with a
// return, in a function that returns nothing, returns whether it ended the
// function; in one that returns only an error, it returns that error, nil
// when it goes on, and may not return nil itself. The parameter the plan
// names with ptr is given by its address, so a step may write it: a step
// using it is a method of its type when the package declares that type,
// else a function of a pointer to it. A step that writes another
// parameter, uses a local declared outside it, declares one used after it,
// or leaves through a break, a continue, a label or a goto is refused; so
// is a defer, unless the step is marked defers: its defers then run as it
// ends, which the plan says is safe.
func splitFree(pkgDir string, pl *stepsPlan) {
	pkg := load(pkgDir)
	fset, info := pkg.Fset, pkg.TypesInfo
	recvType, fnName, _ := strings.Cut(pl.fn, ".")
	if fnName == "" {
		recvType, fnName = "", pl.fn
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
		fail("no function %s", pl.fn)
	}
	tf := fset.File(file.Pos())
	src, err := os.ReadFile(tf.Name())
	if err != nil {
		fail("%v", err)
	}
	off := func(p token.Pos) int { return tf.Offset(p) }
	line := func(p token.Pos) int { return tf.Line(p) }
	lineStart := func(l int) int {
		if l > tf.LineCount() {
			return len(src)
		}
		return tf.Offset(tf.LineStart(l))
	}
	lineText := func(l int) string {
		return strings.TrimSpace(string(src[lineStart(l):lineStart(l+1)]))
	}
	objOf := func(id *ast.Ident) types.Object {
		if o := info.Defs[id]; o != nil {
			return o
		}
		return info.Uses[id]
	}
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
	sig := info.Defs[decl.Name].Type().(*types.Signature)
	// a function that returns only an error: a step returns it
	errOnly := sig.Results().Len() == 1 && types.Identical(sig.Results().At(0).Type(), types.Universe.Lookup("error").Type())

	// the parameters, in order, and the receiver
	var params []*types.Var
	if sig.Recv() != nil {
		params = append(params, sig.Recv())
	}
	for i := 0; i < sig.Params().Len(); i++ {
		params = append(params, sig.Params().At(i))
	}
	isParam := map[types.Object]bool{}
	for _, p := range params {
		isParam[p] = true
	}
	// a parameter written anywhere: a step would write its own copy
	written := map[types.Object]bool{}
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		mark := func(e ast.Expr) {
			if id, ok := ast.Unparen(e).(*ast.Ident); ok {
				written[objOf(id)] = true
			}
		}
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				for _, e := range n.Lhs {
					mark(e)
				}
			}
		case *ast.IncDecStmt:
			mark(n.X)
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				mark(n.X)
			}
		}
		return true
	})

	// every statement list in the body, closures' aside
	var lists [][]ast.Stmt
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.BlockStmt:
			lists = append(lists, n.List)
		case *ast.CaseClause:
			lists = append(lists, n.Body)
		case *ast.CommClause:
			lists = append(lists, n.Body)
		}
		return true
	})

	type stepCut struct {
		from, to int // byte offsets, whole lines
		took     []ast.Stmt
	}
	cuts := make([]stepCut, len(pl.steps))
	var edits []stepEdit
	var funcs strings.Builder
	for si, st := range pl.steps {
		from := st.from
		for from > 1 && strings.HasPrefix(lineText(from-1), "//") {
			from--
		}
		var took []ast.Stmt
		for _, list := range lists {
			var in []ast.Stmt
			cut := false
			for _, s := range list {
				a, b := line(s.Pos()), line(s.End())
				if b < from || a > st.to {
					continue
				}
				if a < from || b > st.to {
					cut = true
					continue
				}
				in = append(in, s)
			}
			if len(in) > 0 && !cut {
				took = in
				break
			}
		}
		if took == nil {
			fail("step %s (%d-%d) takes no whole statements of one list", st.name, from, st.to)
		}
		for l := from; l <= st.to; l++ {
			t := lineText(l)
			if t == "" || strings.HasPrefix(t, "//") {
				continue
			}
			covered := false
			for _, s := range took {
				if line(s.Pos()) <= l && l <= line(s.End()) {
					covered = true
				}
			}
			if !covered {
				fail("step %s: line %d is outside its statements: %s", st.name, l, t)
			}
		}
		c := stepCut{lineStart(from), lineStart(st.to + 1), took}
		if si > 0 && c.from < cuts[si-1].to {
			fail("step %s starts before step %s ends", st.name, pl.steps[si-1].name)
		}
		cuts[si] = c
		lo, hi := took[0].Pos(), took[len(took)-1].End()
		inStep := func(p token.Pos) bool { return p >= lo && p < hi }

		// what it uses of the function: parameters only
		used := map[types.Object]bool{}
		ast.Inspect(decl.Body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			v, ok := objOf(id).(*types.Var)
			if !ok || v.IsField() || v.Pos() < decl.Pos() || v.Pos() >= decl.End() {
				return true
			}
			switch {
			case inStep(id.Pos()) && isParam[v]:
				if written[v] && v.Name() != pl.ptr {
					fail("step %s: %s is written in %s", st.name, v.Name(), fnName)
				}
				used[v] = true
			case inStep(id.Pos()) && !inStep(v.Pos()):
				fail("step %s: %s, declared at line %d, is used at line %d", st.name, v.Name(), line(v.Pos()), line(id.Pos()))
			case !inStep(id.Pos()) && inStep(v.Pos()):
				fail("step %s: %s is declared in it and used at line %d", st.name, v.Name(), line(id.Pos()))
			}
			return true
		})

		// how it ends: a return ends the function; nothing leaves it
		// otherwise
		ends := false
		var walk func(n ast.Node, inLoop, inBreakable bool)
		walk = func(n ast.Node, inLoop, inBreakable bool) {
			ast.Inspect(n, func(m ast.Node) bool {
				if m == n {
					return true
				}
				switch m := m.(type) {
				case *ast.FuncLit:
					return false
				case *ast.ForStmt, *ast.RangeStmt:
					walk(m, true, true)
					return false
				case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
					walk(m, inLoop, true)
					return false
				case *ast.DeferStmt:
					if !st.defers {
						fail("step %s: a defer at line %d would run as the step ends (mark the step defers if that is safe)", st.name, line(m.Pos()))
					}
				case *ast.LabeledStmt:
					fail("step %s: a label at line %d", st.name, line(m.Pos()))
				case *ast.ReturnStmt:
					ends = true
					if errOnly {
						if id, ok := m.Results[0].(*ast.Ident); ok && id.Name == "nil" {
							fail("step %s: a return nil at line %d would read as going on", st.name, line(m.Pos()))
						}
						return true
					}
					if sig.Results().Len() > 0 {
						fail("step %s: a return at line %d, in a function with results", st.name, line(m.Pos()))
					}
					edits = append(edits, stepEdit{off: off(m.End()), end: off(m.End()), text: " true"})
				case *ast.BranchStmt:
					if m.Label != nil || m.Tok == token.GOTO || m.Tok == token.FALLTHROUGH ||
						m.Tok == token.CONTINUE && !inLoop || m.Tok == token.BREAK && !inBreakable {
						fail("step %s: a %s at line %d leaves it", st.name, m.Tok, line(m.Pos()))
					}
				}
				return true
			})
		}
		for _, s := range took {
			walk(&ast.BlockStmt{List: []ast.Stmt{s}}, false, false)
		}

		// its function
		var recv, recvName string
		var ps, args []string
		for _, p := range params {
			if !used[p] {
				continue
			}
			if p == sig.Recv() {
				recv, recvName = "("+p.Name()+" "+types.TypeString(p.Type(), qual)+") ", p.Name()
				continue
			}
			if p.Name() == pl.ptr {
				if n, ok := p.Type().(*types.Named); ok && n.Obj().Pkg() == pkg.Types && recv == "" {
					recv, recvName = "("+p.Name()+" *"+types.TypeString(p.Type(), qual)+") ", p.Name()
					continue
				}
				ps = append(ps, p.Name()+" *"+types.TypeString(p.Type(), qual))
				args = append(args, "&"+p.Name())
				continue
			}
			ps = append(ps, p.Name()+" "+types.TypeString(p.Type(), qual))
			args = append(args, p.Name())
		}
		result := ""
		if ends {
			result = " bool"
			if errOnly {
				result = " error"
			}
		}
		body := freeEdits(src, c.from, c.to, edits)
		last := took[len(took)-1]
		if ends && !freeTerminates(last) {
			if errOnly {
				body += "return nil\n"
			} else {
				body += "return false\n"
			}
		}
		if st.doc != "" {
			funcs.WriteString("\n" + docOf(st.doc))
		} else {
			funcs.WriteString("\n")
		}
		funcs.WriteString("func " + recv + st.name + "(" + strings.Join(ps, ", ") + ")" + result + " {\n" + body + "}\n")
		call := st.name + "(" + strings.Join(args, ", ") + ")"
		if recv != "" {
			call = recvName + "." + call
		}
		text := call + "\n"
		switch {
		case ends && errOnly:
			text = "if err := " + call + "; err != nil {\nreturn err\n}\n"
		case ends:
			text = "if " + call + " {\nreturn\n}\n"
		}
		edits = append(edits, stepEdit{off: c.from, end: c.to, text: text, span: true})
	}

	// the function with its steps' calls, then the steps
	end := off(decl.End())
	out := freeEdits(src, 0, end, edits) + "\n" + funcs.String() + string(src[end:])
	b, err := format.Source([]byte(out))
	if err != nil {
		os.WriteFile(tf.Name()+".broken", []byte(out), 0o644)
		fail("%v (written to %s.broken)", err, tf.Name())
	}
	if err := os.WriteFile(tf.Name(), b, 0o644); err != nil {
		fail("%v", err)
	}
	fmt.Printf("%s: %d steps\n", tf.Name(), len(pl.steps))
}

// freeEdits is src[from:to] with the edits inside it made, in order of
// offset: a span's text in place of its lines, an edit inside a span
// already made dropped with it. A span that is [from, to) itself is left
// out: its text is what is being made.
func freeEdits(src []byte, from, to int, edits []stepEdit) string {
	var es []stepEdit
	for _, e := range edits {
		if e.off < from || e.end > to || e.span && e.off == from && e.end == to {
			continue
		}
		es = append(es, e)
	}
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].off != es[j].off {
			return es[i].off < es[j].off
		}
		return es[i].span && !es[j].span
	})
	var b strings.Builder
	at := from
	for _, e := range es {
		if e.off < at {
			continue
		}
		b.Write(src[at:e.off])
		b.WriteString(e.text)
		at = e.end
	}
	b.Write(src[at:to])
	return b.String()
}

// freeTerminates is whether a step's last statement ends it.
func freeTerminates(s ast.Stmt) bool {
	switch s := s.(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.BlockStmt:
		return len(s.List) > 0 && freeTerminates(s.List[len(s.List)-1])
	case *ast.IfStmt:
		return s.Else != nil && freeTerminates(s.Body) && freeTerminates(s.Else)
	case *ast.ExprStmt:
		if c, ok := s.X.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "panic" {
				return true
			}
		}
	}
	return false
}

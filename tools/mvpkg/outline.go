package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"
)

// outline prints a long function's shape, to plan how it is split: each
// statement of its body's top level with its lines, the locals it
// declares there and the returns inside it; then each top-level local
// with the lines it is used between, so a local used within one stretch
// of statements can stay a local of the step made of them, and one used
// across stretches has to be carried from step to step.
func outline(dir, name string, at int) {
	pkg := load(dir)
	recv, fn, _ := strings.Cut(name, ".")
	if fn == "" {
		recv, fn = "", name
	}
	var decl *ast.FuncDecl
	var fset = pkg.Fset
	for _, f := range pkg.Syntax {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Name.Name != fn || fd.Body == nil {
				continue
			}
			if (recv == "") != (fd.Recv == nil) {
				continue
			}
			if recv != "" && recvName(fd) != recv {
				continue
			}
			decl = fd
		}
	}
	if decl == nil {
		fail("no function %s in %s", name, dir)
	}
	line := func(p token.Pos) int { return fset.Position(p).Line }
	info := pkg.TypesInfo
	block := decl.Body
	var loop ast.Stmt
	if at > 0 {
		block = nil
		ast.Inspect(decl.Body, func(n ast.Node) bool {
			if block != nil || n == nil {
				return false
			}
			if st, ok := n.(ast.Stmt); ok && line(st.Pos()) == at {
				switch st := st.(type) {
				case *ast.ForStmt:
					block, loop = st.Body, st
				case *ast.RangeStmt:
					block, loop = st.Body, st
				case *ast.IfStmt:
					block = st.Body
				case *ast.BlockStmt:
					block = st
				case *ast.CaseClause:
					block = &ast.BlockStmt{Lbrace: st.Colon, List: st.Body, Rbrace: st.End()}
				}
			}
			return true
		})
		if block == nil {
			fail("no block opens at line %d", at)
		}
	}
	// the body's top-level locals: declared by a statement of the top
	// level itself, not inside one of its blocks
	type local struct {
		obj         *types.Var
		at          int
		first, last int
		uses        int
		closure     bool
	}
	var locals []*local
	byObj := map[types.Object]*local{}
	declares := func(s ast.Stmt) []string {
		var names []string
		add := func(id *ast.Ident, closure bool) {
			if v, ok := info.Defs[id].(*types.Var); ok {
				l := &local{obj: v, at: line(id.Pos()), first: 1 << 30, closure: closure}
				locals = append(locals, l)
				byObj[v] = l
				names = append(names, id.Name)
			}
		}
		switch s := s.(type) {
		case *ast.AssignStmt:
			if s.Tok == token.DEFINE {
				for i, e := range s.Lhs {
					_, isFunc := ast.Unparen(rhsAt(s, i)).(*ast.FuncLit)
					add(e.(*ast.Ident), isFunc)
				}
			}
		case *ast.DeclStmt:
			if g, ok := s.Decl.(*ast.GenDecl); ok && g.Tok == token.VAR {
				for _, sp := range g.Specs {
					vs := sp.(*ast.ValueSpec)
					for i, id := range vs.Names {
						isFunc := false
						if i < len(vs.Values) {
							_, isFunc = ast.Unparen(vs.Values[i]).(*ast.FuncLit)
						}
						add(id, isFunc)
					}
				}
			}
		}
		return names
	}
	for _, s := range block.List {
		declares(s)
	}
	// params and results are carried too: note them as locals at the top
	for _, fl := range []*ast.FieldList{decl.Type.Params, decl.Type.Results} {
		if at > 0 {
			break
		}
		if fl == nil {
			continue
		}
		for _, f := range fl.List {
			for _, id := range f.Names {
				if v, ok := info.Defs[id].(*types.Var); ok {
					l := &local{obj: v, at: line(id.Pos()), first: 1 << 30}
					locals = append(locals, l)
					byObj[v] = l
				}
			}
		}
	}
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if l := byObj[info.Uses[id]]; l != nil {
				at := line(id.Pos())
				l.uses++
				l.first = min(l.first, at)
				l.last = max(l.last, at)
			}
		}
		return true
	})
	fmt.Printf("%s: lines %d-%d (%d), %d top-level statements, %d locals carried\n",
		name, line(block.Pos()), line(block.End()), line(block.End())-line(block.Pos())+1, len(block.List), len(locals))
	for _, s := range block.List {
		returns, defers, labels, gotos, conts, breaks := 0, 0, 0, 0, 0, 0
		var walk func(n ast.Node, inLoop, inBreakable bool)
		walk = func(n ast.Node, inLoop, inBreakable bool) {
			ast.Inspect(n, func(m ast.Node) bool {
				if m == n {
					return true
				}
				switch m := m.(type) {
				case *ast.ForStmt, *ast.RangeStmt:
					walk(m, true, true)
					return false
				case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
					walk(m, inLoop, true)
					return false
				case *ast.BranchStmt:
					if loop != nil && m.Label == nil && m.Tok == token.CONTINUE && !inLoop {
						conts++
					}
					if loop != nil && m.Label == nil && m.Tok == token.BREAK && !inBreakable {
						breaks++
					}
				}
				return true
			})
		}
		walk(&ast.BlockStmt{List: []ast.Stmt{s}}, false, false)
		ast.Inspect(s, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return false // a closure's returns are its own
			case *ast.ReturnStmt:
				returns++
			case *ast.DeferStmt:
				defers++
			case *ast.LabeledStmt:
				labels++
			case *ast.BranchStmt:
				if n.Tok == token.GOTO {
					gotos++
				}
			}
			return true
		})
		var names []string
		for _, l := range locals {
			if l.at >= line(s.Pos()) && l.at <= line(s.End()) {
				name := l.obj.Name()
				if l.closure {
					name += "()"
				}
				names = append(names, name)
			}
		}
		kind := strings.TrimPrefix(fmt.Sprintf("%T", s), "*ast.")
		var marks []string
		if returns > 0 {
			marks = append(marks, fmt.Sprintf("return×%d", returns))
		}
		if defers > 0 {
			marks = append(marks, fmt.Sprintf("defer×%d", defers))
		}
		if conts > 0 {
			marks = append(marks, fmt.Sprintf("continue×%d", conts))
		}
		if breaks > 0 {
			marks = append(marks, fmt.Sprintf("break×%d", breaks))
		}
		if labels+gotos > 0 {
			marks = append(marks, fmt.Sprintf("label×%d goto×%d", labels, gotos))
		}
		fmt.Printf("  %5d-%-5d %-14s %-22s %s\n", line(s.Pos()), line(s.End()), kind, strings.Join(marks, " "), strings.Join(names, " "))
	}
	sort.Slice(locals, func(i, j int) bool { return locals[i].at < locals[j].at })
	fmt.Println("locals: declared, used from-to, uses, type")
	for _, l := range locals {
		if l.uses == 0 {
			l.first, l.last = l.at, l.at
		}
		name := l.obj.Name()
		if l.closure {
			name += "()"
		}
		t := types.TypeString(l.obj.Type(), types.RelativeTo(pkg.Types))
		if len(t) > 60 {
			t = t[:60] + "…"
		}
		fmt.Printf("  %-24s %5d  %5d-%-5d %4d  %s\n", name, l.at, l.first, l.last, l.uses, t)
	}
}

// rhsAt is the value an assignment gives its ith left side, nil when one
// call gives them all.
func rhsAt(s *ast.AssignStmt, i int) ast.Expr {
	if len(s.Rhs) == len(s.Lhs) {
		return s.Rhs[i]
	}
	return nil
}

// recvName is a method's receiver type name, without a pointer or type
// parameters.
func recvName(fd *ast.FuncDecl) string {
	t := fd.Recv.List[0].Type
	if st, ok := t.(*ast.StarExpr); ok {
		t = st.X
	}
	switch t := t.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

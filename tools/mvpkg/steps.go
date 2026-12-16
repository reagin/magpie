package main

import (
	"bufio"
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

// A stepPlan is one step of a long function: the lines it takes, its
// method's name and doc.
type stepPlan struct {
	name     string
	from, to int
	doc      string
	defers   bool // its defers may run as it ends
}

// A stepsPlan says how a long function is split: the type its state goes
// into, and its steps in order. In loop mode the body of the loop at a
// line is split instead, its state a value made for each pass.
type stepsPlan struct {
	fn                 string
	typ, recv, typeDoc string
	answerDoc          string
	carry              []int
	loop               int
	tryName, tryDoc    string
	endType, endDoc    string
	on, next, stop     string
	ptr                string // with no type: a parameter the steps get the address of
	steps              []*stepPlan
}

// readStepsPlan reads a plan, a directive a line:
//
//	func Server.serve
//	type serveTurn q // doc of the type
//	answer // doc of the method a step ends the function through
//	carry 1532
//	loop 1532 try // doc of the method one pass is
//	ends tryEnd tryOn nextTry stopTries // doc of the type
//	step name 33-120 // doc of the step's method
//	step name 121-140 defers // a step whose defers may run as it ends
//
// With no type, the steps share no locals and each becomes a function
// (splitFree); ptr s gives them the parameter s's address, so they may
// write it.
func readStepsPlan(file string) *stepsPlan {
	f, err := os.Open(file)
	if err != nil {
		fail("%v", err)
	}
	defer f.Close()
	pl := &stepsPlan{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		text, doc, _ := strings.Cut(sc.Text(), "//")
		doc = strings.TrimSpace(doc)
		w := strings.Fields(text)
		if len(w) == 0 {
			continue
		}
		bad := func() { fail("%s:%d: %q", file, n, sc.Text()) }
		switch w[0] {
		case "func":
			pl.fn = w[1]
		case "type":
			if len(w) != 3 {
				bad()
			}
			pl.typ, pl.recv, pl.typeDoc = w[1], w[2], doc
		case "ptr":
			if len(w) != 2 {
				bad()
			}
			pl.ptr = w[1]
		case "answer":
			pl.answerDoc = doc
		case "carry":
			for _, a := range w[1:] {
				l, err := strconv.Atoi(a)
				if err != nil {
					bad()
				}
				pl.carry = append(pl.carry, l)
			}
		case "loop":
			if len(w) != 3 {
				bad()
			}
			l, err := strconv.Atoi(w[1])
			if err != nil {
				bad()
			}
			pl.loop, pl.tryName, pl.tryDoc = l, w[2], doc
		case "ends":
			if len(w) != 5 {
				bad()
			}
			pl.endType, pl.on, pl.next, pl.stop, pl.endDoc = w[1], w[2], w[3], w[4], doc
		case "step":
			defers := len(w) == 4 && w[3] == "defers"
			if len(w) != 3 && !defers {
				bad()
			}
			a, b, ok := strings.Cut(w[2], "-")
			from, err1 := strconv.Atoi(a)
			to, err2 := strconv.Atoi(b)
			if !ok || err1 != nil || err2 != nil || to < from {
				bad()
			}
			pl.steps = append(pl.steps, &stepPlan{name: w[1], from: from, to: to, doc: doc, defers: defers})
		default:
			bad()
		}
	}
	if pl.fn == "" {
		fail("%s: no func", file)
	}
	if pl.typ != "" && pl.ptr != "" {
		fail("%s: ptr is for a plan with no type", file)
	}
	if pl.typ == "" && (pl.loop > 0 || len(pl.carry) > 0 || pl.answerDoc != "") {
		fail("%s: a loop, carry or answer needs a type", file)
	}
	if pl.loop > 0 && pl.endType == "" {
		fail("%s: a loop needs its ends", file)
	}
	return pl
}

// a stepEdit replaces src[off:end] with text; edits at one offset go in
// order of prio
type stepEdit struct {
	off, end int
	text     string
	prio     int
	span     bool // a step's lines, replaced by its call
}

const (
	prioDecl = iota
	prioWrap
	prioPrefix
	prioReplace
)

// splitSteps applies a plan: the function's (or the loop body's) locals
// that more than one part uses go into the plan's type, each step
// becomes a method of it, and the function (or the loop) calls them in
// order. Everything else is the code as written: comments, order and
// the variables a closure captures, each still one variable.
func splitSteps(dir, planFile string) {
	pl := readStepsPlan(planFile)
	if pl.typ == "" {
		splitFree(dir, pl)
		return
	}
	pkg := load(dir)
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
	R := pl.recv

	// the block split, and in loop mode its loop
	block := decl.Body
	var loop ast.Stmt
	if pl.loop > 0 {
		block = nil
		ast.Inspect(decl.Body, func(n ast.Node) bool {
			if block != nil {
				return false
			}
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
			if st, ok := n.(ast.Stmt); ok && line(st.Pos()) == pl.loop {
				switch st := st.(type) {
				case *ast.ForStmt:
					block, loop = st.Body, st
				case *ast.RangeStmt:
					block, loop = st.Body, st
				}
			}
			return true
		})
		if block == nil {
			fail("no loop at line %d", pl.loop)
		}
	}
	loopMode := loop != nil
	inBlock := func(p token.Pos) bool { return p >= block.Lbrace && p <= block.Rbrace }

	// each top-level statement's part: -1 the function (or the pass)
	// itself, a step's index, or past the steps a statement carry names.
	// A step is whole statements of one statement list: the block's own,
	// or one inside a statement of it, such as a case's.
	seg := make([]int, len(block.List))
	for i := range seg {
		seg[i] = -1
	}
	type span struct{ from, to int } // byte offsets, whole lines
	spans := make([]span, len(pl.steps))
	spanLines := make([][2]int, len(pl.steps))
	// every statement list in the block, closures' aside, with the
	// statement a break or continue at its top leaves: a switch's for its
	// cases, a loop's for its body
	var lists [][]ast.Stmt
	var owners []ast.Stmt
	lists, owners = append(lists, block.List), append(owners, nil)
	bodies := map[*ast.BlockStmt]bool{}
	ast.Inspect(block, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ForStmt:
			lists, owners = append(lists, n.Body.List), append(owners, n)
			bodies[n.Body] = true
		case *ast.RangeStmt:
			lists, owners = append(lists, n.Body.List), append(owners, n)
			bodies[n.Body] = true
		case *ast.SwitchStmt:
			for _, c := range n.Body.List {
				lists, owners = append(lists, c.(*ast.CaseClause).Body), append(owners, n)
			}
			bodies[n.Body] = true
		case *ast.TypeSwitchStmt:
			for _, c := range n.Body.List {
				lists, owners = append(lists, c.(*ast.CaseClause).Body), append(owners, n)
			}
			bodies[n.Body] = true
		case *ast.SelectStmt:
			for _, c := range n.Body.List {
				lists, owners = append(lists, c.(*ast.CommClause).Body), append(owners, n)
			}
			bodies[n.Body] = true
		case *ast.BlockStmt:
			if n != block && !bodies[n] {
				lists, owners = append(lists, n.List), append(owners, nil)
			}
		}
		return true
	})
	nested := make([]bool, len(pl.steps))
	// a step that is the rest of its list leaves it as a break or continue
	// at the list's top would: it returns
	stepOwner := make([]ast.Stmt, len(pl.steps))
	stepTail := make([]bool, len(pl.steps))
	stepLast := make([]ast.Stmt, len(pl.steps)) // its last statement
	for si, st := range pl.steps {
		from := st.from
		for from > 1 && strings.HasPrefix(lineText(from-1), "//") {
			from--
		}
		// the list whose statements the lines take whole
		var took []ast.Stmt
		for li, list := range lists {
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
				nested[si] = li > 0
				stepOwner[si] = owners[li]
				stepTail[si] = in[len(in)-1] == list[len(list)-1]
				break
			}
		}
		if took == nil {
			fail("step %s (%d-%d) takes no whole statements of one list", st.name, from, st.to)
		}
		stepLast[si] = took[len(took)-1]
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
		spans[si] = span{lineStart(from), lineStart(st.to + 1)}
		spanLines[si] = [2]int{from, st.to}
		if si > 0 && spans[si].from < spans[si-1].to {
			fail("step %s starts before step %s ends", st.name, pl.steps[si-1].name)
		}
		for i, s := range block.List {
			if line(s.Pos()) >= from && line(s.End()) <= st.to {
				seg[i] = si
			}
		}
	}
	for k, l := range pl.carry {
		found := false
		for i, s := range block.List {
			if line(s.Pos()) == l {
				if seg[i] != -1 {
					fail("carry %d is in a step", l)
				}
				seg[i] = len(pl.steps) + k
				found = true
			}
		}
		if !found {
			fail("no statement of the block starts at carry line %d", l)
		}
	}
	isStep := func(sg int) bool { return sg >= 0 && sg < len(pl.steps) }
	stepAt := func(p token.Pos) int {
		for si, sp := range spans {
			if o := off(p); o >= sp.from && o < sp.to {
				return si
			}
		}
		return -1
	}
	top := func(p token.Pos) int {
		for i, s := range block.List {
			if p >= s.Pos() && p < s.End() {
				return i
			}
		}
		return -1
	}
	segAt := func(p token.Pos) int {
		if si := stepAt(p); si >= 0 {
			return si
		}
		if i := top(p); i >= 0 {
			return seg[i]
		}
		return -1
	}

	for _, s := range block.List {
		if _, ok := s.(*ast.LabeledStmt); ok {
			fail("line %d: a label at the block's top", line(s.Pos()))
		}
		if d, ok := s.(*ast.DeclStmt); ok && d.Decl.(*ast.GenDecl).Tok != token.VAR {
			fail("line %d: a type or const declared at the block's top", line(s.Pos()))
		}
	}

	// the block's own locals: declared by a statement at its top
	type local struct {
		obj   *types.Var
		seg   int
		used  map[int]bool
		carry bool
	}
	locals := map[types.Object]*local{}
	var order []*local
	objOf := func(id *ast.Ident) types.Object {
		if o := info.Defs[id]; o != nil {
			return o
		}
		return info.Uses[id]
	}
	for i, s := range block.List {
		var ids []*ast.Ident
		switch s := s.(type) {
		case *ast.AssignStmt:
			if s.Tok == token.DEFINE {
				for _, e := range s.Lhs {
					ids = append(ids, e.(*ast.Ident))
				}
			}
		case *ast.DeclStmt:
			for _, sp := range s.Decl.(*ast.GenDecl).Specs {
				ids = append(ids, sp.(*ast.ValueSpec).Names...)
			}
		}
		for _, id := range ids {
			if v, ok := info.Defs[id].(*types.Var); ok {
				l := &local{obj: v, seg: seg[i], used: map[int]bool{}}
				locals[v] = l
				order = append(order, l)
			}
		}
	}

	// what each part uses, of the locals and of what is declared outside
	// the block; a nested step uses nothing else of the blocks around it,
	// and nothing after it uses what it declares
	declLo, declHi := decl.Pos(), decl.End()
	outerUsed := map[types.Object]map[int]bool{}
	var outerOrder []types.Object
	isOuter := func(o types.Object) bool {
		v, ok := o.(*types.Var)
		return ok && !v.IsField() && v.Pos() >= declLo && v.Pos() < declHi && !inBlock(v.Pos())
	}
	ast.Inspect(block, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		o := objOf(id)
		if o == nil {
			return true
		}
		sg := segAt(id.Pos())
		if l := locals[o]; l != nil {
			l.used[sg] = true
		} else if isOuter(o) {
			if outerUsed[o] == nil {
				outerUsed[o] = map[int]bool{}
				outerOrder = append(outerOrder, o)
			}
			outerUsed[o][sg] = true
		} else if v, ok := o.(*types.Var); ok && !v.IsField() && inBlock(v.Pos()) {
			// declared inside the block, not at its top
			if ds, us := stepAt(v.Pos()), stepAt(id.Pos()); ds != us && (isStep(ds) && nested[ds] || isStep(us) && nested[us]) {
				fail("%s, declared at line %d, is used at line %d across a nested step's edge", v.Name(), line(v.Pos()), line(id.Pos()))
			}
		}
		return true
	})
	for _, l := range order {
		for sg := range l.used {
			if sg != l.seg {
				l.carry = true
			}
		}
	}

	// whether a variable is ever written after its declaration, or its
	// address taken: one that is not can be copied where it is read
	written := map[types.Object]bool{}
	// the variable a write lands in: none when it goes through a pointer,
	// a slice or a map to what they point at
	rootOf := func(e ast.Expr) types.Object {
		for {
			switch x := e.(type) {
			case *ast.Ident:
				return objOf(x)
			case *ast.SelectorExpr:
				sel := info.Selections[x]
				if sel == nil || sel.Indirect() {
					return nil
				}
				if _, ptr := info.TypeOf(x.X).Underlying().(*types.Pointer); ptr {
					return nil
				}
				e = x.X
			case *ast.IndexExpr:
				if _, arr := info.TypeOf(x.X).Underlying().(*types.Array); !arr {
					return nil
				}
				e = x.X
			case *ast.ParenExpr:
				e = x.X
			default:
				return nil
			}
		}
	}
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, e := range n.Lhs {
				if id, ok := e.(*ast.Ident); ok && n.Tok == token.DEFINE && info.Defs[id] != nil {
					continue
				}
				if o := rootOf(e); o != nil {
					written[o] = true
				}
			}
		case *ast.IncDecStmt:
			if o := rootOf(n.X); o != nil {
				written[o] = true
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				if o := rootOf(n.X); o != nil {
					written[o] = true
				}
			}
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				for _, e := range []ast.Expr{n.Key, n.Value} {
					if e != nil {
						if o := rootOf(e); o != nil {
							written[o] = true
						}
					}
				}
			}
		case *ast.SelectorExpr:
			// a pointer method called on a value takes its address
			if sel := info.Selections[n]; sel != nil && sel.Kind() == types.MethodVal {
				if fn, ok := sel.Obj().(*types.Func); ok {
					if _, isPtr := fn.Type().(*types.Signature).Recv().Type().(*types.Pointer); isPtr {
						if _, xPtr := info.TypeOf(n.X).Underlying().(*types.Pointer); !xPtr {
							if o := rootOf(n.X); o != nil {
								written[o] = true
							}
						}
					}
				}
			}
		}
		return true
	})

	// what is declared outside the block and becomes a field
	type outer struct {
		obj      types.Object
		field    bool
		readOnly bool
		loopVar  bool
	}
	var outers []*outer
	outerOf := map[types.Object]*outer{}
	var loopVars map[types.Object]bool
	if fs, ok := loop.(*ast.ForStmt); ok && fs.Init != nil {
		loopVars = map[types.Object]bool{}
		if a, ok := fs.Init.(*ast.AssignStmt); ok && a.Tok == token.DEFINE {
			for _, e := range a.Lhs {
				if o := info.Defs[e.(*ast.Ident)]; o != nil {
					loopVars[o] = true
				}
			}
		}
	}
	sort.Slice(outerOrder, func(i, j int) bool { return outerOrder[i].Pos() < outerOrder[j].Pos() })
	for _, o := range outerOrder {
		ou := &outer{obj: o, readOnly: !written[o], loopVar: loopVars[o]}
		if loopMode {
			ou.field = true
			if !ou.readOnly && !ou.loopVar {
				fail("%s, declared outside the loop, is written: carry it first", o.Name())
			}
		} else {
			for sg := range outerUsed[o] {
				if isStep(sg) {
					ou.field = true
				}
			}
		}
		if ou.field {
			outers = append(outers, ou)
			outerOf[o] = ou
		}
	}

	// the receiver's name is free in the block
	ast.Inspect(decl.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == R && info.Defs[id] != nil && inBlock(id.Pos()) {
			fail("%s is declared at line %d: pick another receiver", R, line(id.Pos()))
		}
		return true
	})
	ast.Inspect(block, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == R && info.Uses[id] != nil {
			fail("%s is a name the block uses (line %d): pick another receiver", R, line(id.Pos()))
		}
		return true
	})

	// the function's results, when a step ends it
	sig := info.Defs[decl.Name].Type().(*types.Signature)
	var resultNames []string
	for i := 0; i < sig.Results().Len(); i++ {
		n := sig.Results().At(i).Name()
		if n == "" || n == "_" {
			n = fmt.Sprintf("r%d", i)
		}
		resultNames = append(resultNames, n)
	}

	// the names imports go by in this file
	qual := func(p *types.Package) string {
		if p == pkg.Types {
			return ""
		}
		for _, im := range file.Imports {
			ip, _ := strconv.Unquote(im.Path.Value)
			if ip != p.Path() {
				continue
			}
			if im.Name != nil && im.Name.Name != "_" && im.Name.Name != "." {
				return im.Name.Name
			}
			return p.Name()
		}
		needImports[p.Path()] = p.Name()
		return p.Name()
	}
	typeOf := func(t types.Type) string { return types.TypeString(t, qual) }

	// the edits
	var edits []stepEdit
	add := func(e stepEdit) { edits = append(edits, e) }
	handled := map[*ast.Ident]bool{}
	fieldDoc := map[types.Object]string{}
	fieldNote := map[types.Object]string{} // a comment after it, on its line
	dropped := map[ast.Stmt]bool{}
	dropGroup := map[types.Object]ast.Stmt{} // the declaration it came out of
	typeText := map[types.Object]string{}    // the type a declaration that goes wrote
	// a declaration that leaves nothing to do goes, its comments to the
	// field: those above it and the one after it on its line
	dropDecl := func(s ast.Stmt, ids ...*ast.Ident) {
		from := lineStart(line(s.Pos()))
		l := line(s.Pos()) - 1
		for l >= 1 && strings.HasPrefix(lineText(l), "//") {
			l--
		}
		var doc []string
		for k := l + 1; k < line(s.Pos()); k++ {
			doc = append(doc, lineText(k))
		}
		if l+1 < line(s.Pos()) {
			from = lineStart(l + 1)
		}
		note := ""
		if rest := strings.TrimSpace(string(src[off(s.End()):lineStart(line(s.End())+1)])); rest != "" {
			if !strings.HasPrefix(rest, "//") {
				fail("line %d: more than a declaration on its line", line(s.Pos()))
			}
			note = rest
		}
		dropped[s] = true
		for _, id := range ids {
			dropGroup[info.Defs[id]] = s
			handled[id] = true
			fieldDoc[info.Defs[id]] = strings.Join(doc, "\n")
			fieldNote[info.Defs[id]] = note
		}
		add(stepEdit{from, lineStart(line(s.End()) + 1), "", prioReplace, false})
	}
	// a carried local nothing writes after its declaration is copied at
	// the start of a later step that reads it, as what is read-only from
	// outside is
	copied := func(l *local, sg int) bool {
		return l.carry && !written[l.obj] && isStep(sg) && sg != l.seg
	}
	prefixOf := func(o types.Object, sg int) string {
		if l := locals[o]; l != nil && l.carry {
			if copied(l, sg) {
				return ""
			}
			return R + "."
		}
		if ou := outerOf[o]; ou != nil && !ou.readOnly {
			return R + "."
		}
		return ""
	}
	// declarations of what is carried, at the block's top
	for i, s := range block.List {
		switch s := s.(type) {
		case *ast.AssignStmt:
			if s.Tok != token.DEFINE {
				continue
			}
			var fresh []*ast.Ident
			any := false
			for _, e := range s.Lhs {
				id := e.(*ast.Ident)
				if id.Name == "_" {
					continue
				}
				o := objOf(id)
				if p := prefixOf(o, segAt(id.Pos())); p != "" {
					add(stepEdit{off(id.Pos()), off(id.Pos()), p, prioPrefix, false})
					handled[id] = true
					any = true
				} else if info.Defs[id] != nil {
					fresh = append(fresh, id)
				}
			}
			if !any {
				continue
			}
			if len(s.Lhs) == 1 && len(s.Rhs) == 1 && info.Defs[s.Lhs[0].(*ast.Ident)] != nil && isZero(s.Rhs[0]) {
				// the field starts at it: the declaration goes
				dropDecl(s, s.Lhs[0].(*ast.Ident))
				continue
			}
			for _, id := range fresh {
				add(stepEdit{off(s.Pos()), off(s.Pos()), "var " + id.Name + " " + typeOf(info.Defs[id].Type()) + "\n", prioDecl, false})
			}
			add(stepEdit{off(s.TokPos), off(s.TokPos) + 2, "=", prioReplace, false})
		case *ast.DeclStmt:
			g := s.Decl.(*ast.GenDecl)
			var carried, kept int
			for _, sp := range g.Specs {
				for _, id := range sp.(*ast.ValueSpec).Names {
					if l := locals[info.Defs[id]]; l != nil && l.carry {
						carried++
					} else {
						kept++
					}
				}
			}
			if carried == 0 {
				continue
			}
			if kept > 0 || len(g.Specs) != 1 || g.Lparen.IsValid() {
				fail("line %d: a var declaration only part of which is carried", line(s.Pos()))
			}
			vs := g.Specs[0].(*ast.ValueSpec)
			for _, id := range vs.Names {
				handled[id] = true
			}
			if len(vs.Values) > 0 {
				var names []string
				for _, id := range vs.Names {
					names = append(names, R+"."+id.Name)
				}
				add(stepEdit{off(s.Pos()), off(vs.Values[0].Pos()), strings.Join(names, ", ") + " = ", prioReplace, false})
				continue
			}
			if vs.Type != nil {
				// its type as written, comments and all
				for _, id := range vs.Names {
					typeText[info.Defs[id]] = string(src[off(vs.Type.Pos()):off(vs.Type.End())])
				}
			}
			dropDecl(s, vs.Names...)
		}
		_ = i
	}
	// every other use
	ast.Inspect(block, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || handled[id] || info.Uses[id] == nil {
			return true
		}
		if p := prefixOf(info.Uses[id], segAt(id.Pos())); p != "" {
			add(stepEdit{off(id.Pos()), off(id.Pos()), p, prioPrefix, false})
		}
		return true
	})

	// how each part ends: returns in a step, and in loop mode the loop's
	// own continue and break
	ends := make([]bool, len(pl.steps)) // the step can end the function, or the pass
	type exit struct {
		step int
		at   *ast.BranchStmt
	}
	var exits []exit
	for _, s := range block.List {
		// loopAt and breakAt are where the statements a continue and a
		// break go to start: none for the block's own loop
		var walk func(n ast.Node, loopAt, breakAt token.Pos)
		walk = func(n ast.Node, loopAt, breakAt token.Pos) {
			ast.Inspect(n, func(m ast.Node) bool {
				if m == n {
					return true
				}
				var sg int
				if m != nil {
					sg = segAt(m.Pos())
				}
				switch m := m.(type) {
				case *ast.FuncLit:
					return false
				case *ast.ForStmt, *ast.RangeStmt:
					walk(m, m.Pos(), m.Pos())
					return false
				case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
					walk(m, loopAt, m.Pos())
					return false
				case *ast.DeferStmt:
					if isStep(sg) && !pl.steps[sg].defers {
						fail("step %s: a defer at line %d would run as the step ends", pl.steps[sg].name, line(m.Pos()))
					}
				case *ast.LabeledStmt:
					if isStep(sg) || loopMode {
						fail("line %d: a label in a part that moves", line(m.Pos()))
					}
				case *ast.ReturnStmt:
					if loopMode {
						fail("line %d: a return inside the loop", line(m.Pos()))
					}
					if !isStep(sg) {
						return true
					}
					ends[sg] = true
					if len(resultNames) == 0 {
						add(stepEdit{off(m.End()), off(m.End()), " true", prioReplace, false})
					} else if len(m.Results) == 0 {
						fail("line %d: a bare return", line(m.Pos()))
					} else {
						add(stepEdit{off(m.Results[0].Pos()), off(m.Results[0].Pos()), R + ".answer(", prioWrap, false})
						add(stepEdit{off(m.Results[len(m.Results)-1].End()), off(m.Results[len(m.Results)-1].End()), ")", prioWrap, false})
					}
				case *ast.BranchStmt:
					if m.Tok == token.GOTO || m.Tok == token.FALLTHROUGH {
						if isStep(sg) {
							fail("line %d: a %s in a step", line(m.Pos()), m.Tok)
						}
						return true
					}
					if m.Label != nil {
						if isStep(sg) || loopMode {
							fail("line %d: a labeled %s", line(m.Pos()), m.Tok)
						}
						return true
					}
					target := breakAt
					if m.Tok == token.CONTINUE {
						target = loopAt
					}
					if target.IsValid() {
						// to a statement of the block: in the step too, or the
						// one the step ends the list of
						if isStep(sg) && segAt(target) != sg {
							if !stepTail[sg] || stepOwner[sg] == nil || stepOwner[sg].Pos() != target {
								fail("line %d: a %s out of step %s", line(m.Pos()), m.Tok, pl.steps[sg].name)
							}
							exits = append(exits, exit{sg, m})
						}
						return true
					}
					if !loopMode {
						return true
					}
					to := pl.next
					if m.Tok == token.BREAK {
						to = pl.stop
					}
					add(stepEdit{off(m.Pos()), off(m.End()), "return " + to, prioReplace, false})
					if isStep(sg) {
						ends[sg] = true
					}
				}
				return true
			})
		}
		walk(&ast.BlockStmt{List: []ast.Stmt{s}}, token.NoPos, token.NoPos)
	}
	for _, x := range exits {
		text := "return"
		if ends[x.step] && loopMode {
			text = "return " + pl.on
		} else if ends[x.step] {
			text = "return false"
		}
		add(stepEdit{off(x.at.Pos()), off(x.at.End()), text, prioReplace, false})
	}

	// whether a part's last statement ends it, so nothing need follow
	var terminates func(s ast.Stmt) bool
	terminates = func(s ast.Stmt) bool {
		switch s := s.(type) {
		case *ast.ReturnStmt:
			return true
		case *ast.BranchStmt:
			return loopMode && (s.Tok == token.CONTINUE || s.Tok == token.BREAK) && s.Label == nil
		case *ast.BlockStmt:
			return len(s.List) > 0 && terminates(s.List[len(s.List)-1])
		case *ast.IfStmt:
			return s.Else != nil && terminates(s.Body) && terminates(s.Else)
		case *ast.ExprStmt:
			if c, ok := s.X.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "panic" {
					return true
				}
			}
		}
		return false
	}

	// names: the type's fields and methods apart
	names := map[string]string{}
	claim := func(n, what string) {
		if was, ok := names[n]; ok {
			fail("%s is both %s and %s", n, was, what)
		}
		names[n] = what
	}
	for _, ou := range outers {
		claim(ou.obj.Name(), "a field")
	}
	anyEnds := false
	for _, e := range ends {
		anyEnds = anyEnds || e
	}
	needAnswer := !loopMode && anyEnds && len(resultNames) > 0
	if needAnswer {
		for _, n := range resultNames {
			claim(n, "a result")
		}
		claim("answer", "a method")
	}
	for _, l := range order {
		if l.carry {
			claim(l.obj.Name(), "a field")
		}
	}
	for _, st := range pl.steps {
		claim(st.name, "a step")
	}
	if loopMode {
		claim(pl.tryName, "the pass")
	}

	// a step's call, in place of its lines
	ret := "return"
	if len(resultNames) > 0 {
		var rs []string
		for _, n := range resultNames {
			rs = append(rs, R+"."+n)
		}
		ret = "return " + strings.Join(rs, ", ")
	}
	// in loop mode a last step that always ends the pass is the pass's end
	lastStmt := ast.Stmt(nil)
	if n := len(block.List); n > 0 {
		lastStmt = block.List[n-1]
	}
	endsPass := func(si int) bool {
		return loopMode && lastStmt != nil && segAt(lastStmt.Pos()) == si && !nested[si] && terminates(lastStmt)
	}
	for si, st := range pl.steps {
		call := R + "." + st.name + "()"
		text := call + "\n"
		switch {
		case endsPass(si):
			text = "return " + call + "\n"
		case ends[si] && loopMode:
			text = "if e := " + call + "; e != " + pl.on + " {\nreturn e\n}\n"
		case ends[si]:
			text = "if " + call + " {\n" + ret + "\n}\n"
		}
		add(stepEdit{spans[si].from, spans[si].to, text, prioReplace, true})
	}

	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].off != edits[j].off {
			return edits[i].off < edits[j].off
		}
		if edits[i].span != edits[j].span {
			return edits[i].span
		}
		return edits[i].prio < edits[j].prio
	})
	// src[from:to] with the edits inside it; an edit inside one already
	// made (a declaration that goes, a step's lines) is dropped with it
	apply := func(from, to int, own func(stepEdit) bool) string {
		var b strings.Builder
		at := from
		for _, e := range edits {
			if e.off < from || e.end > to || !own(e) {
				continue
			}
			if e.off < at {
				if e.end > at {
					fail("edits overlap at line %d", line(tf.Pos(e.off)))
				}
				continue
			}
			b.Write(src[at:e.off])
			b.WriteString(e.text)
			at = e.end
		}
		b.Write(src[at:to])
		return b.String()
	}
	all := func(stepEdit) bool { return true }
	stepText := func(si int) string {
		return apply(spans[si].from, spans[si].to, func(e stepEdit) bool { return !e.span })
	}

	// the aliases a method starts with: what it reads and nothing writes
	// lines of copies, what came from outside first, each line kept short
	aliases := func(uses func(o types.Object) bool, sg int) string {
		var b strings.Builder
		var ns, vs []string
		flush := func() {
			if len(ns) > 0 {
				b.WriteString(strings.Join(ns, ", ") + " := " + strings.Join(vs, ", ") + "\n")
			}
			ns, vs = nil, nil
		}
		copyOf := func(n string) {
			if w := len(strings.Join(append(ns, n), ", ")) + len(strings.Join(append(vs, R+"."+n), ", ")) + 4; w > 72 {
				flush()
			}
			ns, vs = append(ns, n), append(vs, R+"."+n)
		}
		for _, ou := range outers {
			if ou.readOnly && uses(ou.obj) {
				copyOf(ou.obj.Name())
			}
		}
		flush()
		for _, l := range order {
			if copied(l, sg) && l.used[sg] {
				copyOf(l.obj.Name())
			}
		}
		flush()
		return b.String()
	}
	usedIn := func(sg int) func(types.Object) bool {
		return func(o types.Object) bool { return outerUsed[o][sg] }
	}
	usedOutsideSteps := func(o types.Object) bool {
		for sg := range outerUsed[o] {
			if !isStep(sg) {
				return true
			}
		}
		return false
	}

	// the type
	var out strings.Builder
	if pl.typeDoc != "" {
		out.WriteString(docOf(pl.typeDoc))
	}
	out.WriteString("type " + pl.typ + " struct {\n")
	if len(outers) > 0 {
		if loopMode {
			out.WriteString("// from the loop around it\n")
		} else {
			out.WriteString("// what " + fnName + " was given\n")
		}
	}
	for _, ou := range outers {
		out.WriteString(ou.obj.Name() + " " + typeOf(ou.obj.Type()) + "\n")
	}
	if needAnswer {
		out.WriteString("\n// what it returns, once a step ends it (answer)\n")
		for i, n := range resultNames {
			out.WriteString(n + " " + typeOf(sig.Results().At(i).Type()) + "\n")
		}
	}
	// the carried locals, in the order something first sets them,
	// grouped by the part that does; one with a doc set apart
	firstSet := map[types.Object]token.Pos{}
	set := func(e ast.Expr, at token.Pos) {
		for {
			if p, ok := e.(*ast.ParenExpr); ok {
				e = p.X
				continue
			}
			break
		}
		if id, ok := e.(*ast.Ident); ok {
			if o := objOf(id); o != nil && locals[o] != nil {
				if was, ok := firstSet[o]; !ok || at < was {
					firstSet[o] = at
				}
			}
		} else if o := rootOf(e); o != nil && locals[o] != nil {
			if was, ok := firstSet[o]; !ok || at < was {
				firstSet[o] = at
			}
		}
	}
	ast.Inspect(block, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if !dropped[n] {
				for _, e := range n.Lhs {
					set(e, n.Pos())
				}
			}
		case *ast.DeclStmt:
			if !dropped[n] {
				for _, sp := range n.Decl.(*ast.GenDecl).Specs {
					if vs, ok := sp.(*ast.ValueSpec); ok && len(vs.Values) > 0 {
						for _, id := range vs.Names {
							set(id, n.Pos())
						}
					}
				}
			}
		case *ast.IncDecStmt:
			set(n.X, n.Pos())
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				set(n.X, n.Pos())
			}
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				for _, e := range []ast.Expr{n.Key, n.Value} {
					if e != nil {
						set(e, n.Pos())
					}
				}
			}
		}
		return true
	})
	var carried []*local
	for _, l := range order {
		if l.carry {
			carried = append(carried, l)
		}
	}
	setAt1 := func(l *local) token.Pos {
		if p, ok := firstSet[l.obj]; ok {
			return p
		}
		return l.obj.Pos()
	}
	// the names one declaration gave stay together, at the first set
	setAt := func(l *local) token.Pos {
		p := setAt1(l)
		if g := dropGroup[l.obj]; g != nil {
			for _, m := range carried {
				if dropGroup[m.obj] == g {
					p = min(p, setAt1(m))
				}
			}
		}
		return p
	}
	sort.SliceStable(carried, func(i, j int) bool { return setAt(carried[i]) < setAt(carried[j]) })
	group, apart := -2, false
	for k := 0; k < len(carried); k++ {
		l := carried[k]
		d := fieldDoc[l.obj]
		// the names after it out of the same declaration, of its type
		names := []string{l.obj.Name()}
		for g := dropGroup[l.obj]; g != nil && k+1 < len(carried) && dropGroup[carried[k+1].obj] == g &&
			types.Identical(carried[k+1].obj.Type(), l.obj.Type()); k++ {
			names = append(names, carried[k+1].obj.Name())
		}
		if sg := segAt(setAt(l)); sg != group {
			group = sg
			by := fnName
			if loopMode {
				by = pl.tryName
			}
			if isStep(group) {
				by = pl.steps[group].name
			}
			out.WriteString("\n// set by " + by + "\n")
			if d != "" {
				out.WriteString("\n")
			}
		} else if d != "" || apart {
			out.WriteString("\n")
		}
		if d != "" {
			out.WriteString(d + "\n")
		}
		tt := typeText[l.obj]
		if tt == "" {
			tt = typeOf(l.obj.Type())
		}
		out.WriteString(strings.Join(names, ", ") + " " + tt)
		if n := fieldNote[l.obj]; n != "" {
			out.WriteString(" " + n)
		}
		out.WriteString("\n")
		apart = d != ""
	}
	out.WriteString("}\n\n")
	if needAnswer {
		doc := pl.answerDoc
		if doc == "" {
			doc = "answer keeps what " + fnName + " returns, for a step that ends it."
		}
		var ps, fs, vs []string
		for i, n := range resultNames {
			ps = append(ps, n+" "+typeOf(sig.Results().At(i).Type()))
			fs = append(fs, R+"."+n)
			vs = append(vs, n)
		}
		out.WriteString(docOf(doc) + "func (" + R + " *" + pl.typ + ") answer(" + strings.Join(ps, ", ") + ") bool {\n" +
			strings.Join(fs, ", ") + " = " + strings.Join(vs, ", ") + "\nreturn true\n}\n\n")
	}
	if loopMode {
		doc := pl.endDoc
		if doc != "" {
			out.WriteString(docOf(doc))
		}
		out.WriteString("type " + pl.endType + " int\n\nconst (\n" + pl.on + " " + pl.endType + " = iota\n" + pl.next + "\n" + pl.stop + "\n)\n\n")
		// the pass itself
		body := strings.TrimLeft(apply(off(block.Lbrace)+1, off(block.Rbrace), all), "\n")
		tail := ""
		if lastStmt == nil || !terminates(lastStmt) || segAt(lastStmt.Pos()) >= 0 && !endsPass(segAt(lastStmt.Pos())) {
			tail = "return " + pl.next + "\n"
		}
		if pl.tryDoc != "" {
			out.WriteString(docOf(pl.tryDoc))
		}
		out.WriteString("func (" + R + " *" + pl.typ + ") " + pl.tryName + "() " + pl.endType + " {\n" +
			aliases(usedOutsideSteps, -1) + body + tail + "}\n\n")
	}
	for si, st := range pl.steps {
		if st.doc != "" {
			out.WriteString(docOf(st.doc))
		}
		res := ""
		tail := ""
		last := stepLast[si]
		if ends[si] {
			res = " bool"
			tail = "return false\n"
			if loopMode {
				res = " " + pl.endType
				tail = "return " + pl.on + "\n"
			}
			if terminates(last) {
				tail = ""
			}
		}
		out.WriteString("func (" + R + " *" + pl.typ + ") " + st.name + "()" + res + " {\n" +
			aliases(usedIn(si), si) + stepText(si) + tail + "}\n\n")
	}

	// the function, or the loop, around them
	var result []byte
	if loopMode {
		var ctor []string
		for _, ou := range outers {
			ctor = append(ctor, ou.obj.Name()+": "+ou.obj.Name())
		}
		nb := "{\n" + R + " := &" + pl.typ + "{" + strings.Join(ctor, ", ") + "}\n"
		var back []string
		for _, ou := range outers {
			if ou.loopVar && !ou.readOnly {
				back = append(back, ou.obj.Name()+" = "+R+"."+ou.obj.Name()+"\n")
			}
		}
		if len(back) > 0 {
			nb += "end := " + R + "." + pl.tryName + "()\n" + strings.Join(back, "") + "if end == " + pl.stop + " {\nbreak\n}\n}"
		} else {
			nb += "if " + R + "." + pl.tryName + "() == " + pl.stop + " {\nbreak\n}\n}"
		}
		result = append(result, src[:off(block.Lbrace)]...)
		result = append(result, nb...)
		result = append(result, src[off(block.Rbrace)+1:off(decl.End())]...)
		result = append(result, "\n\n"...)
		result = append(result, out.String()...)
		result = append(result, src[off(decl.End()):]...)
	} else {
		var ctor []string
		for _, ou := range outers {
			ctor = append(ctor, ou.obj.Name()+": "+ou.obj.Name())
		}
		body := apply(off(block.Lbrace)+1, off(block.Rbrace), all)
		nb := "{\n" + R + " := &" + pl.typ + "{" + strings.Join(ctor, ", ") + "}\n" + strings.TrimLeft(body, "\n") + "}"
		result = append(result, src[:off(block.Lbrace)]...)
		result = append(result, nb...)
		result = append(result, "\n\n"...)
		result = append(result, out.String()...)
		result = append(result, src[off(decl.End()):]...)
	}
	result = withNeededImports(tf.Name(), result)
	if err := os.WriteFile(tf.Name(), result, 0o644); err != nil {
		fail("%v", err)
	}
	nCarried := 0
	for _, l := range order {
		if l.carry {
			nCarried++
		}
	}
	fmt.Printf("%s: %d steps, %d fields (%d from outside, %d carried locals)\n", pl.fn, len(pl.steps), len(outers)+nCarried, len(outers), nCarried)
}

// docOf is a plan's doc as a comment, wrapped at 74 columns.
func docOf(text string) string {
	var b strings.Builder
	n := 0
	for _, w := range strings.Fields(text) {
		if n > 0 && n+1+len(w) > 74 {
			b.WriteString("\n")
			n = 0
		}
		if n == 0 {
			b.WriteString("//")
			n = 2
		}
		b.WriteString(" " + w)
		n += 1 + len(w)
	}
	return b.String() + "\n"
}

// isZero is whether e is the zero value written out: false, nil, 0 or
// "".
func isZero(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name == "false" || e.Name == "nil"
	case *ast.BasicLit:
		return e.Value == "0" || e.Value == `""` || e.Value == "``"
	}
	return false
}

// needImports are the packages a field's type names that the file did
// not import, by path
var needImports = map[string]string{}

// withNeededImports adds needImports to a file and formats it.
func withNeededImports(name string, src []byte) []byte {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		os.WriteFile(name+".broken", src, 0o644)
		fail("%s: %v (written to %s.broken)", name, err, name)
	}
	for p, n := range needImports {
		if path.Base(p) == n {
			astutil.AddImport(fset, f, p)
		} else {
			astutil.AddNamedImport(fset, f, n, p)
		}
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, f); err != nil {
		fail("%v", err)
	}
	return b.Bytes()
}

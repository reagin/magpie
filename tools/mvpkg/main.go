// mvpkg splits a Go package: it moves a set of its files into a new
// subpackage, exports what the rest of the package (its tests too) uses,
// rewrites every use to the qualified name, moves the tests that test the
// moved code alone, and stops, changing nothing, when the moved code uses
// what stays behind. docs/architecture.md says how a split is made with it.
//
//	mvpkg -dir internal/gateway -to fastjson -files a.go,b.go [-why]           report
//	mvpkg -dir internal/gateway -to fastjson -files a.go,b.go -rename x=Y -apply
//	mvpkg -dir internal/gateway -relocate f,T.m,v -into a.go                  gather declarations
//	mvpkg -dir internal/gateway -to fastjson comments old=New …                rename in comments
//	mvpkg -dir internal/gateway rename old=new …                               rename by type
//	mvpkg -dir internal/gateway detach T.m=fn …                                method to function
//	mvpkg -dir internal/gateway splitlit T inner f1,f2,…                       nest a literal's fields
//	mvpkg fix a.go b.go                                                        fix imports
//	mvpkg -dir . docs                                                          check the docs' folders
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/imports"
)

type edit struct {
	off, n int
	text   string
}

func main() {
	dir := flag.String("dir", "", "the package's directory")
	to := flag.String("to", "", "the new subpackage's name, a directory under dir")
	filesFlag := flag.String("files", "", "comma-separated files to move")
	renameFlag := flag.String("rename", "", "comma-separated old=New names for exported declarations")
	apply := flag.Bool("apply", false, "write the move; without it, report only")
	keepTests := flag.Bool("keeptests", false, "move no test file")
	why := flag.Bool("why", false, "say which staying files use each export")
	relocateFlag := flag.String("relocate", "", "comma-separated declarations to move within the package")
	into := flag.String("into", "", "the file -relocate moves them into")
	flag.Parse()
	if flag.Arg(0) == "comments" {
		mapping := map[string]string{}
		for _, r := range flag.Args()[1:] {
			if a, b, ok := strings.Cut(r, "="); ok {
				mapping[a] = b
			}
		}
		fmt.Printf("comments rewritten in %d files\n", rewriteComments(*dir, *to, mapping))
		return
	}
	if flag.Arg(0) == "fix" {
		fixImports(flag.Args()[1:])
		return
	}
	if flag.Arg(0) == "docs" {
		checkDocs(*dir)
		return
	}
	if flag.Arg(0) == "rename" {
		renameInPackage(*dir, flag.Args()[1:])
		return
	}
	if flag.Arg(0) == "splitlit" {
		// splitlit Type inner field,field,…
		splitLiterals(*dir, flag.Arg(1), flag.Arg(2), flag.Arg(3))
		return
	}
	if flag.Arg(0) == "detach" {
		detach(*dir, strings.Join(flag.Args()[1:], ","))
		return
	}
	if *relocateFlag != "" {
		relocate(*dir, *relocateFlag, *into)
		return
	}
	abs, _ := filepath.Abs(*dir)
	moving := map[string]bool{}
	for _, f := range strings.Split(*filesFlag, ",") {
		if f = strings.TrimSpace(f); f != "" {
			moving[filepath.Join(abs, f)] = true
		}
	}
	renames := map[string]string{}
	for _, r := range strings.Split(*renameFlag, ",") {
		if a, b, ok := strings.Cut(strings.TrimSpace(r), "="); ok {
			renames[a] = b
		}
	}

	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedDeps | packages.NeedModule, Dir: abs, Tests: true}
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
		for _, e := range pkg.Errors {
			fmt.Fprintln(os.Stderr, e)
		}
		fail("the package doesn't type-check")
	}
	fset, info := pkg.Fset, pkg.TypesInfo
	newPath := pkg.PkgPath + "/" + *to
	fileOf := func(pos token.Pos) string { return fset.Position(pos).Filename }
	isTest := func(f string) bool { return strings.HasSuffix(f, "_test.go") }
	scope := pkg.Types.Scope()

	origin := func(o types.Object) types.Object {
		switch o := o.(type) {
		case *types.Func:
			return o.Origin()
		case *types.Var:
			return o.Origin()
		}
		return o
	}
	// what the package declares: package-level objects, and the fields and
	// methods of its types
	ours := func(o types.Object) bool {
		return o != nil && o.Pkg() == pkg.Types && o.Pos().IsValid() && (o.Parent() == scope || isMember(o))
	}

	// tests that move: those whose uses of the package's declarations are
	// of moved files' or of other moving tests', to a fixpoint
	testUses := map[string]map[types.Object]bool{}
	for id, o := range info.Uses {
		o = origin(o)
		if !ours(o) {
			continue
		}
		f := fileOf(id.Pos())
		if isTest(f) {
			if testUses[f] == nil {
				testUses[f] = map[types.Object]bool{}
			}
			testUses[f][o] = true
		}
	}
	movingTests := map[string]bool{}
	if !*keepTests {
		for f := range testUses {
			movingTests[f] = true
		}
		for changed := true; changed; {
			changed = false
			for f := range movingTests {
				touchesMoved := false
				for o := range testUses[f] {
					home := fileOf(o.Pos())
					switch {
					case moving[home]:
						touchesMoved = true
					case home == f, movingTests[home]:
					default:
						delete(movingTests, f)
						changed = true
					}
					if !movingTests[f] {
						break
					}
				}
				if movingTests[f] && !touchesMoved {
					delete(movingTests, f)
					changed = true
				}
				// a test whose own declarations a staying file uses stays:
				// another package's test files are out of its sight
				if movingTests[f] {
					for user, uses := range testUses {
						if movingTests[user] || user == f {
							continue
						}
						for o := range uses {
							if fileOf(o.Pos()) == f {
								delete(movingTests, f)
								changed = true
								break
							}
						}
						if !movingTests[f] {
							break
						}
					}
				}
			}
		}
	}
	moves := func(f string) bool { return moving[f] || movingTests[f] }
	if *why {
		// what keeps each test that touches moved code where it is
		for f, uses := range testUses {
			if movingTests[f] {
				continue
			}
			var touches bool
			var keeps []string
			for o := range uses {
				home := fileOf(o.Pos())
				switch {
				case moving[home]:
					touches = true
				case home == f, movingTests[home]:
				default:
					keeps = append(keeps, o.Name()+"("+filepath.Base(home)+")")
				}
			}
			if touches {
				sort.Strings(keeps)
				if len(keeps) > 8 {
					keeps = append(keeps[:8], "…")
				}
				fmt.Printf("  stays %s: %s\n", filepath.Base(f), strings.Join(keeps, " "))
			}
		}
	}

	// what the moved code uses of what stays: the move can't be made
	outward := map[string]int{}
	for id, o := range info.Uses {
		o = origin(o)
		if !ours(o) || !moves(fileOf(id.Pos())) || moves(fileOf(o.Pos())) {
			continue
		}
		outward[fmt.Sprintf("%s (%s)", o.Name(), filepath.Base(fileOf(o.Pos())))]++
	}
	// methods declared where they stay on types that move, or the reverse
	for _, f := range pkg.Syntax {
		name := fileOf(f.Pos())
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil {
				continue
			}
			obj := info.Defs[fd.Name]
			recv := obj.(*types.Func).Type().(*types.Signature).Recv().Type()
			if p, ok := recv.(*types.Pointer); ok {
				recv = p.Elem()
			}
			named, ok := recv.(*types.Named)
			if !ok {
				continue
			}
			if moves(fileOf(named.Obj().Pos())) != moves(name) {
				outward[fmt.Sprintf("method %s.%s declared in %s", named.Obj().Name(), fd.Name.Name, filepath.Base(name))]++
			}
		}
	}

	// what must be exported: moved declarations used from what stays
	export := map[types.Object]string{}
	users := map[types.Object]map[string]int{}
	for id, o := range info.Uses {
		o = origin(o)
		if !ours(o) || moves(fileOf(id.Pos())) || !moves(fileOf(o.Pos())) || o.Exported() {
			continue
		}
		if users[o] == nil {
			users[o] = map[string]int{}
		}
		users[o][filepath.Base(fileOf(id.Pos()))]++
		if _, ok := export[o]; !ok {
			export[o] = exportName(o.Name(), renames)
		}
	}
	for o := range export {
		if n, ok := renames[o.Name()]; ok {
			export[o] = n
		}
	}
	for _, o := range scope.Names() {
		if n, ok := renames[o]; ok {
			obj := scope.Lookup(o)
			if moves(fileOf(obj.Pos())) {
				export[obj] = n
			}
		}
	}
	// a clash among the new package's names
	newNames := map[string]string{}
	for _, name := range scope.Names() {
		o := scope.Lookup(name)
		if !moves(fileOf(o.Pos())) {
			continue
		}
		n := name
		if e, ok := export[o]; ok {
			n = e
		}
		if was, dup := newNames[n]; dup {
			outward[fmt.Sprintf("name clash: %s and %s both become %s", was, name, n)]++
		}
		newNames[n] = name
	}

	// a clash among a moved type's fields and methods once exported
	for _, name := range scope.Names() {
		tn, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || !moves(fileOf(tn.Pos())) {
			continue
		}
		named, ok := tn.Type().(*types.Named)
		if !ok {
			continue
		}
		seen := map[string]string{}
		final := func(o types.Object) string {
			if n, ok := export[o]; ok {
				return n
			}
			return o.Name()
		}
		if st, ok := named.Underlying().(*types.Struct); ok {
			for i := range st.NumFields() {
				f := st.Field(i)
				seen[final(f)] = "field " + f.Name()
			}
		}
		for i := range named.NumMethods() {
			m := named.Method(i)
			if was, dup := seen[final(m)]; dup {
				outward[fmt.Sprintf("name clash in %s: %s and method %s both become %s", name, was, m.Name(), final(m))]++
			}
			seen[final(m)] = "method " + m.Name()
		}
	}

	var movedFiles, movedTests []string
	for f := range moving {
		movedFiles = append(movedFiles, filepath.Base(f))
	}
	for f := range movingTests {
		movedTests = append(movedTests, filepath.Base(f))
	}
	sort.Strings(movedFiles)
	sort.Strings(movedTests)
	fmt.Printf("move to %s: %d files, %d tests\n", newPath, len(movedFiles), len(movedTests))
	fmt.Printf("tests: %s\n", strings.Join(movedTests, " "))
	var ex []string
	for o, n := range export {
		ex = append(ex, o.Name()+"→"+n)
	}
	sort.Strings(ex)
	fmt.Printf("exports (%d): %s\n", len(ex), strings.Join(ex, " "))
	if *why {
		var lines []string
		for o, fs := range users {
			var names []string
			tests := 0
			for f := range fs {
				names = append(names, f)
				if isTest(f) {
					tests++
				}
			}
			sort.Strings(names)
			if len(names) > 6 {
				names = append(names[:6], "…")
			}
			kind := "decl"
			if isMember(o) {
				kind = "member"
			}
			lines = append(lines, fmt.Sprintf("  %-22s %-6s %d files (%d tests): %s", o.Name(), kind, len(fs), tests, strings.Join(names, " ")))
		}
		sort.Strings(lines)
		fmt.Println(strings.Join(lines, "\n"))
	}
	if len(outward) > 0 {
		var out []string
		for k, n := range outward {
			out = append(out, fmt.Sprintf("%s×%d", k, n))
		}
		sort.Strings(out)
		fmt.Printf("BLOCKED, uses what stays (%d):\n  %s\n", len(out), strings.Join(out, "\n  "))
		os.Exit(2)
	}
	if !*apply {
		return
	}

	// the edits: renamed idents everywhere, qualified uses where it stays
	edits := map[string][]edit{}
	add := func(id *ast.Ident, text string) {
		p := fset.Position(id.Pos())
		edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, len(id.Name), text})
	}
	short := *to
	for id, o := range info.Defs {
		if o == nil {
			continue
		}
		if n, ok := export[origin(o)]; ok {
			add(id, n)
		}
	}
	embeddedName := func(o types.Object) (string, bool) {
		v, ok := o.(*types.Var)
		if !ok || !v.IsField() || !v.Embedded() || moves(fileOf(v.Pos())) {
			return "", false
		}
		t := v.Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		nt, ok := t.(*types.Named)
		if !ok {
			return "", false
		}
		n, ok := export[nt.Obj()]
		return n, ok
	}
	for id, o := range info.Uses {
		o = origin(o)
		if n, ok := embeddedName(o); ok && id.Name != n {
			if _, isType := info.Uses[id].(*types.TypeName); !isType {
				add(id, n)
			}
			continue
		}
		if !ours(o) || !moves(fileOf(o.Pos())) {
			continue
		}
		name := o.Name()
		if n, ok := export[o]; ok {
			name = n
		}
		here := fileOf(id.Pos())
		if !moves(here) && o.Parent() == scope {
			add(id, short+"."+name)
		} else if name != o.Name() {
			add(id, name)
		}
	}
	// a field exported now is kept out of JSON, as it was unexported, in a
	// struct JSON reads (one with json tags of its own); another struct
	// isn't given tags it never needed
	for _, f := range pkg.Syntax {
		if !moves(fileOf(f.Pos())) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			st, ok := n.(*ast.StructType)
			if !ok {
				return true
			}
			jsonShaped := false
			for _, fld := range st.Fields.List {
				if fld.Tag != nil && strings.Contains(fld.Tag.Value, "json:") {
					jsonShaped = true
				}
			}
			if !jsonShaped {
				return true
			}
			for _, fld := range st.Fields.List {
				exported := false
				for _, id := range fld.Names {
					if _, ok := export[info.Defs[id]]; ok {
						exported = true
					}
				}
				if !exported {
					continue
				}
				if fld.Tag == nil {
					p := fset.Position(fld.Type.End())
					edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, 0, " `json:\"-\"`"})
				} else if !strings.Contains(fld.Tag.Value, "json:") {
					p := fset.Position(fld.Tag.End() - 1)
					edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, 0, ` json:"-"`})
				}
			}
			return true
		})
	}
	// a moved file's uses of the package it moves into lose their
	// qualifier: it can't import itself
	for _, f := range pkg.Syntax {
		if !moves(fileOf(f.Pos())) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if pn, ok := info.Uses[id].(*types.PkgName); ok && pn.Imported().Path() == newPath {
				p := fset.Position(id.Pos())
				edits[p.Filename] = append(edits[p.Filename], edit{p.Offset, fset.Position(sel.Sel.Pos()).Offset - p.Offset, ""})
			}
			return true
		})
	}
	// the package clause of what moves
	for _, f := range pkg.Syntax {
		name := fileOf(f.Pos())
		if moves(name) {
			p := fset.Position(f.Name.Pos())
			edits[name] = append(edits[name], edit{p.Offset, len(f.Name.Name), short})
		}
	}
	newDir := filepath.Join(abs, short)
	os.MkdirAll(newDir, 0o755)
	// every file moves before any is written: a move that fails leaves
	// the package as it was
	for name := range edits {
		if !moves(name) {
			continue
		}
		from, to := filepath.Base(name), filepath.Join(short, filepath.Base(name))
		if _, err := exec.Command("git", "-C", abs, "ls-files", "--error-unmatch", from).CombinedOutput(); err == nil {
			if out, err := exec.Command("git", "-C", abs, "mv", from, to).CombinedOutput(); err != nil {
				fail("git mv %s: %v %s", name, err, out)
			}
		} else if err := os.Rename(name, filepath.Join(abs, to)); err != nil {
			fail("%v", err)
		}
	}
	for name, es := range edits {
		src, err := os.ReadFile(name)
		dest := name
		if moves(name) {
			dest = filepath.Join(newDir, filepath.Base(name))
			src, err = os.ReadFile(dest)
		}
		if err != nil {
			fail("%v", err)
		}
		src = applyEdits(src, es)
		if !moves(name) {
			src = withImport(name, src, newPath)
		}
		out, err := imports.Process(dest, src, &imports.Options{Comments: true, TabIndent: true, TabWidth: 8, FormatOnly: false})
		if err != nil {
			fail("%s: %v", dest, err)
		}
		if err := os.WriteFile(dest, out, 0o644); err != nil {
			fail("%v", err)
		}
	}
	// moved files with no edit are moved as they are, but their clause
	for name := range moving {
		if _, ok := edits[name]; !ok {
			fail("%s had no package clause edit", name)
		}
	}
	var pairs []string
	for o, n := range export {
		if o.Parent() == scope {
			pairs = append(pairs, o.Name()+"="+n)
		}
	}
	sort.Strings(pairs)
	fmt.Println("applied; package-level renames (for the comments step and docs):")
	fmt.Println(strings.Join(pairs, " "))
}

// isMember is whether o is a field or a method.
func isMember(o types.Object) bool {
	switch o := o.(type) {
	case *types.Var:
		return o.IsField()
	case *types.Func:
		return o.Type().(*types.Signature).Recv() != nil
	}
	return false
}

// exportName is name with its first letter upper case.
func exportName(name string, renames map[string]string) string {
	if n, ok := renames[name]; ok {
		return n
	}
	r, size := utf8.DecodeRuneInString(name)
	if r == '_' {
		return "X" + name
	}
	return string(unicode.ToUpper(r)) + name[size:]
}

// withImport is src with path imported.
func withImport(name string, src []byte, path string) []byte {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		fail("%s: %v", name, err)
	}
	astutil.AddImport(fset, f, path)
	var b bytes.Buffer
	if err := format.Node(&b, fset, f); err != nil {
		fail("%s: %v", name, err)
	}
	return b.Bytes()
}

func fail(f string, a ...any) {
	fmt.Fprintf(os.Stderr, f+"\n", a...)
	os.Exit(1)
}

// applyEdits is src with es made, last first; an ident edited twice is
// edited once.
func applyEdits(src []byte, es []edit) []byte {
	sort.Slice(es, func(i, j int) bool { return es[i].off > es[j].off })
	last := -1
	for _, e := range es {
		if e.off == last {
			continue
		}
		last = e.off
		src = append(src[:e.off], append([]byte(e.text), src[e.off+e.n:]...)...)
	}
	return src
}

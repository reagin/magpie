package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"strings"
)

// splitLiterals nests, in every composite literal of the type named, the
// elements keyed by fields: Request{Model: m, told: true} becomes
// Request{inner: inner{Model: m}, told: true}, the step before those
// fields move to the embedded type inner. It runs while the type still
// has them, so the package type-checks.
func splitLiterals(dir, typeName, inner, fieldsFlag string) {
	pkg := load(dir)
	fset, info := pkg.Fset, pkg.TypesInfo
	tn, _ := pkg.Types.Scope().Lookup(typeName).(*types.TypeName)
	if tn == nil {
		fail("no type %s", typeName)
	}
	moving := map[string]bool{}
	for _, f := range strings.Split(fieldsFlag, ",") {
		if f = strings.TrimSpace(f); f != "" {
			moving[f] = true
		}
	}
	edits := map[string][]edit{}
	n := 0
	for _, f := range pkg.Syntax {
		name := fset.Position(f.Pos()).Filename
		body, _ := os.ReadFile(name)
		text := func(a, b token.Pos) string { return string(body[fset.Position(a).Offset:fset.Position(b).Offset]) }
		ast.Inspect(f, func(node ast.Node) bool {
			lit, ok := node.(*ast.CompositeLit)
			if !ok {
				return true
			}
			t := info.TypeOf(lit)
			if p, ok := t.(*types.Pointer); ok {
				t = p.Elem()
			}
			if nt, ok := t.(*types.Named); !ok || nt.Obj() != tn {
				return true
			}
			var in, out []string
			multiline := fset.Position(lit.Lbrace).Line != fset.Position(lit.Rbrace).Line
			for _, e := range lit.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					fail("%s: an unkeyed %s literal", fset.Position(lit.Pos()), typeName)
				}
				key := kv.Key.(*ast.Ident).Name
				// the element's own text, with the comments before it
				if moving[key] {
					in = append(in, text(kv.Pos(), kv.End()))
				} else {
					out = append(out, text(kv.Pos(), kv.End()))
				}
			}
			if len(in) == 0 {
				return true
			}
			sep := ", "
			if multiline {
				sep = ",\n"
			}
			nested := inner + ": " + inner + "{" + strings.Join(in, sep)
			if multiline {
				nested = inner + ": " + inner + "{\n" + strings.Join(in, sep) + ",\n}"
			} else {
				nested += "}"
			}
			elems := append([]string{nested}, out...)
			repl := strings.Join(elems, sep)
			if multiline {
				repl = "\n" + repl + ",\n"
			}
			p := fset.Position(lit.Lbrace + 1)
			edits[name] = append(edits[name], edit{p.Offset, fset.Position(lit.Rbrace).Offset - p.Offset, repl})
			n++
			return true
		})
	}
	writeEdits(fset, edits)
	fmt.Printf("split %d %s literals\n", n, typeName)
}

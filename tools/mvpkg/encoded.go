package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"reflect"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

// encoders are the packages whose functions and methods read or write a
// value's fields by reflection.
var encoders = []string{
	"encoding/json", "encoding/gob", "encoding/xml", "gopkg.in/yaml.v3",
	"github.com/pelletier/go-toml/v2", "/gateway/fastjson",
}

func isEncoder(path string) bool {
	for _, e := range encoders {
		if path == e || strings.HasPrefix(e, "/") && strings.HasSuffix(path, e) {
			return true
		}
	}
	return false
}

// encodedFields lists, in the packages whose import paths have one of
// prefixes, the exported fields with no json tag of struct types an
// encoder may reach: a value passed to an encoder, or converted to an
// interface anywhere (an encoder may be handed it later), and every
// struct reached from one through its encodable fields. "direct" marks a
// type an encoder call names.
func encodedFields(dir string, prefixes []string) {
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedDeps | packages.NeedModule, Dir: dir}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		fail("%v", err)
	}
	direct := map[*types.Named]bool{}
	reached := map[*types.Named]bool{}
	var walk func(t types.Type, isDirect bool, seen map[types.Type]bool)
	walk = func(t types.Type, isDirect bool, seen map[types.Type]bool) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		switch u := t.(type) {
		case *types.Pointer:
			walk(u.Elem(), isDirect, seen)
		case *types.Slice:
			walk(u.Elem(), isDirect, seen)
		case *types.Array:
			walk(u.Elem(), isDirect, seen)
		case *types.Map:
			walk(u.Key(), isDirect, seen)
			walk(u.Elem(), isDirect, seen)
		case *types.Alias:
			walk(types.Unalias(u), isDirect, seen)
		case *types.Named:
			if _, ok := u.Underlying().(*types.Struct); ok {
				reached[u] = true
				if isDirect {
					direct[u] = true
				}
			}
			walk(u.Underlying(), isDirect, seen)
		case *types.Struct:
			for i := 0; i < u.NumFields(); i++ {
				f := u.Field(i)
				if f.Exported() || f.Embedded() {
					if reflect.StructTag(u.Tag(i)).Get("json") == "-" {
						continue
					}
					walk(f.Type(), isDirect, seen)
				}
			}
		}
	}
	root := func(t types.Type, isDirect bool) {
		if t == nil || types.IsInterface(t) {
			return
		}
		walk(t, isDirect, map[types.Type]bool{})
	}
	for _, p := range pkgs {
		info := p.TypesInfo
		for _, f := range p.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					var fn *types.Func
					switch fun := ast.Unparen(n.Fun).(type) {
					case *ast.SelectorExpr:
						fn, _ = info.Uses[fun.Sel].(*types.Func)
					case *ast.Ident:
						fn, _ = info.Uses[fun].(*types.Func)
					}
					enc := fn != nil && fn.Pkg() != nil && isEncoder(fn.Pkg().Path())
					sig, _ := info.TypeOf(n.Fun).(*types.Signature)
					for i, a := range n.Args {
						at := info.TypeOf(a)
						if enc {
							root(at, true)
							continue
						}
						if sig == nil {
							continue
						}
						var pt types.Type
						if sig.Variadic() && i >= sig.Params().Len()-1 {
							if s, ok := sig.Params().At(sig.Params().Len() - 1).Type().(*types.Slice); ok {
								pt = s.Elem()
							}
						} else if i < sig.Params().Len() {
							pt = sig.Params().At(i).Type()
						}
						if pt != nil && types.IsInterface(pt) {
							root(at, false)
						}
					}
				case *ast.CompositeLit:
					// values put into interface-typed slots: map[string]any{...}
					t := info.TypeOf(n)
					if t == nil {
						return true
					}
					var elem types.Type
					switch u := t.Underlying().(type) {
					case *types.Map:
						elem = u.Elem()
					case *types.Slice:
						elem = u.Elem()
					}
					if elem != nil && types.IsInterface(elem) {
						for _, e := range n.Elts {
							if kv, ok := e.(*ast.KeyValueExpr); ok {
								e = kv.Value
							}
							root(info.TypeOf(e), false)
						}
					}
				case *ast.AssignStmt:
					for i, l := range n.Lhs {
						if i < len(n.Rhs) && len(n.Lhs) == len(n.Rhs) {
							if lt := info.TypeOf(l); lt != nil && types.IsInterface(lt) {
								root(info.TypeOf(n.Rhs[i]), false)
							}
						}
					}
				}
				return true
			})
		}
	}
	var lines []string
	for t := range reached {
		obj := t.Obj()
		if obj.Pkg() == nil {
			continue
		}
		ok := false
		for _, pre := range prefixes {
			if strings.HasPrefix(obj.Pkg().Path(), pre) {
				ok = true
			}
		}
		if !ok {
			continue
		}
		s := t.Underlying().(*types.Struct)
		for i := 0; i < s.NumFields(); i++ {
			f := s.Field(i)
			if !f.Exported() || f.Embedded() {
				continue
			}
			tag := reflect.StructTag(s.Tag(i))
			if _, has := tag.Lookup("json"); has {
				continue
			}
			kind := "via-any"
			if direct[t] {
				kind = "direct"
			}
			lines = append(lines, fmt.Sprintf("%s.%s.%s %s", obj.Pkg().Path(), obj.Name(), f.Name(), kind))
		}
	}
	sort.Strings(lines)
	for _, l := range lines {
		fmt.Println(l)
	}
}

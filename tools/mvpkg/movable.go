package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// movableDecls reports the declarations of files that use nothing else of
// dir but each other: a type with its methods and fields is one unit, and
// a unit moves only when every unit it uses moves. What it prints is the
// -relocate list that gathers them into one file for a move.
func movableDecls(dir string, files []string) {
	pkg := load(dir)
	fset, info, scope := pkg.Fset, pkg.TypesInfo, pkg.Types.Scope()
	abs, _ := filepath.Abs(dir)
	in := map[string]bool{}
	for _, f := range files {
		in[filepath.Join(abs, f)] = true
	}
	fileOf := func(pos token.Pos) string { return fset.Position(pos).Filename }
	// unit names a declaration's unit: a method or field is its type's
	unitOf := func(o types.Object) string {
		switch o := o.(type) {
		case *types.Func:
			if sig, ok := o.Type().(*types.Signature); ok && sig.Recv() != nil {
				t := sig.Recv().Type()
				if p, ok := t.(*types.Pointer); ok {
					t = p.Elem()
				}
				if n, ok := t.(*types.Named); ok {
					return n.Obj().Name()
				}
			}
		case *types.Var:
			if o.IsField() {
				return "" // resolved through its struct below
			}
		}
		return o.Name()
	}
	fieldUnit := map[*types.Var]string{}
	for _, n := range scope.Names() {
		if tn, ok := scope.Lookup(n).(*types.TypeName); ok {
			if st, ok := tn.Type().Underlying().(*types.Struct); ok {
				for i := range st.NumFields() {
					fieldUnit[st.Field(i)] = n
				}
			}
		}
	}
	type unit struct {
		names []string // the -relocate names
		files []string // the file of each name
		every []string // every -relocate name, in files or not
		where []string // the file of each of every
		uses  map[string]bool
		inAll bool // every declaration of it is in files
		some  bool // some declaration of it is in files
	}
	units := map[string]*unit{}
	get := func(n string) *unit {
		if units[n] == nil {
			units[n] = &unit{uses: map[string]bool{}, inAll: true}
		}
		return units[n]
	}
	for _, f := range pkg.Syntax {
		name := fileOf(f.Pos())
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			var u *unit
			var reloc []string
			switch d := d.(type) {
			case *ast.FuncDecl:
				o := info.Defs[d.Name]
				if o == nil || d.Name.Name == "init" || d.Name.Name == "_" {
					continue
				}
				u = get(unitOf(o))
				if d.Recv != nil {
					reloc = append(reloc, unitOf(o)+"."+d.Name.Name)
				} else {
					reloc = append(reloc, d.Name.Name)
				}
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				// a group is one unit, named by its first name
				var first string
				for _, sp := range d.Specs {
					switch sp := sp.(type) {
					case *ast.TypeSpec:
						if first == "" {
							first = sp.Name.Name
						}
					case *ast.ValueSpec:
						for _, n := range sp.Names {
							if first == "" && n.Name != "_" {
								first = n.Name
							}
						}
					}
				}
				if first == "" {
					continue
				}
				u = get(first)
				reloc = append(reloc, first)
				for _, sp := range d.Specs {
					switch sp := sp.(type) {
					case *ast.TypeSpec:
						if sp.Name.Name != first {
							units[sp.Name.Name] = u
						}
					case *ast.ValueSpec:
						for _, n := range sp.Names {
							if n.Name != first && n.Name != "_" {
								units[n.Name] = u
							}
						}
					}
				}
			}
			u.every = append(u.every, reloc...)
			for range reloc {
				u.where = append(u.where, filepath.Base(name))
			}
			if in[name] {
				u.some = true
				u.names = append(u.names, reloc...)
				for range reloc {
					u.files = append(u.files, filepath.Base(name))
				}
			} else {
				u.inAll = false
			}
			ast.Inspect(d, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				o := info.Uses[id]
				if o == nil || o.Pkg() != pkg.Types || !o.Pos().IsValid() {
					return true
				}
				o = originOf(o)
				if v, ok := o.(*types.Var); ok && v.IsField() {
					if t := fieldUnit[v]; t != "" {
						u.uses[t] = true
					}
					return true
				}
				if o.Parent() == scope || isMember(o) {
					u.uses[unitOf(o)] = true
				}
				return true
			})
		}
	}
	// firstName is the name a unit is listed under
	names := map[*unit]string{}
	for n, u := range units {
		if names[u] == "" || n < names[u] {
			names[u] = n
		}
	}
	firstName := func(u *unit) string { return names[u] }
	if seeds := os.Getenv("MVPKG_CLOSURE"); seeds != "" {
		// what the seeds use, and what that uses, all through: what has to
		// go with them to another package. A name in MVPKG_STOP is left
		// out and not followed (it stays behind and is reached back).
		stop := map[*unit]bool{}
		for _, n := range strings.Split(os.Getenv("MVPKG_STOP"), ",") {
			if u := units[n]; u != nil {
				stop[u] = true
			}
		}
		via := map[*unit]*unit{}
		var queue []*unit
		for _, n := range strings.Split(seeds, ",") {
			if u := units[n]; u != nil && via[u] == nil && !stop[u] {
				via[u] = u
				queue = append(queue, u)
			} else if u == nil {
				fmt.Fprintf(os.Stderr, "no %s\n", n)
			}
		}
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			for n := range u.uses {
				if v := units[n]; v != nil && via[v] == nil && !stop[v] {
					via[v] = u
					queue = append(queue, v)
				}
			}
		}
		byFile := map[string][]string{}
		for u := range via {
			for i, n := range u.every {
				byFile[u.where[i]] = append(byFile[u.where[i]], n)
			}
		}
		var fs []string
		for f := range byFile {
			fs = append(fs, f)
		}
		sort.Strings(fs)
		for _, f := range fs {
			sort.Strings(byFile[f])
			fmt.Printf("%s %s\n", f, strings.Join(byFile[f], ","))
		}
		if os.Getenv("MVPKG_VIA") != "" {
			var us []string
			for u, p := range via {
				if p != u {
					us = append(us, firstName(u)+" <- "+firstName(p))
				}
			}
			sort.Strings(us)
			fmt.Fprintln(os.Stderr, strings.Join(us, "\n"))
		}
		return
	}
	ok := map[*unit]bool{}
	for _, u := range units {
		if u.some && u.inAll {
			ok[u] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for u := range ok {
			for n := range u.uses {
				if v := units[n]; v != nil && v != u && !ok[v] {
					delete(ok, u)
					changed = true
					break
				}
			}
		}
	}
	byFile := map[string][]string{}
	var all []string
	seen := map[*unit]bool{}
	for _, u := range units {
		if ok[u] && !seen[u] {
			seen[u] = true
			all = append(all, u.names...)
			for i, n := range u.names {
				byFile[u.files[i]] = append(byFile[u.files[i]], n)
			}
		}
	}
	if os.Getenv("MVPKG_BYFILE") != "" {
		var fs []string
		for f := range byFile {
			fs = append(fs, f)
		}
		sort.Strings(fs)
		for _, f := range fs {
			sort.Strings(byFile[f])
			fmt.Printf("%s %s\n", f, strings.Join(byFile[f], ","))
		}
		return
	}
	sort.Strings(all)
	var kept []string
	for _, u := range units {
		if u.some && !ok[u] && !seen[u] {
			seen[u] = true
			kept = append(kept, u.names...)
		}
	}
	sort.Strings(kept)
	if os.Getenv("MVPKG_WHY") != "" {
		// what each staying unit uses that neither moves nor is in files
		counts := map[string]int{}
		for n, u := range units {
			if !u.some || ok[u] || n != firstName(u) {
				continue
			}
			for d := range u.uses {
				if v := units[d]; v != nil && !v.some {
					counts[d]++
				}
			}
		}
		var ds []string
		for d := range counts {
			ds = append(ds, d)
		}
		sort.Slice(ds, func(i, j int) bool { return counts[ds[i]] > counts[ds[j]] })
		for _, d := range ds {
			fmt.Printf("  %-32s holds %d\n", d, counts[d])
		}
		return
	}
	fmt.Printf("movable (%d): %s\n", len(all), strings.Join(all, ","))
	fmt.Printf("stays (%d): %s\n", len(kept), strings.Join(kept, " "))
}

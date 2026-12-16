package toolschema

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// antigravitySchema is one schema being cut down to Antigravity's subset:
// its root, the definitions its references name, and the references being
// expanded.
type antigravitySchema struct {
	root      map[string]any
	defs      map[string]any
	expanding map[string]bool
}

// AntigravityPlain is a JSON schema cut down to what Antigravity's function
// declarations take: an OpenAPI-style subset with no references, unions
// or keywords outside it.
func AntigravityPlain(raw json.RawMessage) json.RawMessage {
	as := &antigravitySchema{}
	if json.Unmarshal(raw, &as.root) != nil {
		return raw
	}
	as.defs = map[string]any{}
	for _, k := range []string{"$defs", "definitions"} {
		if d, ok := as.root[k].(map[string]any); ok {
			for n, v := range d {
				as.defs[n] = v
			}
		}
	}
	// expanding is the $ref chain being walked, a self-reference caught
	// before it recurses
	as.expanding = map[string]bool{}
	b, err := json.Marshal(as.walk(as.root, 0, ""))
	if err != nil {
		return raw
	}
	return b
}

// localRef is the schema a local $ref names in root: a JSON pointer
// ("#", "#/properties/func/properties/triggers/items", as dsh's tool
// parameters carry one, #4561) or, when it is none, a $defs or
// definitions name; ok false where it names nothing here
func (as *antigravitySchema) localRef(ref string) (any, bool) {
	if rest, ok := strings.CutPrefix(ref, "#/"); ok {
		cur := any(as.root)
		for _, tok := range strings.Split(rest, "/") {
			tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
			switch m := cur.(type) {
			case map[string]any:
				cur = m[tok]
			case []any:
				n, err := strconv.Atoi(tok)
				if err != nil || n < 0 || n >= len(m) {
					return nil, false
				}
				cur = m[n]
			default:
				return nil, false
			}
			if cur == nil {
				// named nowhere the pointer says: its last
				// segment as a $defs or definitions name, as
				// before pointers were walked
				d, ok := as.defs[ref[strings.LastIndex(ref, "/")+1:]]
				return d, ok
			}
		}
		return cur, true
	}
	if ref == "#" {
		return as.root, true
	}
	d, ok := as.defs[ref[strings.LastIndex(ref, "/")+1:]]
	return d, ok
}

// resolve is a member as its local $ref names it, nil when it is no
// schema
func (as *antigravitySchema) resolve(v any) map[string]any {
	m, _ := v.(map[string]any)
	if ref, ok := m["$ref"].(string); ok {
		if d, ok := as.localRef(ref); ok {
			m, _ = d.(map[string]any)
		} else {
			m = nil
		}
	}
	return m
}

// selfRef is whether a local $ref names the site it sits at or one
// of its containers: in a tree, a reference to an ancestor is a
// self-reference
func (as *antigravitySchema) selfRef(ref, path string) bool {
	if strings.HasPrefix(ref, "#") {
		// whole segments: "#/properties/a" is no container of
		// /properties/ab
		r := ref[1:]
		return r == "" || path == r || strings.HasPrefix(path, r+"/")
	}
	return false
}

// refPath is the path a $ref's target is walked at: its own pointer
// where the ref is a JSON pointer, the site's where it is none (a
// $defs name, whose place the pointer doesn't say)
func (as *antigravitySchema) refPath(ref, path string) string {
	if strings.HasPrefix(ref, "#") {
		return ref[1:]
	}
	return path
}

// schemaTypeOf is the type a schema's own shape says, what a
// self-reference stops at: the target's type alone
func (as *antigravitySchema) schemaTypeOf(m map[string]any) string {
	if t, ok := m["type"].(string); ok {
		return t
	}
	if m["properties"] != nil {
		return "object"
	}
	if m["items"] != nil {
		return "array"
	}
	return "object"
}

// oneSays is the schema every member of a tuple that says anything
// says alike ({} and whatever isn't an object say nothing), or nil when
// they differ or none says anything: one member's schema would tell the
// model every item is that kind, and a [field, op, value] is not three
// fields
func (as *antigravitySchema) oneSays(members []any) any {
	var one map[string]any
	for _, m := range members {
		s, ok := m.(map[string]any)
		if !ok || len(s) == 0 {
			continue
		}
		if one != nil && !reflect.DeepEqual(one, s) {
			return nil
		}
		one = s
	}
	if one == nil {
		return nil
	}
	return one
}

// walk is a schema cut down at depth and path: a boolean as the object it
// stands for, each member of a list, and an object by object.
func (as *antigravitySchema) walk(v any, depth int, path string) any {
	switch x := v.(type) {
	case bool:
		// a boolean schema, which JSON Schema has wherever a schema
		// goes: true is any value, the schema {}; false is none, nil,
		// and whoever holds it leaves it out. Google's Schema is an
		// object only, and turns the whole request away over a
		// boolean ("…items.items (…aiplatform.master.Schema), true",
		// han_tiv on Discord: an MCP tool's array of arrays of
		// anything)
		if x {
			return map[string]any{}
		}
		return nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = as.walk(e, depth, path)
		}
		return out
	case map[string]any:
		return as.object(x, depth, path)
	}
	return v
}

// object is an object schema cut down: its local $ref followed, its allOf
// merged into one, an anyOf or oneOf down to one member, and its keywords
// down to those Antigravity takes.
func (as *antigravitySchema) object(x map[string]any, depth int, path string) any {
	if depth > 32 {
		return map[string]any{"type": "object"}
	}
	if ref, ok := x["$ref"].(string); ok {
		if d, found := as.localRef(ref); found {
			if as.expanding[ref] || as.selfRef(ref, path) {
				// a self-reference stops at the target's
				// type alone
				if m, ok := d.(map[string]any); ok {
					return map[string]any{"type": as.schemaTypeOf(m)}
				}
				return map[string]any{"type": "object"}
			}
			as.expanding[ref] = true
			out := as.walk(d, depth+1, as.refPath(ref, path))
			delete(as.expanding, ref)
			return out
		}
		return map[string]any{"type": "object"}
	}
	// allOf: one schema with all the members' fields, and every
	// field one of them requires
	if all, ok := x["allOf"].([]any); ok {
		merged := map[string]any{}
		for k, v := range x {
			if k != "allOf" {
				merged[k] = v
			}
		}
		required := requiredNames(x["required"])
		for _, e := range all {
			// a member's required is read before it is walked: walked
			// alone, a member that only requires ({"required":["a"]})
			// has no properties to keep its names for
			required = append(required, requiredNames(as.resolve(e)["required"])...)
			if m, ok := as.walk(e, depth+1, path+"/allOf").(map[string]any); ok {
				for k, v := range m {
					if k == "required" {
						continue
					}
					if k == "properties" {
						props, _ := merged["properties"].(map[string]any)
						if props == nil {
							props = map[string]any{}
						}
						for pk, pv := range v.(map[string]any) {
							props[pk] = pv
						}
						merged["properties"] = props
					} else if _, has := merged[k]; !has {
						merged[k] = v
					}
				}
			}
		}
		if len(required) > 0 {
			merged["required"] = distinctNames(required)
		}
		return as.walk(merged, depth+1, path)
	}
	if (x["anyOf"] != nil || x["oneOf"] != nil) && ownShape(x) {
		// a schema with its own type or properties beside an anyOf
		// or oneOf keeps them, and the union is folded into it:
		// Philo's rg tool is an object whose oneOf only says which
		// of its fields go together, and its first branch, standing
		// for the whole, sent it as {"type":"string"}; Claude on
		// Antigravity answered 400 "input_schema.type: Input should
		// be 'object'" (#4046, imuxin)
		return as.walk(foldUnion(x, as.resolve), depth+1, path)
	}
	// anyOf / oneOf with nothing of its own beside it: the first
	// member that isn't null, nullable
	for _, k := range []string{"anyOf", "oneOf"} {
		if alts, ok := x[k].([]any); ok {
			var pick map[string]any
			nullable := false
			for _, a := range alts {
				m, _ := a.(map[string]any)
				if m["type"] == "null" {
					nullable = true
				} else if pick == nil && m != nil {
					pick = m
				}
			}
			out := map[string]any{}
			if pick != nil {
				if m, ok := as.walk(pick, depth+1, path+"/"+k).(map[string]any); ok {
					out = m
				}
			}
			if d, ok := x["description"].(string); ok && out["description"] == nil {
				out["description"] = d
			}
			if nullable {
				out["nullable"] = true
			}
			if out["type"] == nil {
				out["type"] = "string"
			}
			return out
		}
	}
	out := map[string]any{}
	for k, v := range x {
		switch k {
		case "description", "nullable", "required", "pattern", "minimum", "maximum", "minLength", "maxLength",
			"minItems", "maxItems", "minProperties", "maxProperties", "propertyOrdering":
			out[k] = v
		case "exclusiveMinimum", "exclusiveMaximum":
			// a bound it takes only as inclusive (draft 6 on: a number)
			if n, ok := v.(float64); ok {
				if b := "m" + strings.TrimPrefix(k, "exclusiveM"); x[b] == nil {
					out[b] = n
				}
			}
		case "type":
			if ts, ok := v.([]any); ok {
				for _, t := range ts {
					if t == "null" {
						out["nullable"] = true
					} else if out["type"] == nil {
						out["type"] = t
					}
				}
				// Google has one type a node: of a list, the one
				// its items or properties are for
				for _, t := range ts {
					if t == "array" && x["items"] != nil || t == "object" && x["properties"] != nil {
						out["type"] = t
						break
					}
				}
			} else {
				out["type"] = v
			}
		case "properties":
			props := map[string]any{}
			if m, ok := v.(map[string]any); ok {
				for pk, pv := range m {
					if pk == "" {
						// Google turns a request away over a property
						// with no name ("Request contains an invalid
						// argument", fwxkogaia on X)
						continue
					}
					// a property whose schema is false is one the
					// call may not have: it is left out, and so is
					// its name in required
					at := strings.ReplaceAll(strings.ReplaceAll(pk, "~", "~0"), "/", "~1")
					if w := as.walk(pv, depth+1, path+"/properties/"+at); w != nil {
						props[pk] = w
					}
				}
			}
			out[k] = props
		case "items":
			if w := as.walk(v, depth+1, path+"/items"); w != nil {
				out[k] = w
			} else if x["maxItems"] == nil {
				// items false: an array with nothing in it
				out[k] = map[string]any{}
				out["maxItems"] = 0
			}
		case "enum":
			// Google takes string enums only, and none of them
			// blank: Portainer's "" (no operation running) turned
			// the whole turn away ("enum[3]: cannot be empty",
			// #5235). A blank value is left out; an enum with
			// nothing else in it is left out whole.
			if es, ok := v.([]any); ok {
				strs := make([]any, 0, len(es))
				all := true
				for _, e := range es {
					s, ok := e.(string)
					if !ok {
						all = false
						break
					}
					if strings.TrimSpace(s) != "" {
						strs = append(strs, s)
					}
				}
				if all && len(strs) > 0 {
					out[k] = strs
				}
			}
		default:
			// a keyword outside its subset (format, default, title,
			// additionalProperties, const…): Antigravity refuses the
			// request over any it doesn't know (#187)
		}
	}
	if c, ok := x["const"]; ok {
		if s, ok := c.(string); ok && strings.TrimSpace(s) != "" {
			out["enum"] = []any{s}
		}
	}
	if es, ok := out["enum"]; ok && out["type"] == "array" {
		// an enum on an array is its items' values; Google takes enum on a string
		delete(out, "enum")
		if it, ok := out["items"].(map[string]any); ok && it["enum"] == nil && (it["type"] == nil || it["type"] == "string") {
			it["type"] = "string"
			it["enum"] = es
		}
	}
	if out["type"] == nil {
		switch {
		case out["properties"] != nil:
			out["type"] = "object"
		case out["items"] != nil:
			out["type"] = "array"
		}
	}
	if out["type"] == "array" {
		if t, ok := out["items"].([]any); ok {
			// a tuple (draft 07's items as an array) stands as one
			// schema: Gemini takes an items object and nothing
			// else, so members alike are said once, and members
			// that differ as any item ({} below)
			out["items"] = as.oneSays(t)
		}
		if out["items"] == nil {
			// the members prefixItems said are gone from the subset;
			// when they are alike, their schema stands in for them
			if pfx, _ := x["prefixItems"].([]any); len(pfx) > 0 {
				if s := as.oneSays(pfx); s != nil {
					out["items"] = as.walk(s, depth+1, path+"/items")
				}
			}
			if out["items"] == nil {
				// an array says what its members are, or Google turns
				// the whole request away over the missing field (#2826;
				// plugins#375): any item is what JSON Schema means by
				// none, and {} answers 200
				out["items"] = map[string]any{}
			}
		}
	}
	if t, ok := out["type"].(string); ok {
		// JSON Schema reads an array's keywords only on an array
		// and an object's only on an object; Google turns the
		// whole request away over one on another type ("properties
		// [display].items: field predicate failed: $type ==
		// Type.ARRAY", ferock on Discord: items beside a string
		// enum)
		if t != "array" {
			delete(out, "items")
			delete(out, "minItems")
			delete(out, "maxItems")
		}
		if t != "object" {
			delete(out, "properties")
			delete(out, "required")
			delete(out, "minProperties")
			delete(out, "maxProperties")
			delete(out, "propertyOrdering")
		}
	}
	if req, ok := out["required"].([]any); ok {
		// required names only the properties there are
		props, _ := out["properties"].(map[string]any)
		keep := []any{}
		for _, n := range req {
			if s, ok := n.(string); ok && props[s] != nil {
				keep = append(keep, s)
			}
		}
		if len(keep) == 0 {
			delete(out, "required")
		} else {
			out["required"] = keep
		}
	}
	return out
}

// ownShape is whether a schema says what it is beside its anyOf or
// oneOf: a type that isn't only null, properties or items.
func ownShape(x map[string]any) bool {
	if x["properties"] != nil || x["items"] != nil {
		return true
	}
	switch t := x["type"].(type) {
	case string:
		return t != "null"
	case []any:
		for _, e := range t {
			if e != "null" {
				return true
			}
		}
	}
	return false
}

// foldUnion is x, which has a shape of its own (ownShape), with its anyOf
// and oneOf folded in, for a schema subset that has no unions. What x says
// itself stands. A null branch makes it nullable. On an object, a field
// only branches declare joins its properties, as the first branch to
// declare it gives it, and a field every branch that isn't null requires
// is required: the model sees every field it may send, and is held only
// to what any choice holds it to. The rest of a branch — which fields go together, a "not" —
// is a rule the subset can't say, and the client still checks the call
// against its own schema.
func foldUnion(x map[string]any, resolve func(any) map[string]any) map[string]any {
	out := make(map[string]any, len(x))
	for k, v := range x {
		if k != "anyOf" && k != "oneOf" {
			out[k] = v
		}
	}
	object := x["type"] == "object" || x["properties"] != nil
	if ts, ok := x["type"].([]any); ok {
		for _, t := range ts {
			object = object || t == "object"
		}
	}
	props := map[string]any{}
	own, _ := x["properties"].(map[string]any)
	for k, v := range own {
		props[k] = v
	}
	var common []any
	branches := 0
	for _, k := range []string{"anyOf", "oneOf"} {
		alts, _ := x[k].([]any)
		for _, a := range alts {
			m := resolve(a)
			if m == nil {
				continue
			}
			if m["type"] == "null" {
				out["nullable"] = true
				continue
			}
			if !object {
				continue
			}
			bp, _ := m["properties"].(map[string]any)
			for _, pk := range slices.Sorted(maps.Keys(bp)) {
				if _, has := props[pk]; !has {
					props[pk] = bp[pk]
				}
			}
			br := requiredNames(m["required"])
			if branches == 0 {
				common = append([]any(nil), br...)
			} else {
				common = slices.DeleteFunc(common, func(n any) bool { return !slices.Contains(br, n) })
			}
			branches++
		}
	}
	if object {
		if len(props) > 0 {
			out["properties"] = props
		}
		if req := requiredNames(x["required"]); len(req)+len(common) > 0 {
			out["required"] = distinctNames(append(req, common...))
		}
	}
	return out
}

// requiredNames is a required list's names: its strings, a fresh slice.
func requiredNames(v any) []any {
	l, _ := v.([]any)
	var out []any
	for _, e := range l {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// distinctNames is vs with each value kept once, in order.
func distinctNames(vs []any) []any {
	var out []any
	for _, v := range vs {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

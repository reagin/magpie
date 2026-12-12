package wire

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// WithTopMembers is fastjson.WithFields(body, fields) for body, a valid JSON
// object: each field's member is given its value where body has it and
// is added first where it hasn't, every other byte as it came, where
// fastjson.WithFields decodes and encodes the whole of it.
func WithTopMembers(body []byte, fields map[string]any) []byte {
	raw := fastjson.Trim(body)
	set := make(map[string][]byte, len(fields))
	grow := 0
	for k, v := range fields {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false) // as fastjson.WithFields writes them
		if enc.Encode(v) != nil {
			return body
		}
		set[k] = bytes.TrimSuffix(b.Bytes(), []byte("\n"))
		grow += len(k) + b.Len() + 4
	}
	// where body has each member: found first, so the body is copied once
	type span struct {
		v0, v1 int
		val    []byte
	}
	var at []span
	found := make(map[string]bool, len(set))
	ok := true
	fastjson.EachMemberAt(raw, func(k0, k1, v0, v1 int) bool {
		name, named := fastjson.Unquote(raw[k0:k1])
		if !named {
			ok = false
			return false
		}
		if v, has := set[name]; has {
			at = append(at, span{v0, v1, v})
			found[name] = true
		}
		return true
	})
	if !ok {
		return fastjson.WithFields(body, fields)
	}
	var missing []string
	for k := range set {
		if !found[k] {
			missing = append(missing, k)
		}
	}
	slices.Sort(missing)
	out := make([]byte, 0, len(raw)+grow)
	last := 0
	if len(missing) > 0 {
		out = append(out, '{')
		for i, k := range missing {
			if i > 0 {
				out = append(out, ',')
			}
			q, _ := json.Marshal(k)
			out = append(append(append(out, q...), ':'), set[k]...)
		}
		if raw[fastjson.SkipSpace(raw, 1)] != '}' {
			out = append(out, ',') // before the members body had
		}
		last = 1
	}
	for _, s := range at {
		out = append(append(out, raw[last:s.v0]...), s.val...)
		last = s.v1
	}
	return append(out, raw[last:]...)
}

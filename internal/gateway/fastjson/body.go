package fastjson

import (
	"bytes"
	"encoding/json"

	"github.com/tidwall/gjson"
)

// WithModel swaps the model field, keeping every other byte as it was:
// the fields in their order, and the text unescaped. A relay that only lets
// Claude Code in (packy) takes a body with its fields sorted and its < and >
// escaped, as re-encoding leaves it, for one tampered with (#179).
func WithModel(body []byte, model string) []byte {
	out, _ := WithModelLong(body, model, false)
	return out
}

func WithModelLong(body []byte, model string, keepLong bool) ([]byte, *LongFacts) {
	var oldMembers []Span
	var lead int
	if len(body) >= MemoMin {
		valid, members := LongBody(body)
		if valid && members != nil {
			oldMembers = members
			lead = SkipSpace(body, 0)
			raw := body[lead:]
			for _, m := range members {
				if KeyIs(raw[m.K0:m.K1], "model") {
					val := raw[m.V0:m.V1]
					if len(val) < 2 || val[0] != '"' {
						return WithFields(body, map[string]any{"model": model}), nil
					}
					if s, ok := StringBytes(val); ok && string(s) == model {
						return body, nil
					}
					name, _ := json.Marshal(model)
					idx := lead + m.V0
					out := make([]byte, 0, len(body)-len(val)+len(name))
					out = append(out, body[:idx]...)
					out = append(out, name...)
					out = append(out, body[idx+len(val):]...)
					if keepLong {
						shifted := ShiftSpans(oldMembers, m.V0, len(val), len(name))
						return out, &LongFacts{N: len(out), Valid: true, Members: shifted}
					}
					return out, nil
				}
			}
			return WithFields(body, map[string]any{"model": model}), nil
		}
	}
	v := TopGet(body, "model")
	if v.Type == gjson.String && v.Str == model {
		return body, nil
	}
	if v.Type != gjson.String || v.Index <= 0 || !Valid(body) {
		return WithFields(body, map[string]any{"model": model}), nil
	}
	name, _ := json.Marshal(model)
	out := make([]byte, 0, len(body)-len(v.Raw)+len(name))
	out = append(out, body[:v.Index]...)
	out = append(out, name...)
	return append(out, body[v.Index+len(v.Raw):]...), nil
}

// WithFields sets top-level fields, keeping every other field as it was.
func WithFields(body []byte, fields map[string]any) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return body
	}
	for k, v := range fields {
		m[k] = v
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false) // <, > and & as the agent wrote them
	if enc.Encode(m) != nil {
		return body
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n"))
}

package gateway

import (
	"bytes"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

func TestToolsFoldMatchesFoldTools(t *testing.T) {
	roots := []string{
		`{"type":"object","properties":{"a":{"anyOf":[{"type":"string"},{"type":"number"}]}}}`,
		`{"type":"object","anyOf":[{"properties":{"a":{}}},{"properties":{"b":{}}}]}`,
		`{"oneOf":[{"type":"object","properties":{"a":{}}}]}`,
		`{"type":"object","allOf":null}`,
		`{"properties":{"a":{"oneOf":[{}]}}}`,
		`{"type":["object","null"],"properties":{"x":{"allOf":[]}}}`,
		`{"type":"object","type":"string"}`,
		`{"type":"string","type":"object"}`,
		`{"typ\u0065":"obj\u0065ct","properties":{"x":{"anyOf":[]}}}`,
		`{"type":"object","\u0061nyOf":[{"properties":{"a":{}}}]}`,
		`{}`, `null`, `[]`,
	}
	wrap := map[provider.Protocol]func(string) string{
		provider.Anthropic: func(r string) string {
			return `{"name":"t","description":"x anyOf\n\"quoted\" \u00e9","input_schema":` + r + `}`
		},
		provider.Chat:      func(r string) string { return `{"type":"function","function":{"parameters":` + r + `}}` },
		provider.Responses: func(r string) string { return `{"type":"function","parameters":` + r + `}` },
	}
	for proto, tool := range wrap {
		for _, root := range roots {
			raw := tool(root)
			cases := []string{`[` + raw + `,null,1,{"type":"web_search_20250305"}]`, `[]`, `null`, `{"x":1}`}
			switch proto {
			case provider.Chat:
				cases = append(cases, `[{"function":{"parameters":{},"paramet\u0065rs":`+root+`}}]`)
			case provider.Responses:
				cases = append(cases, `[{"type":"n\u0061mespace","tools":[`+raw+`],"parameters":{}}]`, `[{"type":"namespace","tools":{"x":`+raw+`}}]`)
			}
			for _, raw := range cases {
				tools, _ := fastjson.DecodeAny([]byte(raw)).([]any)
				if got, want := toolsFold(proto, []byte(raw)), foldTools(proto, tools); got != want {
					t.Errorf("%s %s: peek %v, foldTools %v", proto, raw, got, want)
				}
			}
		}
		plain := []byte(`[` + tool(roots[0]) + `]`)
		if n := testing.AllocsPerRun(10, func() { toolsFold(proto, plain) }); n != 0 {
			t.Errorf("%s: %v allocations to inspect ordinary tools", proto, n)
		}
	}
}

func TestObjectRootsBodyRewritesToolsOnly(t *testing.T) {
	prefix := ` {"model":"m", "messages":[{"content":"<file> \u00e9 ` + strings.Repeat("x", fastjson.MemoMin) + `"}], "tools" : `
	suffix := " ,\n\"stream\": true } \t"
	const union = `[{"name":"pick","input_schema":{"anyOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"object","properties":{"b":{"type":"number"}}}]}}]`
	const folded = `[{"input_schema":{"properties":{"a":{"type":"string"},"b":{"type":"number"}},"type":"object"},"name":"pick"}]`
	const deep = `[{"name":"pick","input_schema":{"type":"object","properties":{"x":{"anyOf":[{"type":"string"}]}}}}]`
	for _, tc := range []struct{ raw, want string }{{union, folded}, {deep, deep}} {
		body := []byte(prefix + tc.raw + suffix)
		release := fastjson.HoldScoped(body, nil)
		got, changed := objectRootsBody(provider.Anthropic, body)
		release()
		if changed != (tc.raw != tc.want) || !bytes.Equal(got, []byte(prefix+tc.want+suffix)) {
			t.Errorf("tools %s: changed %v, got suffix %.250s", tc.raw, changed, got[len(prefix):])
		}
		if !changed && &got[0] != &body[0] {
			t.Error("the unchanged request was copied")
		}
	}
	invalid := []byte(prefix + union + `,`)
	if got, changed := objectRootsBody(provider.Anthropic, invalid); changed || &got[0] != &invalid[0] {
		t.Error("the invalid request was rewritten")
	}
}

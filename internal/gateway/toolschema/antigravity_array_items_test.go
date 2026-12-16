package toolschema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// Every array AntigravityPlain writes has items, however deep it sits: under
// properties, items, an anyOf/oneOf member, an allOf, a $ref to $defs, a
// type list with null; one that has items keeps its own.
func TestPlainSchemaArraysAllHaveItems(t *testing.T) {
	t.Cleanup(provider.AntigravityBuiltinForTest()) // the retired built-in route
	in := `{"type":"object","$defs":{"Tags":{"type":"array","description":"tags"}},
	"properties":{
		"grid":{"type":"array","items":{"type":"array"}},
		"maybe":{"anyOf":[{"type":"null"},{"type":"array"}]},
		"one":{"oneOf":[{"type":"array","minItems":1},{"type":"string"}]},
		"both":{"allOf":[{"type":"object","properties":{"list":{"type":"array"}}}]},
		"tags":{"$ref":"#/$defs/Tags"},
		"opt":{"type":["array","null"]},
		"kept":{"type":"array","items":{"type":"string"}},
		"deep":{"type":"object","properties":{"rows":{"type":"array","items":{"type":"object","properties":{"cells":{"type":"array"}}}}}}
	}}`
	want := `{"type":"object","properties":{
		"grid":{"type":"array","items":{"type":"array","items":{}}},
		"maybe":{"type":"array","items":{},"nullable":true},
		"one":{"type":"array","items":{},"minItems":1},
		"both":{"type":"object","properties":{"list":{"type":"array","items":{}}}},
		"tags":{"type":"array","items":{},"description":"tags"},
		"opt":{"type":"array","items":{},"nullable":true},
		"kept":{"type":"array","items":{"type":"string"}},
		"deep":{"type":"object","properties":{"rows":{"type":"array","items":{"type":"object","properties":{"cells":{"type":"array","items":{}}}}}}}
	}}`
	var got, exp any
	if err := json.Unmarshal(AntigravityPlain(json.RawMessage(in)), &got); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal([]byte(want), &exp)
	if !reflect.DeepEqual(got, exp) {
		b, _ := json.Marshal(got)
		t.Errorf("got %s", b)
	}
	// a schema that isn't an array gets no items
	if b := AntigravityPlain(json.RawMessage(`{"type":"object","properties":{"s":{"type":"string"}}}`)); strings.Contains(string(b), "items") {
		t.Errorf("items added to a non-array: %s", b)
	}
}

package picture

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLeanAllocatesForRemainingBody(t *testing.T) {
	const prefix = "data:image/png;base64,"
	image := prefix + strings.Repeat("a", 1<<20)
	body := []byte(`{"images":["` + image + `","` + image + `"],"text":"keep this"}`)
	for _, keep := range []bool{false, true} {
		lean, ids := Lean(body, keep)
		LetGo(ids)
		if !json.Valid(lean) || !strings.Contains(string(lean), `"text":"keep this"`) || strings.Count(string(lean), prefix+Ref) != 2 {
			t.Fatalf("keep=%t: lost text or image references", keep)
		}
		if len(lean) > 1024 || cap(lean) != len(lean) {
			t.Errorf("keep=%t: lean body of %d bytes has capacity %d", keep, len(lean), cap(lean))
		}
	}
}

package gateway

import (
	"strings"
	"testing"
)

func TestOutputConfigEffortReadOnlyWhereNamed(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"output_config":{"effort":"high"},"messages":[]}`, "high"},
		{`{"Output_Config":{"effort":"max"},"messages":[]}`, "max"},
		{`{"\u004futput\u005fconfig":{"effort":"low"},"messages":[]}`, "low"},
		{`{"messages":[{"role":"system","output_\u0063onfig":{"effort":"medium"}}]}`, "medium"},
		{`{"messages":[{"output_config":{"effort":"medium"}},{"Output_Config":{"effort":"high"}}]}`, "high"},
		{`{"output_config":{"format":{"type":"json"}}}`, ""},
		{`{"output_config":`, ""},
		{`output_confi`, ""},
	} {
		if got := outputConfigEffort([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.body, got, tc.want)
		}
	}
	none := []byte(`{"messages":[` + strings.Repeat(`{"role":"user","content":"fix the build_config of my_output \u4f60"},`, 200) + `{"role":"user","content":"hi"}]}`)
	if n := testing.AllocsPerRun(20, func() { outputConfigEffort(none) }); n != 0 {
		t.Errorf("a body naming no output_config allocated %v times", n)
	}
}

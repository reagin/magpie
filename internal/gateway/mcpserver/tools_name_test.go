package mcpserver

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/plugin"
)

// A tool's name in Chinese is cut to 64 bytes where a character begins,
// and so is one told apart by a number (#2416).
func TestToolNameCutKeepsCharactersWhole(t *testing.T) {
	long := strings.Repeat("工", 30)
	pts := []plugin.PluginTools{{Spec: "demo", Tools: []plugin.Tool{{Name: long}, {Name: long + "二"}}}}
	tools := namedTools(pts)
	if len(tools) != 2 {
		t.Fatalf("tools %d", len(tools))
	}
	for _, tl := range tools {
		if !utf8.ValidString(tl.Served) || len(tl.Served) > 64 {
			t.Fatalf("name %q (%d bytes)", tl.Served, len(tl.Served))
		}
	}
	if tools[0].Served == tools[1].Served || !strings.HasSuffix(tools[1].Served, "_2") {
		t.Fatalf("names %q %q", tools[0].Served, tools[1].Served)
	}
}

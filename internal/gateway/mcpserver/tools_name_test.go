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
		if !utf8.ValidString(tl.Name) || len(tl.Name) > 64 {
			t.Fatalf("name %q (%d bytes)", tl.Name, len(tl.Name))
		}
	}
	if tools[0].Name == tools[1].Name || !strings.HasSuffix(tools[1].Name, "_2") {
		t.Fatalf("names %q %q", tools[0].Name, tools[1].Name)
	}
}

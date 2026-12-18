package access

import (
	"slices"
	"testing"
)

// A Library server renamed takes the keys held to it along, its tools
// with it; one removed leaves them, and a key held to it alone is held to
// no server, not to every one.
func TestMoveMCPServerMovesKeys(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if err := Restore([]Key{
		{ID: "k1", Name: "Tools", Secret: "sk-1", MCP: []string{"github/search_code", "github/create_issue", "fetch"}},
		{ID: "k2", Name: "Whole", Secret: "sk-2", MCP: []string{"github"}},
		{ID: "k3", Name: "Free", Secret: "sk-3"},
	}); err != nil {
		t.Fatal(err)
	}
	mcpOf := func() [][]string {
		keys, _ := Export()
		var out [][]string
		for _, k := range keys {
			out = append(out, k.MCP)
		}
		return out
	}
	if err := MoveMCPServer("github", "gh"); err != nil {
		t.Fatal(err)
	}
	if got := mcpOf(); !slices.Equal(got[0], []string{"gh/search_code", "gh/create_issue", "fetch"}) || !slices.Equal(got[1], []string{"gh"}) || got[2] != nil {
		t.Fatalf("renamed: %q", got)
	}
	if err := MoveMCPServer("gh", ""); err != nil {
		t.Fatal(err)
	}
	if got := mcpOf(); !slices.Equal(got[0], []string{"fetch"}) || !slices.Equal(got[1], []string{NoMCP}) || got[2] != nil {
		t.Fatalf("removed: %q", got)
	}
	if ok, _ := (Identity{MCP: mcpOf()[1]}).MCPServer("gh"); ok {
		t.Fatal("a key held to a removed server alone may use a server added by its name")
	}
}

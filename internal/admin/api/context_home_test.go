package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/magpie/internal/platform/agentenv"
	"github.com/yetone/magpie/internal/usage"
	"github.com/yetone/magpie/internal/usage/clients"
)

// TestMain wires the agents' table as the server does at start: usage
// reads it once, so it is there before any test names an agent.
func TestMain(m *testing.M) {
	usage.Agents = clients.Known
	os.Exit(m.Run())
}

// sandboxHome gives the test a machine of its own: no agents, no magpie files.
func sandboxHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(h, ".cache"))
	t.Setenv("PATH", "")
	for _, v := range agentenv.Vars {
		t.Setenv(v, "")
	}
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	return h
}

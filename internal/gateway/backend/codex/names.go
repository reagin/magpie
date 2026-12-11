package codex

import (
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider/codex"
)

// NamesBack maps each declared tool's name the ChatGPT backend is
// given in its place back to the agent's; nil when none is renamed.
func NamesBack(tools []ir.Tool) map[string]string {
	if len(tools) == 0 {
		return nil
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return codex.CodexToolNamesBack(names)
}

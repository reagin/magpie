package codex

import "github.com/yetone/magpie/internal/provider/catalog"

// RemoteCodexList is where another magpie lists its models in Codex's
// shape, after its /v1: the gateway's CodexCatalogPath (#1281).
const RemoteCodexList = "/codex/models"

// WithCodex gives m the Codex entry c has, and what that entry says of the
// model where m's own list said nothing.
func WithCodex(m *catalog.Model, c catalog.Model) {
	m.Codex = c.Codex
	if m.Context == 0 {
		m.Context = c.Context
	}
	if m.MaxContext == 0 {
		m.MaxContext = c.MaxContext
	}
	if len(m.Efforts) == 0 {
		m.Efforts = c.Efforts
	}
	if m.ImageInput == nil && c.ImageInput != nil {
		m.ImageInput, m.Images, m.InputModalities = c.ImageInput, c.Images, c.InputModalities
	}
}

package provider

import (
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/settings"
)

// CodexServiceTier is the service tier set for every request Codex sends
// (settings.CodexServiceTier): "" as Codex asks it, settings.CodexTierStandard
// for none, "priority" or "ultrafast". A value this magpie doesn't know
// (a newer one's, a file edited by hand) is read as "" and changes nothing.
func CodexServiceTier() string {
	v := strings.TrimSpace(heldSettings().CodexServiceTier)
	if !slices.Contains(settings.CodexServiceTiers, v) {
		return ""
	}
	return v
}

// CodexClient is the Codex client magpie presents to the ChatGPT backend
// (settings.CodexClient): "" for Codex CLI, "desktop" for the Codex app. A
// value this magpie doesn't know (a newer one's, a file edited by hand) is
// read as "" and changes nothing.
func CodexClient() string {
	v := strings.TrimSpace(heldSettings().CodexClient)
	if !slices.Contains(settings.CodexClients, v) {
		return ""
	}
	return v
}

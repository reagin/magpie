package codex

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/settings"
)

// SetCodexServiceTier sets settings.CodexServiceTier.
func SetCodexServiceTier(tier string) error {
	tier = strings.TrimSpace(tier)
	if !slices.Contains(settings.CodexServiceTiers, tier) {
		return fmt.Errorf("Codex's service tier must be one of %q, not %q", settings.CodexServiceTiers[1:], tier)
	}
	s := settings.Load()
	if s.CodexServiceTier == tier {
		return nil
	}
	s.CodexServiceTier = tier
	return settings.Save(s)
}

// SetCodexOpen sets what Codex opens in from its Agents row menu: "",
// "app" or "terminal" (Yink88564391 on X).
func SetCodexOpen(v string) error {
	v = strings.TrimSpace(v)
	if !slices.Contains(settings.CodexOpens, v) {
		return fmt.Errorf("Open Codex with must be one of %q, not %q", settings.CodexOpens[1:], v)
	}
	s := settings.Load()
	if s.CodexOpen == v {
		return nil
	}
	s.CodexOpen = v
	return settings.Save(s)
}

// SetCodexClient sets settings.CodexClient.
func SetCodexClient(v string) error {
	v = strings.TrimSpace(v)
	if !slices.Contains(settings.CodexClients, v) {
		return fmt.Errorf("the Codex client must be one of %q, not %q", settings.CodexClients[1:], v)
	}
	s := settings.Load()
	if s.CodexClient == v {
		return nil
	}
	s.CodexClient = v
	return settings.Save(s)
}

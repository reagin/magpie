package gateway

import (
	"time"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/provider"
)

// antigravityForeseen says whether p is an Antigravity account that would
// turn body away: it carries the system prompt Antigravity refuses, and
// Antigravity has refused it within antigravity.Foreseeing. It holds for
// exactly the requests antigravity.TurnedAway would tell as the refusal,
// and it changes nothing about the account. What it gives is the hint for
// that system prompt, or "" when p would be asked.
func (s *Server) antigravityForeseen(p provider.Provider, from provider.Protocol, body []byte) string {
	if accountAgent(p) != "antigravity" {
		return ""
	}
	at := s.agTurnedAway.Load()
	if at == 0 || time.Since(time.Unix(0, at)) > antigravity.Foreseeing {
		return ""
	}
	req, err := parse(from, body)
	if err != nil || !antigravity.TurnsAway(req.System) {
		return ""
	}
	return antigravity.Hint(req.System)
}

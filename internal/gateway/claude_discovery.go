package gateway

import (
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/provider"
)

// claudeCodeDiscovers is Claude Code's Gateway Model Discovery asking for
// the list: its User-Agent (claude-code/, or claude-cli/ as its turns
// say it) and the anthropic-version header it sends.
func claudeCodeDiscovers(r *http.Request) bool {
	if r.Header.Get("anthropic-version") == "" {
		return false
	}
	ua := agentUA(r.Context(), r.Header)
	return strings.HasPrefix(ua, "claude-code/") || claudeCodeUA(ua)
}

// claudeCodeListed is the id Claude Code's discovery is shown a row by,
// id being the row's id and e the model it is: id itself when Claude Code
// keeps it or the calling key gives it a name (the user's own, put there
// by aliasNames), else e's alias. A row by a bare id
// (settings.BareModelIDs) that Claude Code wouldn't keep is left out
// (""): it is the model its full id's row is listed by already.
func claudeCodeListed(who access.Identity, e provider.Entry, id string, bare bool) string {
	if claude.CodeKept.MatchString(id) {
		return id
	}
	if _, ok := who.AliasOf(id); ok {
		return id
	}
	if bare {
		return ""
	}
	return aliasFor(e.ID)
}

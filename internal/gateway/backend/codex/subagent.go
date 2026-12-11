package codex

import (
	"context"
	"net/http"
)

// SubagentPick is a subagent's request put on the model the user set for
// its agent's subagents, in place of the one its lead asked for: Codex's
// (provider.CodexSubagentModel, willz on Discord), Claude Desktop's
// (provider.DesktopSubagentModel) or Antigravity CLI's
// (provider.AgySubagentModel). Kept says why it went on the model
// asked for instead, "" when it was put on To. Lead says To is the model
// the lead's own turns go on (provider.CodexSubagentLead).
type SubagentPick struct {
	Asked string `json:"asked"`
	To    string `json:"to"`
	Kept  string `json:"kept,omitempty"`
	Lead  bool   `json:"lead,omitempty"`
}

// Moved says the request went on To.
func (p *SubagentPick) Moved() bool { return p != nil && p.Kept == "" }

type subagentPickKey struct{}

func WithSubagentPick(r *http.Request, p *SubagentPick) *http.Request {
	if p == nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), subagentPickKey{}, p))
}

func SubagentPickOf(r *http.Request) *SubagentPick {
	p, _ := r.Context().Value(subagentPickKey{}).(*SubagentPick)
	return p
}

// SealedKept is why a Codex subagent stayed on the model its lead asked
// for when the one set for its subagents can't open its task.
const SealedKept = "its task was sealed by the ChatGPT backend that answered its lead, and only a ChatGPT account can open it"

// SealedTaskIn says a request carries a sealed agent task, not only sealed
// messages: serve leaves those out with a note (WithoutSealedMessages).
func SealedTaskIn(body []byte) bool {
	if !HasSealedAgentMessage(body) {
		return false
	}
	b, _ := WithoutSealedMessages(body)
	return HasSealedAgentMessage(b)
}

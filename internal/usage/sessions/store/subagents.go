package store

import "time"

// Subagent is a conversation a session's agent started inside it, which its
// agent keeps beside the session's own and counts in it (#2261): a Claude
// Code (or Qoder) subagent's agent-<id>.jsonl, an OpenCode child session, a
// Kimi Code agents/agent-<n>/wire.jsonl, an agy conversation it started.
// Codex's subagents are sessions of their own, which name theirs in
// ParentSession instead.
type Subagent struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	// Kind is the agent it ran as: Claude Code's agentType ("Explore"),
	// OpenCode's agent ("general"), Kimi Code's subagentName ("coder")
	Kind string `json:"kind,omitempty"`
	// Parent is the subagent that started it, "" when the session did
	Parent string    `json:"parent,omitempty"`
	Start  time.Time `json:"start,omitzero"`
	Last   time.Time `json:"last,omitzero"`
	// Path is the file its conversation is in (OpenCode's database)
	Path string `json:"-"`
}

// CCSubMeta is what Claude Code's agent-<id>.meta.json beside a subagent's
// file says of it.
type CCSubMeta struct {
	AgentType     string `json:"agentType"`
	Description   string `json:"description"`
	ParentAgentID string `json:"parentAgentId"`
}

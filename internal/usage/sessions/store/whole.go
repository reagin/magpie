package store

// Whole is a conversation summed whole: the session and every subagent
// under it that is a session of its own, at any depth. Codex runs each
// subagent (spawn_agent, Ultra's) as a thread of its own, a rollout whose
// session_meta names the thread that started it (source.subagent.
// thread_spawn.parent_thread_id, Session.ParentSession). Its row showed
// the lead thread's spend alone, a few billion cache reads short of the
// conversation with 86 subagents (shangyuan0818 on X). Subagents kept in
// the session's own files (Claude Code's, Qoder's, OpenCode's, Kimi
// Code's, agy's, Grok's, Droid's, dsh's, Pi's, WorkBuddy's) are counted
// in the session already, and a Claude branch (role "branch") is a
// conversation of its own, not one the session started: neither is
// summed here.
//
// It is what a list shows for the session; the session's own Tokens,
// Cost and Models stay its own, and nothing that counts a day, a folder
// or the overview reads it: each subagent's calls are counted there once,
// as its own session's.
type Whole struct {
	Tokens
	Cost     float64 `json:"cost"`
	Unpriced int     `json:"unpriced"`
	Models   []Model `json:"models"`
	// Subagents is how many sessions were summed in beside its own
	Subagents int `json:"subagents"`
}

// Conversation is what a list shows the session spent: Whole when it has
// subagents that are sessions of their own, else its own.
func (s Session) Conversation() Whole {
	if s.Whole != nil {
		return *s.Whole
	}
	return Whole{Tokens: s.Tokens, Cost: s.Cost, Unpriced: s.Unpriced, Models: s.Models}
}

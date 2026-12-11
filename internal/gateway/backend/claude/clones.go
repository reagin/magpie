package claude

import "sync"

// A Claude Code clone is an agent that sends Claude Code's own headers,
// its User-Agent (claude-cli/…), X-Claude-Code-Session-Id, x-app: cli and
// the claude-code beta, so its requests read as Claude Code's
// everywhere magpie names the caller (the Routing card, usage, Sessions,
// the logs). omp is one: an anthropic-messages provider in its
// models.yml with an apiKey and no auth (internal/agent/omp.go writes one
// once an image model is listed, or the gateway asks for a named key) is
// taken for a Claude subscription (pi-coding-agent's
// resolveCustomModelIsOAuth), and pi-ai's OAuth shaping sends
// "claude-cli/2.1.326 (external, cli)" (anthropic-headers.ts), so omp's
// Antigravity calls were shown as Claude Code's (SadApple235141 on X,
// v0.1.4743). Nothing in its headers is its own; its system prompt is.
//
// Only what the caller is named changes. fromClaudeCode still answers for
// the User-Agent (its cache lifetime, claudeHere), and what goes upstream
// is what came.
type Clone struct {
	Agent string
	// lines: the words a system block of its own begins with,
	// lower-cased; Claude Code's own prompt has none of them
	Lines []string
}

type CloneCtx struct{}

// CloneSessions are the sessions a clone was known in by its prompt, so its
// side calls in them (a title, a commit message), whose prompts say
// nothing of it, are its too. Bounded: an old session is dropped for a new
// one past CloneSessionsMax.
var CloneSessions = struct {
	sync.Mutex
	M map[string]string
}{M: map[string]string{}}

const CloneSessionsMax = 4096

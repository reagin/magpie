// Package claude is the Claude subscription backend's own side: running
// Claude Code for a claude.ai account and speaking to it, apart from the
// server that picks the account and serves the request. One file a
// concern, each named as the gateway's claude_*.go that uses it: the
// Claude Code binary, its arguments, environment and the turn written to
// it (subscription.go), its interactive mode's tool schemas
// (tui_schema.go), the prompt cache's breakpoints and their TTLs
// (cache.go), the runs kept for their next turn, their memory and room
// (runs.go, rss.go, room.go, persist.go), the working copies a run gets
// (clones.go, workdir_owner_other.go), warming a run up (warmup.go),
// images a client takes out of its history (lost_media.go), signed
// thinking through a Responses client (seal.go), the sign-in it sends as
// its key (signin.go) and the folders it trusts (trusted.go).
package claude

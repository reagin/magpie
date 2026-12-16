// Package claude is the Claude subscription backend's own side: running
// Claude Code for a claude.ai account and speaking to it, apart from the
// server that picks the account and serves the request. One file a
// concern, each named as the gateway's claude_*.go that uses it: the
// Claude Code binary, its arguments and environment (subscription.go),
// the turn written to it: Claude Code's own prompt and what is said
// around it (prompt.go), the tools it is offered and their results
// (tools.go, results.go), what a run sends back and how it ends
// (output.go), the keys a conversation is resumed by and the sessions
// kept and cut (resume.go, shelf.go), the run's work folder (workdir.go),
// its interactive mode and that mode's tool schemas (tui.go,
// tui_schema.go), the prompt cache's breakpoints and their TTLs
// (cache.go), the runs kept for their next turn, their memory and room
// (runs.go, rss.go, room.go, persist.go), the working copies a run gets
// (clones.go, workdir_owner_other.go), warming a run up (warmup.go),
// images a client takes out of its history (lost_media.go), signed
// thinking through a Responses client (seal.go), the sign-in it sends as
// its key (signin.go) and the folders it trusts (trusted.go).
package claude

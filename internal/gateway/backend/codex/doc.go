// Package codex is the Codex backend's protocol for a ChatGPT account:
// what Codex sends to chatgpt.com's backend-api and how its answers read,
// apart from the server that picks the account and serves the request.
// One file a concern, each named as the gateway's codex_*.go that uses
// it: the Responses request as Codex shapes it and the reply recorded
// (codex.go), the WebSocket and the keeping of it alive and reused
// (socket*.go), the model catalog (catalog.go, spawn_models.go), the
// limits and credits its headers and events carry (limits.go), the
// cookies its front pins a client with (cookies.go), compaction and its
// guard (compact_guard.go), resumed and spawned threads (resume.go,
// subagent.go), titles and descriptions it asks for (titles.go), and its
// own search (search.go).
package codex

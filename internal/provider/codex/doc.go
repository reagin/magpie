// Package codex is a ChatGPT account's side of Codex apart from the
// provider list that holds the account: Codex's auth.json and the store
// of accounts magpie keeps for it (store.go, expiring.go, expired.go,
// signin_gone.go, device_signin.go), the app-server, app and daemon on
// this computer and restarting them on a switch (app_*.go, daemon.go,
// switch.go), the usage, limits, credits and resets ChatGPT reports
// (limits.go, credits.go, resets*.go, autoreset.go, usage_words.go), the
// models and projects it lists (models.go, projects.go), warming a 5-hour
// window up (warmup.go), and how a request to it is written: tool names,
// strict schemas, zstd bodies (request.go, names.go, strict.go, zstd.go).
// The gateway's backend/codex serves requests with an account; this
// package keeps and reads the account. A gateway file that imports both
// names this one providercodex.
package codex

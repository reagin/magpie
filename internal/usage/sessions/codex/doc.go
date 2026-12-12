// Package codex reads Codex's sessions: its rollout files' lines and
// prompts (codex.go), what each turn spent (usage.go), the thread
// catalog in its state database (catalog.go), finding rollouts and their
// copies (discovery.go, fingerprint.go), moving a session between Codex
// homes and providers (portable.go, provider.go), resuming (resume.go),
// thread titles (titles.go), the rate-limit windows it records
// (window.go) and its traces (traces.go). What needs the sessions
// package's listing and caches stays there, in the files of the same
// names (codex_*.go).
package codex

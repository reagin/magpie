// Package claude reads Claude Code's sessions: its projects' JSONL lines
// and messages (claude.go), what each message spent, read without
// decoding the line (usage_json.go) and counted once across retries and
// forks (usage.go), the copies a resumed session leaves and the family
// they make (copies.go, family_memo.go), the message ids kept per file
// (uuid_kept.go), moving a project's sessions with its folder
// (relocate.go), and its traces (traces.go). What needs the sessions
// package's listing and caches stays there, in the files of the same
// names (claude.go, cc_*.go, …).
package claude

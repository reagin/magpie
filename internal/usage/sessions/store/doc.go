// Package store is what the sessions package reads the agents' session
// files into and keeps between reads: each file found (File, FileMore)
// and the folders listed to find them (discovery.go); its parse (State),
// with what each agent's own reading keeps there — Codex's and Claude
// Code's usage accounting (codex_usage.go, claude_usage.go), the carries
// a calls read keeps per file (CallFile, PiCarry, GrokCarry, …), the
// databases a store-backed agent's files are read from (opencode.go,
// hermes.go, db.go); the parses held by path (Cache, under Mu, with
// ChangeMu keeping reads apart from changes to the files) and how they
// are written to disk (cache_binary.go); which agents are read (Reads,
// access.go); and the records a listing and the calls are made of
// (Session, Tokens, Model, Call, Part, TraceSpan), with the line, day,
// title, JSON and transcript helpers the agents' readers share
// (sessions.go, json_scan.go, carry_convert.go, thin.go, transcript.go).
package store

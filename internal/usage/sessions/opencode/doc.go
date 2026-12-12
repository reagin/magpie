// Package opencode reads OpenCode's sessions: its database and the older
// JSON files (opencode.go), the calls and their errors (calls.go),
// carrying a session to another agent (carry.go), and its traces, from
// either store (traces.go, traces_db.go). ZCode keeps the same database,
// and reads it through DBStore. What needs the sessions package's
// listing and caches stays there, in the files of the same names
// (opencode.go, calls_opencode.go, …).
package opencode

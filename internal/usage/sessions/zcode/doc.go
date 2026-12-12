// Package zcode reads ZCode's sessions: its database, which keeps
// OpenCode's tables (zcode.go, read through DBStore), the calls and those
// it sent through magpie's gateway (calls.go, calls_gateway.go), its
// tasks and titles (tasks.go, titles.go), and its transcript
// (transcript.go). What needs the sessions package's listing and caches
// stays there, in the files of the same names (zcode*.go,
// calls_zcode*.go, …).
package zcode

package store

import "path/filepath"

// CodexHomeOf is the Codex folder a rollout is kept in: the one holding its
// sessions or archived_sessions folder.
func CodexHomeOf(path string) string {
	for d := filepath.Dir(path); ; {
		up := filepath.Dir(d)
		if up == d {
			return ""
		}
		if b := filepath.Base(d); b == "sessions" || b == "archived_sessions" {
			return up
		}
		d = up
	}
}

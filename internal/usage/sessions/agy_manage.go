package sessions

import (
	"path/filepath"
	"slices"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// agySubIDs are the conversations agyFold filed under a session's files.
func agySubIDs(fs []store.File) []string {
	var out []string
	for _, f := range fs {
		if !f.Main && safeID.MatchString(f.M().SID) && !slices.Contains(out, f.M().SID) {
			out = append(out, f.M().SID)
		}
	}
	return out
}

// agyDataDir is the agy data folder a conversation's files are in: a
// transcript is brain/<id>/.system_generated/logs/transcript_full.jsonl in
// it, a conversation listed from its row alone conversations/<id>.db.
func agyDataDir(fs []store.File) string {
	for _, f := range fs {
		if !f.Main {
			continue
		}
		up := 5
		if agyRowOnly(f.Path) {
			up = 2
		}
		d := f.Path
		for range up {
			d = filepath.Dir(d)
		}
		return d
	}
	return ""
}

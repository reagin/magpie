package agy

import (
	"path/filepath"
	"slices"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// DataDir is the agy data folder a conversation's files are in: a
// transcript is brain/<id>/.system_generated/logs/transcript_full.jsonl in
// it, a conversation listed from its row alone conversations/<id>.db.
func DataDir(fs []store.File) string {
	for _, f := range fs {
		if !f.Main {
			continue
		}
		up := 5
		if RowOnly(f.Path) {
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

// SubIDs are the conversations agyFold filed under a session's files.
func SubIDs(fs []store.File) []string {
	var out []string
	for _, f := range fs {
		if !f.Main && store.SafeID.MatchString(f.M().SID) && !slices.Contains(out, f.M().SID) {
			out = append(out, f.M().SID)
		}
	}
	return out
}

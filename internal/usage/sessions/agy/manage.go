package agy

import (
	"path/filepath"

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

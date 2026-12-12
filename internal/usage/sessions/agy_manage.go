package sessions

import (
	"slices"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// agySubIDs are the conversations agyFold filed under a session's files.
func agySubIDs(fs []store.File) []string {
	var out []string
	for _, f := range fs {
		if !f.Main && store.SafeID.MatchString(f.M().SID) && !slices.Contains(out, f.M().SID) {
			out = append(out, f.M().SID)
		}
	}
	return out
}

package zcode

import (
	"sync"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// CallList is the last listing of ZCode's database, kept while the
// database and its WAL are as they were. Its lock is the one opencode.CallList
// uses: callSources runs on more than one read at a time, and two of them
// finding the stamp changed would write this at once.
var CallList struct {
	sync.Mutex
	Stamp string
	Files []store.File
}

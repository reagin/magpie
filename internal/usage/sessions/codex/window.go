package codex

import (
	"path/filepath"
	"sync"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// WindowVersion is the shape of a kept window: raised whenever
// store.CodexUsageState or cxRun changes what its fields mean, so a window an
// older magpie kept is read again from the source rather than taken in.
const WindowVersion = 1

// WindowsWritten are the summaries whose windows are on disk: a
// parse is never changed once in the cache, so one written is not
// written again.
var WindowsWritten struct {
	sync.Mutex
	Files map[string]*store.State
}

func WindowDir() string { return filepath.Join(filepath.Dir(store.CachePath()), "codex-windows") }

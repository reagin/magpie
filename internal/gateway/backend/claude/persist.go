package claude

import (
	"context"
	"path/filepath"
	"sync"

	"github.com/yetone/magpie/internal/provider"
)

const ShelfFileVersion = 1

// ShelfEntryLine is a callLine as the file has it, by its call's id.
type ShelfEntryLine struct {
	Call string `json:"call"`
	UUID string `json:"uuid"`
	Seq  int    `json:"seq"`
	Told string `json:"told,omitempty"`
}

type ShelfEntryCache struct {
	Count int    `json:"count"`
	Floor string `json:"floor"`
	TTL   string `json:"ttl,omitempty"`
}

func ShelfPath() string { return filepath.Join(filepath.Dir(provider.Path()), "claude-shelf.json") }

// ShelfRead is when the file was last read (its mtime), per path, so a
// turn that finds nothing looks at the file again only when it changed.
var ShelfRead sync.Map

// A replacement request can arrive while the cancelled request is still
// cutting its transcript or rewinding its process. Only requests for the
// same history wait; shutdown waits for all cancellations already observed.
type CancelTurn struct {
	Ctx  context.Context
	Key  string
	Done chan struct{}
}

// ShelfFileMu is held while the shelf file is read for what it keeps
// (keptSessions) and while its entries move to the shelf (loadShelf).
var ShelfFileMu sync.Mutex

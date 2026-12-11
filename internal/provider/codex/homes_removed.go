package codex

import "sync"

// AsideMu guards the record's file.
var AsideMu sync.Mutex

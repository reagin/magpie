package codex

import "time"

// ListTagFor is how long a kept tag is used at most: what the stamp
// can't see (an account another app signed in to; a model retired by its
// date) reaches Codex's list within it.
var ListTagFor = time.Minute

// ListSettled is how old a stamped file's time must be to tell a
// later write by: two writes of one size inside a tick of a coarse clock
// leave the same time and size (filememo's settled).
const ListSettled = 2 * time.Second

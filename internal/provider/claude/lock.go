package claude

import "errors"

// ErrLocked is a lock Claude Code held past Wait.
var ErrLocked = errors.New("Claude Code is refreshing its sign-in: try again in a moment")

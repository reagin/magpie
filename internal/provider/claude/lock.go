package claude

import "errors"

// ErrClaudeLocked is a lock Claude Code held past Wait.
var ErrClaudeLocked = errors.New("Claude Code is refreshing its sign-in: try again in a moment")

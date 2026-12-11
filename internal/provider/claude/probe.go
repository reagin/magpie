package claude

import (
	"context"
	"errors"
	"time"
)

// ErrViaCLI is what a request straight to Anthropic's API on a
// Claude account comes to: such requests run Claude Code instead.
var ErrViaCLI = errors.New("a Claude account is used through Claude Code, not by requests to Anthropic's API")

// CLIProbe has Claude Code answer one "hi" at model, with configDir
// the config directory of a saved account (claude_dirs.go), "" for the one
// Claude Code is signed in to.
// The gateway, which runs Claude Code, sets it (ProbeVia).
var CLIProbe func(ctx context.Context, configDir, model string) error

// ProbeVia sets how a Claude account's test runs Claude Code.
func ProbeVia(f func(ctx context.Context, configDir, model string) error) { CLIProbe = f }

// Wait is how long a test waits on Claude Code, which takes a few
// seconds to start before it asks.
const Wait = time.Minute

package claude

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/privacy/redact"
)

// ClaudeRunsPath is where the gateway lists its Claude Code runs.
const ClaudeRunsPath = "/v1/magpie/claude-runs"

// ClaudeRun is one Claude Code process a conversation runs on.
type ClaudeRun struct {
	PID     int    `json:"pid"`
	Model   string `json:"model"`
	Account string `json:"account,omitempty"`
	// State is "answering" (a turn is under way), "idle" (kept for the
	// conversation's next turn) or "tools" (its reply called the client's
	// tools, whose results it waits for); Since is when it began to.
	State   string    `json:"state"`
	Since   time.Time `json:"since"`
	Started time.Time `json:"started"`
	// Ends is when magpie lets it go if nothing comes for it (its timer).
	Ends time.Time `json:"ends,omitzero"`
	// RSS is Claude Code's resident memory in bytes, 0 when not read.
	RSS int64 `json:"rss,omitempty"`
	// Screen is, asked for (?screen=1), the interactive Claude Code's
	// screen as it stands, row by row, masked (ScreenSafe); ScreenWhy
	// says why there is none.
	Screen    []string `json:"screen,omitempty"`
	ScreenWhy string   `json:"screenWhy,omitempty"`
}

// ClaudeRuns is what ClaudeRunsPath answers.
type ClaudeRuns struct {
	Object string      `json:"object"` // "claude-runs"
	Runs   []ClaudeRun `json:"runs"`
	// Live is every Claude Code magpie has running, the runs and its
	// one-off asks (a test, a warm-up, a /usage read) together.
	Live int `json:"live"`
	// Most is how many may run at once (0: no bound), MostWhy what says so.
	Most    int    `json:"most"`
	MostWhy string `json:"mostWhy,omitempty"`
	// IdleMost runs are kept for a next turn, IdleFor each at most.
	IdleMost int           `json:"idleMost"`
	IdleFor  time.Duration `json:"idleFor"`
}

// RunTimeout is how long a run is kept with nothing coming for it while
// a turn is under way or its client's tools run: its timer (endIn).
const RunTimeout = 30 * time.Minute

// ScreenWait is how long a helper may take to answer a look at its screen:
// it answers at once (claudetui's reading), so one that doesn't is stuck
// or gone.
var ScreenWait = 2 * time.Second

// ScreenPrefix begins a look's request id: its answer is told apart from
// the others' in readOutput, as it answers no message.
const ScreenPrefix = "screen-"

// ScreenSafe is a screen's rows masked as logSafe masks a log line, the
// layout kept: secrets out (redact.Scrub), this user's home folder and any
// other written ~.
func ScreenSafe(rows []string) []string {
	s := strings.Join(rows, "\n")
	s = homeSafe(s)
	s = redact.Scrub(s)
	return strings.Split(s, "\n")
}

// homeSafe writes ~ for this user's home folder in s, in each of its
// spellings, and for any other home folder (homePath).
func homeSafe(s string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		for _, h := range []string{home, filepath.ToSlash(home), strings.ReplaceAll(home, "/", `\`)} {
			s = strings.ReplaceAll(s, h, "~")
		}
	}
	return homePath.ReplaceAllString(s, "~")
}

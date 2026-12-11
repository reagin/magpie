package claude

import (
	"strings"
	"time"
)

// ClaudeLimit is one allowance window as Claude Code tells it: its kind
// (five_hour, seven_day, seven_day_opus, seven_day_sonnet,
// seven_day_overage_included), the share used,
// 0–1, when it renews, in Unix seconds (0 when not said), and its status
// as Anthropic says it in anthropic-ratelimit-unified-<window>-status
// ("allowed", "allowed_warning" or "rejected"; "" when not said).
type ClaudeLimit struct {
	Kind     string
	Used     float64
	ResetsAt int64
	Status   string
}

// ClaudeLimitStatus is s when it is a status Anthropic gives a window
// (allowed, allowed_warning, rejected), "" for anything else: Claude Code
// takes no other (its rate_limit_info's schema).
func ClaudeLimitStatus(s string) string {
	switch s = strings.TrimSpace(s); s {
	case "allowed", "allowed_warning", "rejected":
		return s
	}
	return ""
}

// StatusTold is a window's status as Claude Code told it, with the
// share and reset it was told beside: it stands only while the window kept
// is that one, as told, so a later reading (another reply, /usage) or a
// renewal leaves it unknown, never stale.
type StatusTold struct {
	Status   string
	Used     float64 // as kept: QuotaWindow.Used, 0–100
	ResetsAt int64
}

// Window is one of the windows Claude Code names: its kind as the
// usage endpoint names it, and the window magpie shows for it.
type Window struct {
	Kind, Name, Model string
	Span              time.Duration
}

// Kinds are the windows Claude Code names, as the usage endpoint's
// are kept, in that order.
var Kinds = []Window{
	{"five_hour", "5 hours", "", 5 * time.Hour},
	{"seven_day", "7 days", "", 7 * 24 * time.Hour},
	{"seven_day_opus", "7 days · Opus", "opus", 7 * 24 * time.Hour},
	{"seven_day_sonnet", "7 days · Sonnet", "sonnet", 7 * 24 * time.Hour},
	// the week's allowance of the models Claude Code lists as taking
	// usage credits past it ("Fable", "Fable 5", "Fable 5.1"), which it
	// calls the Fable limit: the usage endpoint's weekly_scoped Fable
	{"seven_day_overage_included", "7 days · Fable", "fable", 7 * 24 * time.Hour},
}

// Heard is how long what Claude Code said as it answered stands in
// for the usage endpoint when that fails.
const Heard = time.Hour

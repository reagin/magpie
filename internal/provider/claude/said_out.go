package claude

import (
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// Said is one account's: until when it is out, and Claude Code's
// words. Models is what is out for one model family only, by family
// ("fable": Claude Code's "You've hit your Fable limit", its
// seven_day_overage_included window), each till its own reset: the
// account still serves its other models, so Claude Code is moved off it
// only while it is on that family (claudeSaidOutFor). An entry of one
// family alone has no Until. A file written before Models was kept reads
// as whole-account entries, as it always did, and a magpie from before
// reads an entry of one family alone as not out.
type Said struct {
	Until  time.Time       `json:"until,omitzero"`
	Said   string          `json:"said,omitempty"`
	Models map[string]Said `json:"models,omitempty"`
}

// Out says the entry, for one family (empty: the whole account) or the
// whole, stands at now.
func (s Said) Out(family string, now time.Time) bool {
	if s.Until.After(now) {
		return true
	}
	return family != "" && s.Models[family].Until.After(now)
}

// claudeFamilies is the model families Anthropic gives a limit of their
// own, as a model id or alias names them.
var claudeFamilies = lazyre.New(`(?i)(opus|sonnet|haiku|fable|mythos)`)

// ClaudeModelFamily is the family of a Claude model id or alias
// ("claude-fable-5-2[1m]", "fable", "opusplan"): fable, opus, sonnet,
// haiku or mythos; empty for none of them ("default", "<synthetic>").
func ClaudeModelFamily(model string) string {
	if m := claudeFamilies.FindStringSubmatch(model); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// claudeFamilyLimitSaid is Claude Code naming one family's limit: "You've
// hit your Fable limit · resets …", "… Opus limit", "You've reached your
// Fable limit for this week".
var claudeFamilyLimitSaid = lazyre.New(`(?i)(?:hit|reached) your (opus|sonnet|haiku|fable|mythos) limit`)

// LimitFamily is the one model family a refusal is for: the family
// of the window Anthropic named (kind, its rateLimitType:
// seven_day_overage_included is Fable's, as Kinds has it), else the
// one Claude Code's words name (claudeFamilyLimitSaid). Empty: the whole
// account (the 5-hour, weekly or usage limit, or a window it doesn't
// say).
func LimitFamily(kind, said string) string {
	if kind != "" {
		for _, k := range Kinds {
			if k.Kind == kind {
				return k.Model
			}
		}
		return ""
	}
	if m := claudeFamilyLimitSaid.FindStringSubmatch(said); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

var SaidMu sync.Mutex

// SaidUnknownFor is how long an account Claude Code said is out
// stays out when its words name no reset magpie can read: then it is
// looked at again (the next /usage or warm-up says it once more).
const SaidUnknownFor = time.Hour

// claudeSaidReset is the reset Claude Code names after the limit: "·
// resets Nov 24 at 5am (Asia/Shanghai)", "resets 5pm".
var claudeSaidReset = lazyre.New(`(?i)\bresets\s+(.+?)\s*$`)

// SaidUntil is when the limit s says the account hit is over: the
// reset it names, read in a weekly window's span, or in a 5-hour one's
// for the session limit; else SaidUnknownFor from now.
func SaidUntil(s string, now time.Time) time.Time {
	if t, ok := claudeSaidResetAt(s, now); ok {
		return t
	}
	return now.Add(SaidUnknownFor)
}

// claudeSaidResetAt is the reset s names, when it names one magpie can
// read that is still to come.
func claudeSaidResetAt(s string, now time.Time) (time.Time, bool) {
	if m := claudeSaidReset.FindStringSubmatch(s); m != nil {
		span := 7 * 24 * time.Hour
		if lower := strings.ToLower(s); strings.Contains(lower, "session") || strings.Contains(lower, "5-hour") {
			span = 5 * time.Hour
		}
		if t, ok := ResetTime(strings.TrimRight(strings.TrimSpace(m[1]), "."), now, span); ok && t.After(now) {
			return t, true
		}
	}
	return time.Time{}, false
}

// PruneClaudeSaid drops from m what is over at now: an account's whole
// entry and each family's on their own, and the account once nothing of
// it stands.
func PruneClaudeSaid(m map[string]Said, now time.Time) {
	for k, v := range m {
		for f, e := range v.Models {
			if !e.Until.After(now) {
				delete(v.Models, f)
			}
		}
		if len(v.Models) == 0 {
			v.Models = nil
		}
		if !v.Until.After(now) {
			v.Until, v.Said = time.Time{}, ""
		}
		if v.Until.IsZero() && v.Models == nil {
			delete(m, k)
			continue
		}
		m[k] = v
	}
}

// SaidCache is claude-limits.json as the gateway last read it, for
// ClaudeModelOutUntil, which every request's plan of a Claude account
// asks: read again once a second at most, and at once after this magpie
// writes it.
var SaidCache struct {
	sync.Mutex
	At  time.Time
	Mod time.Time
	N   int64
	M   map[string]Said
}

// SaidCacheFor is how long the gateway goes by the file it read
// before it looks at it again.
const SaidCacheFor = time.Second

// StaleDefault is the shortest window a Claude account has (its 5
// hours), for a reading that kept no window's span.
const StaleDefault = 5 * time.Hour

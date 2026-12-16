package claude

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/claude"
)

// ControlWait is how long Claude Code may take to answer a control
// request; TuiInitWait the interactive mode's helper its initialize: as
// long as Claude Code may take to show its prompt, with ControlWait's
// room twice over.
var (
	ControlWait = 10 * time.Second
	TuiInitWait = claudetui.ReadyWait + 2*ControlWait
)

// ControlUnanswered is a control request Claude Code took and didn't
// answer in time.
type ControlUnanswered struct{ What string }

func (e *ControlUnanswered) Error() string { return "Claude Code has not " + e.What }

// RewindLongest is how long Claude Code may take to answer a rewind
// before its run is let go.
var RewindLongest = 10 * time.Second

// ControlReply is Claude Code's control_response to a control request.
type ControlReply struct {
	Subtype   string `json:"subtype"`
	RequestID string `json:"request_id"`
	Error     string `json:"error"`
	Response  struct {
		Rewound bool `json:"rewound"`
		// the interactive mode's screen, row by row, answering a look at
		// it (claudetui.ScreenRequest)
		Rows []string `json:"rows"`
	} `json:"response"`
}

// Looked says a control_response answers a look at the screen (screen).
func Looked(raw json.RawMessage) bool {
	var reply struct {
		RequestID string `json:"request_id"`
	}
	return json.Unmarshal(raw, &reply) == nil && strings.HasPrefix(reply.RequestID, ScreenPrefix)
}

// NoAnswer is the error of a turn Claude Code ended with no message:
// what it said in its own words, else its result's, else that it said
// nothing.
func NoAnswer(said, result string) string {
	why := "Claude Code ended the turn without an answer"
	for _, w := range []string{said, strings.TrimSpace(result)} {
		if len(w) > 300 {
			w = strings.ToValidUTF8(w[:300], "") + "…"
		}
		if w != "" {
			return why + ": " + w
		}
	}
	return why + ", and said nothing of why"
}

// UnstreamedQuiet is how long a message told in whole messages is taken
// as whole once none of its blocks come: Claude Code writes them all at
// once.
var UnstreamedQuiet = 300 * time.Millisecond

// CallFirst is how long a call of a client's tool in Claude Code's
// interactive mode waits for its message in the transcript before the call
// tells the client itself (readOutput). A message written before its call
// was read 118 to 162ms after the call came in (8 calls on a real account),
// so half a second leaves it room and makes a late message cost half as
// long as it did at 1s.
var CallFirst = 500 * time.Millisecond

// StatusWait is how long after CallFirst a call told by itself waits for
// Claude Code's status line to say what its message cost, once the status
// line has said anything (claudetui's status).
var StatusWait = 1500 * time.Millisecond

// SameMessageGap is how soon after a call's result Claude Code makes a
// call of the same message: at once, as it runs a message's calls one at
// a time. The next message's call waits for a round trip to Anthropic.
var SameMessageGap = time.Second

// Limits are the allowance windows a rate_limit_event's info tells:
// each of its unifiedWindows, and the one it is about, when that says how
// much is used or that it turned the request away. A window's status is
// its own (Claude Code tells a unified window's from its
// anthropic-ratelimit-unified-<window>-status header); the window the info
// is about (rateLimitType, Anthropic's representative claim) has the
// info's status when it tells none of its own, as that status is the
// claim's.
func Limits(raw json.RawMessage) []claude.Limit {
	type window struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    int64   `json:"resetsAt"`
		Status      string  `json:"status"`
	}
	var info struct {
		Status         string            `json:"status"`
		RateLimitType  string            `json:"rateLimitType"`
		Utilization    *float64          `json:"utilization"`
		ResetsAt       int64             `json:"resetsAt"`
		UnifiedWindows map[string]window `json:"unifiedWindows"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return nil
	}
	var out []claude.Limit
	for kind, w := range info.UnifiedWindows {
		st := claude.LimitStatus(w.Status)
		if st == "" && kind == info.RateLimitType {
			st = claude.LimitStatus(info.Status)
		}
		out = append(out, claude.Limit{Kind: kind, Used: w.Utilization, ResetsAt: w.ResetsAt, Status: st})
	}
	if _, told := info.UnifiedWindows[info.RateLimitType]; !told && info.RateLimitType != "" {
		st := claude.LimitStatus(info.Status)
		switch {
		case info.Utilization != nil:
			out = append(out, claude.Limit{Kind: info.RateLimitType, Used: *info.Utilization, ResetsAt: info.ResetsAt, Status: st})
		case info.Status == "rejected":
			out = append(out, claude.Limit{Kind: info.RateLimitType, Used: 1, ResetsAt: info.ResetsAt, Status: st})
		}
	}
	return out
}

// UsingOverage is a rate_limit_event's isUsingOverage, nil when the
// event did not say.
func UsingOverage(raw json.RawMessage) *bool {
	var info struct {
		UsingOverage *bool `json:"isUsingOverage"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return nil
	}
	return info.UsingOverage
}

// RejectedTill is when the limit a rate_limit_event's info says turned the
// request away renews: its resetsAt, when it is rejected and the time is
// still to come. Zero otherwise: one that only reports what is used says
// nothing of a refusal.
func RejectedTill(raw json.RawMessage, now time.Time) time.Time {
	var info struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
	}
	if json.Unmarshal(raw, &info) != nil || info.Status != "rejected" || info.ResetsAt <= 0 {
		return time.Time{}
	}
	if t := time.Unix(info.ResetsAt, 0); t.After(now) {
		return t
	}
	return time.Time{}
}

// CLISchema is a schema as Claude Code's --json-schema takes it: without
// its root $schema. Claude Code checks the schema with Ajv's default
// class, which knows draft-07's meta-schema alone, and exits "no schema
// with key or ref" over any other a schema names, as Codex's titles name
// draft 2020-12 (zod's toJSONSchema), before it reads its input (#3036).
// Without it the schema is read as draft-07. The rest is kept as written:
// $id, $defs and a $schema below the root pass Ajv as they are.
func CLISchema(raw json.RawMessage) json.RawMessage {
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil {
		return raw
	}
	if _, ok := root["$schema"]; !ok {
		return raw
	}
	delete(root, "$schema")
	out, err := json.Marshal(root)
	if err != nil {
		return raw
	}
	return out
}

// CLISchemaWords are how Claude Code exits over the --json-schema it was
// given, before it reads its input: not JSON, not an object, or a schema
// its Ajv won't compile ("strict mode: unknown keyword" for one only a
// later draft has).
var CLISchemaWords = lazyre.New(`--json-schema (is not a valid JSON Schema|is not valid JSON|must be a JSON object)`)

// CLISchemaRefused is a run's Claude Code ending over the request's schema:
// it ends the same for the same schema on every account and every try,
// so it is the request's 400, neither asked again nor of the next
// account, and no account rests for it (#3036: asked three times).
type CLISchemaRefused struct{ Msg string }

func (e *CLISchemaRefused) Error() string { return e.Msg }

// Unscreened is a run's stderr without the interactive helper's rows of
// Claude Code's screen ("claude-tui: screen| "), which go to the log
// (lockedWriter) but never into a failure's tail: the screen holds the
// prompt and the transcript, the user's own words, and a 502's tail was a
// diff the user had pasted (alien_jambob on X).
func Unscreened(said string) string {
	if !strings.Contains(said, tuiScreenRow) {
		return said
	}
	var b strings.Builder
	for line := range strings.Lines(said) {
		if !strings.HasPrefix(line, tuiScreenRow) {
			b.WriteString(line)
		}
	}
	return b.String()
}

// tuiScreenRow begins each row of Claude Code's screen the interactive
// helper writes on its stderr as it ends (claudetui's say).
const tuiScreenRow = "claude-tui: screen| "

// ClipTail is s's last n bytes at most, cut at a rune, "…" before them
// where some went.
func ClipTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return "…" + s[i:]
}

// OutputDrain is how long the run's output is read once Claude Code has
// exited and its group been ended: a process that left the group may
// still hold the pipes, and is not waited for longer.
var OutputDrain = 2 * time.Second

// StopGrace is how long Claude Code is given to clean up after it is asked
// to end, before its tree is killed: it removes an OAuth refresh lock it
// holds as it exits, which a SIGKILL left for the next requests to wait on
// (#2195). Claude Code 2.1.299 exits within half a second of SIGTERM.
const StopGrace = 5 * time.Second

var ClosedChan = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// LostRun is a run that had a conversation and ended: when, and why.
type LostRun struct {
	At  time.Time
	Why string
}

// LostMost is how many ended runs' reasons are kept for the log, by
// conversation and by tool call.
const LostMost = 64

// KeepLost keeps l in m under key, the oldest let go past most (b.mu held).
func KeepLost(m map[string]LostRun, key string, l LostRun, most int) {
	for len(m) >= most {
		oldest := ""
		for k, o := range m {
			if oldest == "" || o.At.Before(m[oldest].At) {
				oldest = k
			}
		}
		delete(m, oldest)
	}
	m[key] = l
}

// RatelimitWindows are the windows Claude Code reads from
// anthropic-ratelimit-unified-<window>-*, by the kind it names them in its
// rate_limit_event.
var RatelimitWindows = map[string]string{
	"five_hour":                  "5h",
	"seven_day":                  "7d",
	"seven_day_overage_included": "7d_oi",
}

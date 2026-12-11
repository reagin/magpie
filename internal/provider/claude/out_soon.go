package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// LookEvery is how often Claude's sign-in is looked at between
// KeepOnAnAccountWithRoom's full looks, while it has an account to move to.
// A var so tests can say.
var LookEvery = time.Minute

// NearOutWait is how long after a /usage run the next unasked one is
// due while the account Claude Code is on is near out, in place of
// claudeUsageWait.
const NearOutWait = time.Minute

// LimitHit is when Claude Code last wrote a rate_limit refusal into
// one of its sessions, as unix nanoseconds (zero: none seen).
var LimitHit atomic.Int64

// LimitHitAfter says Claude Code was refused for its limit after t.
func LimitHitAfter(t time.Time) bool {
	n := LimitHit.Load()
	return n != 0 && time.Unix(0, n).After(t)
}

// Transcripts is where scanClaudeLimits got to: the sessions written
// to are read on from where the last scan stopped, so each line is read
// once.
var Transcripts struct {
	sync.Mutex
	Started bool
	Gen     uint32                // the scan's, marking the sessions it found
	Off     map[string]*SessionAt // by session path
	Path    []byte                // room for the path of the session looked up
	Line    []byte                // room for a line longer than the reader's
}

// SessionAt is how far a session was read, and the scan that last found
// it.
type SessionAt struct {
	At  int64
	Gen uint32
}

// claudeScanTail is the most of one session read by one scan: a refusal is
// the last line Claude Code writes, and a session that grew more than this
// since is read from its end.
const claudeScanTail = 1 << 20

// LineKept is the most room for a line kept between scans: a scan
// can read a line of up to claudeScanTail.
const LineKept = 64 << 10

// ScanClaudeSession reads path from from to size for rate_limit refusals,
// and answers where it got to: the end of its last whole line, so a line
// still being written is read whole next time. A line longer than the
// reader's buffer is put together in *room.
func ScanClaudeSession(path string, from, size int64, room *[]byte) int64 {
	if size < from {
		from = 0 // written over
	}
	start := max(from, size-claudeScanTail)
	f, err := os.Open(path)
	if err != nil {
		return from
	}
	defer f.Close()
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return from
	}
	r := bufio.NewReader(io.LimitReader(f, size-start))
	pos := start
	if start > from {
		// started mid-line: what is before the first newline is cut
		skipped, err := claudeLine(r, room)
		pos += int64(len(skipped))
		if err != nil {
			return size // all one line not ended, longer than any refusal
		}
	}
	for {
		line, err := claudeLine(r, room)
		if err != nil {
			return pos // the rest is a line not yet ended
		}
		pos += int64(len(line))
		NoteClaudeModel(line)
		noteClaudeRefusal(line)
	}
}

// claudeLine is r's next line, with its newline, as ReadBytes has it, but
// in r's buffer or *room rather than made new: valid until the next call.
func claudeLine(r *bufio.Reader, room *[]byte) ([]byte, error) {
	b, err := r.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return b, err
	}
	l := append((*room)[:0], b...)
	for err == bufio.ErrBufferFull {
		b, err = r.ReadSlice('\n')
		l = append(l, b...)
	}
	*room = l
	return l, err
}

// OnModels is the model families Claude Code answered on lately, by
// the latest time the scan read one of its replies on each ("fable":
// "message":{"model":"claude-fable-5-1",…}): what claudeOnFamilies says
// Claude Code is on, every session counted, as two sessions on two models
// both stop on an account one of them is out for.
var OnModels struct {
	sync.Mutex
	At map[string]time.Time
}

// OnRecent is how long a model Claude Code answered on counts as one
// it is on.
const OnRecent = time.Hour

// claudeReplyModel is what marks a line of Claude Code's that names the
// model it answered on, cheaply found before it is read.
var claudeReplyModel = []byte(`"model":"`)

// NoteClaudeModel keeps the family of the model line, a reply Claude Code
// wrote, was answered on, by the line's own time. A refusal's is
// "<synthetic>", no family.
func NoteClaudeModel(line []byte) {
	if !bytes.Contains(line, []byte(`"type":"assistant"`)) {
		return
	}
	i := bytes.Index(line, claudeReplyModel)
	if i < 0 {
		return
	}
	rest := line[i+len(claudeReplyModel):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 || j > 200 {
		return
	}
	family := ClaudeModelFamily(string(rest[:j]))
	if family == "" {
		return
	}
	at := time.Now()
	if k := bytes.Index(line, []byte(`"timestamp":"`)); k >= 0 {
		ts := line[k+len(`"timestamp":"`):]
		if e := bytes.IndexByte(ts, '"'); e > 0 && e < 64 {
			if t, err := time.Parse(time.RFC3339Nano, string(ts[:e])); err == nil {
				at = t
			}
		}
	}
	c := &OnModels
	c.Lock()
	if c.At == nil {
		c.At = map[string]time.Time{}
	}
	if at.After(c.At[family]) {
		c.At[family] = at
	}
	c.Unlock()
}

// claudeRefusal is what marks a line Claude Code writes for a refusal for
// the account's limit ("You've hit your session limit"), cheaply found
// before it is parsed.
var claudeRefusal = []byte(`"rate_limit"`)

// noteClaudeRefusal keeps the time of line in LimitHit when it is
// Claude Code's own message for a rate_limit refusal.
func noteClaudeRefusal(line []byte) {
	if !bytes.Contains(line, claudeRefusal) {
		return
	}
	var m struct {
		Error     string `json:"error"`
		APIError  bool   `json:"isApiErrorMessage"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
		Quota  RefusalQuota `json:"quotaLimits"`
		Params struct {
			Info RefusalQuota `json:"rate_limit_info"`
		} `json:"apiErrorParams"`
	}
	if json.Unmarshal(line, &m) != nil || m.Error != "rate_limit" || !m.APIError {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, m.Timestamp)
	if err != nil {
		at = time.Now()
	}
	var said string
	for _, c := range m.Message.Content {
		if c.Type == "text" && c.Text != "" {
			said = c.Text
			break
		}
	}
	q := m.Quota
	if q.ResetsAt == 0 && q.Type == "" {
		q = m.Params.Info
	}
	Refused.Lock()
	if at.After(Refused.At) {
		Refused.At, Refused.Said, Refused.Until, Refused.Kept = at, said, RefusalUntil(q, said, at), false
		Refused.Family = LimitFamily(q.Type, said)
	}
	Refused.Unlock()
	for {
		was := LimitHit.Load()
		if at.UnixNano() <= was || LimitHit.CompareAndSwap(was, at.UnixNano()) {
			return
		}
	}
}

// RefusalQuota is what Claude Code keeps of the limit a refusal
// was for: its quotaLimits, or apiErrorParams' rate_limit_info, as
// Anthropic's unified headers had it ("seven_day", resetsAt in unix
// seconds).
type RefusalQuota struct {
	Status   string `json:"status"`
	ResetsAt int64  `json:"resetsAt"`
	Type     string `json:"rateLimitType"`
}

// Refused is the latest refusal the scan read: when, until when it
// says the account is out (RefusalUntil), its words, and whether it
// was kept for the account Claude Code was on (keepClaudeRefusal).
var Refused struct {
	sync.Mutex
	At, Until time.Time
	Said      string
	Kept      bool
	// family is the one model family the refusal was for
	// (LimitFamily: seven_day_overage_included, "your Fable
	// limit"); empty for the whole account
	Family string
}

// RefusalUntil is until when the refusal at at says the account is
// out: the reset Anthropic named (resetsAt), else the one its words name
// ("· resets Nov 12 at 2pm (Asia/Shanghai)"), else as long as the window
// it named can be out from at, five hours for the 5-hour one and a day
// for any other, where a week guessed would write the account off for
// longer than it may be out; else SaidUnknownFor. A reading of the
// account that comes out well since (clearClaudeSaid) ends it sooner.
func RefusalUntil(q RefusalQuota, said string, at time.Time) time.Time {
	if q.ResetsAt > 0 {
		if t := time.Unix(q.ResetsAt, 0); t.After(at) {
			return t
		}
	}
	if t, ok := claudeSaidResetAt(said, at); ok {
		return t
	}
	switch {
	case q.Type == "five_hour":
		return at.Add(5 * time.Hour)
	case q.Type != "":
		return at.Add(24 * time.Hour)
	}
	return at.Add(SaidUnknownFor)
}

// SwitchSettles is how long after the switch found Claude Code on an
// account a refusal may still be the account it was on before: a Claude
// Code already running reads its sign-in again only every half minute,
// and a request it sent before is answered after.
const SwitchSettles = time.Minute

// On is the account the switch last found Claude Code on, and since
// when: a refusal Claude Code wrote before is another account's.
var On struct {
	sync.Mutex
	User  string
	Since time.Time
}

// OnSince is since when the switch has found Claude Code on user,
// now when it finds it there first.
func OnSince(user string, now time.Time) time.Time {
	On.Lock()
	defer On.Unlock()
	if On.Since.IsZero() || !strings.EqualFold(On.User, user) {
		On.User, On.Since = user, now
	}
	return On.Since
}

// LimitSaid is Claude Code's own word that the account is out:
// "You've hit your session limit", "… weekly limit", "… Fable limit for
// this week", "… limit · resets 5pm" (2.1.327 builds it as "You've hit
// your " and the window's words), and the older "usage limit reached".
var LimitSaid = lazyre.New(`(?i)(?:hit|reached) your (?:[\w.-]+ ){0,3}limit|\b(?:session|weekly|usage) limit (?:reached|hit)`)

// FamilyStops says a limit of family (empty: the whole account's)
// stops Claude Code on the families fams (nil: not known, so it does).
func FamilyStops(family string, fams []string) bool {
	return family == "" || fams == nil || slices.Contains(fams, family)
}

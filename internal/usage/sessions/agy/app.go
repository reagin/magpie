package agy

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// AppDir is the Antigravity app's data folder,
// ~/.gemini/antigravity.
func AppDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity")
}

// InsidersDir is the Insiders app's separate data folder.
func InsidersDir() string {
	return filepath.Join(filepath.Dir(AppDir()), "antigravity-insiders")
}

// Conversations is the folder of the app's conversation databases.
func Conversations() string {
	return filepath.Join(AppDir(), "conversations")
}

// TranscriptPath is the plain-text transcript of the conversation
// whose database is db: brain/<id>/.system_generated/logs/transcript_full.jsonl
// in the same data folder (stable's, Insiders' or a WSL distro's), as
// Antigravity 2.30 writes it. Its size and time are the session file's
// too (antigravityFilesIn), so a step it adds reads the session again.
func TranscriptPath(db string) string {
	id := strings.TrimSuffix(filepath.Base(db), ".db")
	return filepath.Join(filepath.Dir(filepath.Dir(db)), "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
}

// AppCall is one model call of a conversation.
type AppCall struct {
	Step     int64
	At       time.Time
	Model    string
	Tokens   store.Tokens
	Response string
	// began, first and ended: the step's start, first content and end
	// (StepTimesOf); a response's later step keeps its first step's
	// start and first content
	Began, First, Ended time.Time
}

// StepTimes is how long a model's step took from its start: to its first
// content (ttft) and to its end (millis), in ms; 0 for what isn't known.
type StepTimes struct{ Ttft, Millis int64 }

// StepTimesOf reads a step's times from its metadata: 1 its start, 6 its
// first content, 7 its model's end. A time before the start, or a first
// content after the end, is not known.
func StepTimesOf(b []byte) StepTimes {
	var start, first, end time.Time
	_ = PbWalk(b, func(num int, v uint64, d []byte) {
		if d == nil {
			return
		}
		switch num {
		case 1:
			start = pbTime(d)
		case 6:
			first = pbTime(d)
		case 7:
			end = pbTime(d)
		}
	})
	return TimesFrom(start, first, end)
}

// TimesFrom is StepTimes from a call's start, first content and end.
func TimesFrom(start, first, end time.Time) StepTimes {
	var t StepTimes
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return t
	}
	t.Millis = max(end.Sub(start).Milliseconds(), 1)
	if !first.IsZero() && !first.Before(start) && !first.After(end) {
		t.Ttft = max(first.Sub(start).Milliseconds(), 1)
	}
	return t
}

// errAgApp is a protobuf that can't be read.
var errAgApp = errors.New("antigravity: unreadable metadata")

// AppStep is a step's model call and its generator, ok when the step is
// a model's call with tokens and a time.
func AppStep(b []byte) (c AppCall, gen int64, ok bool) {
	var usage []byte
	err := PbWalk(b, func(num int, v uint64, d []byte) {
		switch num {
		case 1:
			if d != nil {
				c.At = pbTime(d)
				c.Began = c.At
			}
		case 6:
			if d != nil {
				c.First = pbTime(d)
			}
		case 7:
			if d != nil {
				c.Ended = pbTime(d)
			}
		case 9:
			usage = d
		case 20:
			_ = PbWalk(d, func(n int, v uint64, d []byte) {
				if n == 3 && d == nil {
					gen = int64(v)
				}
			})
		}
	})
	if err != nil || usage == nil || c.At.IsZero() {
		return c, 0, false
	}
	if PbWalk(usage, func(num int, v uint64, d []byte) {
		if d == nil {
			switch num {
			case 2:
				c.Tokens.Input = int(v)
			case 3:
				c.Tokens.Output = int(v)
			case 4:
				c.Tokens.CacheWrite = int(v)
			case 5:
				c.Tokens.CacheRead = int(v)
			}
		} else if num == 11 {
			c.Response = string(d)
		}
	}) != nil || c.Tokens.Zero() {
		return c, 0, false
	}
	return c, gen, true
}

// AppModel is the model a generator's message names: its field 19, else
// 21, else 22.
func AppModel(b []byte) string {
	var named [3]string
	_ = PbWalk(b, func(num int, v uint64, d []byte) {
		if num != 1 || d == nil {
			return
		}
		_ = PbWalk(d, func(n int, v uint64, d []byte) {
			if d == nil {
				return
			}
			switch n {
			case 19:
				named[0] = strings.TrimSpace(string(d))
			case 21:
				named[1] = strings.TrimSpace(string(d))
			case 22:
				named[2] = strings.TrimSpace(string(d))
			}
		})
	})
	for _, m := range named {
		if m != "" && len(m) <= 200 {
			if base, ok := GeminiDeployment(m); ok {
				return base
			}
			return m
		}
	}
	return ""
}

// GeminiDeployment is the Gemini model a Google deployment's name stands
// for, and whether m is such a name: a gemini-* id with one letter after
// its last hyphen. Google names the deployment serving gemini-3.8-flash
// "gemini-3.8-flash-n" (the owner's real Antigravity account, b2432754e)
// and the one serving gemini-4-argon "gemini-4-argon-d" (oioio's
// Antigravity database, 11-06): ids no request can ask for, which are that
// model, at its price. No Gemini model's own id ends in a lone letter
// (-lite, -nano, -pro, -001 and -exp are longer), and other makers' ids
// are left as written.
func GeminiDeployment(m string) (string, bool) {
	i := strings.LastIndexByte(m, '-')
	if i < 0 || len(m)-i != 2 || m[i+1] < 'a' || m[i+1] > 'z' {
		return m, false
	}
	base := m[:i]
	if !strings.HasPrefix(base, "gemini-") || len(base) == len("gemini-") {
		return m, false
	}
	return base, true
}

// pbTime is a google.protobuf.Timestamp, zero when it has no seconds.
func pbTime(b []byte) time.Time {
	var sec, nanos uint64
	_ = PbWalk(b, func(num int, v uint64, d []byte) {
		switch {
		case d != nil:
		case num == 1:
			sec = v
		case num == 2:
			nanos = v
		}
	})
	if sec == 0 || sec > 1<<40 || nanos >= 1e9 {
		return time.Time{}
	}
	return time.Unix(int64(sec), int64(nanos))
}

// PbWalk walks a protobuf message's fields, handing each to field: a
// varint's value, or a length-delimited field's bytes (non-nil). Fixed-width
// fields are skipped.
func PbWalk(b []byte, field func(num int, v uint64, d []byte)) error {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag>>3 == 0 {
			return errAgApp
		}
		b = b[n:]
		num := int(tag >> 3)
		switch tag & 7 {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return errAgApp
			}
			b = b[n:]
			field(num, v, nil)
		case 1:
			if len(b) < 8 {
				return errAgApp
			}
			b = b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return errAgApp
			}
			field(num, 0, b[n:n+int(l)])
			b = b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return errAgApp
			}
			b = b[4:]
		default:
			return errAgApp
		}
	}
	return nil
}

// Usage gives a listing adjusted copies of the parses that hold a
// shared call. As in callsFor, the earliest file by modification time, then
// path, counts the response. Keep each original parse so a vanished copy can
// give ownership back to the remaining file without a reparse.
func Usage(files []store.File) []store.File {
	var indices []int
	for i, f := range files {
		if f.Agent == "antigravity" {
			if st := store.Cache[f.Path]; st != nil && len(st.More().AntigravityCalls) != 0 {
				indices = append(indices, i)
			}
		}
	}
	if len(indices) < 2 {
		return files
	}
	slices.SortFunc(indices, func(i, j int) int {
		a, b := files[i], files[j]
		return cmp.Or(a.Mod.Compare(b.Mod), strings.Compare(a.Path, b.Path))
	})
	seen := map[string]bool{}
	var out []store.File
	for _, i := range indices {
		st := store.Cache[files[i].Path]
		var adjusted *store.State
		for _, call := range st.More().AntigravityCalls {
			if !seen[call.ID] {
				seen[call.ID] = true
				continue
			}
			if call.Tokens.Zero() {
				continue
			}
			if adjusted == nil {
				adjusted = st.Clone()
			}
			adjusted.UnuseAt(call.Time, call.Model, call.Tokens)
			if adjusted.Models.Of(call.Model).Zero() {
				adjusted.Models.Del(call.Model)
			}
		}
		if adjusted != nil {
			if out == nil {
				out = slices.Clone(files)
			}
			out[i].W().AntigravityUsage = adjusted
		}
	}
	if out == nil {
		return files
	}
	return out
}

// AppModelOr is the model a call is counted under: its generator's, else
// the agent's own name.
func AppModelOr(m string) string {
	if m == "" {
		return "antigravity"
	}
	return m
}

// CallID is the id a call counts once by over every file
// (callsFor, and the Usage page's visibleLocal, keep the first file's
// call of an id). A call whose step names the vendor's response id is
// that response, whichever conversation's database holds it: a
// subagent's call is written in its own database and in its parent's,
// each under its own step, and was counted once for each
// (Taytay_19891213 on X: 728 calls in a day where 424 were made).
// antigravityRead already reads one response's steps in one database as
// one call. A step with no response id is its own conversation's step.
// Insiders' ids stay apart from stable's, as its sessions do
// (antigravityInsiders).
func CallID(session string, c AppCall) string {
	if c.Response == "" {
		return "antigravity:" + session + ":" + strconv.FormatInt(c.Step, 10)
	}
	store := ""
	if strings.HasPrefix(session, "insiders-") {
		store = "insiders-"
	}
	return "antigravity:" + store + "response:" + c.Response
}

// AppTranscript reads the conversation whose database is db from
// its transcript, as agy's; ErrNoTranscript when the app wrote none.
func AppTranscript(db string, keep func([]byte) bool, add func(bool, store.Part) bool) error {
	p := TranscriptPath(db)
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return store.ErrNoTranscript
	}
	return Transcript(p, keep, add)
}

// ToolUse counts the tools and skills of the transcript at path (the
// app's own, as agy writes it: its language server is agy's) on s: each
// model step's tool calls and the skills they read (agy.Tools), and the
// skills a prompt calls up (agy.AskedSkills). A step written again counts
// once. No transcript (an app before 2.30) counts none.
func ToolUse(s *store.State, path string) {
	seen := map[int]bool{}
	store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		var l Line
		if json.Unmarshal(b, &l) != nil || l.Step == nil || seen[*l.Step] {
			return true
		}
		at, err := time.Parse(time.RFC3339Nano, l.CreatedAt)
		if err != nil {
			return true
		}
		seen[*l.Step] = true
		switch {
		case l.Source == "USER_EXPLICIT" && l.Type == "USER_INPUT":
			for _, k := range AskedSkills(l.Content) {
				s.Tool(at, "", k)
			}
		case l.Source == "MODEL" && l.Type == "PLANNER_RESPONSE":
			Tools(s, at, l)
		}
		return true
	})
}

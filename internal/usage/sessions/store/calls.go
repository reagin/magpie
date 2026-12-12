package store

import (
	"crypto/sha256"
	"io"
	"maps"
	"os"
	"sync"
	"time"
)

// Call is one model call as an agent's own session file records it.
type Call struct {
	ResponseID string    `json:"response_id,omitempty"`
	Time       time.Time `json:"t"`
	Agent      string    `json:"agent"`   // claude (Claude Code's CLI), claude-desktop (Desktop's Code tab and Cowork), codex
	Session    string    `json:"session"` // the id the agent sends the gateway as its session header
	ThreadID   string    `json:"thread_id,omitempty"`
	Model      string    `json:"model"` // the model the file names: for Claude, the one the vendor answered
	// Requested: the model Claude Code was running as (its identity note) when it made
	// the call, as it was asked for: claude-opus-5[1m] for claude-opus-5 with the long context
	Requested string `json:"requested,omitempty"`
	Tokens
	Reasoning int    `json:"reasoning,omitempty"`  // Codex: inside Output already
	Effort    string `json:"effort,omitempty"`     // the thinking effort: Codex's, of the turn; Claude's, of the line
	RequestID string `json:"request_id,omitempty"` // Claude's
	// Codex's session metadata identifies its configured provider and creator.
	// These identify the historical session, not whichever account is signed in now.
	Upstream  string `json:"upstream,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	// Credits: what the call cost in its plan's own credits, as the file
	// says (Qoder's, which writes no tokens of its own models)
	Credits   *float64 `json:"credits,omitempty"`
	Error     string   `json:"error,omitempty"`      // Claude: the API error's kind (rate_limit, server_error …); such a call has no tokens
	ErrorText string   `json:"error_text,omitempty"` // its message, the first 400 characters
	// Codex: the turn's own figures, set only when the turn made just this call
	TTFT int64 `json:"ttft_ms,omitempty"`
	// Compaction is Codex's explicit marker that this response compacted the context.
	Compaction bool `json:"compaction,omitempty"`
	// Millis: how long the call took. Codex's, of a turn that made this call alone, is what
	// it says; the rest are told from the file's times, the call's last line less the line
	// that asked for it (a prompt, a tool's result), and so a little more or less than it was
	Millis int64 `json:"ms,omitempty"`
	// Compact: how long a compaction of the context kept the agent waiting, in ms.
	// Codex's is on the compaction's own call (its Millis); Claude Code's is the
	// durationMs its compact_boundary line says, on the first call after it
	Compact int64  `json:"compact_ms,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	// Where the call is in its file, for reading what was said in it (ContentOf): the file,
	// from where what it was asked began — after the reply before it — to where it ended,
	// and for Claude Code the id of its message
	File string `json:"file,omitempty"`
	From int64  `json:"from,omitempty"`
	To   int64  `json:"to,omitempty"`
	Msg  string `json:"msg,omitempty"`
}

// headLen is how much of a file's start is kept to know it again.
const headLen = 256

// HeadOf is the start of a file.
func HeadOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, headLen)
	n, _ := io.ReadFull(f, b)
	return string(b[:n])
}

func SameHead(head string, hash Digest, size int) bool {
	return size >= 0 && len(head) >= size && HeadDigest(head[:size]) == hash
}

// PrefixHash checks distributed windows of the indexed prefix. Small files
// are checked in full.
// Rewrites outside the sampled windows can go undetected; appends cost at most
// 64 KiB of reads per fingerprint regardless of the session's length.
func PrefixHash(path string, n int64) Digest {
	f, err := os.Open(path)
	if err != nil {
		return Digest{}
	}
	defer f.Close()
	h := sha256.New()
	const window, samples = int64(4096), int64(16)
	// io.CopyN made a 32 KB buffer each call, and each of the 16 samples
	// of a long file: 0.8 GB of a cold start's first 2 minutes.
	buf := hashBufs.Get().(*[window * samples]byte)
	defer hashBufs.Put(buf)
	if n <= window*samples {
		if _, err = io.ReadFull(f, buf[:n]); err != nil {
			return Digest{}
		}
		h.Write(buf[:n])
	} else {
		for i := int64(0); i < samples; i++ {
			off := (n - window) * i / (samples - 1)
			// A full window may come back with io.EOF at the file's end.
			if k, _ := f.ReadAt(buf[:window], off); int64(k) < window {
				return Digest{}
			}
			h.Write(buf[:window])
		}
	}
	return Digest(h.Sum(nil)[:16])
}

var hashBufs = sync.Pool{New: func() any { return new([64 << 10]byte) }}

// CallFile is what one file's read has come to: the calls found in it, and
// what it takes to read on from off.
type CallFile struct {
	Claude      *ClaudeUsageState
	ContentHash Digest
	Dirty       map[int]bool
	// readSize is the size of the file being read (prepareCalls), for
	// growCalls
	ReadSize int64
	// oldFrames: read from a frame an older magpie wrote, of more than
	// framePatches or in gob, from a shard of its own (loadCalls)
	OldFrames bool
	Size      int64
	Mod       int64  // unix nanoseconds
	Off       int64  // after the last whole line read
	Head      Digest // of the prefix, to tell one replaced from one grown
	HeadSize  int
	Path      string
	Calls     []Call
	Agent     string
	// where the line being handled begins and ends, and where the last reply's did
	At, End, AsstEnd int64
	Strs             map[string]string
	// Claude Code: the session by the file's name, and each message's place in
	// calls, as its blocks are lines of their own repeating its usage
	Session string
	Msgs    map[string]int
	// and the model it runs as, when the last user line and the last reply
	// line were, and where each message's asking began: a call took from there
	// to its last line
	Requested          string
	LastUser, LastAsst time.Time
	Began              map[string]time.Time
	// how long a compaction its file told of took, for the call after it
	CompactMs int64
	// Codex
	CX *CodexRun
	// Pi and omp
	Pi *PiCarry
	// dsh
	Dsh *DshCarry
	// Grok Build
	Grok *GrokCallCarry
	// WorkBuddy, WorkBuddy AI and CodeBuddy Code
	Buddy *BuddyCallCarry
}

// CodexRun is where a rollout's read stands: what its lines have said so far.
type CodexRun struct {
	Meta                                        bool // session_meta seen
	Session, ThreadID, Cwd, Model, Effort, Turn string
	Upstream, AccountID, UserID                 string
	Usage                                       *CodexUsageState
	Contexts                                    map[string]CodexContext
	Turns                                       map[string]CodexOpen
	LastIn, LastCall                            time.Time // the last thing the model was given, and the last call's end
	// Answering is set from a call's first output item until its usage line:
	// AskedAt is what the model had last been given when the call began to
	// answer, Answered its last output item. An older rollout writes a call's
	// usage after its own tool's output, so LastIn alone would start the call
	// at that output, and the usage line's time would end it after the tool ran.
	Answering         bool
	AskedAt, Answered time.Time
	AskedTurn         string
	LastEnd           int64 // where the last call's line ended
	Timings           []CodexCallTiming
	LastIndex         int
}

// CodexOpen is a turn still open: how many calls it has made, and where the first is.
type CodexOpen struct {
	N, First             int
	Duration, FirstToken int64
	Complete             bool
}

type CodexCallTiming struct {
	Input    time.Time
	Previous int
	End      time.Time // the call's last output item when its tool's output came before its usage line; else zero, and the line's time ends it
}

type CodexContext struct {
	Model, Effort, Cwd, Upstream string
	LastIn                       time.Time
}

func (st *CallFile) Clone() *CallFile {
	c := st.CloneState()
	c.Calls = append([]Call(nil), st.Calls...)
	c.Msgs, c.Began, c.Strs = maps.Clone(st.Msgs), maps.Clone(st.Began), maps.Clone(st.Strs)
	return c
}

// CloneState is a copy of st's reading state that shares its calls, and
// their Msgs, Began and Strs. The state may be a kept continuation's
// (restoreCallContinuation), so it is copied; the calls of a file just
// read from disk have no other reader, and copying them on every change
// of a live session was 160 MB of eight Requests polls (of 3.9 GB) on
// real history.
func (st *CallFile) CloneState() *CallFile {
	c := *st
	c.Claude = st.Claude.Clone()
	if st.CX != nil {
		r := *st.CX
		r.Turns = maps.Clone(r.Turns)
		r.Usage = r.Usage.Clone()
		r.Contexts = maps.Clone(r.Contexts)
		r.Timings = append([]CodexCallTiming(nil), r.Timings...)
		c.CX = &r
	}
	if st.Pi != nil {
		p := *st.Pi
		p.Gateway = nil // read again for the next read (PiCarry)
		c.Pi = &p
	}
	if st.Dsh != nil {
		d := *st.Dsh
		if d.Tail != nil {
			t := *d.Tail
			d.Tail = &t
		}
		c.Dsh = &d
	}
	if st.Grok != nil {
		g := *st.Grok
		c.Grok = &g
	}
	if st.Buddy != nil {
		b := *st.Buddy
		b.Gateway = nil // read again for the next read (workbuddy.BuddyCallCarry)
		c.Buddy = &b
	}
	return &c
}

// Str is s kept once per file, as the calls of a file repeat a few.
func (st *CallFile) Str(s string) string {
	if s == "" {
		return ""
	}
	if v, ok := st.Strs[s]; ok {
		return v
	}
	if st.Strs == nil {
		st.Strs = map[string]string{}
	}
	st.Strs[s] = s
	return s
}

func (r *CodexRun) SaveContext() {
	if r.Contexts == nil {
		r.Contexts = map[string]CodexContext{}
	}
	r.Contexts[r.Turn] = CodexContext{r.Model, r.Effort, r.Cwd, r.Upstream, r.LastIn}
	r.Usage.Context(r.Session, r.Turn, r.Model)
}

func (st *CallFile) MarkCall(i int) {
	if st.Dirty != nil {
		st.Dirty[i] = true
	}
}

func (st *CallFile) CodexChanged(change *CodexChange) {
	if change == nil {
		return
	}
	r, v, i := st.CX, change.Value, change.Index
	context, ok := r.Contexts[v.Turn]
	if !ok {
		context = CodexContext{r.Model, r.Effort, r.Cwd, r.Upstream, r.LastIn}
	}
	threadID := v.ThreadID
	if threadID == "" && !v.ThreadIDConflict {
		threadID = r.ThreadID
	}
	c := Call{Time: v.At, Agent: "codex", Session: r.Session, ThreadID: threadID, Model: v.Model, Tokens: CodexSpent(v.Usage.Raw()), ResponseID: v.ResponseID,
		Upstream: context.Upstream, AccountID: r.AccountID, UserID: r.UserID, Reasoning: v.Usage.Reasoning, Effort: context.Effort, Compaction: v.Compaction, Cwd: context.Cwd, File: st.Path, From: r.LastEnd, To: st.End}
	if c.Session == "" {
		c.Session = r.Session
	}

	if change.Old != nil {
		// The response may arrive after the next call's content. Upgrading its
		// identity/time must not expand its physical content range into that call.
		c.From, c.To = st.Calls[i].From, min(st.Calls[i].To, st.End)
		st.Calls[i] = c
	} else {
		prev := -1
		if i > 0 && !r.LastCall.After(v.At) {
			prev = r.LastIndex
		} else {
			for j, old := range st.Calls {
				if old.Time.Before(v.At) && (prev < 0 || old.Time.After(st.Calls[prev].Time)) {
					prev = j
				}
			}
		}
		input, end := context.LastIn, time.Time{}
		if r.Answering && r.AskedTurn == v.Turn && !r.AskedAt.IsZero() {
			input = r.AskedAt
			// its own tool's output came between its answer and this line
			if r.LastIn.After(r.Answered) && !r.Answered.After(v.At) {
				end = r.Answered
			}
		}
		if input.After(v.At) {
			input = time.Time{}
		}
		r.Answering = false
		r.Timings = append(r.Timings, CodexCallTiming{input, prev, end})
		st.Calls = append(st.Calls, c)
		if r.Turns == nil {
			r.Turns = map[string]CodexOpen{}
		}
		turn := r.Turns[v.Turn]
		if turn.N == 0 {
			turn.First = i
		}
		turn.N++
		r.Turns[v.Turn] = turn
		if turn.N == 2 {
			st.codexTiming(turn.First)
		}
		if st.End > r.LastEnd {
			r.LastEnd = st.End
		}
	}
	if i == r.LastIndex || v.At.After(r.LastCall) {
		r.LastCall, r.LastIndex = v.At, i
	}
	st.codexTiming(i)
	if change.Old != nil && !change.Old.At.Equal(v.At) {
		for j, timing := range r.Timings {
			if timing.Previous == i {
				st.codexTiming(j)
			}
		}
	}
}

func (st *CallFile) codexTiming(i int) {
	r := st.CX
	c, timing := &st.Calls[i], r.Timings[i]
	asked := timing.Input
	if timing.Previous >= 0 && st.Calls[timing.Previous].Time.After(asked) {
		asked = st.Calls[timing.Previous].Time
	}
	end := c.Time
	if !timing.End.IsZero() {
		end = timing.End
	}
	c.Millis, c.TTFT = 0, 0
	if !asked.IsZero() && end.After(asked) && end.Sub(asked) < 2*time.Hour {
		c.Millis = end.Sub(asked).Milliseconds()
	}
	turn := r.Turns[r.Usage.Entries[i].Turn]
	if turn.N == 1 && turn.Complete {
		c.Millis, c.TTFT = turn.Duration, turn.FirstToken
	}
	st.CodexCompact(i)
	st.MarkCall(i)

}

// CodexCompact notes a compaction's call's time as the wait it made: Codex
// compacts by a call of its own to the model.
func (st *CallFile) CodexCompact(i int) {
	c := &st.Calls[i]
	c.Compact = 0
	if e := st.CX.Usage.Entries; i < len(e) && e[i].Compaction {
		c.Compact = c.Millis
	}
}

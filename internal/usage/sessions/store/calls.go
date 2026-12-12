package store

import (
	"crypto/sha256"
	"io"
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

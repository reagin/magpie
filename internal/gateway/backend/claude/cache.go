package claude

import (
	"net/http"

	"github.com/yetone/magpie/internal/provider"
)

// ClientCache owns the marks of an explicitly opted-in Messages request.
// Message marks stay out of conversation hashes: a running process cannot
// move them in its existing history, and reports that gap on the reply.
type ClientCache struct {
	System          []CachePoint
	Tail            string
	Count           int
	Tools           int
	Messages        int
	DroppedSystem   int
	DroppedMessages int
	SystemMarks     int // the system's marks, as the request has them
	Fresh           bool
	// pasted: the run is Claude Code's interactive mode, which is pasted
	// the words with none of their marks (claudetui's userPieces), and
	// keeps its own prompt caching (startRun): every mark but the tools'
	// is dropped
	Pasted bool
	// print: the run is claude -p though the interactive mode is on
	// (Request.tuiRefused)
	Print bool
	// kept: the run is claude -p for the marks' sake (keptByPrint)
	Kept   bool
	Report func()
}

// MarksPrintAt is how much of a request's history its client's cache
// marks keep before claude -p is cheaper than the interactive mode for it
// (keptByPrint). The interactive mode is pasted the words with no marks,
// and Claude Code marks only the end of what it is pasted, so a fresh run
// writes everything after Claude Code's own prompt again, at 2x for an
// hour's cache (about 0.1·S + 2·M a call, S its prompt and M the marked
// history). -p is counted at about twice the five-hour allowance a token,
// but keeps the client's marks, so a call reads what the last one wrote
// and writes only what is new (about 2·(0.1·(S+M) + 2·D), D the new part).
// With S ≈ 69K tokens and D ≈ 5K the two meet at M ≈ 15–20K tokens, about
// 64KB of text (#5585, #5655).
const MarksPrintAt = 64 << 10

// KeptAsPrint reports whether the run is claude -p for the marks' sake.
func (c *ClientCache) KeptAsPrint() bool {
	return c != nil && c.Kept
}

func WantsClientCache(r *http.Request, from provider.Protocol) bool {
	return from == provider.Anthropic && r.Header.Get("X-Magpie-Cache-Marks") == "client"
}

// Selected reports the mapping as soon as run selection is known. Starting
// Claude Code or waiting for its first output must not hold keepalives.
func (c *ClientCache) Selected(fresh bool) {
	if c == nil {
		return
	}
	c.Fresh = fresh
	c.Pasted = TUIOn() && !c.Print
	if c.Report != nil {
		c.Report()
	}
}

type CachePoint struct {
	End int
	TTL string
}

func CacheControlTTL(cc map[string]string) string {
	if cc["type"] != "ephemeral" {
		return ""
	}
	if cc["ttl"] == "" {
		return "5m"
	}
	return cc["ttl"]
}

func CacheMark(ttl string) map[string]string {
	return map[string]string{"type": "ephemeral", "ttl": ttl}
}

// PartMark is the mark of a client's own a rebuilt block keeps (#4571):
// the ttl the parse read off the block, or none.
func PartMark(ttl string) map[string]string {
	if ttl == "" {
		return nil
	}
	return CacheMark(ttl)
}

func ShorterTTL(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if a == "5m" || b == "5m" {
		return "5m"
	}
	return "1h"
}

// CachePrefix is immutable after launch and survives shelving. A new tail
// must fit the marks already stored in Claude Code's first user message.
type CachePrefix struct {
	Count int
	Floor string
	// ttl is how long the run's Claude Code keeps its cache, as its
	// first message's marks (claudeRunTTL); "" is a session saved before
	// it was kept, an hour's
	Ttl string
}

func (p CachePrefix) RunTTL() string {
	if p.Ttl == "" {
		return "1h"
	}
	return p.Ttl
}

func (p CachePrefix) Accepts(tail string) bool {
	return tail == "" || (p.Count < 4 && !(p.Floor == "5m" && tail == "1h"))
}

func PromptCachePrefix(blocks []map[string]any) CachePrefix {
	var p CachePrefix
	for _, b := range blocks {
		if cc, ok := b["cache_control"].(map[string]string); ok {
			p.Count++
			p.Floor = ShorterTTL(p.Floor, CacheControlTTL(cc))
		}
	}
	return p
}

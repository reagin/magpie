package opencode

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

type CarryTool struct {
	Type   string `json:"type"`
	Text   string `json:"text"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Tool   string `json:"tool"`   // OpenCode 1's name
	CallID string `json:"callID"` // OpenCode 1's id
	State  struct {
		Status  string          `json:"status"`
		Input   json.RawMessage `json:"input"`
		Output  string          `json:"output"` // OpenCode 1's
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Error json.RawMessage `json:"error"` // {type, message}, or OpenCode 1's string
	} `json:"state"`
	Synthetic bool `json:"synthetic"`
	Ignored   bool `json:"ignored"`
	// an OpenCode 1 file part
	Mime string `json:"mime"`
	URL  string `json:"url"`
}

func ToolOutput(p CarryTool) string {
	if p.State.Output != "" {
		return p.State.Output
	}
	var words []string
	for _, c := range p.State.Content {
		if c.Type == "text" {
			words = append(words, c.Text)
		}
	}
	return strings.Join(words, "\n")
}

// ErrorText is a tool's error: {type, message} in OpenCode 2, a string
// in 1.
func ErrorText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var e struct {
		Message string `json:"message"`
	}
	json.Unmarshal(raw, &e)
	return e.Message
}

var (
	Imported  = lazyre.New(`Imported session:\s*(?:\x1b\[[0-9;]*m)*(ses_[0-9A-Za-z]+)`)
	AnsiCodes = lazyre.New(`\x1b\[[0-9;]*[A-Za-z]`)
)

// IDs mints ids as OpenCode does: a prefix, the time in milliseconds
// times 0x1000 plus a count, its low 48 bits as 12 hex digits (each bit
// turned over for a session's, so the newest sorts first), then 14
// random base62 characters.
type IDs struct {
	mu    sync.Mutex
	last  int64
	count int64
}

func (g *IDs) Next(prefix string, at time.Time, descending bool) string {
	g.mu.Lock()
	now := at.UnixMilli()
	if now != g.last {
		g.last, g.count = now, 0
	}
	g.count++
	v := uint64(now)*0x1000 + uint64(g.count)
	g.mu.Unlock()
	if descending {
		v = ^v
	}
	const b62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	rnd := make([]byte, 14)
	rand.Read(rnd)
	for i := range rnd {
		rnd[i] = b62[int(rnd[i])%62]
	}
	return fmt.Sprintf("%s_%012x%s", prefix, v&0xFFFFFFFFFFFF, rnd)
}

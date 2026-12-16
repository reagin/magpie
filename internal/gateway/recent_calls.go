package gateway

import (
	"cmp"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// Call is one request the gateway handled, for the status views.
type Call struct {
	CapHeld *Weighed `json:"capHeld,omitempty"`
	// ID numbers the call in the Recent-calls ring, from 1, for the page
	// to ask for its bodies by (the ring's summary leaves them out, #1521)
	ID uint64 `json:"id,omitempty"`
	// Route: the Routing page's request (Route.ID) this call is, for it
	// to ask for the call's bodies by while the ring still has them
	Route int64     `json:"route,omitempty"`
	Time  time.Time `json:"time"`
	Agent string    `json:"agent"`         // who called, from the client's User-Agent
	Via   string    `json:"via,omitempty"` // the computer a remote magpie's request came from (AgentHeader)
	// Kind: what the agent made the call for, when it isn't its turn —
	// a Codex subagent's (callKind) — "" for a turn
	Kind string `json:"kind,omitempty"`
	// For: the request a call of magpie's own (a web search) was made for
	For *CallFor `json:"for,omitempty"`
	// Masked: what masking swapped in it, nil for nothing
	Masked   *Masked           `json:"masked,omitempty"`
	Model    string            `json:"model"`
	Provider string            `json:"provider"`
	From     provider.Protocol `json:"from"`
	To       provider.Protocol `json:"to"`
	Status   int               `json:"status"`
	Millis   int64             `json:"ms"`
	// TTFT: ms from the request to its reply's first content — text,
	// reasoning or a tool call — and FirstText to its first text, when
	// it was streamed (#196)
	TTFT      int64 `json:"ttft,omitempty"`
	FirstText int64 `json:"firstText,omitempty"`
	// FirstReasoning: ms to the reply's first sign of reasoning, streamed or sealed (a reasoning delta, a reasoning item's or thinking block's start, or a sealed one's start once its reasoning streamed), or to its request going out when the stream didn't show the reasoning being written (firstToken.reasonedFrom); 0 for none.
	FirstReasoning  int64 `json:"firstReasoning,omitempty"`
	ReasoningHidden bool  `json:"reasoningHidden,omitempty"`
	// Flow: the ms its content took to come, from where its speed is
	// counted (firstToken.flowMs): next to none for a reply that came in
	// a burst, so it tells no speed
	Flow  int64  `json:"flow,omitempty"`
	Error string `json:"error,omitempty"`
	// Canceled: the agent canceled the call before it was answered
	// (usage.CanceledBy), which the page shows as no failure
	Canceled          bool     `json:"canceled,omitempty"`
	Fallback          string   `json:"fallback,omitempty"` // providers that failed first, and why
	Usage             ir.Usage `json:"usage"`
	RequestBody       string   `json:"requestBody,omitempty"`
	ResponseBody      string   `json:"responseBody,omitempty"`
	RequestTruncated  bool     `json:"requestTruncated,omitempty"`
	ResponseTruncated bool     `json:"responseTruncated,omitempty"`
	// Archive: "<date>/<id>", where the request archive keeps the call,
	// when it was on (archive.go); wire what it keeps besides
	Archive string `json:"archive,omitempty"`
	wire    *archiveWire
	// headers: its headers both ways, as they went (wire_headers.go),
	// read masked by Headers
	headers *headerLog
	// wholeIn/wholeOut are the whole bodies for an observer that asks for
	// them uncut (the OTLP export, #538): nil leaves it to the 256 KiB
	// bodies above, which is all the Recent-calls page keeps
	wholeIn, wholeOut       []byte
	wholeInCut, wholeOutCut bool
	// maskIn: the request went as written (unredactedRoute) with masking
	// on, so an observer is handed its body masked here, not as it went
	maskIn *laterMasked
}

// Recent lists the last calls, newest first.
func (s *Server) Recent() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Call, len(s.recent))
	for i, c := range s.recent {
		out[len(s.recent)-1-i] = c
	}
	return out
}

// RouteCall is the call the Routing page's request route was, while it is
// still in the ring.
func (s *Server) RouteCall(route int64) (Call, bool) {
	hide := HidesRequestText()
	s.mu.Lock()
	defer s.mu.Unlock()
	if hide {
		s.forgetRingText()
	}
	for i := len(s.recent) - 1; i >= 0; i-- {
		if route != 0 && s.recent[i].Route == route {
			return s.recent[i], true
		}
	}
	return Call{}, false
}

// RecentCall is the call numbered id while it is still in the ring.
func (s *Server) RecentCall(id uint64) (Call, bool) {
	hide := HidesRequestText()
	s.mu.Lock()
	defer s.mu.Unlock()
	if hide {
		s.forgetRingText()
	}
	for _, c := range s.recent {
		if c.ID == id {
			return c, true
		}
	}
	return Call{}, false
}

func (s *Server) record(c Call) {
	// Whole bodies belong only to the export, never to the Recent-calls ring.
	// This is a copy: the serving call still needs them for withBodies.
	c.wholeIn, c.wholeOut = nil, nil
	c.Canceled = usage.CanceledBy(c.Status, c.Error)
	if c.wire != nil {
		c.Archive = c.wire.name
		archive(c)
		c.wire = nil
	}
	// Show request content off: the ring keeps no call's bodies, and lets
	// go of those kept before (request_text.go)
	hide := HidesRequestText()
	if hide {
		c = withoutText(c)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if hide {
		s.forgetRingText()
	}
	s.calls++
	c.ID = s.calls
	s.recent = keepRecent(s.recent, c)
	if s.debug {
		log.Printf("%s %s → %s (%s→%s) %d %dms %s", c.Model, c.Provider, c.Provider, c.From, c.To, c.Status, c.Millis, c.Error)
	} else if line, ok := failedCallLine(c, time.Now()); ok {
		log.Print(line)
	}
}

// failedCallLine is the app.log line of a call that failed: its status,
// or a 200 whose reply was cut, canceled or failed on its stream. Every
// failure was the Routing page's and the usage ledger's alone, so a
// report that came with app.log had no trace of it (wjh66 on Discord:
// Codex's "error decoding response body" after "reconnecting 5/5", and
// nothing in the log about the turns). The same failure again within
// failedLogEvery is counted, not logged again, so a client asking in a
// loop can't fill the log.
func failedCallLine(c Call, now time.Time) (string, bool) {
	if c.Status < 400 && c.Error == "" {
		return "", false
	}
	said := c.Error
	if r := []rune(said); len(r) > 300 {
		said = string(r[:300]) + "…"
	}
	key := c.Agent + "|" + c.Provider + "|" + c.Model + "|" + strconv.Itoa(c.Status) + "|" + said
	failedLog.Lock()
	defer failedLog.Unlock()
	if failedLog.last == nil {
		failedLog.last = map[string]failedSeen{}
	}
	seen := failedLog.last[key]
	if !seen.at.IsZero() && now.Sub(seen.at) < failedLogEvery {
		seen.skipped++
		failedLog.last[key] = seen
		return "", false
	}
	if len(failedLog.last) >= 256 {
		for k, v := range failedLog.last {
			if now.Sub(v.at) >= failedLogEvery {
				delete(failedLog.last, k)
			}
		}
	}
	failedLog.last[key] = failedSeen{at: now}
	agent := cmp.Or(c.Agent, "a client")
	line := fmt.Sprintf("gateway: %s's call to %s on %s failed: %d after %s: %s",
		agent, cmp.Or(c.Model, "(no model)"), cmp.Or(c.Provider, "(none)"), c.Status,
		(time.Duration(c.Millis) * time.Millisecond).Round(time.Millisecond), cmp.Or(said, "(nothing said)"))
	if seen.skipped > 0 {
		line += fmt.Sprintf(" (and %d times more like it since the last line)", seen.skipped)
	}
	return line, true
}

// failedLogEvery is how often the same failure is logged at most.
const failedLogEvery = time.Minute

type failedSeen struct {
	at      time.Time
	skipped int
}

var failedLog struct {
	sync.Mutex
	last map[string]failedSeen
}

// recentMost is how many calls the Recent-calls ring keeps.
const recentMost = 40

// keepRecent appends c to the ring and drops the oldest past recentMost,
// in place. Re-slicing the oldest off (ring[1:]) left it in the backing
// array, bodies and all, until an append outgrew the array and copied the
// ring to a new one, about twice its size: up to ~80 calls of up to
// 2×256 KiB of bodies each were kept for a page that shows 40.
func keepRecent(ring []Call, c Call) []Call {
	if len(ring) < recentMost {
		return append(ring, c)
	}
	n := copy(ring, ring[len(ring)-recentMost+1:])
	clear(ring[n:])
	ring = ring[:n]
	return append(ring, c)
}

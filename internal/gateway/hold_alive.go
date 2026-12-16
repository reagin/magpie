package gateway

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// keepHeldAfter is how long a held stream waits before its agent is first
// kept alive (keepAlive): the stream's 200, then a comment every
// keepHeldEvery. A refusal after it still goes to another account, whose
// stream follows the comments in the same response. It was holdLongest,
// 15s, and a proxy between the agent and magpie that hangs up on a
// request with nothing back for about 10s ended every turn whose vendor
// took longer to its first event: Codex on Windows sends its requests for
// 127.0.0.1 through the system proxy a Clash-style app sets, "127.*" in
// its bypass list notwithstanding (codexProxyFor), and they ended 499
// (mrten_95615 on Discord). A failure before it is still a status, its
// Retry-After with it.
var keepHeldAfter = 3 * time.Second

// heldNever is the user's KeepHeldAfter of -1: never sent early.
const heldNever = 100 * 365 * 24 * time.Hour

// heldAfterSet is keepHeldAfter, or the user's KeepHeldAfter in seconds
// (#1421, LoneFireBlossom: an agent that reads a status, not a stream's
// error, to fail over or retry itself), read once a try.
func heldAfterSet() time.Duration {
	n := settings.Shared().KeepHeldAfter
	switch {
	case n == nil || *n == 0:
		return keepHeldAfter
	case *n < 0:
		return heldNever
	}
	return time.Duration(min(*n, 3600)) * time.Second
}

// heldAfter is how long h's stream waits before its agent is kept alive:
// heldAfterSet as h was made.
func (h *holdWriter) heldAfter() time.Duration {
	if h.keepAfter > 0 {
		return h.keepAfter
	}
	return keepHeldAfter
}

// keepHeldEvery is the longest a held stream's agent goes without a
// comment once it has its 200, under keepaliveEvery: the same proxy waits
// for bytes, not for events.
var keepHeldEvery = 5 * time.Second

// keptAlive is what a request's held streams have sent its agent ahead of
// a reply: the stream's headers and SSE comments, nothing of the reply.
type keptAlive struct {
	proto provider.Protocol
	// model is the one the agent asked for, which an error sent in the
	// stream names (streamError, #3728)
	model string
	sent  bool      // the stream's 200 and headers went out
	at    time.Time // the last comment
	// told is when the agent was last sent anything of a reply, else when
	// it asked; streams, whether it asked for a stream
	told    time.Time
	streams bool
	// codex, whether Codex sent the request (fromCodex)
	codex bool
	// whole, a reply wanted only whole (codex.WantsWhole): a compaction's summary
	// ask, written into codexCompact's recorder, which Codex never reads.
	// It is never sent a 200 or a comment: once one went, a refusal after
	// it came as the stream's error, not its status, and a summary over
	// the vendor's byte cap whose fitting tries took past keepHeldAfter (a
	// 40 MB upload asked four times) failed 502 instead of being made
	// without a model (#4862)
	whole bool
	// clientEnd is when the client said it stops waiting (clientEnd),
	// zero when it said nothing
	clientEnd time.Time
	// Only opted-in Claude cache reporting can defer initial keepalives.
	// Selection releases it before process startup; expiry keeps the stream alive.
	cacheReportUntil time.Time
}

// agentQuietMost is the longest a streaming Responses agent goes with no
// event while its tries are held, one after another, and the pauses
// between them. Codex counts only events toward its stream idle timeout,
// 300s by default, not the SSE comments keepAlive sends: codex-cli 0.162
// on a server sending nothing but ": keepalive" every 2s, with
// stream_idle_timeout_ms 6000, failed "stream disconnected before
// completion: idle timeout waiting for SSE" and reconnected (fadenoob on
// Discord). Each try was held for up to holdThinking or holdLead by
// itself, so a second held try, or a group's pause (#1418), went past it.
var agentQuietMost = 4 * time.Minute

// compactsInStream says a refusal of a request too large to be taken —
// past the vendor's byte cap (413) or the model's window
// (failwords.TooLong) — goes to the agent in its stream though none was
// sent yet: Codex compacts on response.failed context_length_exceeded
// alone. Told by status, it takes a 413 for an unexpected status and a
// 400 context_length_exceeded for an invalid request, and either ends the
// turn with nothing compacted, a compaction refused the same way failing
// outright (codex-rs codex-api api_bridge.rs). Another client keeps the
// status, and so does magpie's own summary ask (whole), whose 413
// codexCompact reads as its cue to ask the conversation as text and then
// compact without a model.
func (a *keptAlive) compactsInStream(status int, msg string) bool {
	return a.codex && !a.whole && a.streams && a.proto == provider.Responses && (status == http.StatusRequestEntityTooLarge || failwords.TooLong(status, msg))
}

// tooQuiet says whether a Responses agent that has had no event of its
// reply would go agentQuietMost without one after d more.
func (a *keptAlive) tooQuiet(d time.Duration) bool {
	return a != nil && a.streams && a.proto == provider.Responses && !a.told.IsZero() && time.Since(a.told)+d >= agentQuietMost
}

// clientRoom is how long a client that said how long it waits is left,
// after a pause, for the try the pause is for to answer and the reply or
// its error to reach it.
const clientRoom = 10 * time.Second

// clientEnd is when a request's client stops waiting, from the seconds
// it named in provider.WaitHeader (a model test asking a remote magpie),
// counted from start; zero when it named none, or nothing readable.
func clientEnd(h http.Header, start time.Time) time.Time {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get(provider.WaitHeader)))
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return start.Add(time.Duration(min(n, 3600)) * time.Second)
}

// outlives says whether a pause of d, with clientRoom after it, would end
// past the time the client said it waits: its pause isn't taken, and the
// client has the error while it still waits for one (plugins#827: a
// remote magpie's model test waited 20s while the server kept its 502
// through the provider's patience, 45s and more, and the test said only
// that no answer came).
func (a *keptAlive) outlives(d time.Duration) bool {
	return a != nil && !a.clientEnd.IsZero() && time.Now().Add(d+clientRoom).After(a.clientEnd)
}

// keepAlive tells the agent of a stream held past keepHeldAfter for its
// reasoning that it goes on, every keepHeldEvery: held for up to
// holdThinking (4 minutes), the agent heard nothing at all, and Alma's
// idle timeout for a reasoning model, 240s, ended the turn first (#751). A
// comment is no event in any protocol, so another account may still answer
// after it, its stream going on in the same response (pass).
func (h *holdWriter) keepAlive() {
	a := h.alive
	// a Gemini stream has none, as geminiEncoder.keepalive: agy fails on
	// the comment ("invalid stream chunk: : keepalive", #934)
	if a == nil || a.whole || a.proto == provider.Gemini || time.Since(a.at) < min(keepaliveEvery, keepHeldEvery) {
		return
	}
	if !a.sent {
		if !a.cacheReportUntil.IsZero() {
			if time.Now().Before(a.cacheReportUntil) {
				return
			}
			a.cacheReportUntil = time.Time{}
			h.header.Del("X-Magpie-Cache-Marks-Dropped")
			h.notes.Del("X-Magpie-Cache-Marks-Dropped")
			log.Printf("claude: cache-mark report timed out before run selection; streaming without the dropped-mark header")
		}
		// the try's header is whole once it has its status (WriteHeader,
		// under mu); before, the vendor's are still being copied into it
		// from the try's goroutine, and only magpie's notes are read
		src := h.header
		if h.status == 0 {
			src = h.notes
		}
		dst := h.w.Header()
		for k, v := range src {
			if k != resetsHeader && k != refusedHeader && k != zdrHeader && k != shapeToldHeader && k != answeredThereHeader && k != keyLimitThereHeader && k != namedStatusHeader && k != "Content-Length" {
				dst[k] = slices.Clone(v)
			}
		}
		dst.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.w.WriteHeader(http.StatusOK)
		a.sent = true
	}
	// no blank line after it, as sseio.Writer.comment
	_, _ = io.WriteString(h.w, ": keepalive\n")
	a.at = time.Now()
	h.wrote, h.atLine = a.at, true
	if f, ok := h.w.(http.Flusher); ok {
		f.Flush()
	}
}

// sent notes b going to the agent.
func (h *holdWriter) sent(b []byte) {
	if len(b) > 0 {
		h.wrote, h.atLine = time.Now(), b[len(b)-1] == '\n'
		if h.alive != nil {
			h.alive.told = h.wrote
		}
	}
}

// watchEvery is how often watch looks at a try.
var watchEvery = time.Second

// keepQueued keeps the agent of a stream alive while its try waits for a
// slot of its key's or account's (MaxConcurrency) or for room in its
// minute (MaxRPM), before anything is sent to the vendor: past
// keepHeldAfter it is sent the stream's 200 and SSE comments
// (keepAlive), every keepHeldEvery for as long as the wait lasts, as a
// try's held stream is. A wait of up to 2 minutes for the minute, or
// QueueWait's for a slot, sent the agent nothing at all, which an agent's
// or a proxy's timeout for its headers ended first (coeo91 on Discord:
// WorkBuddy, Trae and Qoder said the request timed out). Once they are
// sent the try is held (hold), so that a failure, or the queue turning it
// away, reaches the agent as the stream's error (failTo), and another
// candidate may still answer in the same stream. A wait shorter than
// keepHeldAfter sends nothing, its 429 still a status with its
// Retry-After. The returned func ends it, and returns once it has.
func (h *holdWriter) keepQueued() func() {
	if !h.streams || h.alive == nil || h.alive.proto == provider.Gemini {
		return func() {}
	}
	done, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		tick := time.NewTicker(watchEvery)
		defer tick.Stop()
		began := time.Now()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				h.mu.Lock()
				if (time.Since(began) >= h.heldAfter() || h.alive.sent) && (h.ctx == nil || h.ctx.Err() == nil) {
					h.keepAlive()
					if h.alive.sent {
						h.hold = true
					}
				}
				h.mu.Unlock()
			}
		}
	}()
	return func() {
		close(done)
		<-over
	}
}

// watch lets the try go — stop, with slow said — once firstWait passes
// with no first content and nothing of it sent to the agent: the stream
// held, or no reply begun at all. And it keeps the agent of a stream alive
// while the vendor says nothing (keepQuiet), a vendor that says nothing
// running no scan of its own: watch runs it (onClock), for a held
// stream's limits to pass on time. The returned func ends the watch, and
// returns once it has.
func (h *holdWriter) watch() func() {
	first := h.firstWait > 0 && h.stop != nil
	if !first && !h.streams {
		return func() {}
	}
	done, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		var deadline <-chan time.Time
		if first {
			t := time.NewTimer(h.firstWait)
			defer t.Stop()
			deadline = t.C
		}
		tick := time.NewTicker(watchEvery)
		defer tick.Stop()
		h.mu.Lock()
		began := time.Now()
		if h.heard.IsZero() {
			h.heard = began // the request to the vendor, nothing heard yet
		}
		h.mu.Unlock()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				h.mu.Lock()
				if first && h.started() {
					first = false
				}
				if !first && !h.streams {
					h.mu.Unlock()
					return
				}
				// The hold delay controls the first response. Once headers
				// went out, a quiet stream keeps its usual heartbeat.
				if h.passing || h.alive != nil && h.alive.sent || time.Since(began) >= h.heldAfter() {
					h.keepQuiet()
				}
				h.onClock()
				h.mu.Unlock()
			case <-deadline:
				deadline = nil
				if !first {
					continue
				}
				h.mu.Lock()
				if !h.started() {
					h.slow = true
				}
				h.mu.Unlock()
				if h.slow {
					h.stop()
					return
				}
				first = false
			}
		}
	}()
	return func() {
		close(done)
		<-over
	}
}

// onClock reads a held stream's limits (scan: holdThinking, holdBuffered,
// holdLead, holdLongest, holdMost, agentQuietMost) on watch's tick, not
// only on the vendor's next write. A Gemini model that thought and then
// went quiet was held past holdThinking with nothing sent, as a Gemini
// stream takes no keepalive, until the agent's own idle timeout ended the
// request (499) and it asked again (#8358, MiniMax Code on a group of
// gemini-4-carbon). Only what is held already is let through, as the next
// write would have let it through: a stream with nothing held yet is left
// for its first event to decide, an error in it still going to the next
// candidate; one that ended, failed, was let go or handed over is the
// gateway's to settle.
func (h *holdWriter) onClock() {
	if !h.stream || h.passing || h.whole || h.held.Len() == 0 || h.failure != 0 || h.ended || h.handedOver || h.slow || h.stuck != "" || h.looped != "" || h.relooped || h.ctx != nil && h.ctx.Err() != nil {
		return
	}
	h.scan()
}

// keepQuiet keeps the agent of a stream alive with SSE comments while the
// vendor says nothing, every keepaliveEvery for up to translatedQuietLongest
// since it last did, as a translated reply's client is kept
// (keepThroughSilence), and then ends the try with an error the agent is
// told (endStuck). It stopped at keepaliveLongest (5 minutes) and left the
// agent with nothing: a Claude relay that took longer than that before its
// headers, or quiet mid-reply, had pi's 300s idle timeout end the request
// with no word of why (Wing8Aqua on X). A vendor that sent its 200 and response.created, then
// nothing while it reasoned, had the stream held with none of it sent,
// and Cloudflare in front of a remote magpie ended the request at 125s
// (524) with the agent sent nothing at all; one quiet mid-reply was reset
// by it as well (#947). Held, the agent is sent the stream's headers and
// comments only (keepAlive), none of the try, which another account may
// still answer instead; passed, a comment goes between two lines of it.
func (h *holdWriter) keepQuiet() {
	if h.slow || h.relooped || h.ended || h.stuck != "" || h.alive == nil || h.alive.proto == provider.Gemini || h.ctx != nil && h.ctx.Err() != nil {
		return
	}
	if !h.heard.IsZero() && time.Since(h.heard) >= translatedQuietLongest {
		h.endStuck(time.Since(h.heard))
		return
	}
	if !h.passing && h.stream && h.failure == 0 && !h.whole && !h.wantWhole && h.held.Len() > 0 && h.alive.tooQuiet(0) {
		// a stream held while its vendor is quiet: Codex would hang up
		// before the next event let it through (agentQuietMost)
		h.flow()
		return
	}
	if !h.passing {
		// only a stream, no reply yet to an agent that asked for one, or
		// one yet to say whether it streams (wholeUnsure), none of it sent;
		// an error held is told as the stream's own once the 200 is out
		if h.hold && h.failure == 0 && (!h.whole || h.wholeUnsure) && h.status < 400 && (h.stream || h.status == 0 || h.wholeUnsure) {
			h.keepAlive()
		}
		return
	}
	if !h.atLine || time.Since(h.wrote) < keepaliveEvery || !strings.HasPrefix(h.w.Header().Get("Content-Type"), "text/event-stream") {
		return
	}
	// no blank line after it, as sseio.Writer.comment
	_, _ = io.WriteString(h.w, ": keepalive\n")
	h.wrote = time.Now()
	if f, ok := h.w.(http.Flusher); ok {
		f.Flush()
	}
}

// endStuck lets a try go whose vendor said nothing for quiet
// (translatedQuietLongest), its agent kept alive all that time. Passing,
// the agent's stream ends with the error as its own event, after a blank
// line, as cutLoop ends one; held, the gateway tells it (stuck, failTo),
// and nobody else is asked: the agent has waited that long already.
func (h *holdWriter) endStuck(quiet time.Duration) {
	name := h.name
	if name == "" {
		name = "the provider"
	}
	d := quiet.Round(time.Second)
	if d == 0 {
		d = quiet.Round(time.Millisecond)
	}
	h.stuck = fmt.Sprintf("%s sent nothing for %s; the request was ended", name, d)
	if h.passing && strings.HasPrefix(h.w.Header().Get("Content-Type"), "text/event-stream") {
		proto := h.alive.proto
		if h.atLine {
			io.WriteString(h.w, "\n")
		} else {
			io.WriteString(h.w, "\n\n")
		}
		streamError(h.w, proto, "", http.StatusGatewayTimeout, h.stuck)
		h.ended = true
		h.flush()
	}
	if h.stop != nil {
		h.stop()
	}
}

// started says whether the try has begun its reply, or ended, as far as
// watch need know: its first content, anything sent on to the agent,
// a failure, or a reply that isn't streamed.
func (h *holdWriter) started() bool {
	return h.first.first != 0 || h.passing || h.ended || h.failure != 0 || h.whole || h.status >= 400
}

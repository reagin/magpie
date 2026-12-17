package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// holdWriter keeps an error reply back while another provider may still
// answer: headers and body wait until release, or are dropped for the next
// try. Anything else goes straight through — but for a stream, only once
// its first content comes: an error before that is a failure another may
// answer, as an error status is. So is a safety refusal with nothing said
// before it (#248), and a reply that isn't streamed is held whole to read
// for one.
type holdWriter struct {
	// keepAfter is how long its stream waits before its agent is kept
	// alive (heldAfter)
	keepAfter time.Duration
	w         http.ResponseWriter
	hold      bool
	header    http.Header
	status    int
	passing   bool
	held      bytes.Buffer

	stream     bool      // a stream held until its first content
	since      time.Time // when it began
	scanned    int       // how much of held has been read as events
	failure    int       // the status the stream's error stands for
	failMsg    string
	sharedPool bool // an OpenRouter upstream pool rejected this attempt

	// turnedAway: the account is asked with the system prompt Antigravity
	// answers with a 429 whatever quota it has left — Claude Code's, its
	// Agent SDK's — so the account isn't at fault and doesn't rest (#666)
	turnedAway bool
	// turnedAwayHint says why, for that system prompt (antigravityHint)
	turnedAwayHint string

	// refused: the vendor's safety filter ended the reply before any of it
	// was said — Anthropic's stop_reason "refusal", OpenAI's content_filter
	// — which another account or model may answer (#248)
	refused bool
	// refusedAfter: the same filter ended a reply that had already begun,
	// which the scan of a held stream never sees, as the reply goes
	// through as it comes. A refusal isn't a failure of the account, so
	// nobody rests for it, whatever its timing (#248)
	refusedAfter bool
	// calls: a tool call of some kind has gone by in the reply, so a
	// refusal after it is not handed over (handsOff): the call the agent
	// has would sit beside the next member's, broken or doubled
	calls bool
	// after is what came of the reply once it began, for a refusal in it
	// to be read event by event
	after []byte
	whole bool // a reply that isn't streamed, held whole until release
	// wholeUnsure: held whole only as the agent has a stream's headers,
	// under a type that says neither JSON nor a stream: the reply's first
	// bytes say whether it streams after all (Write)
	wholeUnsure bool

	// buffered: the vendor said it holds the reply back for safety checks,
	// which may end in a refusal: held longer (holdBuffered)
	buffered bool
	// thinking: the reply has reasoned but said nothing yet, which a
	// refusal may still end: held longer (holdThinking)
	thinking bool
	// thinkingShown: the model's vendor never refuses after reasoning
	// (refusesAfterThinking), or the member has gone on from its thinking
	// to an answer enough times running (holdsThinking), so its reasoning
	// goes through as it comes
	thinkingShown bool
	// thoughtThrough: the try went through on its reasoning alone
	// (thinkingShown) while the request could still have asked again, so
	// an empty reply is asked again in place as often (emptyRetries)
	thoughtThrough bool

	ended bool   // the stream's last event was written: the reply is whole
	tail  []byte // the end of the last write, for a marker split across two
	// ctx is the agent's request: a stream's last event written once it
	// has gone reached nobody, and doesn't make the reply whole (#751)
	ctx context.Context

	// alive is the request's, shared by its tries: a stream held for its
	// reasoning keeps the agent from its idle timeout with SSE comments
	// meanwhile (#751)
	alive *keptAlive
	// notes are the headers magpie says of the try (noteMember), set
	// under mu: all keepAlive sends of the try's before it has its status,
	// as until then the try is still writing header, with no lock
	notes http.Header

	first firstToken // when its first content and text came (#196)

	// stop ends the try's request to the vendor: a stream whose error
	// came before any content has failed, and one that kept its
	// connection open after it — a 429 said as an event — kept the agent
	// waiting with nothing sent, the next account never asked
	stop func()

	// streams: the agent asked for a stream, which watch keeps alive
	// while the vendor says nothing (#947)
	streams bool
	// heard is when the vendor last gave the try something to write, and
	// wrote when the agent was last written to; atLine says that was a
	// whole line, after which an SSE comment may go
	heard, wrote time.Time
	atLine       bool

	// mu keeps a try's writes apart from watch, which ends a try that is
	// slow to start and keeps a quiet one's agent alive from its own
	// goroutine
	mu sync.Mutex
	// firstWait is how long a try may take to its first content before
	// the next member is asked (Group.FirstToken), 0 for as long as it
	// takes; slow says it took longer, and was let go with nothing sent
	firstWait time.Duration
	slow      bool
	// stuck says the vendor said nothing for translatedQuietLongest
	// while the agent was kept alive (keepQuiet), and the try was let go:
	// the agent is told so as an error, never left with silence
	stuck string
	// name is the provider's, for what stuck tells the agent
	name string
	// p is the try's provider, for a failure only its vendor's words
	// make one another member may answer (failwords.WorkBuddyModelState, #8096)
	p provider.Provider
	// modelState says the vendor's own body, before magpie told it in the
	// agent's shape, was WorkBuddy's 400 11133
	// (failwords.WorkBuddyModelState): the told body no longer has the code
	// (writeVendorErrorFrom)
	modelState bool
	// arrivalError keeps an upload timeout's original code and message for
	// retry classification before writeVendorErrorFrom adds context
	arrivalError []byte
	// budgeted says firstWait was cut to what was left of the walk's
	// total time (groupBudget), so its running out is the budget's end,
	// not this member being slow (#5113)
	budgeted bool

	// loop reads a streamed reply for a loop it won't leave (#1359), nil
	// when Settings' NoLoopGuard is on or the agent asked for no stream;
	// looped is what the agent was told once one was found, the reply
	// ended there
	loop   *loopGuard
	looped string
	// the user's conversation language, kept across a reasoning re-ask
	loopLang string
	// reask, when the try's reply can be asked again in place
	// (streamTranslated), is told of a loop first, and says whether the
	// reply is asked again instead of ended: the guard then reads the
	// next try's afresh
	reask func(loopTrip) bool
	// reasked is how many times reask asked the reply again in place,
	// tries of the request its route doesn't list (#2436)
	reasked int
	// reloop: a reply passed through, whose reasoning loops before it
	// said anything, may be let go for the request to ask it again
	// (loopReasks, #2436); relooped says it was
	reloop, relooped bool

	// wantWhole: a reply wanted only whole, a compaction's summary (#2274): its
	// stream is held to its end, never let through at its first content,
	// so an error or a cut anywhere in it is a failure the next candidate
	// answers, and its account rests for, as one before any content is.
	// Let through at its first content, Antigravity's "the reply ended
	// before it was complete" and its 429 halfway went to the summary
	// as the only answer, the next account never asked
	wantWhole bool
	// review: held whole for the group's reviewer (review.go) only while
	// it is an answer: the first tool call lets it go as it comes, as a
	// reply not held whole would, and a Responses reply cut short goes
	// to the agent as it would have
	review bool
	// reviewCalls: held whole for the reviewer's stall check (review.go,
	// reviewStall) tool calls and all, the step read before it goes
	reviewCalls bool

	// upstreamKeys are the headers of the vendor's reply heardUpstream put
	// in header (#4145)
	upstreamKeys []string
	// tierStamp, on a try for another magpie, says on the reply's header
	// the tier the request went out at (stampTier), once it has a status
	tierStamp func(http.Header)

	// emptyFails: a routing group's member stands behind the try, and a
	// reply of it that ends having said nothing at all fails it, for that
	// member to answer instead (emptyEnded, #6712); spoke says the held
	// reply has said something, read whole (wantWhole) past its first
	// content
	emptyFails, spoke bool

	// over, when another candidate stands behind the try, reads what
	// passes before its answer begins for a refusal to hand to the next
	// one in the same stream (refusalHandover); handedOver says it was
	over       *refusalHandover
	handedOver bool

	// retold is how the vendor's error the try wrote is told to the
	// agent (retell): the held bytes keep magpie's reading of it, which
	// the rest, the rate hold and the retired model are read from
	retold []retelling
}

// onLoop sets what is told of a loop before it ends the reply (reask),
// nil for nobody.
func (h *holdWriter) onLoop(f func(loopTrip) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reask = f
}

// errSlowStart is what a try's writes get once it was let go for taking
// longer than its group waits for a first token.
var errSlowStart = errors.New("let go: no first token in time")

// errLooped is what a try's writes get once its reply was ended for
// looping (cutLoop).
var errLooped = errors.New("ended: the reply was stuck in a loop")

func newHoldWriter(w http.ResponseWriter, hold bool) *holdWriter {
	return &holdWriter{w: w, hold: hold, header: http.Header{}, first: firstToken{start: time.Now()}, keepAfter: heldAfterSet()}
}

func (h *holdWriter) Header() http.Header { return h.header }

// timedFrom is rd, the vendor's stream of a reply the agent is written
// whole (translate), with the try's first tokens read off it as it
// comes: the whole reply written at its end tells none.
func (h *holdWriter) timedFrom(rd io.Reader) io.Reader {
	h.mu.Lock()
	h.first.vendor = true
	h.mu.Unlock()
	return seenReader{rd, func(b []byte) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.first.see(b)
	}}
}

// seenReader is r, each read shown to see as it comes.
type seenReader struct {
	r   io.Reader
	see func([]byte)
}

func (s seenReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.see(p[:n])
	}
	return n, err
}

// note sets a header magpie says of the try, which keepAlive may send
// from watch's goroutine before the try has its status.
func (h *holdWriter) note(k, v string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.header.Set(k, v)
	if h.notes == nil {
		h.notes = http.Header{}
	}
	h.notes.Set(k, v)
}

// unnote takes back a header note set, for a value no longer known.
func (h *holdWriter) unnote(k string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.header.Del(k)
	h.notes.Del(k)
}

func (h *holdWriter) WriteHeader(code int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.writeHeader(code)
}

func (h *holdWriter) writeHeader(code int) {
	if h.status != 0 || h.slow {
		return
	}
	h.status = code
	if h.tierStamp != nil {
		h.tierStamp(h.header)
	}
	if h.hold && code >= 400 {
		return
	}
	if h.hold && strings.HasPrefix(h.header.Get("Content-Type"), "text/event-stream") {
		h.stream, h.since = true, time.Now()
		return
	}
	if h.hold && strings.HasPrefix(h.header.Get("Content-Type"), "application/json") {
		// read whole for a refusal once the try is over (settle)
		h.whole = true
		return
	}
	if h.hold && h.alive != nil && h.alive.sent {
		// any other reply, once the agent has a stream's headers: held
		// whole for release to send as that stream, unless it begins as
		// one
		h.whole, h.wholeUnsure = true, true
		return
	}
	h.pass()
}

func (h *holdWriter) pass() {
	if h.alive != nil && h.alive.sent {
		// the agent has the stream's headers already, from keepAlive
		h.passing = true
		return
	}
	dst := h.w.Header()
	for k, v := range h.header {
		if k != resetsHeader && k != refusedHeader && k != zdrHeader && k != shapeToldHeader && k != answeredThereHeader && k != keyLimitThereHeader && k != namedStatusHeader { // magpie's own notes, for restAfter and settle
			dst[k] = v
		}
	}
	h.w.WriteHeader(h.status)
	h.passing, h.wrote, h.atLine = true, time.Now(), true
}

func (h *holdWriter) Write(b []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.slow {
		return 0, errSlowStart
	}
	if h.looped != "" || h.relooped || h.stuck != "" {
		return 0, errLooped
	}
	if h.handedOver {
		return 0, errHandedOver
	}
	if h.status == 0 {
		h.writeHeader(http.StatusOK)
	}
	if h.loop != nil && !h.whole && h.status < 400 {
		if t, ok := h.loop.feed(b); ok {
			switch {
			case h.reask != nil && h.reask(t):
				h.reasked++
				h.loop = &loopGuard{}
			case h.reask == nil && h.mayReloop(t):
				return h.letGoLoop(b)
			default:
				return h.cutLoop(b, t)
			}
		}
	}
	h.see(b)
	if !h.first.vendor {
		h.first.see(b)
	}
	h.heard = time.Now()
	if h.wholeUnsure {
		head := append(h.held.Bytes()[:h.held.Len():h.held.Len()], b...)
		if sse, sure := sseStart(head); sure {
			h.wholeUnsure = false
			if sse {
				// a stream under a type that doesn't say so: held as a
				// stream from here, its events read as they come, so an
				// error before anything is said still goes to the next
				// candidate. It went through at once before, and a 200
				// that only framed a reply and then failed reached the
				// agent (#1418)
				h.whole, h.stream, h.since = false, true, time.Now()
			}
		}
	}
	if h.overActive() {
		// nothing said yet: a refusal is handed to the next candidate
		h.passOver(b)
		if h.handedOver {
			return 0, errHandedOver
		}
		return len(b), nil
	}
	if h.first.first != 0 || h.passing {
		h.refusalAfter(b)
	}
	if h.passing {
		h.sent(b)
		if n, err := h.w.Write(retell(h.retold, b)); err != nil {
			return n, err
		}
		return len(b), nil
	}
	n, err := h.held.Write(b)
	if h.stream && h.failure == 0 {
		h.scan()
	}
	if h.handedOver {
		return 0, errHandedOver
	}
	return n, err
}

// cutLoop ends a reply found stuck in a loop (loopGuard): what came of it
// goes to the agent as it would have, the held part of it too, and then
// the stream's error in the agent's protocol, which Codex asks again on
// and other agents show; the vendor's request is let go, and the try's
// writes after it fail. The stream is no longer held for another to
// answer: its loop was said as it came, unless the model's reasoning is
// held for a refusal, and then it goes now.
func (h *holdWriter) cutLoop(b []byte, t loopTrip) (int, error) {
	msg := t.message(h.loopLang)
	if h.passing {
		h.sent(b)
		h.w.Write(b)
	} else {
		h.held.Write(b)
		h.flow()
	}
	proto := provider.Chat
	if h.alive != nil {
		proto = h.alive.proto
	}
	// what is appended begins after a blank line, as in passthrough: the
	// reply's last write may have stopped mid-line, and an event joined
	// onto it is one the client can't parse (TestLoopCutMidLine)
	if h.atLine {
		io.WriteString(h.w, "\n")
	} else {
		io.WriteString(h.w, "\n\n")
	}
	// no model: the reply went ahead under its own id and model, and an
	// error that starts a message of its own after it is #3792
	streamError(h.w, proto, "", http.StatusBadGateway, msg)
	h.looped, h.ended = msg, true
	h.flush()
	if h.stop != nil {
		h.stop()
	}
	return 0, errLooped
}

// mayReloop says whether a reply passed through, found stuck in a loop
// (t), is let go for the request to ask it again (letGoLoop) rather than
// ended: its reasoning looped before it said a text or a call, the
// request has an ask left (reloop), and the next try's stream can follow
// what the agent has. Nothing of it sent, any can; sent, only a Chat
// stream, whose chunks are deltas the agent adds up: a second stream's
// follow the first's as they would its own. An Anthropic or Responses
// stream begun can't be followed by another's message_start or
// response.created, so it ends with the loop's error, as before.
func (h *holdWriter) mayReloop(t loopTrip) bool {
	if !h.reloop || !t.reasoning || h.loop.spoke || h.alive == nil || h.ctx != nil && h.ctx.Err() != nil {
		return false
	}
	return !h.passing || h.alive.proto == provider.Chat
}

// letGoLoop lets a reply go whose reasoning looped before it said a word
// (mayReloop), for the request to ask it again: the vendor's request is
// let go, and the try's writes after it fail. Held, none of it reaches
// the agent; passing, its events go up to the end of the one the loop was
// found in, for the next try's stream to begin on a whole event.
func (h *holdWriter) letGoLoop(b []byte) (int, error) {
	if h.passing {
		b = b[:max(len(b)-len(h.loop.pending), 0)]
		h.sent(b)
		h.w.Write(b)
		h.flush()
		// the next try's stream follows this one: its 200 and headers
		// are not sent again
		h.alive.sent = true
	} else {
		h.held.Reset()
	}
	h.relooped = true
	if h.stop != nil {
		h.stop()
	}
	return 0, errLooped
}

// sseStart reports whether a body that begins with head is server-sent
// events, by the field its first line begins with, and whether head is
// enough to tell.
func sseStart(head []byte) (sse, sure bool) {
	head = bytes.TrimLeft(head, " \t\r\n")
	if len(head) == 0 {
		return false, false
	}
	for _, field := range []string{"data:", "event:", "id:", "retry:", ":"} {
		if bytes.HasPrefix(head, []byte(field)) {
			return true, true
		}
		if len(head) < len(field) && strings.HasPrefix(field, string(head)) {
			return false, false
		}
	}
	return false, true
}

// streamEnds are how each protocol's stream says it is over, in every
// spelling a relay sends: SSE makes the space after "data:" and "event:"
// optional, and JSON the one after a colon (data:[DONE] from a relay was
// logged 499 when the agent hung up on it, #1978). A JSON marker can only
// appear outside a quoted string, as text that says so is escaped; an SSE
// one starts a line, which text inside the JSON can't.
var streamEnds = [][]byte{
	[]byte(`"type":"response.completed"`), []byte(`"type": "response.completed"`), // Responses
	[]byte(`"type":"response.incomplete"`), []byte(`"type": "response.incomplete"`),
	[]byte(`"type":"message_stop"`), []byte(`"type": "message_stop"`), // Anthropic
	[]byte("\nevent: message_stop"), []byte("\nevent:message_stop"),
	[]byte("\ndata: [DONE]"), []byte("\ndata:[DONE]"), // Chat Completions
}

// see notes a stream's last event going by. An agent may hang up as soon as
// it has that — Codex does — and a reply it had whole is not canceled.
func (h *holdWriter) see(b []byte) {
	if h.ended || h.ctx != nil && h.ctx.Err() != nil {
		return
	}
	buf := append(h.tail, b...)
	if len(h.tail) == 0 {
		buf = append([]byte{'\n'}, b...) // the stream starts a line
	}
	for _, m := range streamEnds {
		if fastjson.BodyHasBytes(buf, m) {
			h.ended = true
			return
		}
	}
	h.tail = append(h.tail[:0], buf[max(len(buf)-32, 0):]...)
}

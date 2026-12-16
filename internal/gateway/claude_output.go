package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

type lockedWriter struct{ run *subscriptionRun }

func (w *lockedWriter) Write(p []byte) (int, error) {
	// the interactive mode's helper says on its own line why it ended,
	// then Claude Code's screen row by row (claudetui.Run): the user's
	// folders and secrets taken out (claude.LogSafe), as a one-off run's are
	if fastjson.BodyHas(p, "claude-tui: ") {
		for _, l := range strings.Split(string(p), "\n") {
			if why, ok := strings.CutPrefix(l, "claude-tui: "); ok {
				log.Printf("claude: %s", claude.LogSafe(why))
			}
		}
	}
	w.run.mu.Lock()
	defer w.run.mu.Unlock()
	if w.run.stderr.Len() < 1<<20 {
		_, _ = w.run.stderr.Write(p)
	}
	return len(p), nil
}

func (r *subscriptionRun) attach() chan ir.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch := make(chan ir.Event, 64)
	r.segment = ch
	r.active = time.Now()
	r.unended = false
	return ch
}

func (r *subscriptionRun) emit(ev ir.Event) {
	r.sending.Lock()
	defer r.sending.Unlock()
	r.mu.Lock()
	ch := r.segment
	if ch != nil {
		switch ev.Kind {
		case ir.KStart: // a reply begins
			r.shown, r.unended = nil, true
		case ir.KText:
			if r.adviceReq != nil {
				r.adviceSaid = append(r.adviceSaid, ev.Text)
			}
		case ir.KStop, ir.KError:
			r.unended = false
		case ir.KToolStart:
			r.shown = append(r.shown, claude.ShownCall{ID: ev.ID, Name: ev.Name})
			// The call answers the conversation the run last heard from
			// the moment it is shown, not from park: a side request that
			// arrives while the reply still streams (Claude Code's
			// AgentSummary, #6128) finds the call by it (branch).
			if r.lines == nil {
				r.lines = map[string]claude.CallLine{}
			}
			if l := r.lines[ev.ID]; l.Told == "" && r.told != "" {
				if l.UUID == "" {
					l.Seq = r.lineSeq
				}
				l.Told = r.told
				r.lines[ev.ID] = l
			}
		case ir.KToolArgs:
			if n := len(r.shown); n > 0 {
				r.shown[n-1].Args += ev.Text
			}
		}
	}
	r.mu.Unlock()
	if ch != nil {
		ch <- ev
	}
}

// adviseOn has the run answer the advisor calls of the reply to req, the
// advisor seeing req's conversation, with advice when req asks for the
// advisor; a request that doesn't takes it away. ctx is req's own: the
// advisor and web search are asked as its caller.
func (r *subscriptionRun) adviseOn(ctx context.Context, req *Request, advice func(ctx context.Context, q *Request, said []ir.Part, c ir.Part, n int) (ir.Part, ir.Event)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advice, r.adviceReq, r.advised, r.adviceSaid = nil, nil, 0, nil
	r.asker = access.Caller(ctx)
	r.askerSession, _ = ctx.Value(adviseForKey{}).(adviseFor)
	if req.Advisor != "" {
		r.advice, r.adviceReq = advice, req
	}
}

// sideCalls is the context the turn's advisor, web search and web_fetch
// calls end with when the turn is taken back or the run ends
// (endSideCalls).
func (r *subscriptionRun) sideCalls() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sideCtx == nil {
		r.sideCtx, r.sideStop = context.WithCancel(context.Background())
		if r.closed {
			r.sideStop() // the run has ended: nothing waits for the call
		}
	}
	return r.sideCtx
}

// endSideCalls ends the calls sideCalls gave a context to. A call is
// bounded by sideDeadline for minutes (#7559), and a turn taken back
// leaves Claude Code's MCP helper waiting on it all the same: the
// advisor went on spending the client's key for no one.
func (r *subscriptionRun) endSideCalls() {
	r.mu.Lock()
	stop := r.sideStop
	r.sideCtx, r.sideStop = nil, nil
	r.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// closeSegment closes a segment taken off the run, once no send to it is
// under way.
func (r *subscriptionRun) closeSegment(ch chan ir.Event) {
	r.sending.Lock()
	close(ch)
	r.sending.Unlock()
}

func (r *subscriptionRun) endSegment() {
	r.mu.Lock()
	ch := r.segment
	r.segment = nil
	if ch != nil {
		r.resuming = false
	}
	r.mu.Unlock()
	if ch != nil {
		r.closeSegment(ch)
	}
}

func (r *subscriptionRun) readOutput(rd io.Reader) {
	s := bufio.NewScanner(rd)
	s.Buffer(make([]byte, 64<<10), 64<<20)
	ro := &outputRead{
		r:        r,
		own:      map[int]bool{},
		statusCh: make(chan struct{}),
		streamed: map[string]bool{},
		told:     map[string]bool{},
		awaited:  map[string]bool{},
		written:  map[string]bool{},
		unheard:  map[string]bool{},
		owed:     map[string]bool{},
	}
	ro.hearCalls()
	for s.Scan() {
		ro.pmu.Lock()
		ro.line(s.Bytes())
		ro.pmu.Unlock()
	}
	ro.pmu.Lock()
	defer ro.pmu.Unlock()
	ro.over = true
	ro.settle()
	if err := s.Err(); err != nil && !errors.Is(err, os.ErrClosed) {
		r.emit(ir.Event{Kind: ir.KError, Text: err.Error()})
	} else if ro.cut {
		ro.failed("and Claude Code stopped")
	} else if ro.refused {
		ro.refusal()
	} else if r.replyUnended() {
		// Claude Code exited after its reply began, with no message_stop
		// nor a result: only its message_start, or part of its text, was
		// heard. Closed as it was, the segment went to the client as a
		// reply that ended, a 200 with nothing or part of the answer, and
		// the agent took it as done (#4822). It is a failure: a status
		// before anything was sent, else the stream's error event
		r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code " + r.endedBefore("ended its reply").Error(), Status: http.StatusBadGateway, RequestID: ro.reqID})
		r.endSegment()
	}
}

// outputRead is one run's output being read: the reply being told the
// client, message by message, and what the turn and its calls have shown
// so far.
type outputRead struct {
	r *subscriptionRun // the run whose output it is

	// A call to one of Claude Code's own tools (WebSearch) is run by Claude
	// Code, not the client: its block is left out, and the message it ends
	// goes on in the next one, so the client hears one reply.
	own map[int]bool // this message's blocks that are such calls
	// With a schema the answer is what Claude Code's StructuredOutput call
	// gave once Claude Code took it as fitting: its result's
	// structured_output. A call that doesn't fit is told so and made again,
	// and a reply in words is asked for the call, so every message but one
	// calling a client's tool goes on into the next, as after Claude Code's
	// own call, and the text the model writes is left out.
	theirs bool // this message calls a client's tool
	inside bool // a message goes on after Claude Code's own call
	// A message Anthropic's safeguards stopped (stop_reason refusal) Claude
	// Code asks again once, then on its fallback model (its
	// model_refusal_fallback), and the reply goes on in the message that
	// answers, as after its own call. Ended there, the client was told a
	// refusal, and the gateway took it to another account or handed it
	// back, while Claude Code went on to answer (Chixi_Fang on X). Only a
	// refusal still standing at the turn's result ends the reply as one.
	refused        bool   // a refusal Claude Code may go on from
	refusedDetails []byte // its stop_details, told only if it stands
	replyModel     string // the model the reply began with
	// what the messages before cost, as each message's usage counts only
	// itself and the client keeps the last it is told: their output is
	// told with this one's, their prompt billed only (after)
	before, this ir.Usage
	lateUsage    cliUsage // a message left out as told by its call (onCall)
	// the message lateUsage is of, and the last one a reply took it from:
	// Claude Code writes a message a line a block, each with the whole
	// message's usage, and a line written after a reply took it is told
	// again by none
	lateFrom, lateSpent string
	// A call told by itself is told before its message is written, and
	// its message's usage with it from what Claude Code's status line
	// said (claudetui's status): the latest message's, as Claude Code
	// ended it. Fresh is a usage of a message whose usage wasn't told yet:
	// its prompt isn't the last one told (claimed). A Claude Code whose
	// status line says nothing tells it a reply late, as lateUsage.
	status, claimed       cliUsage
	statusOn, statusFresh bool
	statusCh              chan struct{} // closed as a fresh usage comes
	// byCall is the usage a call was told with: the message's lines
	// written later (Claude Code writes a line a block, each with the
	// message's usage) are told with only the output it didn't have
	// (byCallRest), matched by prompt as nothing else names the message
	byCall cliUsage
	// callTook is whether a call took the latest status line's usage
	callTook       bool
	reqID, errKind string // the last request's id, and how it failed
	// when the limit that turned the turn away renews, as its
	// rate_limit_event said: told with the turn's error (Event.Resets)
	refusedTill time.Time

	// A stream Anthropic cut short (a dropped connection, a stall) Claude
	// Code ends with a message_stop of its own and no message_delta, and
	// asks again: streamed, then once more without a stream, whose answer
	// it tells only in whole messages, a block each (#726). That
	// message_stop ends nothing: the reply goes on in the attempt that
	// answers. Taken for the reply's end, it told the client end_turn with
	// the first attempt's usage (5 tokens out, the thinking so far, no
	// answer) and ended the run, its next turn writing the whole
	// conversation to the cache again.
	stopped bool // this message's message_delta said why it stopped
	cut     bool // an attempt was cut short, and Claude Code asks again
	shown   bool // this message has shown the client words or a call
	// the messages streamed: their whole messages come too, after their
	// stream has begun, in Claude Code's interactive mode (claudetui's
	// tap) as late as during the next message's stream
	streamed map[string]bool
	// a message told in whole messages: its id, its stop, and its blocks
	// so far; it is whole when anything else comes, or nothing does for
	// claude.UnstreamedQuiet, as when Claude Code goes on to call the client's
	// tools and waits on them
	unstreamed, unstreamedStop string
	blocks                     int
	// The reply's tool calls written as text (claude.TextCalls), held back from
	// the client. A reply that ends with them and calls none of the
	// client's tools goes on: once its turn's result is in, the run is
	// told to make them (claude.TextCallsAsk), and the reply goes on in its next
	// message, as after Claude Code's own call. Only once a reply: told
	// again, the words go to the client as written.
	calls claude.TextCalls
	// A turn whose result came with no message begun since the last one:
	// Claude Code took the user's message and answered nothing, or only
	// in words of its own (<synthetic>). Its segment, left open, was
	// closed empty when the run ended, and a reply asked for whole went
	// as a 200 with no content and no usage, which the client took for
	// the answer (steven_4422, 18 images to claude-sonnet-5-5).
	begun       bool       // a message began since the turn's last result
	aside       string     // what Claude Code said in its own words this turn
	retell      bool       // the run is told to make its calls once this turn's result is in
	answerAsked bool       // the interactive mode's turn was asked for its answer tool's call
	retold      bool       // this reply was told so
	pmu         sync.Mutex // held for each line, and by quiet's settle
	quiet       *time.Timer
	ownSearches int // Claude Code's own web searches the reply ran

	// A run in Claude Code's interactive mode tells its messages from the
	// session's transcript (claudetui), where a message is written whole
	// once it ends, and not always before its call of a client's tool is
	// answered: Claude Code may hold the message back until the result is
	// in, which only the client gives. The call, as the MCP helper hands it
	// over, then tells the client: not in the transcript within claude.CallFirst,
	// it is the reply, a message calling that one tool (Claude Code makes
	// its MCP calls one at a time), and the message written later is left
	// out, its usage told with the next reply's. That message is the first
	// written after such a call: Claude Code writes no other before it.
	// Calls of one message may now come in side by side (#4611), and a
	// second one before its input is written: such a call is held back and
	// told by the message itself, which carries its input whole.
	told    map[string]bool // the client's calls it was shown
	awaited map[string]bool // calls told by themselves, their message not written yet
	written map[string]bool // calls in a message left out, not made yet
	unheard map[string]bool // calls held back: no reply to tell them in, or their input not written yet
	lateID  string          // the message left out
	owed    map[string]bool // the calls awaited as it began, which it was to have
	over    bool            // the output has ended
}

// claim takes u as the usage last told the client: a status line drawing
// its prompt is no fresh usage.
func (ro *outputRead) claim(u cliUsage) {
	if u.Input+u.CacheRead+u.CacheWrite == 0 {
		return
	}
	ro.claimed = u
	if ro.statusFresh && samePrompt(ro.status, u) {
		ro.statusFresh = false
	}
}

// byCallRest is what is left to tell of u, a usage written with a
// message whose call told its usage already (byCall).
func (ro *outputRead) byCallRest(u cliUsage) cliUsage {
	if ro.byCall.Input+ro.byCall.CacheRead+ro.byCall.CacheWrite == 0 || !samePrompt(u, ro.byCall) {
		return u
	}
	rest := cliUsage{Output: max(0, u.Output-ro.byCall.Output), ServerToolUse: u.ServerToolUse}
	if rest.Output > 0 {
		rest.OutputDetails = u.OutputDetails
	}
	return rest
}

// noteLimits keeps the allowance a reply told (a rate_limit_event's
// rate_limit_info) as the account's
func (ro *outputRead) noteLimits(info json.RawMessage) {
	r := ro.r
	// a run in Claude Code's own home is on whatever account
	// Claude Code is signed in to by now: switched off the
	// owner's, what it says is another's (nil_1024)
	user, own := claude.OwnerAccount(r.owned())
	if user == "" || own && provider.ClaudeCodeMovedOff(user) {
		return
	}
	// the reading it tells has the turns come back as the
	// request took its lane: one telling no window has
	// nothing to count them in (#9148)
	r.mu.Lock()
	claim := r.readClaim
	r.mu.Unlock()
	if provider.NoteClaudeLimitsWithOverage(user, claude.Limits(info), claude.UsingOverage(info)) {
		claim.told()
	}
}

// usage counts u, a usage of this message, as the reply's, and gives
// it as the client is told it: with what the messages before cost.
func (ro *outputRead) usage(u cliUsage) ir.Usage {
	v := u.gateway()
	ro.this.Add(v)
	return v.CarryUpdate(ro.this, ro.before)
}

// text shows the client the reply's words, unless its answer is a
// schema's.
func (ro *outputRead) text(s string) {
	r := ro.r
	if s != "" && !r.schema {
		ro.shown = true
		r.emit(ir.Event{Kind: ir.KText, Text: s})
	}
}

// said tells the client what the model wrote, holding back what may be
// tool calls written as text (calls).
func (ro *outputRead) said(s string) { ro.text(ro.calls.Push(s)) }

// end is what each message's end does, once its stop is known.
func (ro *outputRead) end(why string) {
	r := ro.r
	// A message that stops to call tools but shows the client none of
	// them, each told already by its own call (onCall), goes on too:
	// ended here, the client was told tool_use with no tool_use block,
	// a 200 it ends its turn on in silence (#9441, Claude Code 2.1.339
	// writing every message after its calls are answered). Claude Code
	// goes on once its calls' results are in, so the next message, or
	// the turn's result, ends the reply.
	if goesOn := why != "" && r.schema && !ro.theirs || why == "tool_use" && !ro.theirs; goesOn {
		ro.inside = true // the answer is the next message's, or the result's
	} else if why == "refusal" && !ro.theirs {
		// the attempt Claude Code retracts: its held words go with it
		ro.inside, ro.refused, ro.calls = true, true, claude.TextCalls{}
	} else if why != "" {
		held, seen := ro.calls.End()
		switch {
		case seen && !ro.theirs && why == "end_turn" && !ro.retold && r.stdin != nil:
			ro.retell, ro.retold, ro.inside = true, true, true
			log.Printf("claude: a reply wrote its tool calls as text (%d bytes held back); its run is told to make them", len(held))
			return
		case seen && ro.theirs:
			// it called the client's tools too: those are the reply's
			log.Printf("claude: a reply wrote tool calls as text beside real ones; the text (%d bytes) is left out", len(held))
		case seen:
			log.Printf("claude: a reply wrote its tool calls as text again; the client is told the words as written")
			ro.text(held)
		default:
			ro.text(held)
		}
		r.emit(ir.Event{Kind: ir.KStop, Stop: wire.StopFromAnthropic(why)})
	}
}

// settle ends the message told in whole messages (unstreamed), now
// whole.
func (ro *outputRead) settle() { // pmu held
	r := ro.r
	if ro.quiet != nil {
		ro.quiet.Stop()
	}
	if ro.unstreamed == "" {
		return
	}
	ro.unstreamed = ""
	ro.end(ro.unstreamedStop)
	if !ro.inside {
		r.endSegment()
	}
}

// toolStart says whether a tool_use block, index of this message, is a
// call of the client's, to be handed over as name: Claude Code's own
// calls (WebSearch, magpie's web search, a schema's StructuredOutput)
// are its own to answer
func (ro *outputRead) toolStart(index int, name string) (string, bool) {
	r := ro.r
	if r.schema && name == "StructuredOutput" {
		ro.own[index] = true
		return "", false
	}
	rest, ok := strings.CutPrefix(name, "mcp__magpie__")
	r.mu.Lock()
	called := name
	name = claude.DeclaredName(r.names, rest)
	search := r.search != nil && name == r.searchName || r.fetchNames[name] ||
		r.answerName != "" && name == r.answerName ||
		r.advice != nil && name == advisorTool
	refused := r.allowed != nil && !r.allowed[name]
	// a tool the client announced but hasn't loaded yet (Claude
	// Code's deferred tools, told by name in the conversation and
	// not in tools until a ToolSearch) is called by the client's
	// own name. A tool of magpie's MCP server is
	// mcp__magpie__<server>__<tool> there, the name the run's agent
	// called: cut to <server>__<tool> it is no tool the client has,
	// and it answered "No such tool available" before a retry
	// (packinggoods). A deferred built-in (WebFetch, CronCreate) has
	// no __ in its name and the client no prefix on it: handed over
	// as mcp__magpie__WebFetch it was no tool either (steven_4422).
	// Another server's (mcp__linear__…) is the client's name as cut.
	if ok && !search && name == rest && r.tools != nil && !r.tools[rest] && claude.MagpieServerTool(rest) {
		name = called
	}
	r.mu.Unlock()
	// magpie answers its own web search, as Claude Code does
	// its WebSearch, and a call of a tool the turn may not call
	// (mcpCall): the client is never shown it
	if !ok || search || refused {
		ro.own[index] = true
		return "", false
	}
	ro.theirs, ro.shown = true, true
	r.mu.Lock()
	r.asked = append(r.asked, name)
	r.mu.Unlock()
	return name, true
}

// begin starts a message: the reply's first, or one it goes on in,
// after Claude Code's own call or an attempt cut short
func (ro *outputRead) begin(id, model string, u cliUsage) {
	r := ro.r
	ro.own, ro.theirs, ro.stopped, ro.shown = map[int]bool{}, false, false, false
	if ro.inside || ro.cut {
		ro.inside, ro.cut, ro.refused, ro.refusedDetails = false, false, false, nil
		ro.before, ro.this = ro.before.Plus(ro.this, false), ir.Usage{}
		// Claude Code's fallback model answering: a reply told
		// whole names it; a stream named its model as it began
		// its prompt is the reply's, the messages before billed as
		// its Deferred (after)
		v := ro.usage(u)
		v.Restart = true
		if model == ro.replyModel {
			model = ""
		}
		v.Served = model
		r.emit(ir.Event{Kind: ir.KUsage, Usage: v, Model: model})
		return
	}
	ro.replyModel = model
	ro.begun = true
	ro.ownSearches = 0
	ro.before, ro.this = ro.lateUsage.gateway(), ir.Usage{}
	ro.lateUsage = cliUsage{}
	if ro.lateFrom != "" {
		ro.lateSpent, ro.lateFrom = ro.lateFrom, ""
	}
	ro.calls, ro.retold = claude.TextCalls{}, false
	r.mu.Lock()
	r.asked = nil
	r.mu.Unlock()
	// the start tells the reply's usage whole: the output of the
	// messages before is added even to none of its own. A call told
	// by itself has no message_delta to add it to, and the output
	// of the message before, written since, was lost (its rest,
	// byCallRest, when Claude Code's status line drew the message
	// as it streamed)
	start := u.gateway()
	ro.this.Add(start)
	r.emit(ir.Event{Kind: ir.KStart, MsgID: id, Model: model, Usage: start.After(ro.before, false)})
}

// hearCalls has the interactive mode's run tell the client a call of its
// tools as the MCP helper hands it over, when its message is not written
// in time.
func (ro *outputRead) hearCalls() {
	r := ro.r
	told, awaited := ro.told, ro.awaited
	written, unheard := ro.written, ro.unheard
	if r.tui {
		r.mu.Lock()
		r.onCall = func(id, name string, args json.RawMessage) {
			r.mu.Lock()
			atOnce := time.Since(r.answeredAt) < claude.SameMessageGap
			r.mu.Unlock()
			time.AfterFunc(claude.CallFirst, func() {
				ro.pmu.Lock()
				defer ro.pmu.Unlock()
				if ro.over || told[id] {
					return
				}
				// a call made at once after another's result, that one
				// told with the status line's usage, is another of its
				// message's: Claude Code asks for no other message
				// before it writes this one, once its calls are answered
				// (#9441), and the next one's call comes a round trip to
				// Anthropic later
				sameMessage := ro.callTook && atOnce
				// Claude Code runs its status line a moment after the
				// message ends (0.2s with 2.1.339): its usage is waited
				// for, for claude.StatusWait at most
				for until := time.Now().Add(claude.StatusWait); ro.statusOn && !ro.statusFresh && !sameMessage && !ro.over && !told[id]; {
					left := time.Until(until)
					if left <= 0 {
						log.Printf("claude: Claude Code's status line told no usage for a call within %v; its usage is told with the next reply", claude.StatusWait)
						break
					}
					ch := ro.statusCh
					ro.pmu.Unlock()
					select {
					case <-ch:
					case <-time.After(left):
					}
					ro.pmu.Lock()
				}
				if ro.over || told[id] {
					return
				}
				ro.settle()
				r.mu.Lock()
				waits := r.segment != nil && r.pending[id] != nil
				r.mu.Unlock()
				if !waits || len(args) == 0 || string(args) == "null" {
					// A call the client is not hearing now, or one with no
					// arguments to run (#4611: Claude Code calls a second
					// tool while its input is still being streamed), would
					// reach the client broken. The message written after it
					// carries its input whole: it tells the call from there.
					unheard[id] = true
					return
				}
				var u cliUsage
				if ro.statusFresh {
					u, ro.claimed, ro.statusFresh = ro.status, ro.status, false
					ro.byCall, ro.callTook = ro.status, true
				}
				ro.begin("msg_"+strings.ReplaceAll(newUUID(), "-", ""), r.model, u)
				name, _ = ro.toolStart(0, "mcp__magpie__"+name)
				told[id] = true
				if written[id] {
					delete(written, id)
				} else {
					awaited[id] = true
				}
				log.Printf("claude: Claude Code called %s before writing its message; the call is the reply", name)
				r.emit(ir.Event{Kind: ir.KToolStart, ID: id, Name: name})
				if len(args) > 0 {
					r.emit(ir.Event{Kind: ir.KToolArgs, Text: string(args)})
				}
				ro.end("tool_use")
				if !ro.inside {
					r.endSegment()
				}
			})
		}
		r.mu.Unlock()
	}
}

// refusal ends the reply as refused, once Claude Code went on from
// its refusal no more
func (ro *outputRead) refusal() {
	r := ro.r
	ro.refused, ro.cut = false, false
	r.emit(ir.Event{Kind: ir.KUsage, StopDetails: ro.refusedDetails})
	ro.refusedDetails = nil
	r.emit(ir.Event{Kind: ir.KStop, Stop: wire.StopFromAnthropic("refusal")})
	r.endSegment()
}

// heldIfRefused is a message's stop_details as told the client: a
// refusal's are held until it stands, the reply not ending on it
func (ro *outputRead) heldIfRefused(why string, raw json.RawMessage) json.RawMessage {
	r := ro.r
	d := wire.StopDetails(raw)
	if why != "refusal" || ro.theirs || r.schema {
		return d
	}
	if d != nil {
		ro.refusedDetails = d
	}
	return nil
}

// failed ends the reply with an error where it was cut short with
// nothing to go on in
func (ro *outputRead) failed(why string) {
	r := ro.r
	ro.cut = false
	r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code's stream from Anthropic was cut short " + why, Status: http.StatusBadGateway, RequestID: ro.reqID})
	r.endSegment()
}

// waitingOnReply is whether a request waits on the run's segment.
func (r *subscriptionRun) waitingOnReply() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.segment != nil
}

// replyUnended is whether a reply was begun on the run's segment, which
// is still open, and hasn't ended.
func (r *subscriptionRun) replyUnended() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.segment != nil && r.unended
}

// samePrompt is whether two usages are of one prompt: a message's, as its
// status line and its transcript tell it.
func samePrompt(a, b cliUsage) bool {
	return a.Input == b.Input && a.CacheRead == b.CacheRead && a.CacheWrite == b.CacheWrite
}

type cliUsage struct {
	Input         int                          `json:"input_tokens"`
	Output        int                          `json:"output_tokens"`
	CacheRead     int                          `json:"cache_read_input_tokens"`
	CacheWrite    int                          `json:"cache_creation_input_tokens"`
	CacheCreation *wire.AnthropicCacheCreation `json:"cache_creation"`
	OutputDetails struct {
		Thinking int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
	ServerToolUse *wire.AnthropicServerToolUse `json:"server_tool_use"`
}

func (u cliUsage) gateway() ir.Usage {
	out := ir.Usage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Reasoning: u.OutputDetails.Thinking}
	if c := u.CacheCreation; c != nil {
		out.CacheCreationReported = true
		out.CacheCreationHasCounts = c.Ephemeral5m+c.Ephemeral1h > 0
		out.CacheWrite = max(out.CacheWrite, c.Ephemeral5m+c.Ephemeral1h)
		out.CacheWrite1h = c.Ephemeral1h
	}
	if u.ServerToolUse != nil && u.ServerToolUse.WebSearchRequests > 0 {
		out.Searches = u.ServerToolUse.WebSearchRequests
	}
	return out
}

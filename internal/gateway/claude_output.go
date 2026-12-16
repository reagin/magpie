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
	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	providerclaude "github.com/yetone/magpie/internal/provider/claude"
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
	// A call to one of Claude Code's own tools (WebSearch) is run by Claude
	// Code, not the client: its block is left out, and the message it ends
	// goes on in the next one, so the client hears one reply.
	own := map[int]bool{} // this message's blocks that are such calls
	// With a schema the answer is what Claude Code's StructuredOutput call
	// gave once Claude Code took it as fitting: its result's
	// structured_output. A call that doesn't fit is told so and made again,
	// and a reply in words is asked for the call, so every message but one
	// calling a client's tool goes on into the next, as after Claude Code's
	// own call, and the text the model writes is left out.
	theirs := false // this message calls a client's tool
	inside := false // a message goes on after Claude Code's own call
	// A message Anthropic's safeguards stopped (stop_reason refusal) Claude
	// Code asks again once, then on its fallback model (its
	// model_refusal_fallback), and the reply goes on in the message that
	// answers, as after its own call. Ended there, the client was told a
	// refusal, and the gateway took it to another account or handed it
	// back, while Claude Code went on to answer (Chixi_Fang on X). Only a
	// refusal still standing at the turn's result ends the reply as one.
	refused := false          // a refusal Claude Code may go on from
	var refusedDetails []byte // its stop_details, told only if it stands
	replyModel := ""          // the model the reply began with
	// what the messages before cost, as each message's usage counts only
	// itself and the client keeps the last it is told: their output is
	// told with this one's, their prompt billed only (after)
	var before, this ir.Usage
	var lateUsage cliUsage // a message left out as told by its call (onCall)
	// the message lateUsage is of, and the last one a reply took it from:
	// Claude Code writes a message a line a block, each with the whole
	// message's usage, and a line written after a reply took it is told
	// again by none
	var lateFrom, lateSpent string
	// A call told by itself is told before its message is written, and
	// its message's usage with it from what Claude Code's status line
	// said (claudetui's status): the latest message's, as Claude Code
	// ended it. Fresh is a usage of a message whose usage wasn't told yet:
	// its prompt isn't the last one told (claimed). A Claude Code whose
	// status line says nothing tells it a reply late, as lateUsage.
	var status, claimed cliUsage
	statusOn, statusFresh := false, false
	statusCh := make(chan struct{}) // closed as a fresh usage comes
	// byCall is the usage a call was told with: the message's lines
	// written later (Claude Code writes a line a block, each with the
	// message's usage) are told with only the output it didn't have
	// (byCallRest), matched by prompt as nothing else names the message
	var byCall cliUsage
	// callTook is whether a call took the latest status line's usage
	callTook := false
	claim := func(u cliUsage) {
		if u.Input+u.CacheRead+u.CacheWrite == 0 {
			return
		}
		claimed = u
		if statusFresh && samePrompt(status, u) {
			statusFresh = false
		}
	}
	byCallRest := func(u cliUsage) cliUsage {
		if byCall.Input+byCall.CacheRead+byCall.CacheWrite == 0 || !samePrompt(u, byCall) {
			return u
		}
		rest := cliUsage{Output: max(0, u.Output-byCall.Output), ServerToolUse: u.ServerToolUse}
		if rest.Output > 0 {
			rest.OutputDetails = u.OutputDetails
		}
		return rest
	}
	var reqID, errKind string // the last request's id, and how it failed
	// when the limit that turned the turn away renews, as its
	// rate_limit_event said: told with the turn's error (Event.Resets)
	var refusedTill time.Time
	// noteLimits keeps the allowance a reply told (a rate_limit_event's
	// rate_limit_info) as the account's
	noteLimits := func(info json.RawMessage) {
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
	usage := func(u cliUsage) ir.Usage {
		v := u.gateway()
		this.Add(v)
		return v.CarryUpdate(this, before)
	}
	// A stream Anthropic cut short (a dropped connection, a stall) Claude
	// Code ends with a message_stop of its own and no message_delta, and
	// asks again: streamed, then once more without a stream, whose answer
	// it tells only in whole messages, a block each (#726). That
	// message_stop ends nothing: the reply goes on in the attempt that
	// answers. Taken for the reply's end, it told the client end_turn with
	// the first attempt's usage (5 tokens out, the thinking so far, no
	// answer) and ended the run, its next turn writing the whole
	// conversation to the cache again.
	stopped := false // this message's message_delta said why it stopped
	cut := false     // an attempt was cut short, and Claude Code asks again
	shown := false   // this message has shown the client words or a call
	// the messages streamed: their whole messages come too, after their
	// stream has begun, in Claude Code's interactive mode (claudetui's
	// tap) as late as during the next message's stream
	streamed := map[string]bool{}
	// a message told in whole messages: its id, its stop, and its blocks
	// so far; it is whole when anything else comes, or nothing does for
	// claude.UnstreamedQuiet, as when Claude Code goes on to call the client's
	// tools and waits on them
	unstreamed, unstreamedStop, blocks := "", "", 0
	// The reply's tool calls written as text (claude.TextCalls), held back from
	// the client. A reply that ends with them and calls none of the
	// client's tools goes on: once its turn's result is in, the run is
	// told to make them (claude.TextCallsAsk), and the reply goes on in its next
	// message, as after Claude Code's own call. Only once a reply: told
	// again, the words go to the client as written.
	var calls claude.TextCalls
	// A turn whose result came with no message begun since the last one:
	// Claude Code took the user's message and answered nothing, or only
	// in words of its own (<synthetic>). Its segment, left open, was
	// closed empty when the run ended, and a reply asked for whole went
	// as a 200 with no content and no usage, which the client took for
	// the answer (steven_4422, 18 images to claude-sonnet-5-5).
	begun := false       // a message began since the turn's last result
	aside := ""          // what Claude Code said in its own words this turn
	retell := false      // the run is told to make its calls once this turn's result is in
	answerAsked := false // the interactive mode's turn was asked for its answer tool's call
	retold := false      // this reply was told so
	var pmu sync.Mutex   // held for each line, and by quiet's settle
	var quiet *time.Timer
	text := func(s string) {
		if s != "" && !r.schema {
			shown = true
			r.emit(ir.Event{Kind: ir.KText, Text: s})
		}
	}
	said := func(s string) { text(calls.Push(s)) }
	// what each message's end does, once its stop is known
	end := func(why string) {
		// A message that stops to call tools but shows the client none of
		// them, each told already by its own call (onCall), goes on too:
		// ended here, the client was told tool_use with no tool_use block,
		// a 200 it ends its turn on in silence (#9441, Claude Code 2.1.339
		// writing every message after its calls are answered). Claude Code
		// goes on once its calls' results are in, so the next message, or
		// the turn's result, ends the reply.
		if goesOn := why != "" && r.schema && !theirs || why == "tool_use" && !theirs; goesOn {
			inside = true // the answer is the next message's, or the result's
		} else if why == "refusal" && !theirs {
			// the attempt Claude Code retracts: its held words go with it
			inside, refused, calls = true, true, claude.TextCalls{}
		} else if why != "" {
			held, seen := calls.End()
			switch {
			case seen && !theirs && why == "end_turn" && !retold && r.stdin != nil:
				retell, retold, inside = true, true, true
				log.Printf("claude: a reply wrote its tool calls as text (%d bytes held back); its run is told to make them", len(held))
				return
			case seen && theirs:
				// it called the client's tools too: those are the reply's
				log.Printf("claude: a reply wrote tool calls as text beside real ones; the text (%d bytes) is left out", len(held))
			case seen:
				log.Printf("claude: a reply wrote its tool calls as text again; the client is told the words as written")
				text(held)
			default:
				text(held)
			}
			r.emit(ir.Event{Kind: ir.KStop, Stop: wire.StopFromAnthropic(why)})
		}
	}
	settle := func() { // pmu held
		if quiet != nil {
			quiet.Stop()
		}
		if unstreamed == "" {
			return
		}
		unstreamed = ""
		end(unstreamedStop)
		if !inside {
			r.endSegment()
		}
	}
	// toolStart says whether a tool_use block, index of this message, is a
	// call of the client's, to be handed over as name: Claude Code's own
	// calls (WebSearch, magpie's web search, a schema's StructuredOutput)
	// are its own to answer
	toolStart := func(index int, name string) (string, bool) {
		if r.schema && name == "StructuredOutput" {
			own[index] = true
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
			own[index] = true
			return "", false
		}
		theirs, shown = true, true
		r.mu.Lock()
		r.asked = append(r.asked, name)
		r.mu.Unlock()
		return name, true
	}
	// begin starts a message: the reply's first, or one it goes on in,
	// after Claude Code's own call or an attempt cut short
	ownSearches := 0
	begin := func(id, model string, u cliUsage) {
		own, theirs, stopped, shown = map[int]bool{}, false, false, false
		if inside || cut {
			inside, cut, refused, refusedDetails = false, false, false, nil
			before, this = before.Plus(this, false), ir.Usage{}
			// Claude Code's fallback model answering: a reply told
			// whole names it; a stream named its model as it began
			// its prompt is the reply's, the messages before billed as
			// its Deferred (after)
			v := usage(u)
			v.Restart = true
			if model == replyModel {
				model = ""
			}
			v.Served = model
			r.emit(ir.Event{Kind: ir.KUsage, Usage: v, Model: model})
			return
		}
		replyModel = model
		begun = true
		ownSearches = 0
		before, this = lateUsage.gateway(), ir.Usage{}
		lateUsage = cliUsage{}
		if lateFrom != "" {
			lateSpent, lateFrom = lateFrom, ""
		}
		calls, retold = claude.TextCalls{}, false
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
		this.Add(start)
		r.emit(ir.Event{Kind: ir.KStart, MsgID: id, Model: model, Usage: start.After(before, false)})
	}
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
	told := map[string]bool{}    // the client's calls it was shown
	awaited := map[string]bool{} // calls told by themselves, their message not written yet
	written := map[string]bool{} // calls in a message left out, not made yet
	unheard := map[string]bool{} // calls held back: no reply to tell them in, or their input not written yet
	lateID := ""                 // the message left out
	owed := map[string]bool{}    // the calls awaited as it began, which it was to have
	over := false                // the output has ended
	if r.tui {
		r.mu.Lock()
		r.onCall = func(id, name string, args json.RawMessage) {
			r.mu.Lock()
			atOnce := time.Since(r.answeredAt) < claude.SameMessageGap
			r.mu.Unlock()
			time.AfterFunc(claude.CallFirst, func() {
				pmu.Lock()
				defer pmu.Unlock()
				if over || told[id] {
					return
				}
				// a call made at once after another's result, that one
				// told with the status line's usage, is another of its
				// message's: Claude Code asks for no other message
				// before it writes this one, once its calls are answered
				// (#9441), and the next one's call comes a round trip to
				// Anthropic later
				sameMessage := callTook && atOnce
				// Claude Code runs its status line a moment after the
				// message ends (0.2s with 2.1.339): its usage is waited
				// for, for claude.StatusWait at most
				for until := time.Now().Add(claude.StatusWait); statusOn && !statusFresh && !sameMessage && !over && !told[id]; {
					left := time.Until(until)
					if left <= 0 {
						log.Printf("claude: Claude Code's status line told no usage for a call within %v; its usage is told with the next reply", claude.StatusWait)
						break
					}
					ch := statusCh
					pmu.Unlock()
					select {
					case <-ch:
					case <-time.After(left):
					}
					pmu.Lock()
				}
				if over || told[id] {
					return
				}
				settle()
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
				if statusFresh {
					u, claimed, statusFresh = status, status, false
					byCall, callTook = status, true
				}
				begin("msg_"+strings.ReplaceAll(newUUID(), "-", ""), r.model, u)
				name, _ = toolStart(0, "mcp__magpie__"+name)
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
				end("tool_use")
				if !inside {
					r.endSegment()
				}
			})
		}
		r.mu.Unlock()
	}
	// refusal ends the reply as refused, once Claude Code went on from
	// its refusal no more
	refusal := func() {
		refused, cut = false, false
		r.emit(ir.Event{Kind: ir.KUsage, StopDetails: refusedDetails})
		refusedDetails = nil
		r.emit(ir.Event{Kind: ir.KStop, Stop: wire.StopFromAnthropic("refusal")})
		r.endSegment()
	}
	// heldIfRefused is a message's stop_details as told the client: a
	// refusal's are held until it stands, the reply not ending on it
	heldIfRefused := func(why string, raw json.RawMessage) json.RawMessage {
		d := wire.StopDetails(raw)
		if why != "refusal" || theirs || r.schema {
			return d
		}
		if d != nil {
			refusedDetails = d
		}
		return nil
	}
	// failed ends the reply with an error where it was cut short with
	// nothing to go on in
	failed := func(why string) {
		cut = false
		r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code's stream from Anthropic was cut short " + why, Status: http.StatusBadGateway, RequestID: reqID})
		r.endSegment()
	}
	line := func(b []byte) {
		var envelope struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
			IsError bool   `json:"is_error"`
			// Claude Code's session, on its init message
			SessionID string `json:"session_id"`
			Result    string `json:"result"`
			// the answer fitting the schema, with --json-schema, and what
			// went wrong in a turn that ended without one
			StructuredOutput json.RawMessage `json:"structured_output"`
			Errors           []string        `json:"errors"`
			// Anthropic's id for the request, on the messages it answered,
			// and on a failure the HTTP status Claude Code got and its
			// name for the kind of error (rate_limit, server_error…)
			RequestID      string          `json:"request_id"`
			APIErrorStatus int             `json:"api_error_status"`
			ErrorKind      json.RawMessage `json:"error"`
			// what Claude Code's WebSearch found, on the message that
			// answers its call
			ToolUseResult json.RawMessage `json:"tool_use_result"`
			// what the account has left, as Anthropic told Claude Code
			RateLimitInfo json.RawMessage `json:"rate_limit_info"`
			// Claude Code's answer to a control request (rewind)
			Response json.RawMessage `json:"response"`
			// a user message it took from its input, by the uuid it was
			// given, and where it is: queued, started, completed
			CommandUUID string `json:"command_uuid"`
			State       string `json:"state"`
			// an assistant message, one of its blocks at a time; raw, as
			// a user message's content may be a string. UUID is its line's
			// in the session (lines).
			Message json.RawMessage `json:"message"`
			UUID    string          `json:"uuid"`
			Event   struct {
				Type    string `json:"type"`
				Index   int    `json:"index"`
				Message struct {
					ID    string   `json:"id"`
					Model string   `json:"model"`
					Usage cliUsage `json:"usage"`
				} `json:"message"`
				ContentBlock struct {
					Type string `json:"type"`
					ID   string `json:"id"`
					Name string `json:"name"`
					Text string `json:"text"`
				} `json:"content_block"`
				Delta struct {
					Type             string          `json:"type"`
					Text             string          `json:"text"`
					Thinking         string          `json:"thinking"`
					EstimatedTokens  *int            `json:"estimated_tokens"`
					Signature        string          `json:"signature"`
					PartialJSON      string          `json:"partial_json"`
					StopReason       string          `json:"stop_reason"`
					SafeguardResults json.RawMessage `json:"safeguard_results"`
					StopDetails      json.RawMessage `json:"stop_details"`
				} `json:"delta"`
				Usage cliUsage `json:"usage"`
			} `json:"event"`
		}
		if json.Unmarshal(b, &envelope) != nil {
			return
		}
		if envelope.Type == "system" && envelope.Subtype == claudetui.StatusSubtype {
			// what the status line said is no message's end either
			if len(envelope.RateLimitInfo) > 0 {
				// the allowance a reply told, as the tap told it before
				// Claude Code 2.1.339 stopped loading it: a setup-token
				// account has no other reading. It says no status, so
				// nothing is refused
				noteLimits(envelope.RateLimitInfo)
				return
			}
			var st struct {
				Usage cliUsage `json:"usage"`
			}
			_ = json.Unmarshal(b, &st)
			statusOn = true
			u := st.Usage
			if u.Input+u.CacheRead+u.CacheWrite == 0 || samePrompt(u, claimed) {
				return
			}
			if statusFresh && samePrompt(u, status) {
				status = u // drawn again as the message streams on: its output grew
				return
			}
			status, statusFresh, callTook = u, true, false
			close(statusCh)
			statusCh = make(chan struct{})
			return
		}
		if envelope.Type == "control_response" && claude.Looked(envelope.Response) {
			// a look at the screen (screen) comes at any time, and is
			// no message's end: one told in whole messages goes on
			r.answered(envelope.Response)
			return
		}
		var whole struct {
			ID               string          `json:"id"`
			Model            string          `json:"model"`
			StopReason       string          `json:"stop_reason"`
			Usage            cliUsage        `json:"usage"`
			SafeguardResults json.RawMessage `json:"safeguard_results"`
			StopDetails      json.RawMessage `json:"stop_details"`
			Content          []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Thinking  string          `json:"thinking"`
				Signature string          `json:"signature"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Input     json.RawMessage `json:"input"`
			} `json:"content"`
		}
		if envelope.Type == "assistant" {
			_ = json.Unmarshal(envelope.Message, &whole)
			var ids []string
			for _, c := range whole.Content {
				if c.Type == "tool_use" && strings.HasPrefix(c.Name, "mcp__magpie__") && c.ID != "" {
					ids = append(ids, c.ID)
				}
			}
			msg := ""
			if !streamed[whole.ID] {
				msg = whole.ID
			}
			r.noteLines(envelope.UUID, whole.Model, msg, ids)
		}
		// a message not streamed is told by its id: a streamed one's
		// whole messages come after its stream's events, under its id;
		// Claude Code's own (an error it tells as a message) is
		// <synthetic>
		next := envelope.Type == "assistant" && whole.ID != "" && !streamed[whole.ID] && whole.Model != "<synthetic>"
		if unstreamed != "" && !(next && whole.ID == unstreamed) {
			settle()
		}
		if envelope.Type == "control_response" {
			r.answered(envelope.Response)
			return
		}
		if envelope.Type == "command_lifecycle" {
			r.mu.Lock()
			if ch := r.queued[envelope.CommandUUID]; ch != nil {
				close(ch)
				delete(r.queued, envelope.CommandUUID)
			}
			r.mu.Unlock()
			return
		}
		if envelope.Type == "system" && envelope.Subtype == "init" && envelope.SessionID != "" {
			r.mu.Lock()
			r.sessionID = envelope.SessionID
			r.mu.Unlock()
			return
		}
		if envelope.Type == "rate_limit_event" {
			noteLimits(envelope.RateLimitInfo)
			refusedTill = claude.RejectedTill(envelope.RateLimitInfo, time.Now())
			return
		}
		if envelope.Type == "result" && retell && !envelope.IsError {
			// the turn whose reply wrote its calls as text is over: the run
			// is told to make them, and the reply goes on in its answer
			retell = false
			calls = claude.TextCalls{}
			ask, _ := json.Marshal(map[string]any{"type": "user", "uuid": newUUID(), "message": map[string]any{"role": "user",
				"content": []map[string]any{{"type": "text", "text": claude.TextCallsAsk}}}})
			if err := r.tell(ask); err != nil {
				inside = false
				r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code could not be told to make the tool calls its reply wrote as text: " + err.Error(), Status: http.StatusBadGateway, RequestID: reqID})
				r.endSegment()
			}
			return
		}
		if envelope.Type == "result" && r.schema && r.tui && inside && !envelope.IsError && !refused && !cut {
			// the interactive mode's answer is its answer tool's call
			// (claude_tui_schema.go); a turn that ended without one is
			// asked for it once, and the reply goes on in its answer
			if a := r.takeAnswer(); a != nil {
				envelope.StructuredOutput = a
			} else if r.answerName != "" && !answerAsked {
				answerAsked = true
				ask, _ := json.Marshal(map[string]any{"type": "user", "uuid": newUUID(), "message": map[string]any{"role": "user",
					"content": []map[string]any{{"type": "text", "text": claude.AnswerAsk(r.answerName)}}}})
				if err := r.tell(ask); err == nil {
					return
				}
			}
		}
		if envelope.Type == "result" {
			retell, answerAsked = false, false
			defer func() { refusedTill = time.Time{} }() // the next turn's is its own
			silent, said := !begun, aside
			begun, aside = false, ""
			// a turn that failed — out of quota, rate limited — ends with
			// this and no message_stop, the CLI waiting on its next input:
			// the reply ends here, or it would wait with it (#177)
			waiting := r.schema && inside
			// a reply going on past a message that showed the client no
			// call (end) whose turn ended with no message after it
			goingOn := !r.schema && inside && !refused
			standing := refused
			inside, refused = false, false
			switch {
			case standing && envelope.APIErrorStatus == 0:
				// nothing came after the refusal: with no model left to
				// fall back on, Claude Code ends the turn on it, failed
				// (its model_refusal_no_fallback, told in an error of its
				// own); a retry that failed has its status
				refusal()
			case envelope.IsError:
				cut = false
				text := envelope.Result
				if text == "" && waiting {
					text = "Claude Code gave no answer fitting the schema (" + envelope.Subtype + ")"
					if len(envelope.Errors) > 0 {
						text += ": " + strings.Join(envelope.Errors, "; ")
					}
				}
				// Anthropic refused the account's sign-in, or Claude Code
				// has none for it (its authentication_failed, as "Not
				// logged in · Please run /login"): kept on it, so it isn't
				// run again on that one (provider/claude_auth.go), and the
				// failure is told as the account's sign-in, which serve
				// neither asks again after a pause nor rests (failAuth):
				// as a 502 it was asked six times in a minute, each request
				// over (gakiclin1 on X) — not when Claude Code's own run
				// went on as another account, which is read only for such
				// an error
				if user, own := claude.OwnerAccount(r.owned()); user != "" &&
					providerclaude.CodeSignInLost(errKind, envelope.APIErrorStatus, text) {
					text = providerclaude.SignInLostWords(text)
					if !(own && provider.ClaudeCodeMovedOff(user)) {
						provider.NoteClaudeSignInFailure(user, r.loginVersion, text)
					}
				}
				r.emit(ir.Event{Kind: ir.KError, Text: text, Status: envelope.APIErrorStatus, Code: errKind, RequestID: reqID, Resets: refusedTill})
				r.endSegment()
			case cut:
				failed("and Claude Code ended the turn without asking again")
			case waiting && len(envelope.StructuredOutput) > 0 && string(envelope.StructuredOutput) != "null":
				r.emit(ir.Event{Kind: ir.KText, Text: string(envelope.StructuredOutput)})
				r.emit(ir.Event{Kind: ir.KStop, Stop: "stop"})
				r.endSegment()
			case waiting:
				r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code ended the turn with no answer fitting the schema", RequestID: reqID})
				r.endSegment()
			case goingOn:
				held, _ := calls.End()
				text(held)
				r.emit(ir.Event{Kind: ir.KStop, Stop: wire.StopFromAnthropic("end_turn")})
				r.endSegment()
			case silent && r.waitingOnReply():
				r.emit(ir.Event{Kind: ir.KError, Text: claude.NoAnswer(said, envelope.Result), Status: http.StatusBadGateway, RequestID: reqID})
				r.endSegment()
			}
			return
		}
		if envelope.Type == "assistant" && whole.Model == "<synthetic>" {
			for _, c := range whole.Content {
				if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
					aside = strings.TrimSpace(c.Text)
				}
			}
		}
		if envelope.Type == "assistant" {
			// a failure says how it failed here, before its result
			if envelope.RequestID != "" {
				reqID = envelope.RequestID
			}
			var kind string
			_ = json.Unmarshal(envelope.ErrorKind, &kind)
			errKind = kind
			if !next {
				return
			}
			claim(whole.Usage)
			// a message whose usage its call told is told with the rest
			wholeUsage := byCallRest(whole.Usage)
			anyUnheard := false
			for _, c := range whole.Content {
				if c.Type == "tool_use" && unheard[c.ID] {
					anyUnheard = true
					break
				}
			}
			if whole.ID != lateID && whole.ID != unstreamed {
				// Only the calls the message left out was to have are
				// given up on: one told by itself since waits for this
				// message, the first written after it. The message left
				// out an earlier turn isn't this one's: taken for it, its
				// calls were dropped from those awaited and this message
				// told the client whole.
				missing := 0
				for id := range owed {
					if awaited[id] {
						delete(awaited, id)
						missing++
					}
				}
				// A message that ends the turn called nothing, so none of
				// those awaited will be written: left out, it would be lost,
				// and nothing else would end the reply.
				if whole.StopReason == "end_turn" || whole.StopReason == "stop_sequence" {
					missing += len(awaited)
					clear(awaited)
				}
				if missing > 0 {
					log.Printf("claude: %d calls told by themselves were not in the message written after them", missing)
				}
				clear(owed)
				lateID = ""
				if len(awaited) > 0 && !anyUnheard {
					lateID = whole.ID
					for id := range awaited {
						owed[id] = true
					}
				}
			}
			if whole.ID == lateID && !anyUnheard {
				if whole.ID != lateSpent {
					lateUsage, lateFrom = wholeUsage, whole.ID
				}
				for _, c := range whole.Content {
					if c.Type != "tool_use" {
						continue
					}
					if awaited[c.ID] {
						delete(awaited, c.ID)
					} else if !told[c.ID] {
						written[c.ID] = true // told when it is made
					}
				}
				return
			}
			// asked again without a stream, after attempts cut short:
			// the answer is told here only
			if whole.ID != unstreamed {
				begin(whole.ID, whole.Model, wholeUsage)
				unstreamed, blocks = whole.ID, 0
			}
			unstreamedStop = whole.StopReason
			var raws struct {
				Content []json.RawMessage `json:"content"`
			}
			for i, c := range whole.Content {
				index := blocks
				blocks++
				switch c.Type {
				case "redacted_thinking":
					// sealed whole, as Anthropic wrote it (#1445)
					if raws.Content == nil {
						_ = json.Unmarshal(envelope.Message, &raws)
					}
					if i < len(raws.Content) {
						r.emit(ir.Event{Kind: ir.KSealed, Name: ir.SealAnthropic, Text: string(raws.Content[i])})
					}
				case "thinking":
					r.emit(ir.Event{Kind: ir.KThinkStart})
					if c.Thinking != "" {
						r.emit(ir.Event{Kind: ir.KThink, Text: c.Thinking})
					}
					if c.Signature != "" {
						r.emit(ir.Event{Kind: ir.KSig, Name: ir.SealAnthropic, Text: c.Signature})
					}
				case "text":
					said(c.Text)
				case "tool_use":
					delete(awaited, c.ID)
					if told[c.ID] {
						continue // its call told the client itself already
					}
					// a call held back (#4611) is told here, whole
					delete(unheard, c.ID)
					name, theirs := toolStart(index, c.Name)
					if !theirs {
						continue
					}
					told[c.ID] = true
					r.emit(ir.Event{Kind: ir.KToolStart, ID: c.ID, Name: name})
					if len(c.Input) > 0 {
						r.emit(ir.Event{Kind: ir.KToolArgs, Text: string(c.Input)})
					}
				}
			}
			r.emit(ir.Event{Kind: ir.KUsage, Usage: usage(wholeUsage), RequestID: reqID, SafeguardResults: whole.SafeguardResults, StopDetails: heldIfRefused(whole.StopReason, whole.StopDetails)})
			if quiet != nil {
				quiet.Stop()
			}
			quiet = time.AfterFunc(claude.UnstreamedQuiet, func() {
				pmu.Lock()
				defer pmu.Unlock()
				settle()
			})
			return
		}
		var searched struct {
			Query   string            `json:"query"`
			Results []json.RawMessage `json:"results"`
		}
		if envelope.Type == "user" && json.Unmarshal(envelope.ToolUseResult, &searched) == nil && searched.Query != "" && searched.Results != nil {
			var hits []ir.Hit
			ran := 0
			for _, raw := range searched.Results {
				var found struct {
					Content []ir.Hit `json:"content"`
				}
				if json.Unmarshal(raw, &found) == nil && found.Content != nil {
					ran++
					hits = append(hits, found.Content...)
				}
			}
			r.emit(ir.Event{Kind: ir.KSearch, Text: searched.Query, Hits: hits})
			if ran > 0 {
				ownSearches += ran
				r.emit(ir.Event{Kind: ir.KUsage, Usage: ir.Usage{Searches: ownSearches}})
			}
			return
		}
		if envelope.Type != "stream_event" {
			return
		}
		e := envelope.Event
		switch e.Type {
		case "message_start":
			streamed[e.Message.ID] = true
			r.replyBegun(e.Message.ID)
			begin(e.Message.ID, e.Message.Model, e.Message.Usage)
		case "content_block_start":
			switch e.ContentBlock.Type {
			case "tool_use":
				if name, theirs := toolStart(e.Index, e.ContentBlock.Name); theirs {
					// shown, its call doesn't tell it again (onCall)
					told[e.ContentBlock.ID] = true
					r.emit(ir.Event{Kind: ir.KToolStart, ID: e.ContentBlock.ID, Name: name})
				}
			case "text":
				said(e.ContentBlock.Text)
			case "thinking":
				// a block of its own, signed with no text or not (#1445)
				r.emit(ir.Event{Kind: ir.KThinkStart})
			case "redacted_thinking":
				var raw struct {
					Event struct {
						Block json.RawMessage `json:"content_block"`
					} `json:"event"`
				}
				if json.Unmarshal(b, &raw) == nil && len(raw.Event.Block) > 0 {
					r.emit(ir.Event{Kind: ir.KSealed, Name: ir.SealAnthropic, Text: string(raw.Event.Block)})
				}
			}
		case "content_block_delta":
			switch e.Delta.Type {
			case "text_delta":
				said(e.Delta.Text)
			case "thinking_delta":
				r.emit(ir.Event{Kind: ir.KThink, Text: e.Delta.Thinking, Estimated: e.Delta.EstimatedTokens})
			case "signature_delta":
				r.emit(ir.Event{Kind: ir.KSig, Name: ir.SealAnthropic, Text: e.Delta.Signature})
			case "input_json_delta":
				if !own[e.Index] {
					r.emit(ir.Event{Kind: ir.KToolArgs, Text: e.Delta.PartialJSON})
				}
			}
		case "message_delta":
			r.emit(ir.Event{Kind: ir.KUsage, Usage: usage(e.Usage), RequestID: reqID, SafeguardResults: e.Delta.SafeguardResults, StopDetails: heldIfRefused(e.Delta.StopReason, e.Delta.StopDetails)})
			if e.Delta.StopReason != "" {
				stopped = true
			}
			end(e.Delta.StopReason)
		case "message_stop":
			switch {
			case inside:
			case !stopped && shown:
				// what the client was shown can't be taken back, nor
				// the attempt's answer added to it: Claude Code's own
				// request is the client's to make again
				failed("after the reply had begun")
			case !stopped:
				cut = true
			default:
				r.endSegment()
			}
		}
	}
	for s.Scan() {
		pmu.Lock()
		line(s.Bytes())
		pmu.Unlock()
	}
	pmu.Lock()
	defer pmu.Unlock()
	over = true
	settle()
	if err := s.Err(); err != nil && !errors.Is(err, os.ErrClosed) {
		r.emit(ir.Event{Kind: ir.KError, Text: err.Error()})
	} else if cut {
		failed("and Claude Code stopped")
	} else if refused {
		refusal()
	} else if r.replyUnended() {
		// Claude Code exited after its reply began, with no message_stop
		// nor a result: only its message_start, or part of its text, was
		// heard. Closed as it was, the segment went to the client as a
		// reply that ended, a 200 with nothing or part of the answer, and
		// the agent took it as done (#4822). It is a failure: a status
		// before anything was sent, else the stream's error event
		r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code " + r.endedBefore("ended its reply").Error(), Status: http.StatusBadGateway, RequestID: reqID})
		r.endSegment()
	}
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

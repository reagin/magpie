package gateway

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	providerclaude "github.com/yetone/magpie/internal/provider/claude"
)

// line reads one line of Claude Code's output and tells the client what
// it adds to the reply.
func (ro *outputRead) line(b []byte) {
	ol := &outputLine{ro: ro, b: b}
	if json.Unmarshal(b, &ol.envelope) != nil {
		return
	}
	if ol.statusLine() {
		return
	}
	ol.readWhole()
	if ol.runNotes() {
		return
	}
	if ol.retellCalls() {
		return
	}
	if ol.askAnswer() {
		return
	}
	if ol.result() {
		return
	}
	if ol.message() {
		return
	}
	if ol.search() {
		return
	}
	ol.streamEvent()
}

// outputLine is one line of Claude Code's output being read: the envelope
// it came in, and the message an assistant line carries whole.
type outputLine struct {
	// what line was given
	ro *outputRead
	b  []byte

	// set by line
	envelope struct {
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

	// set by readWhole
	whole struct {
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
	next bool
}

// statusLine reads what Claude Code's status line said, and a look at the
// screen: lines that end no message.
func (ol *outputLine) statusLine() bool {
	ro, b := ol.ro, ol.b
	r := ro.r
	if ol.envelope.Type == "system" && ol.envelope.Subtype == claudetui.StatusSubtype {
		// what the status line said is no message's end either
		if len(ol.envelope.RateLimitInfo) > 0 {
			// the allowance a reply told, as the tap told it before
			// Claude Code 2.1.339 stopped loading it: a setup-token
			// account has no other reading. It says no status, so
			// nothing is refused
			ro.noteLimits(ol.envelope.RateLimitInfo)
			return true
		}
		var st struct {
			Usage cliUsage `json:"usage"`
		}
		_ = json.Unmarshal(b, &st)
		ro.statusOn = true
		u := st.Usage
		if u.Input+u.CacheRead+u.CacheWrite == 0 || samePrompt(u, ro.claimed) {
			return true
		}
		if ro.statusFresh && samePrompt(u, ro.status) {
			ro.status = u // drawn again as the message streams on: its output grew
			return true
		}
		ro.status, ro.statusFresh, ro.callTook = u, true, false
		close(ro.statusCh)
		ro.statusCh = make(chan struct{})
		return true
	}
	if ol.envelope.Type == "control_response" && claude.Looked(ol.envelope.Response) {
		// a look at the screen (screen) comes at any time, and is
		// no message's end: one told in whole messages goes on
		r.answered(ol.envelope.Response)
		return true
	}
	return false
}

// readWhole reads the message an assistant line carries whole and notes
// where in the session its calls are; a line of another message ends the
// one told in whole messages.
func (ol *outputLine) readWhole() {
	ro := ol.ro
	r, streamed := ro.r, ro.streamed
	if ol.envelope.Type == "assistant" {
		_ = json.Unmarshal(ol.envelope.Message, &ol.whole)
		var ids []string
		for _, c := range ol.whole.Content {
			if c.Type == "tool_use" && strings.HasPrefix(c.Name, "mcp__magpie__") && c.ID != "" {
				ids = append(ids, c.ID)
			}
		}
		msg := ""
		if !streamed[ol.whole.ID] {
			msg = ol.whole.ID
		}
		r.noteLines(ol.envelope.UUID, ol.whole.Model, msg, ids)
	}
	// a message not streamed is told by its id: a streamed one's
	// whole messages come after its stream's events, under its id;
	// Claude Code's own (an error it tells as a message) is
	// <synthetic>
	ol.next = ol.envelope.Type == "assistant" && ol.whole.ID != "" && !streamed[ol.whole.ID] && ol.whole.Model != "<synthetic>"
	if ro.unstreamed != "" && !(ol.next && ol.whole.ID == ro.unstreamed) {
		ro.settle()
	}
}

// runNotes keeps what a line tells of the run rather than the reply: a
// control request's answer, a queued message taken in, the session, the
// account's limits.
func (ol *outputLine) runNotes() bool {
	ro := ol.ro
	r := ro.r
	if ol.envelope.Type == "control_response" {
		r.answered(ol.envelope.Response)
		return true
	}
	if ol.envelope.Type == "command_lifecycle" {
		r.mu.Lock()
		if ch := r.queued[ol.envelope.CommandUUID]; ch != nil {
			close(ch)
			delete(r.queued, ol.envelope.CommandUUID)
		}
		r.mu.Unlock()
		return true
	}
	if ol.envelope.Type == "system" && ol.envelope.Subtype == "init" && ol.envelope.SessionID != "" {
		r.mu.Lock()
		r.sessionID = ol.envelope.SessionID
		r.mu.Unlock()
		return true
	}
	if ol.envelope.Type == "rate_limit_event" {
		ro.noteLimits(ol.envelope.RateLimitInfo)
		ro.refusedTill = claude.RejectedTill(ol.envelope.RateLimitInfo, time.Now())
		return true
	}
	return false
}

// retellCalls tells the run, once the turn whose reply wrote its tool
// calls as text is over, to make them: the reply goes on in its answer.
func (ol *outputLine) retellCalls() bool {
	ro := ol.ro
	r := ro.r
	if ol.envelope.Type == "result" && ro.retell && !ol.envelope.IsError {
		// the turn whose reply wrote its calls as text is over: the run
		// is told to make them, and the reply goes on in its answer
		ro.retell = false
		ro.calls = claude.TextCalls{}
		ask, _ := json.Marshal(map[string]any{"type": "user", "uuid": newUUID(), "message": map[string]any{"role": "user",
			"content": []map[string]any{{"type": "text", "text": claude.TextCallsAsk}}}})
		if err := r.tell(ask); err != nil {
			ro.inside = false
			r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code could not be told to make the tool calls its reply wrote as text: " + err.Error(), Status: http.StatusBadGateway, RequestID: ro.reqID})
			r.endSegment()
		}
		return true
	}
	return false
}

// askAnswer takes the interactive mode's answer to a schema from its
// answer tool's call as the turn ends, or asks for the call once.
func (ol *outputLine) askAnswer() bool {
	ro := ol.ro
	r := ro.r
	if ol.envelope.Type == "result" && r.schema && r.tui && ro.inside && !ol.envelope.IsError && !ro.refused && !ro.cut {
		// the interactive mode's answer is its answer tool's call
		// (claude_tui_schema.go); a turn that ended without one is
		// asked for it once, and the reply goes on in its answer
		if a := r.takeAnswer(); a != nil {
			ol.envelope.StructuredOutput = a
		} else if r.answerName != "" && !ro.answerAsked {
			ro.answerAsked = true
			ask, _ := json.Marshal(map[string]any{"type": "user", "uuid": newUUID(), "message": map[string]any{"role": "user",
				"content": []map[string]any{{"type": "text", "text": claude.AnswerAsk(r.answerName)}}}})
			if err := r.tell(ask); err == nil {
				return true
			}
		}
	}
	return false
}

// result ends the reply at its turn's result: failed, refused, cut short,
// with the schema's answer, or with the words held back.
func (ol *outputLine) result() bool {
	ro := ol.ro
	r := ro.r
	if ol.envelope.Type == "result" {
		ro.retell, ro.answerAsked = false, false
		defer func() { ro.refusedTill = time.Time{} }() // the next turn's is its own
		silent, said := !ro.begun, ro.aside
		ro.begun, ro.aside = false, ""
		// a turn that failed — out of quota, rate limited — ends with
		// this and no message_stop, the CLI waiting on its next input:
		// the reply ends here, or it would wait with it (#177)
		waiting := r.schema && ro.inside
		// a reply going on past a message that showed the client no
		// call (end) whose turn ended with no message after it
		goingOn := !r.schema && ro.inside && !ro.refused
		standing := ro.refused
		ro.inside, ro.refused = false, false
		switch {
		case standing && ol.envelope.APIErrorStatus == 0:
			// nothing came after the refusal: with no model left to
			// fall back on, Claude Code ends the turn on it, failed
			// (its model_refusal_no_fallback, told in an error of its
			// own); a retry that failed has its status
			ro.refusal()
		case ol.envelope.IsError:
			ro.cut = false
			text := ol.envelope.Result
			if text == "" && waiting {
				text = "Claude Code gave no answer fitting the schema (" + ol.envelope.Subtype + ")"
				if len(ol.envelope.Errors) > 0 {
					text += ": " + strings.Join(ol.envelope.Errors, "; ")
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
				providerclaude.CodeSignInLost(ro.errKind, ol.envelope.APIErrorStatus, text) {
				text = providerclaude.SignInLostWords(text)
				if !(own && provider.ClaudeCodeMovedOff(user)) {
					provider.NoteClaudeSignInFailure(user, r.loginVersion, text)
				}
			}
			r.emit(ir.Event{Kind: ir.KError, Text: text, Status: ol.envelope.APIErrorStatus, Code: ro.errKind, RequestID: ro.reqID, Resets: ro.refusedTill})
			r.endSegment()
		case ro.cut:
			ro.failed("and Claude Code ended the turn without asking again")
		case waiting && len(ol.envelope.StructuredOutput) > 0 && string(ol.envelope.StructuredOutput) != "null":
			r.emit(ir.Event{Kind: ir.KText, Text: string(ol.envelope.StructuredOutput)})
			r.emit(ir.Event{Kind: ir.KStop, Stop: "stop"})
			r.endSegment()
		case waiting:
			r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code ended the turn with no answer fitting the schema", RequestID: ro.reqID})
			r.endSegment()
		case goingOn:
			held, _ := ro.calls.End()
			ro.text(held)
			r.emit(ir.Event{Kind: ir.KStop, Stop: wire.StopFromAnthropic("end_turn")})
			r.endSegment()
		case silent && r.waitingOnReply():
			r.emit(ir.Event{Kind: ir.KError, Text: claude.NoAnswer(said, ol.envelope.Result), Status: http.StatusBadGateway, RequestID: ro.reqID})
			r.endSegment()
		}
		return true
	}
	return false
}

// message tells the client a message Claude Code wrote whole rather than
// streamed, or keeps one written after its call was told by itself.
func (ol *outputLine) message() bool {
	ro := ol.ro
	r, told, awaited, written := ro.r, ro.told, ro.awaited, ro.written
	unheard, owed, next := ro.unheard, ro.owed, ol.next
	if ol.envelope.Type == "assistant" && ol.whole.Model == "<synthetic>" {
		for _, c := range ol.whole.Content {
			if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
				ro.aside = strings.TrimSpace(c.Text)
			}
		}
	}
	if ol.envelope.Type == "assistant" {
		// a failure says how it failed here, before its result
		if ol.envelope.RequestID != "" {
			ro.reqID = ol.envelope.RequestID
		}
		var kind string
		_ = json.Unmarshal(ol.envelope.ErrorKind, &kind)
		ro.errKind = kind
		if !next {
			return true
		}
		ro.claim(ol.whole.Usage)
		// a message whose usage its call told is told with the rest
		wholeUsage := ro.byCallRest(ol.whole.Usage)
		anyUnheard := false
		for _, c := range ol.whole.Content {
			if c.Type == "tool_use" && unheard[c.ID] {
				anyUnheard = true
				break
			}
		}
		if ol.whole.ID != ro.lateID && ol.whole.ID != ro.unstreamed {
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
			if ol.whole.StopReason == "end_turn" || ol.whole.StopReason == "stop_sequence" {
				missing += len(awaited)
				clear(awaited)
			}
			if missing > 0 {
				log.Printf("claude: %d calls told by themselves were not in the message written after them", missing)
			}
			clear(owed)
			ro.lateID = ""
			if len(awaited) > 0 && !anyUnheard {
				ro.lateID = ol.whole.ID
				for id := range awaited {
					owed[id] = true
				}
			}
		}
		if ol.whole.ID == ro.lateID && !anyUnheard {
			if ol.whole.ID != ro.lateSpent {
				ro.lateUsage, ro.lateFrom = wholeUsage, ol.whole.ID
			}
			for _, c := range ol.whole.Content {
				if c.Type != "tool_use" {
					continue
				}
				if awaited[c.ID] {
					delete(awaited, c.ID)
				} else if !told[c.ID] {
					written[c.ID] = true // told when it is made
				}
			}
			return true
		}
		// asked again without a stream, after attempts cut short:
		// the answer is told here only
		if ol.whole.ID != ro.unstreamed {
			ro.begin(ol.whole.ID, ol.whole.Model, wholeUsage)
			ro.unstreamed, ro.blocks = ol.whole.ID, 0
		}
		ro.unstreamedStop = ol.whole.StopReason
		var raws struct {
			Content []json.RawMessage `json:"content"`
		}
		for i, c := range ol.whole.Content {
			index := ro.blocks
			ro.blocks++
			switch c.Type {
			case "redacted_thinking":
				// sealed whole, as Anthropic wrote it (#1445)
				if raws.Content == nil {
					_ = json.Unmarshal(ol.envelope.Message, &raws)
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
				ro.said(c.Text)
			case "tool_use":
				delete(awaited, c.ID)
				if told[c.ID] {
					continue // its call told the client itself already
				}
				// a call held back (#4611) is told here, whole
				delete(unheard, c.ID)
				name, theirs := ro.toolStart(index, c.Name)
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
		r.emit(ir.Event{Kind: ir.KUsage, Usage: ro.usage(wholeUsage), RequestID: ro.reqID, SafeguardResults: ol.whole.SafeguardResults, StopDetails: ro.heldIfRefused(ol.whole.StopReason, ol.whole.StopDetails)})
		if ro.quiet != nil {
			ro.quiet.Stop()
		}
		ro.quiet = time.AfterFunc(claude.UnstreamedQuiet, func() {
			ro.pmu.Lock()
			defer ro.pmu.Unlock()
			ro.settle()
		})
		return true
	}
	return false
}

// search tells the client what Claude Code's own web search found, and
// counts the searches.
func (ol *outputLine) search() bool {
	ro := ol.ro
	r := ro.r
	var searched struct {
		Query   string            `json:"query"`
		Results []json.RawMessage `json:"results"`
	}
	if ol.envelope.Type == "user" && json.Unmarshal(ol.envelope.ToolUseResult, &searched) == nil && searched.Query != "" && searched.Results != nil {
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
			ro.ownSearches += ran
			r.emit(ir.Event{Kind: ir.KUsage, Usage: ir.Usage{Searches: ro.ownSearches}})
		}
		return true
	}
	return false
}

// streamEvent tells the client one event of a message Claude Code
// streams.
func (ol *outputLine) streamEvent() {
	ro, b := ol.ro, ol.b
	r, streamed, told := ro.r, ro.streamed, ro.told
	if ol.envelope.Type != "stream_event" {
		return
	}
	e := ol.envelope.Event
	switch e.Type {
	case "message_start":
		streamed[e.Message.ID] = true
		r.replyBegun(e.Message.ID)
		ro.begin(e.Message.ID, e.Message.Model, e.Message.Usage)
	case "content_block_start":
		switch e.ContentBlock.Type {
		case "tool_use":
			if name, theirs := ro.toolStart(e.Index, e.ContentBlock.Name); theirs {
				// shown, its call doesn't tell it again (onCall)
				told[e.ContentBlock.ID] = true
				r.emit(ir.Event{Kind: ir.KToolStart, ID: e.ContentBlock.ID, Name: name})
			}
		case "text":
			ro.said(e.ContentBlock.Text)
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
			ro.said(e.Delta.Text)
		case "thinking_delta":
			r.emit(ir.Event{Kind: ir.KThink, Text: e.Delta.Thinking, Estimated: e.Delta.EstimatedTokens})
		case "signature_delta":
			r.emit(ir.Event{Kind: ir.KSig, Name: ir.SealAnthropic, Text: e.Delta.Signature})
		case "input_json_delta":
			if !ro.own[e.Index] {
				r.emit(ir.Event{Kind: ir.KToolArgs, Text: e.Delta.PartialJSON})
			}
		}
	case "message_delta":
		r.emit(ir.Event{Kind: ir.KUsage, Usage: ro.usage(e.Usage), RequestID: ro.reqID, SafeguardResults: e.Delta.SafeguardResults, StopDetails: ro.heldIfRefused(e.Delta.StopReason, e.Delta.StopDetails)})
		if e.Delta.StopReason != "" {
			ro.stopped = true
		}
		ro.end(e.Delta.StopReason)
	case "message_stop":
		switch {
		case ro.inside:
		case !ro.stopped && ro.shown:
			// what the client was shown can't be taken back, nor
			// the attempt's answer added to it: Claude Code's own
			// request is the client's to make again
			ro.failed("after the reply had begun")
		case !ro.stopped:
			ro.cut = true
		default:
			r.endSegment()
		}
	}
}

package gateway

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// endedIncomplete says a Responses event ends its reply cut short —
// response.incomplete, or a completed one whose status says so — and why:
// for a reply wanted whole (wantWhole), no answer (#2274). A filter's
// reason is a refusal, read before this (streamEvent).
func endedIncomplete(ev []byte) (string, bool) {
	if !fastjson.BodyHas(ev, "incomplete") {
		return "", false
	}
	var data []byte
	for _, ln := range bytes.Split(ev, []byte("\n")) {
		if ln = bytes.TrimRight(ln, "\r"); bytes.HasPrefix(ln, []byte("data:")) {
			data = append(data, bytes.TrimSpace(ln[5:])...)
		}
	}
	var v struct {
		Type     string `json:"type"`
		Response struct {
			Status            string `json:"status"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &v) != nil {
		return "", false
	}
	if v.Type != "response.incomplete" && (v.Type != "response.completed" || v.Response.Status != "incomplete") {
		return "", false
	}
	why := "unknown"
	if d := v.Response.IncompleteDetails; d != nil && d.Reason != "" {
		why = d.Reason
	}
	return incompleteReply + " (" + why + ")", true
}

// incompleteReply opens what a reply wanted whole that ended incomplete
// failed with (endedIncomplete).
const incompleteReply = "the reply ended incomplete"

// eventEnd is where the first whole event in b ends, or -1.
func eventEnd(b []byte) int {
	for i := 0; i+1 < len(b); i++ {
		if b[i] != '\n' {
			continue
		}
		if b[i+1] == '\n' {
			return i + 2
		}
		if b[i+1] == '\r' && i+2 < len(b) && b[i+2] == '\n' {
			return i + 3
		}
	}
	return -1
}

const (
	eventContent = iota
	eventLead    // what comes before a reply's content: a start, a ping
	eventError
	eventRefusal      // the reply's end, by the vendor's safety filter
	eventRefusalError // the filter's error event: canceled like eventError
	eventBuffering    // a lead saying the reply is held back for safety checks
	eventThinking     // reasoning, before anything is said: a refusal may yet end it
	// eventEmptyEnd is a reply's end as it ends a whole turn — a stop,
	// not a cut at its length nor a filter's — in an event that says
	// nothing itself. The hold reads one only before anything was said
	// (scan): such a reply answered nothing at all (#6712, emptyEnded)
	eventEmptyEnd
	// eventBlank is text that says nothing: a lone space or newline, as a
	// relay's reply can begin with before it fails in its stream. Held as
	// a reply's frames are, so an error after it still fails the try and
	// the next one is asked; it has said something all the same, so a
	// reply that ends after it is no empty one (scan)
	eventBlank
)

// emptyEnded is what a try whose reply ended with nothing in it at all —
// no text, no reasoning, no call — fails with while a routing group's
// next member stands behind it (holdWriter.emptyFails, #6712): the
// empty reply's error, which the group answers with its next member and
// rests nobody for (#1221). aistudio2api, behind the magpie-gemini-web
// plugin, ended a 200 stream with only its role chunk and finish_reason
// "stop" when Google's every regeneration came back malformed, and the
// try stood as answered, the agent's turn ending with no reply and the
// group's agy-cli and google never asked. The last member's goes as it
// came: a reply meant to be empty ends there, asked of each member once.
const emptyEnded = emptyReply + ": it ended with nothing in it"

// endsEmptyChat, endsEmptyAnthropic and endsEmptyGemini tell whether a
// stop reason ends a turn a reply had nothing in (eventEmptyEnd): not one
// cut at its length (answersNothing) nor one a filter or an error ended,
// which say why themselves.
func endsEmptyChat(fin string) bool {
	_, filtered := filterReasons[fin]
	return fin != "" && fin != "length" && fin != "error" && !filtered
}

func endsEmptyAnthropic(stop string) bool {
	switch stop {
	case "end_turn", "stop_sequence", "tool_use":
		return true
	}
	return false
}

func endsEmptyGemini(fin string) bool {
	return fin == "STOP"
}

// streamPart is what one event of a reply carries of its content, in any
// protocol, to tell a reply begun from its empty frame (#248).
type streamPart struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Think string `json:"thinking"`
	// a Responses item's
	Content []struct {
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
	Summary []struct {
		Text string `json:"text"`
	} `json:"summary"`
}

// thought tells whether a part is reasoning, said or not yet: a thinking
// block, a reasoning item or its summary. It says nothing to the reader.
func (p streamPart) thought() bool {
	switch p.Type {
	case "thinking", "redacted_thinking", "summary_text", "reasoning_text", "reasoning":
		return true
	}
	return false
}

// said tells whether a part says anything an agent would show or act on:
// text, reasoning, a call. Of what isn't known, a call or a tool's part
// (web_search_call, mcp_tool_use, server_tool_use, ...) says something;
// anything else only frames the reply until something does (#1418).
func (p streamPart) said() bool {
	switch p.Type {
	case "text", "output_text", "summary_text", "reasoning_text":
		return p.Text != ""
	case "thinking":
		return p.Think != ""
	case "redacted_thinking":
		return false
	case "message":
		for _, c := range p.Content {
			if c.Text != "" || c.Refusal != "" {
				return true
			}
		}
		return false
	case "reasoning":
		for _, c := range p.Summary {
			if c.Text != "" {
				return true
			}
		}
		for _, c := range p.Content {
			if c.Text != "" {
				return true
			}
		}
		return false
	}
	return strings.Contains(p.Type, "call") || strings.Contains(p.Type, "tool") || strings.HasPrefix(p.Type, "mcp_")
}

// blankText is text that is there and says nothing: spaces, newlines.
func blankText(s string) bool { return s != "" && strings.TrimSpace(s) == "" }

// blank tells whether a part's text, all it says, is blank (blankText): a
// text block or output_text part, or a message item of nothing else.
func (p streamPart) blank() bool {
	switch p.Type {
	case "text", "output_text":
		return blankText(p.Text)
	case "message":
		some := false
		for _, c := range p.Content {
			if c.Refusal != "" || c.Text != "" && !blankText(c.Text) {
				return false
			}
			some = some || c.Text != ""
		}
		return some
	}
	return false
}

// streamEvent says what one server-sent event of a reply is, in any of the
// protocols an agent speaks: the start of a reply, its content, or an
// error — with the status that error stands for.
func streamEvent(ev []byte) (kind, status int, msg string) {
	var name string
	var data []byte
	for _, ln := range bytes.Split(ev, []byte("\n")) {
		ln = bytes.TrimRight(ln, "\r")
		switch {
		case bytes.HasPrefix(ln, []byte("event:")):
			name = strings.TrimSpace(string(ln[6:]))
		case bytes.HasPrefix(ln, []byte("data:")):
			data = append(data, bytes.TrimSpace(ln[5:])...)
		}
	}
	if name == "" && len(data) == 0 {
		return eventLead, 0, "" // a comment, a keep-alive
	}
	return eventOf(name, data)
}

// eventOf is streamEvent of an event already read: its name, "" for
// none, and its data.
func eventOf(name string, data []byte) (kind, status int, msg string) {
	var v struct {
		Type     string          `json:"type"`
		Error    json.RawMessage `json:"error"`
		Message  json.RawMessage `json:"message"` // a Responses error's; an Anthropic start's is the message
		Code     json.RawMessage `json:"code"`    // a Responses error event's own
		Response struct {
			Error             json.RawMessage `json:"error"`
			Status            string          `json:"status"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
			Output json.RawMessage `json:"output"`
			Usage  *rUsage         `json:"usage"`
		} `json:"response"`
		Choices *[]struct {
			Delta        map[string]any `json:"delta"`
			FinishReason *string        `json:"finish_reason"`
		} `json:"choices"`
		// Anthropic's: a text delta's, or message_delta's stop_reason;
		// Responses': a string of text
		Delta        json.RawMessage `json:"delta"`
		ContentBlock streamPart      `json:"content_block"`
		Item         streamPart      `json:"item"`
		Part         streamPart      `json:"part"`
		Text         *string         `json:"text"`
		Candidates   *[]struct {
			Content struct {
				Parts []json.RawMessage `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if json.Unmarshal(data, &v) != nil {
		return eventContent, 0, "" // [DONE], or what isn't ours to read
	}
	typ := v.Type
	if typ == "" {
		typ = name
	}
	errOf := func(raw json.RawMessage) (int, int, string) {
		msg := string(raw)
		var m string
		if json.Unmarshal(v.Message, &m) == nil && m != "" {
			msg += " " + m
		}
		if c := ""; !fastjson.Carries(raw) && json.Unmarshal(v.Code, &c) == nil && c != "" {
			// Responses' own error event says its code beside its
			// message, {"type":"error","code":"server_is_overloaded",…}:
			// read with only the message, an overload whose words don't
			// say so failed as a 502 (#9421)
			msg = c + " " + msg
		}
		if said := namedStatusOf(raw); said != 0 {
			// the error names its own status, and it is the one it fails
			// as (#4855), not the one its words guess
			return eventError, said, msg
		}
		return eventError, streamStatus(msg), msg
	}
	refusal := func(reason string) (int, int, string) {
		return eventRefusal, refusedStatus, refusedNote(reason)
	}
	switch {
	case typ == "error" || typ == "response.failed":
		raw := v.Error
		if len(v.Response.Error) > 0 && string(v.Response.Error) != "null" {
			raw = v.Response.Error
		}
		if len(raw) == 0 || string(raw) == "null" {
			// Responses' own error event: its code and message on it
			if note, ok := policyRefusal(data); ok {
				return eventRefusalError, refusedStatus, note
			}
		}
		if note, ok := policyRefusal(raw); ok {
			return eventRefusalError, refusedStatus, note
		}
		return errOf(raw)
	case len(v.Error) > 0 && string(v.Error) != "null":
		if note, ok := policyRefusal(v.Error); ok {
			return eventRefusalError, refusedStatus, note
		}
		return errOf(v.Error)
	// reasoning, before a word of the reply: held with it, and longer, for
	// a refusal after it to go to another as one with nothing said (#248)
	case typ == "content_block_start" && v.ContentBlock.thought(),
		typ == "content_block_delta" && anthropicDeltaThinks(v.Delta),
		(typ == "response.output_item.added" || typ == "response.output_item.done") && v.Item.thought(),
		(typ == "response.reasoning_summary_part.added" || typ == "response.reasoning_summary_part.done") && v.Part.thought(),
		typ == "response.reasoning_summary_text.delta", typ == "response.reasoning_text.delta",
		typ == "response.reasoning_summary_text.done", typ == "response.reasoning_text.done":
		return eventThinking, 0, ""
	// what only frames a reply, before anything is said in it — held with
	// its start, so a refusal after it can still go to another
	case typ == "content_block_start" && !v.ContentBlock.said(),
		typ == "content_block_stop",
		typ == "content_block_delta" && !anthropicDeltaSays(v.Delta),
		typ == "response.output_item.added" && !v.Item.said(),
		typ == "response.output_item.done" && !v.Item.said(),
		typ == "response.content_part.added" && !v.Part.said(),
		typ == "response.content_part.done" && !v.Part.said(),
		typ == "response.reasoning_summary_part.added" && !v.Part.said(),
		typ == "response.reasoning_summary_part.done" && !v.Part.said(),
		(typ == "response.output_text.delta" || typ == "response.reasoning_summary_text.delta" || typ == "response.reasoning_text.delta") && string(v.Delta) == `""`,
		(typ == "response.output_text.done" || typ == "response.reasoning_summary_text.done" || typ == "response.reasoning_text.done") && v.Text != nil && *v.Text == "":
		return eventLead, 0, ""
	// text that says nothing, before anything else was said: held as the
	// frames are, for an error after it to fail the try (eventBlank)
	case typ == "content_block_start" && v.ContentBlock.blank(),
		typ == "content_block_delta" && anthropicDeltaBlank(v.Delta),
		(typ == "response.output_item.added" || typ == "response.output_item.done") && v.Item.blank(),
		(typ == "response.content_part.added" || typ == "response.content_part.done") && v.Part.blank(),
		typ == "response.output_text.delta" && blankJSON(v.Delta),
		typ == "response.output_text.done" && v.Text != nil && blankText(*v.Text):
		return eventBlank, 0, ""
	case typ == "message_delta":
		var d struct {
			StopReason  string          `json:"stop_reason"`
			StopDetails json.RawMessage `json:"stop_details"`
		}
		if json.Unmarshal(v.Delta, &d) == nil && d.StopReason == "refusal" {
			return eventRefusal, refusedStatus, refusedDetail(d.StopReason, d.StopDetails)
		}
		if endsEmptyAnthropic(d.StopReason) {
			return eventEmptyEnd, 0, ""
		}
	case typ == "response.incomplete" || typ == "response.completed" && v.Response.Status == "incomplete":
		if d := v.Response.IncompleteDetails; d != nil {
			if r, ok := filterReasons[d.Reason]; ok {
				return refusal(r)
			}
		}
	case typ == "response.completed" && v.Response.Status != "incomplete" &&
		outputEmpty(v.Response.Output) && v.Response.Usage != nil && uncounted(v.Response.Usage.usage()):
		// completed, and the reply named its output empty and its usage
		// zero (#2471, MurmuredVelpro): no reply at all, as a translated
		// one that said nothing and counted nothing is (repliesCounted,
		// #2086). An event this reaches is one nothing was said before —
		// the hold lets the first content through and reads no event
		// beside it — so nothing of the try has reached the agent, and
		// the failure is still held for the group's next candidate
		return eventError, streamStatus(emptyCompleted), emptyCompleted
	case typ == "response.completed" && v.Response.Status == "completed":
		// a reply's end; read before anything was said, it said nothing
		return eventEmptyEnd, 0, ""
	case typ == "" && v.Candidates != nil:
		// a Gemini chunk
		if r, ok := filterReasons[v.PromptFeedback.BlockReason]; ok {
			return refusal(r)
		}
		thinks, blank := false, false
		for _, c := range *v.Candidates {
			for _, p := range c.Content.Parts {
				var part struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				}
				if json.Unmarshal(p, &part) == nil && part.Thought && part.Text != "" {
					thinks = true // its reasoning, said to nobody yet
					continue
				}
				if json.Unmarshal(p, &part) == nil && blankText(part.Text) {
					blank = true
					continue
				}
				if json.Unmarshal(p, &part) != nil || part.Text != "" || !fastjson.BodyHas(p, `"text"`) {
					return eventContent, 0, "" // text, or a call
				}
			}
			if r, ok := filterReasons[c.FinishReason]; ok {
				return refusal(r)
			}
			if !blank && !thinks && endsEmptyGemini(c.FinishReason) {
				return eventEmptyEnd, 0, ""
			}
			if c.FinishReason != "" {
				return eventContent, 0, ""
			}
		}
		if blank {
			return eventBlank, 0, ""
		}
		if thinks {
			return eventThinking, 0, ""
		}
		return eventLead, 0, ""
	case typ == "" && len(v.PromptFeedback.BlockReason) > 0:
		if r, ok := filterReasons[v.PromptFeedback.BlockReason]; ok {
			return refusal(r)
		}
	case typ == "ping", typ == "message_start", typ == "response.created", typ == "response.in_progress", typ == "response.queued":
		return eventLead, 0, ""
	case typ == "response.metadata":
		// the ChatGPT backend's word on the turn, ahead of the reply: its
		// safety buffering, moderation, a verification it recommends.
		// Taken for content, it let the stream through, and the
		// response.failed bio_policy after it went to Codex (#248)
		if fastjson.BodyHas(data, `"safety_buffering"`) {
			return eventBuffering, 0, ""
		}
		return eventLead, 0, ""
	case strings.HasPrefix(typ, "codex."):
		// the ChatGPT backend's word on the account (codex.rate_limits),
		// ahead of the reply: taken for content, it let the stream
		// through, and a refusal after it (response.failed) went to the
		// agent rather than tried again
		return eventLead, 0, ""
	case typ == "" && v.Choices != nil:
		// a Chat chunk: the first says only who speaks
		thinks, blank := false, false
		for _, c := range *v.Choices {
			for k, x := range c.Delta {
				if k == "role" || x == nil || x == "" {
					continue
				}
				if t, ok := x.(string); ok && k == "content" && blankText(t) {
					blank = true
					continue
				}
				if k != "reasoning_content" && k != "reasoning" {
					return eventContent, 0, ""
				}
				thinks = true
			}
			if thinks && c.FinishReason == nil {
				continue
			}
			if c.FinishReason != nil {
				if r, ok := filterReasons[*c.FinishReason]; ok {
					return refusal(r)
				}
				if *c.FinishReason == "error" {
					// WorkBuddy's and a DeepSeek harness's word for a turn
					// it failed, not finished (#2471): the failure an error
					// event is, held for the group's next candidate, where
					// taken for content it went to the agent and the try
					// stood as a success
					return eventError, streamStatus(finishFailed), finishFailed
				}
				if !blank && !thinks && endsEmptyChat(*c.FinishReason) {
					return eventEmptyEnd, 0, ""
				}
				return eventContent, 0, ""
			}
		}
		if blank {
			return eventBlank, 0, ""
		}
		if thinks {
			return eventThinking, 0, ""
		}
		return eventLead, 0, ""
	}
	if replyEvent(typ) {
		return eventContent, 0, ""
	}
	// what isn't known to carry a reply only frames it: it lets the
	// stream through no more than a ping does. Taken for content, a 200
	// that sent only such frames went through, and the overloaded error
	// after them reached Codex with five candidates never asked
	// (Aliceonly on #1418). A stream that ends well is released whole
	return eventLead, 0, ""
}

// replyEvent tells whether an event, past the cases streamEvent tells
// apart, is one of a protocol's events that carry a reply or end it:
// Anthropic's blocks and stop, Responses' text, refusal, items, parts,
// calls and audio, and its end.
func replyEvent(typ string) bool {
	switch typ {
	case "content_block_start", "content_block_delta", "message_delta", "message_stop",
		"response.completed", "response.incomplete", "response.done":
		return true
	}
	rest, ok := strings.CutPrefix(typ, "response.")
	if !ok {
		return false
	}
	for _, p := range []string{"output_text.", "refusal.", "output_item.", "content_part.", "audio", "output_audio"} {
		if strings.HasPrefix(rest, p) {
			return true
		}
	}
	// a call's arguments or a hosted tool's progress: function_call_
	// arguments, custom_tool_call_input, web_search_call, mcp_call, ...
	return strings.Contains(rest, "_call") || strings.HasPrefix(rest, "mcp_")
}

// anthropicDeltaThinks tells whether an Anthropic content_block_delta is
// reasoning with something in it.
func anthropicDeltaThinks(raw json.RawMessage) bool {
	var d struct {
		Type     string `json:"type"`
		Thinking string `json:"thinking"`
	}
	return json.Unmarshal(raw, &d) == nil && d.Type == "thinking_delta" && d.Thinking != ""
}

// anthropicDeltaSays tells whether an Anthropic content_block_delta says
// anything: text or reasoning, or a call's input. A signature doesn't.
func anthropicDeltaSays(raw json.RawMessage) bool {
	var d struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return true
	}
	switch d.Type {
	case "text_delta":
		return d.Text != ""
	case "thinking_delta":
		return d.Thinking != ""
	case "signature_delta":
		return false
	}
	return true
}

// anthropicDeltaBlank tells whether an Anthropic content_block_delta is
// text that says nothing (blankText).
func anthropicDeltaBlank(raw json.RawMessage) bool {
	var d struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	return json.Unmarshal(raw, &d) == nil && d.Type == "text_delta" && blankText(d.Text)
}

// blankJSON tells whether raw is a JSON string of blank text (blankText).
func blankJSON(raw json.RawMessage) bool {
	var t string
	return json.Unmarshal(raw, &t) == nil && blankText(t)
}

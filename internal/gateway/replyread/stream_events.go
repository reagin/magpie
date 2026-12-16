package replyread

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// EndedIncomplete says a Responses event ends its reply cut short —
// response.incomplete, or a completed one whose status says so — and why:
// for a reply wanted whole (wantWhole), no answer (#2274). A filter's
// reason is a refusal, read before this (streamEvent).
func EndedIncomplete(ev []byte) (string, bool) {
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
	return IncompleteReply + " (" + why + ")", true
}

// IncompleteReply opens what a reply wanted whole that ended incomplete
// failed with (EndedIncomplete).
const IncompleteReply = "the reply ended incomplete"

const (
	EventContent = iota
	EventLead    // what comes before a reply's content: a start, a ping
	EventError
	EventRefusal      // the reply's end, by the vendor's safety filter
	EventRefusalError // the filter's error event: canceled like EventError
	EventBuffering    // a lead saying the reply is held back for safety checks
	EventThinking     // reasoning, before anything is said: a refusal may yet end it
	// EventEmptyEnd is a reply's end as it ends a whole turn — a stop,
	// not a cut at its length nor a filter's — in an event that says
	// nothing itself. The hold reads one only before anything was said
	// (scan): such a reply answered nothing at all (#6712, EmptyEnded)
	EventEmptyEnd
	// EventBlank is text that says nothing: a lone space or newline, as a
	// relay's reply can begin with before it fails in its stream. Held as
	// a reply's frames are, so an error after it still fails the try and
	// the next one is asked; it has said something all the same, so a
	// reply that ends after it is no empty one (scan)
	EventBlank
)

// EmptyEnded is what a try whose reply ended with nothing in it at all —
// no text, no reasoning, no call — fails with while a routing group's
// next member stands behind it (holdWriter.emptyFails, #6712): the
// empty reply's error, which the group answers with its next member and
// rests nobody for (#1221). aistudio2api, behind the magpie-gemini-web
// plugin, ended a 200 stream with only its role chunk and finish_reason
// "stop" when Google's every regeneration came back malformed, and the
// try stood as answered, the agent's turn ending with no reply and the
// group's agy-cli and google never asked. The last member's goes as it
// came: a reply meant to be empty ends there, asked of each member once.
const EmptyEnded = Empty + ": it ended with nothing in it"

// EndsEmptyChat, EndsEmptyAnthropic and EndsEmptyGemini tell whether a
// stop reason ends a turn a reply had nothing in (EventEmptyEnd): not one
// cut at its length (answersNothing) nor one a filter or an error ended,
// which say why themselves.
func EndsEmptyChat(fin string) bool {
	_, filtered := FilterReasons[fin]
	return fin != "" && fin != "length" && fin != "error" && !filtered
}

func EndsEmptyAnthropic(stop string) bool {
	switch stop {
	case "end_turn", "stop_sequence", "tool_use":
		return true
	}
	return false
}

func EndsEmptyGemini(fin string) bool {
	return fin == "STOP"
}

// Part is what one event of a reply carries of its content, in any
// protocol, to tell a reply begun from its empty frame (#248).
type Part struct {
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
func (p Part) Thought() bool {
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
func (p Part) Said() bool {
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

// BlankText is text that is there and says nothing: spaces, newlines.
func BlankText(s string) bool { return s != "" && strings.TrimSpace(s) == "" }

// blank tells whether a part's text, all it says, is blank (BlankText): a
// text block or output_text part, or a message item of nothing else.
func (p Part) Blank() bool {
	switch p.Type {
	case "text", "output_text":
		return BlankText(p.Text)
	case "message":
		some := false
		for _, c := range p.Content {
			if c.Refusal != "" || c.Text != "" && !BlankText(c.Text) {
				return false
			}
			some = some || c.Text != ""
		}
		return some
	}
	return false
}

// CarriesReply tells whether an event, past the cases streamEvent tells
// apart, is one of a protocol's events that carry a reply or end it:
// Anthropic's blocks and stop, Responses' text, refusal, items, parts,
// calls and audio, and its end.
func CarriesReply(typ string) bool {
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

// AnthropicDeltaThinks tells whether an Anthropic content_block_delta is
// reasoning with something in it.
func AnthropicDeltaThinks(raw json.RawMessage) bool {
	var d struct {
		Type     string `json:"type"`
		Thinking string `json:"thinking"`
	}
	return json.Unmarshal(raw, &d) == nil && d.Type == "thinking_delta" && d.Thinking != ""
}

// AnthropicDeltaSays tells whether an Anthropic content_block_delta says
// anything: text or reasoning, or a call's input. A signature doesn't.
func AnthropicDeltaSays(raw json.RawMessage) bool {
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

// AnthropicDeltaBlank tells whether an Anthropic content_block_delta is
// text that says nothing (BlankText).
func AnthropicDeltaBlank(raw json.RawMessage) bool {
	var d struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	return json.Unmarshal(raw, &d) == nil && d.Type == "text_delta" && BlankText(d.Text)
}

// BlankJSON tells whether raw is a JSON string of blank text (BlankText).
func BlankJSON(raw json.RawMessage) bool {
	var t string
	return json.Unmarshal(raw, &t) == nil && BlankText(t)
}

// NoTokens tells whether a Responses usage counted no token at all, as
// uncounted reads it once the cached and written tokens are taken out of
// the input.
func NoTokens(input, output, cached, written int) bool {
	return max(input-cached-written, 0)+output+cached+written == 0
}

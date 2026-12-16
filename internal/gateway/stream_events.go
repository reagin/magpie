package gateway

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/replyread"
)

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
		return replyread.EventLead, 0, "" // a comment, a keep-alive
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
			Usage  *struct {
				InputTokens        int `json:"input_tokens"`
				OutputTokens       int `json:"output_tokens"`
				InputTokensDetails struct {
					CachedTokens     int `json:"cached_tokens"`
					CacheWriteTokens int `json:"cache_write_tokens"`
				} `json:"input_tokens_details"`
			} `json:"usage"`
		} `json:"response"`
		Choices *[]struct {
			Delta        map[string]any `json:"delta"`
			FinishReason *string        `json:"finish_reason"`
		} `json:"choices"`
		// Anthropic's: a text delta's, or message_delta's stop_reason;
		// Responses': a string of text
		Delta        json.RawMessage `json:"delta"`
		ContentBlock replyread.Part  `json:"content_block"`
		Item         replyread.Part  `json:"item"`
		Part         replyread.Part  `json:"part"`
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
		return replyread.EventContent, 0, "" // [DONE], or what isn't ours to read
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
			return replyread.EventError, said, msg
		}
		return replyread.EventError, replyread.StreamStatus(msg), msg
	}
	refusal := func(reason string) (int, int, string) {
		return replyread.EventRefusal, replyread.RefusedStatus, replyread.RefusedNote(reason)
	}
	switch {
	case typ == "error" || typ == "response.failed":
		raw := v.Error
		if len(v.Response.Error) > 0 && string(v.Response.Error) != "null" {
			raw = v.Response.Error
		}
		if len(raw) == 0 || string(raw) == "null" {
			// Responses' own error event: its code and message on it
			if note, ok := replyread.PolicyRefusal(data); ok {
				return replyread.EventRefusalError, replyread.RefusedStatus, note
			}
		}
		if note, ok := replyread.PolicyRefusal(raw); ok {
			return replyread.EventRefusalError, replyread.RefusedStatus, note
		}
		return errOf(raw)
	case len(v.Error) > 0 && string(v.Error) != "null":
		if note, ok := replyread.PolicyRefusal(v.Error); ok {
			return replyread.EventRefusalError, replyread.RefusedStatus, note
		}
		return errOf(v.Error)
	// reasoning, before a word of the reply: held with it, and longer, for
	// a refusal after it to go to another as one with nothing said (#248)
	case typ == "content_block_start" && v.ContentBlock.Thought(),
		typ == "content_block_delta" && replyread.AnthropicDeltaThinks(v.Delta),
		(typ == "response.output_item.added" || typ == "response.output_item.done") && v.Item.Thought(),
		(typ == "response.reasoning_summary_part.added" || typ == "response.reasoning_summary_part.done") && v.Part.Thought(),
		typ == "response.reasoning_summary_text.delta", typ == "response.reasoning_text.delta",
		typ == "response.reasoning_summary_text.done", typ == "response.reasoning_text.done":
		return replyread.EventThinking, 0, ""
	// what only frames a reply, before anything is said in it — held with
	// its start, so a refusal after it can still go to another
	case typ == "content_block_start" && !v.ContentBlock.Said(),
		typ == "content_block_stop",
		typ == "content_block_delta" && !replyread.AnthropicDeltaSays(v.Delta),
		typ == "response.output_item.added" && !v.Item.Said(),
		typ == "response.output_item.done" && !v.Item.Said(),
		typ == "response.content_part.added" && !v.Part.Said(),
		typ == "response.content_part.done" && !v.Part.Said(),
		typ == "response.reasoning_summary_part.added" && !v.Part.Said(),
		typ == "response.reasoning_summary_part.done" && !v.Part.Said(),
		(typ == "response.output_text.delta" || typ == "response.reasoning_summary_text.delta" || typ == "response.reasoning_text.delta") && string(v.Delta) == `""`,
		(typ == "response.output_text.done" || typ == "response.reasoning_summary_text.done" || typ == "response.reasoning_text.done") && v.Text != nil && *v.Text == "":
		return replyread.EventLead, 0, ""
	// text that says nothing, before anything else was said: held as the
	// frames are, for an error after it to fail the try (replyread.EventBlank)
	case typ == "content_block_start" && v.ContentBlock.Blank(),
		typ == "content_block_delta" && replyread.AnthropicDeltaBlank(v.Delta),
		(typ == "response.output_item.added" || typ == "response.output_item.done") && v.Item.Blank(),
		(typ == "response.content_part.added" || typ == "response.content_part.done") && v.Part.Blank(),
		typ == "response.output_text.delta" && replyread.BlankJSON(v.Delta),
		typ == "response.output_text.done" && v.Text != nil && replyread.BlankText(*v.Text):
		return replyread.EventBlank, 0, ""
	case typ == "message_delta":
		var d struct {
			StopReason  string          `json:"stop_reason"`
			StopDetails json.RawMessage `json:"stop_details"`
		}
		if json.Unmarshal(v.Delta, &d) == nil && d.StopReason == "refusal" {
			return replyread.EventRefusal, replyread.RefusedStatus, replyread.RefusedDetail(d.StopReason, d.StopDetails)
		}
		if replyread.EndsEmptyAnthropic(d.StopReason) {
			return replyread.EventEmptyEnd, 0, ""
		}
	case typ == "response.incomplete" || typ == "response.completed" && v.Response.Status == "incomplete":
		if d := v.Response.IncompleteDetails; d != nil {
			if r, ok := replyread.FilterReasons[d.Reason]; ok {
				return refusal(r)
			}
		}
	case typ == "response.completed" && v.Response.Status != "incomplete" &&
		replyread.OutputEmpty(v.Response.Output) && v.Response.Usage != nil && replyread.NoTokens(v.Response.Usage.InputTokens, v.Response.Usage.OutputTokens,
		v.Response.Usage.InputTokensDetails.CachedTokens, v.Response.Usage.InputTokensDetails.CacheWriteTokens):
		// completed, and the reply named its output empty and its usage
		// zero (#2471, MurmuredVelpro): no reply at all, as a translated
		// one that said nothing and counted nothing is (repliesCounted,
		// #2086). An event this reaches is one nothing was said before —
		// the hold lets the first content through and reads no event
		// beside it — so nothing of the try has reached the agent, and
		// the failure is still held for the group's next candidate
		return replyread.EventError, replyread.StreamStatus(replyread.EmptyCompleted), replyread.EmptyCompleted
	case typ == "response.completed" && v.Response.Status == "completed":
		// a reply's end; read before anything was said, it said nothing
		return replyread.EventEmptyEnd, 0, ""
	case typ == "" && v.Candidates != nil:
		// a Gemini chunk
		if r, ok := replyread.FilterReasons[v.PromptFeedback.BlockReason]; ok {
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
				if json.Unmarshal(p, &part) == nil && replyread.BlankText(part.Text) {
					blank = true
					continue
				}
				if json.Unmarshal(p, &part) != nil || part.Text != "" || !fastjson.BodyHas(p, `"text"`) {
					return replyread.EventContent, 0, "" // text, or a call
				}
			}
			if r, ok := replyread.FilterReasons[c.FinishReason]; ok {
				return refusal(r)
			}
			if !blank && !thinks && replyread.EndsEmptyGemini(c.FinishReason) {
				return replyread.EventEmptyEnd, 0, ""
			}
			if c.FinishReason != "" {
				return replyread.EventContent, 0, ""
			}
		}
		if blank {
			return replyread.EventBlank, 0, ""
		}
		if thinks {
			return replyread.EventThinking, 0, ""
		}
		return replyread.EventLead, 0, ""
	case typ == "" && len(v.PromptFeedback.BlockReason) > 0:
		if r, ok := replyread.FilterReasons[v.PromptFeedback.BlockReason]; ok {
			return refusal(r)
		}
	case typ == "ping", typ == "message_start", typ == "response.created", typ == "response.in_progress", typ == "response.queued":
		return replyread.EventLead, 0, ""
	case typ == "response.metadata":
		// the ChatGPT backend's word on the turn, ahead of the reply: its
		// safety buffering, moderation, a verification it recommends.
		// Taken for content, it let the stream through, and the
		// response.failed bio_policy after it went to Codex (#248)
		if fastjson.BodyHas(data, `"safety_buffering"`) {
			return replyread.EventBuffering, 0, ""
		}
		return replyread.EventLead, 0, ""
	case strings.HasPrefix(typ, "codex."):
		// the ChatGPT backend's word on the account (codex.rate_limits),
		// ahead of the reply: taken for content, it let the stream
		// through, and a refusal after it (response.failed) went to the
		// agent rather than tried again
		return replyread.EventLead, 0, ""
	case typ == "" && v.Choices != nil:
		// a Chat chunk: the first says only who speaks
		thinks, blank := false, false
		for _, c := range *v.Choices {
			for k, x := range c.Delta {
				if k == "role" || x == nil || x == "" {
					continue
				}
				if t, ok := x.(string); ok && k == "content" && replyread.BlankText(t) {
					blank = true
					continue
				}
				if k != "reasoning_content" && k != "reasoning" {
					return replyread.EventContent, 0, ""
				}
				thinks = true
			}
			if thinks && c.FinishReason == nil {
				continue
			}
			if c.FinishReason != nil {
				if r, ok := replyread.FilterReasons[*c.FinishReason]; ok {
					return refusal(r)
				}
				if *c.FinishReason == "error" {
					// WorkBuddy's and a DeepSeek harness's word for a turn
					// it failed, not finished (#2471): the failure an error
					// event is, held for the group's next candidate, where
					// taken for content it went to the agent and the try
					// stood as a success
					return replyread.EventError, replyread.StreamStatus(replyread.FinishFailed), replyread.FinishFailed
				}
				if !blank && !thinks && replyread.EndsEmptyChat(*c.FinishReason) {
					return replyread.EventEmptyEnd, 0, ""
				}
				return replyread.EventContent, 0, ""
			}
		}
		if blank {
			return replyread.EventBlank, 0, ""
		}
		if thinks {
			return replyread.EventThinking, 0, ""
		}
		return replyread.EventLead, 0, ""
	}
	if replyread.CarriesReply(typ) {
		return replyread.EventContent, 0, ""
	}
	// what isn't known to carry a reply only frames it: it lets the
	// stream through no more than a ping does. Taken for content, a 200
	// that sent only such frames went through, and the overloaded error
	// after them reached Codex with five candidates never asked
	// (Aliceonly on #1418). A stream that ends well is released whole
	return replyread.EventLead, 0, ""
}

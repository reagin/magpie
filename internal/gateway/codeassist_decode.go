package gateway

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// codeAssistDecoder reads Code Assist's stream: Gemini chunks, each wrapped
// in {response}.
type codeAssistDecoder struct {
	started bool
	tools   bool
	stopped bool
	// searched is a googleSearch's grounding told already: it is given
	// again with each chunk after it
	searched bool
	usage    *ir.Usage
	prompt   ir.PromptCount
	// held is text that may be the start of a call the model wrote out as
	// text (see wire.GeminiTextCall), kept back until it is one or isn't
	held string
}

func (d *codeAssistDecoder) decode(data string, emit func(ir.Event)) error {
	var ch struct {
		Response *wire.GeminiChunk `json:"response"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
		wire.GeminiChunk
	}
	if err := json.Unmarshal([]byte(data), &ch); err != nil {
		// an error in a shape of its own is still the reply's end (#1933)
		if e, ok := carriedError(data); ok {
			emit(e)
		}
		return nil
	}
	if ch.Error != nil {
		// at the status it names, Google's code: a 400 INVALID_ARGUMENT
		// is the request's fault, never asked again nor the account's
		// (sse_bare.go)
		emit(ir.Event{Kind: ir.KError, Text: cmp.Or(ch.Error.Message, streamErrorText(data)), Status: cmp.Or(namedStatus([]byte(data)), eventStatus(data))})
		return nil
	}
	c := ch.GeminiChunk
	if ch.Response != nil {
		c = *ch.Response
	}
	if c.UsageMetadata != nil {
		u := c.UsageMetadata
		fit := d.prompt.Fit(ir.Usage{CacheRead: u.Cached, Output: u.Candidates + u.Thoughts, Reasoning: u.Thoughts}, u.Prompt)
		d.usage = &fit
	}
	if !d.started {
		d.started = true
		// the prompt's count rides on the first chunk: told at the start,
		// as Anthropic's message_start tells it, which Claude Code's
		// context meter reads before the turn ends (#1887)
		var prompt ir.Usage
		if d.usage != nil {
			prompt = ir.Usage{Input: d.usage.Input, CacheRead: d.usage.CacheRead}
		}
		emit(ir.Event{Kind: ir.KStart, MsgID: c.ResponseID, Model: c.ModelVersion, Usage: prompt})
	}
	for _, cand := range c.Candidates {
		for _, p := range cand.Content.Parts {
			switch {
			case p.FunctionCall != nil:
				d.flush(emit)
				id := p.FunctionCall.ID
				if id == "" {
					id = "call_" + wire.NewID()
				}
				args := p.FunctionCall.Args
				if len(args) == 0 || string(args) == "null" {
					args = json.RawMessage("{}")
				}
				d.tools = true
				// its signature rides in the id, and comes back off it
				// (wire.SignedID, unsignCalls), as on chat (#687, #1445)
				emit(ir.Event{Kind: ir.KToolStart, ID: wire.SignedID(id, p.Signature), Name: wire.GeminiToolOfCall(p.FunctionCall.Name)})
				emit(ir.Event{Kind: ir.KToolArgs, Text: string(args)})
			case p.Thought:
				d.flush(emit)
				if p.Text != "" {
					emit(ir.Event{Kind: ir.KThink, Text: p.Text})
				}
				if p.Signature != "" {
					emit(ir.Event{Kind: ir.KSig, Text: p.Signature})
				}
			case p.InlineData != nil && p.InlineData.Data != "":
				// a picture an image model drew (gemini-*-image): its
				// thought images, drafts on the way, stay with the
				// reasoning above (#620)
				d.flush(emit)
				emit(ir.Event{Kind: ir.KImage, Name: p.InlineData.MimeType, Text: p.InlineData.Data})
			case p.ExecutableCode != nil || p.CodeExecutionResult != nil:
				// what Google's codeExecution ran and gave back, as text
				// in the answer: no other API has a part for code Google
				// ran, and left out the answer read as if it had none
				d.text(wire.GeminiRanCode(p), emit)
			case p.Text != "" || p.Signature != "":
				d.text(p.Text, emit)
				if p.Signature != "" {
					// Gemini's signature on its text, after it (#1445)
					d.flush(emit)
					emit(ir.Event{Kind: ir.KTextSig, Text: p.Signature})
				}
			}
		}
		if g := cand.GroundingMetadata; g != nil && !d.searched {
			// what googleSearch found: the pages, by their site's name and
			// an address of Google's that leads to them
			var hits []ir.Hit
			for _, c := range g.GroundingChunks {
				if c.Web != nil && c.Web.URI != "" {
					hits = append(hits, ir.Hit{Title: cmp.Or(c.Web.Title, c.Web.URI), URL: c.Web.URI})
				}
			}
			if len(hits) > 0 || len(g.WebSearchQueries) > 0 {
				d.flush(emit)
				d.searched = true
				emit(ir.Event{Kind: ir.KSearch, Text: strings.Join(g.WebSearchQueries, "; "), Hits: hits})
			}
		}
		if cand.FinishReason != "" && !d.stopped {
			d.flush(emit)
			if !d.tools && (cand.FinishReason == "MALFORMED_FUNCTION_CALL" || cand.FinishReason == "UNEXPECTED_TOOL_CALL") {
				// the model made a call and Google would not take it as one
				// ("Malformed function call: call:default_api:Name{…}"): the
				// call is in the message, whole, and the client can run it.
				// Left alone the reply read as empty, though it had cost
				// tokens, and was asked again for nothing (fwxkogaia on X)
				if i := strings.Index(cand.FinishMessage, wire.GeminiCallMarker); i >= 0 {
					if name, args, n := wire.GeminiTextCall(cand.FinishMessage[i:]); n > 0 {
						d.tools = true
						emit(ir.Event{Kind: ir.KToolStart, ID: "call_" + wire.NewID(), Name: wire.GeminiToolOfCall(name)})
						emit(ir.Event{Kind: ir.KToolArgs, Text: string(args)})
					}
				}
			}
			d.stopped = true
			stop := wire.StopFromGemini(cand.FinishReason)
			if d.tools && stop == "stop" {
				stop = "tool"
			}
			emit(ir.Event{Kind: ir.KStop, Stop: stop})
		}
	}
	if d.stopped && d.usage != nil {
		emit(ir.Event{Kind: ir.KUsage, Usage: *d.usage})
		d.usage = nil
	}
	return nil
}

// text passes a text part on, making any call written out in it a call.
func (d *codeAssistDecoder) text(s string, emit func(ir.Event)) {
	s = d.held + s
	d.held = ""
	say := func(t string) {
		if t != "" {
			emit(ir.Event{Kind: ir.KText, Text: t})
		}
	}
	for s != "" {
		i := strings.Index(s, wire.GeminiCallMarker)
		if i < 0 {
			// a tail that may be the start of the marker waits for the
			// next part
			k := len(wire.GeminiCallMarker) - 1
			for ; k > 0 && !strings.HasSuffix(s, wire.GeminiCallMarker[:k]); k-- {
			}
			say(s[:len(s)-k])
			d.held = s[len(s)-k:]
			return
		}
		say(s[:i])
		s = s[i:]
		name, args, n := wire.GeminiTextCall(s)
		switch {
		case n == 0 && len(s) < wire.GeminiMaxHeld: // not all here yet
			d.held = s
			return
		case n <= 0: // not a call
			say(s[:len(wire.GeminiCallMarker)])
			s = s[len(wire.GeminiCallMarker):]
		default:
			d.tools = true
			emit(ir.Event{Kind: ir.KToolStart, ID: "call_" + wire.NewID(), Name: name})
			emit(ir.Event{Kind: ir.KToolArgs, Text: string(args)})
			s = s[n:]
		}
	}
}

// flush passes held text on as text: what comes next isn't more of it.
func (d *codeAssistDecoder) flush(emit func(ir.Event)) {
	if d.held != "" {
		emit(ir.Event{Kind: ir.KText, Text: d.held})
		d.held = ""
	}
}

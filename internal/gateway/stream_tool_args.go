package gateway

import (
	"strings"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/toolschema"
)

// Encoders that put a streamed tool call's arguments back as the client
// declared them, where its schema was changed on the way to the vendor
// (toolschema): whole numbers for Grok, free-form objects for Gemini.

// wholeEncoder hands its encoder a reply with the zero fractions dropped
// from its calls' arguments, streamed in pieces. A call to a custom tool
// keeps its arguments as they came (toolschema.CustomTool).
type wholeEncoder struct {
	streamEncoder
	args  toolschema.WholeNums
	named map[string]ir.NamespacedTool // the request's namespaced tools
	asIs  bool                         // the open call is to a custom tool
}

func (e *wholeEncoder) event(ev ir.Event) {
	switch ev.Kind {
	case ir.KToolStart:
		e.args, e.asIs = toolschema.WholeNums{}, toolschema.CustomTool(e.named, ev.Name)
	case ir.KToolArgs:
		if e.asIs {
			break
		}
		if ev.Text = e.args.Feed(ev.Text); ev.Text == "" {
			return // held: a fraction of zeros the next piece may end
		}
	}
	e.streamEncoder.event(ev)
}

// freeEncoder hands its encoder a Gemini model's reply with each call's
// free objects read back: the arguments of a call to a tool that has any
// are held until the call is whole, and said at once.
type freeEncoder struct {
	streamEncoder
	paths []toolschema.FreeArgPath // of the call being held; nil when none is
	held  strings.Builder
	open  bool
	req   *Request
}

func (e *freeEncoder) event(ev ir.Event) {
	if ev.Kind == ir.KToolArgs && e.open {
		e.held.WriteString(ev.Text)
		return
	}
	e.release()
	if ev.Kind == ir.KToolStart {
		if ps := e.req.Free[ev.Name]; len(ps) > 0 {
			e.paths, e.open = ps, true
		}
	}
	e.streamEncoder.event(ev)
}

func (e *freeEncoder) release() {
	if !e.open {
		return
	}
	e.open = false
	text := e.held.String()
	e.held.Reset()
	if text != "" {
		e.streamEncoder.event(ir.Event{Kind: ir.KToolArgs, Text: toolschema.FreeArgs(text, e.paths)})
	}
}

func (e *freeEncoder) finish() {
	e.release()
	e.streamEncoder.finish()
}

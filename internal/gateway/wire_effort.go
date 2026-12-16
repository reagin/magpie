package gateway

import (
	"context"
	"strings"

	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// thinkingBackOn is req with the thinking off it asked for taken back, for
// a model that refused it: at the least the model has, as a request asking
// none was sent before thinking could be turned off (#1636).
func thinkingBackOn(p provider.Provider, model string, req *Request) *Request {
	r := *req
	r.ThinkOff = false
	if r.Effort == "" || offEffort(r.Effort) {
		r.Effort = onEffort(p, model)
	}
	return &r
}

// noteWireEffort leaves, where the request's context has a place for it,
// the reasoning req goes to to at, model the id it was built for. Each
// build notes afresh, so a try built again (a field turned away) never
// keeps the level of the body before it.
func noteWireEffort(ctx context.Context, to provider.Protocol, req *Request, model string) {
	w, _ := ctx.Value(wire.SentAtKey{}).(*wire.SentAt)
	if w == nil {
		return
	}
	w.Effort, w.Set = wireEffort(to, req)
	w.Gemini = req.GeminiCompat || geminiBound(to, model)
}

// noteRelayedGemini leaves, where the request's context has a place for
// it, that a request relayed on its own API to to goes to a Gemini model
// whose level the body says (geminiLevelBody refits it on an Anthropic or
// Chat relay), for wire.NoteSentLevel to read as it leaves.
func noteRelayedGemini(ctx context.Context, to provider.Protocol, model string) {
	if w, _ := ctx.Value(wire.SentAtKey{}).(*wire.SentAt); w != nil {
		w.Gemini = geminiBound(to, model)
	}
}

// geminiBound says a try to to for model asks a Gemini model in fields of
// its own: Gemini's and Code Assist's APIs, and a Gemini 3 or later on an
// Anthropic or Chat relay.
func geminiBound(to provider.Protocol, model string) bool {
	return to == provider.Gemini || to == provider.CodeAssist ||
		(to == provider.Anthropic || to == provider.Chat) && wire.GeminiGeneration(strings.ToLower(model)) >= 3
}

// wireEffort is the reasoning a request built from req asks the model for,
// in the words the log uses: what the client asked can go as another
// level once translated — effort none and minimal read as low where the
// model's levels don't say it can stop (ir.EffortOf), thinking turned off
// goes as off to Anthropic's API — and the log said the one asked while
// another was sent (#1636). false for an API whose builder says it its own
// way (Gemini's levels and budgets): the level is read from the body as it
// leaves (wire.NoteSentLevel), and a budget is left as asked.
func wireEffort(to provider.Protocol, req *Request) (string, bool) {
	switch {
	case req.GeminiCompat:
		return "", false
	case to == provider.Anthropic:
		if req.ThinkOff {
			return "none", true
		}
		return req.Effort, true
	case to == provider.Chat || to == provider.Responses:
		return req.Effort, true
	}
	return "", false
}

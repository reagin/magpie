package gateway

// A translated reply whose stream the upstream cut off mid-way — the
// connection lost, an error out of nowhere — is asked of the same
// conversation again, with what the client already has of the reply sent
// back for the model to go on from: the client reads one reply that
// finished, not one cut short, and the turn doesn't fail the way it used
// to. Only where the upstream goes on from a reply's part sent back (an
// Anthropic Messages upstream natively, a Chat one in its vendor's own
// prefill mode — prefillHow): one that answers the message again from
// the start instead, as most Chat APIs do, would splice a reworded
// re-answer onto the part the client has, with no error to tell anything
// went wrong, so there the reply ends with the error, as it used to.
// Only a reply no tool call of has begun goes on: a call's arguments
// can't be prefilled, so one begun ends the reply as it used to. A
// refusal isn't asked again, and a model that turned the prefill away
// isn't asked to go on (prefill.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/textcalls"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// streamRetries is how many times a cut reply is asked to go on before it
// ends with the error, as it used to at once.
const streamRetries = 2

// emptyRetries is how many times a reply that said nothing (#667) is asked
// again on the same account before it fails: once while its stream is
// held, which the request then asks again, or of another account — or the
// group of its next member — and as often as a cut reply once the client
// has the stream, when nobody asks again after it. A held try whose
// reasoning went through as it came (Gemini's on the last candidate,
// LuckymanJC on Discord) is past the request's asking again, so it is
// asked once more here in its place.
func emptyRetries(w http.ResponseWriter, ctx context.Context) int {
	h, ok := w.(*holdWriter)
	if ok && h.mayAskAgain() || inGroupTry(ctx) {
		return 1
	}
	if ok && h.thoughtOnly() {
		return streamRetries + 1
	}
	return streamRetries
}

// emptyAccounts is how many accounts of one model may answer a request
// with a reply that said nothing before the rest of its accounts aren't
// asked: the same conversation ends empty on whichever account it is sent
// to, and each ask took minutes on a long one (vhjjkkhg on X: 8 to 9 tries
// over 10+ minutes). The others of its group, and other providers, are.
const emptyAccounts = 2

// loopReasks is how many times a reply whose reasoning was stuck in a
// loop (loopGuard) before it said anything is asked again in place, rather
// than ended with the loop's error.
const loopReasks = 1

// cutReasks is how many times a try a plugin ended on its upstream's
// stream dying mid-call (plugins#38) is asked again where it stood, before
// the next member is (#2873): the parser reads the same, the cut doesn't
// come again.
const cutReasks = 1

// errStreamCut ends a reply's read once its error event is in hand,
// without waiting on a vendor that keeps the connection open after it.
var errStreamCut = errors.New("stream cut mid-reply")

// errEndedShort is a stream that ended, its connection closed cleanly,
// before it said its reply had — an Anthropic one with no stop_reason and
// no message_stop, a Responses one with no response.completed: the same
// two the passthrough tells apart. A Chat stream may end without [DONE]
// and be whole, so Chat is not one.
var errEndedShort = errors.New("the reply ended before it was complete")

// errDoneSaid ends a reply's read at the [DONE] a Chat upstream says its
// reply over with: the reply is whole by its protocol, its usage in the
// chunks before it, and a vendor that holds the connection after it — a
// relay slow to hang up (#5936) — kept the client waiting on the
// translated reply's end, said only when the reading gave up, until the
// client gave up first.
var errDoneSaid = errors.New("the stream said its reply over")

// endsAtProbeCap says whether a reply that stopped short of its end, its
// connection closed cleanly, is taken as one that ended at its length:
// the request capped it at a short probe's worth (cutVoidTokens) and the
// reply spent some of it, thinking or saying something. A vendor that
// ends a reply at max_tokens with no closing event looks the same as one
// that cut it, and a reply asked for 16 tokens that thought them all is
// what such an ending most likely is: Open Design's glm-5.3-flash always
// thinks, spent a model test's 16 tokens on it and ended after
// content_block_stop, with no message_delta or message_stop, so every
// plain test of it through a remote magpie was a 502 waited out through
// the patience (plugins#827). A larger reply that ends so is still a cut,
// and so is a Gemini or Code Assist one of any size: Gemini ends every
// reply with its finishReason, MAX_TOKENS included, so one without it was
// cut (vertexCut, asked for 256, TestGeminiUpstreamEndedShort).
func endsAtProbeCap(proto provider.Protocol, capped int, spent bool) bool {
	return (proto == provider.Anthropic || proto == provider.Responses) &&
		spent && capped > 0 && capped <= cutVoidTokens
}

// spends says whether an event spent some of a reply's tokens: text,
// a call, reasoning, a search or an image.
func spends(ev ir.Event) bool {
	switch ev.Kind {
	case ir.KThink, ir.KSealed:
		return true
	}
	return saysSomething(ev)
}

// geminiEnds says whether a Gemini chunk ends the reply, as replyEnds
// does for events that name their type. Gemini's and Code Assist's chunks
// name none and there is no [DONE]: the last one is the one whose
// candidate carries a finishReason (Code Assist's wrap theirs in a
// response). usageMetadata is no end: Vertex AI sends it on every chunk
// ({"trafficType":"ON_DEMAND"} until the last, vertexThought), so a
// stream cut after any of them would read as whole. A chunk with no
// candidate at all — usage alone, or a prompt blocked — ends it too: such
// a reply said nothing, and is the empty reply's to answer (#667), not a
// cut one's.
func geminiEnds(data []byte) bool {
	if !fastjson.BodyHas(data, `"finishReason"`) && fastjson.BodyHas(data, `"candidates"`) {
		return false
	}
	type chunk struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
	}
	var ch struct {
		chunk
		Response *chunk `json:"response"`
	}
	if json.Unmarshal(data, &ch) != nil {
		return false
	}
	c := ch.chunk
	if ch.Response != nil {
		c = *ch.Response
	}
	if len(c.Candidates) == 0 {
		return true
	}
	for _, cand := range c.Candidates {
		if cand.FinishReason != "" {
			return true
		}
	}
	return false
}

// geminiKin is an upstream whose chunks the Gemini decoder reads: Gemini
// (a custom provider's Gemini URL, Vertex AI, Factory's generate route)
// and Code Assist.
func geminiKin(actual provider.Protocol) bool {
	return actual == provider.Gemini || actual == provider.CodeAssist
}

// commandCodeHost is Command Code's API, whose every whole reply carries
// a finish_reason: 665 requests in a reporter's day, 624 ended with one,
// and the 20 that didn't were turns its slow starts lost to a killed
// worker, each a 200 with no stop its client read as "Stream ended
// without finish_reason" (esp32gallery on #2471).
const commandCodeHost = "api.commandcode.ai"

// saysItsEnd tells whether every whole reply of p in proto, serving model,
// says it ended, so a stream that stops short of that is a reply cut
// short: Anthropic's message_stop, Responses' response.completed, a
// Gemini candidate's finishReason (#1643, #1644), and a finish_reason from
// Gemini's OpenAI-compatible API (wire.GeminiCompat). That one sends a whole
// function call in one chunk and its finish_reason in the next; an
// upstream that hung up between the two ended the reply with no end, and
// a strict client (Pi: "Stream ended without finish_reason") threw the
// call away, while a lenient one took the turn as over (Linka on
// Discord). When the last chunk counted the reply's usage, which that API
// sends only once its generation is done, only the finish_reason was lost
// and it is filled in (chatTail); without it the cut is said as one.
// Command Code's is the same kind, its killed workers leaving the turn
// with no closing chunk at all (esp32gallery on #2471). Other Chat APIs
// may end a whole reply with neither a finish_reason nor [DONE], so only
// a failed read is a cut there.
func saysItsEnd(p provider.Provider, proto provider.Protocol, model string) bool {
	switch {
	case proto == provider.Anthropic, proto == provider.Responses, geminiKin(proto):
		return true
	case proto == provider.Chat:
		return wire.GeminiCompat(p.VendorHost(), model) || p.VendorHost() == commandCodeHost
	}
	return false
}

// chatTail follows a Chat stream's chunks for a Gemini OpenAI-compatible
// reply that ended without its finish_reason (saysItsEnd): whether its
// last chunk counted the usage and whether it made calls. A reply asked
// whole is read through it too, for whether it said anything (said), and
// a stream for whether it carried anything at all (void).
type chatTail struct{ usage, calls, text, thought bool }

func (t *chatTail) see(data []byte) {
	var v struct {
		Choices []struct {
			Delta struct {
				Content          string            `json:"content"`
				Refusal          string            `json:"refusal"`
				ToolCalls        []json.RawMessage `json:"tool_calls"`
				FunctionCall     json.RawMessage   `json:"function_call"`
				ReasoningContent json.RawMessage   `json:"reasoning_content"`
				Reasoning        json.RawMessage   `json:"reasoning"`
				ReasoningText    json.RawMessage   `json:"reasoning_text"`
				ReasoningDetails []json.RawMessage `json:"reasoning_details"`
			} `json:"delta"`
			Message struct {
				Content   string            `json:"content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage *cUsage `json:"usage"`
	}
	if json.Unmarshal(data, &v) != nil {
		return // [DONE], or nothing to read
	}
	t.usage = v.Usage != nil && (v.Usage.PromptTokens > 0 || v.Usage.CompletionTokens > 0)
	for _, c := range v.Choices {
		d := c.Delta
		t.calls = t.calls || len(d.ToolCalls) > 0 || rawSays(d.FunctionCall) || len(c.Message.ToolCalls) > 0
		t.text = t.text || d.Content != "" || d.Refusal != "" || c.Message.Content != ""
		t.thought = t.thought || rawSays(d.ReasoningContent) || rawSays(d.Reasoning) || rawSays(d.ReasoningText) || len(d.ReasoningDetails) > 0
	}
}

// rawSays tells whether a JSON value carries something: not left out,
// null or an empty string.
func rawSays(raw json.RawMessage) bool {
	s := string(bytes.TrimSpace(raw))
	return s != "" && s != "null" && s != `""`
}

// void tells whether a stream carried nothing at all: no text, no call,
// no reasoning. One that also never gave a finish_reason is no reply,
// only its usage frame and [DONE] (Copilot's gemini-4-hydrogen,
// @yuushabu_buyinn on X: dsh said "Stream ended without finish_reason"),
// and fails as an empty reply (emptyReply), relayed as translated.
func (t chatTail) void() bool {
	return !t.text && !t.calls && !t.thought
}

// said tells whether the reply said anything an agent shows or acts on:
// text or a call. Thinking is not said (#2972): a reply that spent its
// whole budget on it said nothing.
func (t chatTail) said() bool {
	return t.text || t.calls
}

// finish is the finish_reason a reply that ended without one is given:
// Gemini's OpenAI-compatible API counts the usage only on the
// generation's last chunks, so a last chunk with it says the generation
// was done and only the chunk with its finish_reason was lost (Linka on
// Discord). Without it, "": the reply was cut.
func (t chatTail) finish() string {
	switch {
	case !t.usage:
		return ""
	case t.calls:
		return "tool_calls"
	}
	return "stop"
}

// finishChunk is the Chat chunk that ends a reply with finish_reason fin.
func finishChunk(fin string) []byte {
	return []byte(`{"choices":[{"delta":{},"finish_reason":"` + fin + `","index":0}],"object":"chat.completion.chunk"}`)
}

// groupTryKey marks a try of a routing group's member. A member whose
// stream breaks with an error mid-reply is failed as it used to be — the
// group answers the agent's retry with another of its members (#733) —
// while one whose connection only cut, saying nothing, is still asked to
// go on.
type groupTryKey struct{}

func groupTry(ctx context.Context) context.Context {
	return context.WithValue(ctx, groupTryKey{}, true)
}

func inGroupTry(ctx context.Context) bool {
	v, _ := ctx.Value(groupTryKey{}).(bool)
	return v
}

// fallbackKey marks a try with another candidate after it: a model's next
// account, provider or group member.
type fallbackKey struct{}

func withFallback(ctx context.Context) context.Context {
	return context.WithValue(ctx, fallbackKey{}, true)
}

func hasFallback(ctx context.Context) bool {
	v, _ := ctx.Value(fallbackKey{}).(bool)
	return v
}

// prefillHow is how the upstream a reply is translated to goes on from
// the part of it the client has, sent back as the conversation's last
// assistant message: an Anthropic Messages upstream natively, a Chat one
// only in its vendor's own mode for it (chatPrefill). "" where the
// upstream answers the message again from the start instead — most Chat
// APIs — and a cut reply ends with the error there, as it used to: the
// client can't tell a reworded re-answer from the reply's own rest.
func prefillHow(p provider.Provider, to provider.Protocol, model string) string {
	switch to {
	case provider.Anthropic:
		return "anthropic"
	case provider.Chat:
		return chatPrefill(p.VendorHost(), model)
	}
	return ""
}

// chatPrefill is the prefill mode of a Chat upstream at host serving
// model: DeepSeek's prefix (its own API, where the mode is served under
// /beta, with "prefix": true on the message) or Kimi's partial
// ("partial": true). Partial is a field of the message itself and prefix
// a path the relay forwards, so a relay on this machine or the LAN
// serving one of their models is taken to front the vendor, as
// wire.GeminiCompat takes one to front Gemini. "" elsewhere.
func chatPrefill(host, model string) string {
	h := strings.ToLower(host)
	switch {
	case h == "api.deepseek.com" || strings.HasSuffix(h, ".deepseek.com"):
		return "prefix"
	case strings.Contains(h, "moonshot") || strings.Contains(h, "kimi"):
		return "partial"
	}
	if s, _, err := net.SplitHostPort(h); err == nil {
		h = s
	}
	h = strings.Trim(h, "[]")
	if h != "localhost" && !strings.HasSuffix(h, ".local") {
		if ip := net.ParseIP(h); ip == nil || !ip.IsLoopback() && !ip.IsPrivate() {
			return ""
		}
	}
	switch m := strings.ToLower(model); {
	case strings.Contains(m, "deepseek"):
		return "prefix"
	case strings.Contains(m, "kimi"):
		return "partial"
	}
	return ""
}

// continuation is what of a translated reply the client already has, so a
// cut reply's next try asks the model to go on from there and only what
// is new goes to the client.
type continuation struct {
	think, text strings.Builder // thinking and text the client has
	tools       bool            // a tool call was begun: the reply can't go on
	mode        string          // how the upstream goes on from a prefill (prefillHow), "" where it can't
	resume      bool            // this try is a continuation
	echo        string          // the text it was prefilled with: a full echo of it is dropped
	seen        string          // what of a possible echo has come
}

// possible says whether the reply can go on: the upstream goes on from a
// prefill at all, the client has something of it, and no tool call of it
// was begun.
func (c *continuation) possible() bool {
	return c.mode != "" && !c.tools && (c.think.Len() > 0 || c.text.Len() > 0)
}

// again says whether the cut reply goes on with another try, and readies
// it: not the vendor's refusal (code), nor the request itself turned away
// (a 400 the same ask gets again, a 404 — the mode's endpoint isn't
// there), the tries not up, the client still there.
func (c *continuation) again(status int, code string, again int, ctx context.Context) bool {
	if code != "" || status == http.StatusBadRequest || status == http.StatusUnprocessableEntity ||
		status == http.StatusNotFound || again >= streamRetries || ctx.Err() != nil || !c.possible() {
		return false
	}
	c.resume, c.echo, c.seen = true, c.prefillText(), ""
	return true
}

// prefillText is the reply's text as the prefill carries it: trailing
// whitespace trimmed, which an Anthropic upstream turns the whole request
// away for (400 "final assistant content cannot end with trailing
// whitespace") — the client has it already, so the reply loses nothing,
// and the model goes on from its last word.
func (c *continuation) prefillText() string {
	return strings.TrimRightFunc(c.text.String(), unicode.IsSpace)
}

// request is orig with what the client has of the reply sent back as the
// last message, for the model to go on from.
func (c *continuation) request(orig *Request) *Request {
	r := *orig
	var parts []ir.Part
	if s := c.think.String(); s != "" {
		parts = append(parts, ir.Part{Kind: ir.Thinking, Text: s})
	}
	if s := c.prefillText(); s != "" {
		parts = append(parts, ir.Part{Kind: ir.Text, Text: s})
	}
	r.Messages = append(slices.Clone(orig.Messages), ir.Message{Role: "assistant", Parts: parts})
	r.Resume = true
	return &r
}

// emit hands an event of the reply to the client, less what a
// continuation says again: its framing is the encoder's already, its
// thinking isn't shown a second time, and a full echo of the text it was
// prefilled with is dropped. What goes to the client is journaled, for a
// next try to go on from.
func (c *continuation) emit(enc streamEncoder, ev ir.Event) {
	if c.resume {
		switch ev.Kind {
		case ir.KThink, ir.KSig, ir.KThinkStart, ir.KSealed:
			return
		case ir.KText:
			if ev.Text = c.unecho(ev.Text); ev.Text == "" {
				return
			}
		}
	}
	c.add(ev)
	enc.event(ev)
}

// add journals an event the client has.
func (c *continuation) add(ev ir.Event) {
	switch ev.Kind {
	case ir.KThink:
		c.think.WriteString(ev.Text)
	case ir.KText:
		c.text.WriteString(ev.Text)
	case ir.KToolStart, ir.KToolArgs:
		c.tools = true
	}
}

// unecho drops a continuation's full echo of the text it was prefilled
// with, holding what could still be one until it reads either way. What
// the model says instead of echoing goes whole.
func (c *continuation) unecho(s string) string {
	if c.echo == "" {
		return s
	}
	c.seen += s
	if len(c.seen) < len(c.echo) && strings.HasPrefix(c.echo, c.seen) {
		return "" // could still be the echo
	}
	if strings.HasPrefix(c.seen, c.echo) {
		s = c.seen[len(c.echo):]
	} else {
		s = c.seen
	}
	c.seen, c.echo = "", ""
	return s
}

// streamTranslated relays a translated reply's events to the client as
// they come. A reply the upstream's stream cut off mid-way is asked of
// the same conversation again, going on from what the client has, up to
// streamRetries times; one that can't go on ends with the error in the
// client's own protocol, as it used to.
func (s *Server) streamTranslated(w http.ResponseWriter, r *http.Request, p provider.Provider, from, to provider.Protocol, request *Request, model string, zen *zenReply, u *ir.Usage) (int, string) {
	ts := &translatedStream{s: s, w: w, r: r, p: p, from: from, to: to, request: request, model: model, zen: zen, u: u}
	ts.sw = sseio.NewWriter(w)
	ts.enc = encoder(from, ts.sw, ts.request, u)
	ts.free = ts.request.Free
	ts.cont = &continuation{mode: prefillHow(p, to, model)}
	if !s.fits(p.ID, prefillRefused(model), to) {
		// the model turned a prefill away before (prefill.go, #1447)
		ts.cont.mode = ""
	}
	// named: the reply limit the client named, which a void's error
	// names (a limit asked for in its place, voidRoom, isn't the agent's)
	ts.named = ts.request.MaxTokens
	ts.said, ts.stop = false, ""
	reasks := 0
	if h, ok := w.(*holdWriter); ok {
		h.onLoop(func(t loopTrip) bool {
			// only reasoning nobody acts on: a text or a call the agent
			// has would be said twice, and a continuation's prefill would
			// be asked to go on with the loop
			if !t.reasoning || ts.spoke || ts.cont.resume || reasks >= loopReasks || r.Context().Err() != nil || p.PassesErrors() {
				return false
			}
			reasks++
			ts.relooped = true
			return true
		})
		defer h.onLoop(nil)
	}
	ts.events()
	if ts.tries() {
		return ts.r0, ts.r1
	}
	ts.sayFailed()
	return 200, ts.failed
}

// translatedStream is one translated reply streamTranslated relays: what
// it was given, what the tries so far said and billed, and how the reply
// fails.
type translatedStream struct {
	// what streamTranslated was given
	s       *Server
	w       http.ResponseWriter
	r       *http.Request
	p       provider.Provider
	from    provider.Protocol
	to      provider.Protocol
	request *Request
	model   string
	zen     *zenReply
	u       *ir.Usage

	// what it returns, once a step ends it (answer)
	r0 int
	r1 string

	// set by streamTranslated
	sw    *sseio.Writer
	enc   streamEncoder
	free  map[string][]toolschema.FreeArgPath
	cont  *continuation
	named int
	said  bool
	stop  string

	// spoke: the reply has said something, a text or a call; relooped: this
	// try's reasoning was found stuck in a loop before it had, and it is
	// let go to ask again (loopReasks)
	spoke, relooped bool

	// set by events
	failed, failedCode string
	failedStatus       int
	cut, errSent       bool

	// failedVendor: the vendor's own code for the error held (VendorCode)
	failedVendor string

	// errNamed: the status the last try's error event named for itself,
	// 0 when it named none or the try failed otherwise
	errNamed int

	// spent: this try spent some of the reply's tokens (endsAtProbeCap)
	spent bool

	before, this ir.Usage   // what the tries before this one billed, and this try
	tried        bool       // a try began: the next one's prompt is the reply's (restart)
	kept         []ir.Event // the reply's end, while nothing is said in it
	see          func(ir.Event)
	alive        func()

	// set by tries
	serr            error
	summaryUpstream bool
	empty           bool // a reply in this protocol that says nothing fails (#667)

	// counts: a reply in this protocol counts its tokens, and one that
	// said nothing and counted none fails too (repliesCounted, #2086)
	counts bool

	// voids: a reply in this protocol cut at its length that says nothing
	// fails at once, asked again nowhere (cutVoid, #2972); one that said
	// nothing and never gave a finish_reason fails as an empty reply
	// (Copilot's gemini-4-carbon, now and then, answered 200 with only a
	// usage frame, which went to Codex as a response.completed with
	// nothing in it: codealc on X)
	voids bool

	empties int // the times such a reply was asked again here
}

// answer ends the reply with the status and failure streamTranslated
// returns.
func (ts *translatedStream) answer(r0 int, r1 string) bool {
	ts.r0, ts.r1 = r0, r1
	return true
}

// events sets up how the upstream's events reach the client: the first
// reasoning noted, an error held while the reply may yet go on, each try
// billed apart, a reply's end kept back while it says nothing, and
// keepalives while the upstream is heard from.
func (ts *translatedStream) events() {
	w, r, zen, u := ts.w, ts.r, ts.zen, ts.u
	sw, enc, cont := ts.sw, ts.enc, ts.cont
	emit := func(ev ir.Event) {
		if ts.relooped {
			return // the rest of a try let go for its loop
		}
		ts.spoke = ts.spoke || saysSomething(ev)
		ts.spent = ts.spent || spends(ev)
		switch ev.Kind {
		case ir.KThink, ir.KSealed:
			if h, ok := w.(*holdWriter); ok {
				h.mu.Lock()
				// the client's thinking block or reasoning item is the
				// translator's, opened at the upstream's first reasoning
				// event, not as the model began to think: whether the
				// stream showed the reasoning being written is told by
				// what the upstream sent (unseenReasoning)
				h.first.translated = true
				h.first.sealed = h.first.sealed || ev.Kind == ir.KSealed && !h.first.upThought
				h.first.upThought = true
				if ev.Kind == ir.KSealed || ts.summaryUpstream {
					h.first.hidden = true
					h.first.summarized = h.first.summarized || ev.Kind == ir.KThink
				}
				h.mu.Unlock()
			}
		case ir.KError:
			if ev.Code == "" && cont.possible() && !inGroupTry(r.Context()) {
				// held while the reply may yet go on; sent when it can't
				ts.failed, ts.failedCode, ts.failedStatus, ts.cut = ev.Text, ev.Code, ev.Status, true
				ts.errNamed, ts.failedVendor = ev.Status, ev.VendorCode
				return
			}
			ts.failed, ts.failedCode, ts.failedStatus = ev.Text, ev.Code, ev.Status
			if ev.Code == "" {
				// a refusal's status is magpie's, told by its code
				ts.errNamed = ev.Status
			}
			ts.errSent = true
		case ir.KStart:
			// the tries are each billed: the earlier ones' prompts as the
			// reply's Deferred, their output with this one's (after); the
			// client is told this try's prompt (a cut try's counts are
			// only what it said before the cut)
			ts.this = ev.Usage
			ev.Usage = ev.Usage.After(ts.before, false)
			ev.Usage.Restart = ts.tried
			ts.tried = true
			u.Add(ev.Usage)
			u.Add(ir.Usage{Served: ev.Model}) // the model the vendor says answered
		case ir.KUsage:
			ts.this.Add(ev.Usage)
			ev.Usage = ev.Usage.CarryUpdate(ts.this, ts.before)
			u.Add(ev.Usage)
		case ir.KStop:
			ts.stop = ev.Stop
		}
		if (ts.empty || ts.counts || ts.voids) && !ts.said {
			switch {
			case saysSomething(ev):
				ts.said = true
			case ev.Kind == ir.KStop, ev.Kind == ir.KUsage:
				ts.kept = append(ts.kept, ev)
				return
			}
		}
		cont.emit(enc, ev)
	}
	ts.see = zenSee(zen, emit)
	ts.alive = func() {
		// the provider's keepalives aren't events to translate: while it
		// is heard from, the client hears from magpie (#436)
		if ts.failed == "" && sw.Quiet() >= keepaliveGap {
			enc.keepalive()
		}
	}
}

// tries asks the upstream and relays its reply, asking the same
// conversation again, going on from what the client has, when the reply
// was cut mid-way, its reasoning ran into a loop or it said nothing,
// until it ends or can't go on.
func (ts *translatedStream) tries() bool {
	s, w, r, p, from, to := ts.s, ts.w, ts.r, ts.p, ts.from, ts.to
	model, zen, u := ts.model, ts.zen, ts.u
	sw, enc, free, cont, named := ts.sw, ts.enc, ts.free, ts.cont, ts.named
	see, alive := ts.see, ts.alive
	for again := 0; ; again++ {
		// what cut the reply, which it ends with if the model turns the
		// continuation's prefill away
		cutBy, cutCode, cutErr := ts.failed, ts.failedCode, ts.serr
		ts.failed, ts.failedCode, ts.failedStatus, ts.cut, ts.serr = "", "", 0, false, nil
		ts.errNamed, ts.failedVendor, ts.spent = 0, "", false
		var held func() // what a textcalls.Translated of this try holds back
		req := ts.request
		if cont.resume {
			req = cont.request(ts.request)
		}
		res, actual, err := s.forwardTranslated(r.Context(), p, to, req, model, r.Header)
		if err != nil {
			if !cont.resume {
				return ts.answer(writeError(w, from, 502, media.NameOnce(p, err.Error())), err.Error())
			}
			ts.serr = err
		}
		if err == nil {
			ts.request.Free = free
			if actual == provider.Gemini || actual == provider.CodeAssist {
				ts.request.Free = nil
			}
			u.RequestID = requestID(res.Header)
			ts.summaryUpstream = actual == provider.Responses || actual == provider.Gemini || actual == provider.CodeAssist
			ts.empty, ts.counts = emptyFails(actual), repliesCounted(actual)
			ts.voids = cutVoidAt(actual)
		}
		if err == nil && res.StatusCode >= 400 && !cont.resume && p.PassesErrors() {
			// the user leaves its errors to the client (errors=pass)
			defer res.Body.Close()
			return ts.answer(passError(w, p, from, actual, res, u))
		}
		if err == nil && res.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			ts.failed, ts.failedStatus = explained(p, model, res, b), res.StatusCode
			if cont.resume && refusesPrefill(res.StatusCode, b) {
				// a model that takes no prefill (forwardTranslated
				// remembers it): the reply ends with what cut it, as a
				// reply that can't go on does, not with the refusal of
				// an ask the client never made (#1447)
				ts.failed, ts.failedCode, ts.serr = cutBy, cutCode, cutErr
			}
			if wrongEndpoint(res.StatusCode, b) {
				ts.failed += wrongAPINote(p, model, res, b)
			}
			turnedAway := res.StatusCode == http.StatusTooManyRequests && antigravity.TurnedAway(accountAgent(p), ts.request.System, string(b))
			if turnedAway {
				ts.failed += " — " + antigravity.Hint(ts.request.System)
			}
			if !cont.resume {
				if turnedAway {
					markAntigravityTurnsAway(w, ts.request.System)
				}
				if p.VendorPreset() == "openrouter" && failwords.OpenRouterSharedPool(b) {
					markOpenRouterSharedPool(w)
				}
				keepRetry(w.Header(), res.Header, b)
				u.ErrType = provider.ErrorType(b)
				if turnedAway {
					u.ErrType = antigravity.TurnedAwayErrType
				}
				return ts.answer(writeVendorErrorFrom(w, from, actual, p, res, ts.failed, b), ts.failed)
			}
		}
		if err == nil && res.StatusCode < 400 {
			rd, sse := eventStream(res)
			if !sse {
				// the provider ignored stream:true; read the whole reply as
				// one event stream would be wrong, so give up cleanly
				b, _ := io.ReadAll(io.LimitReader(rd, 1<<20))
				res.Body.Close()
				ts.failed = p.Name + " " + didNotStream + ": " + provider.APIError(b, "unexpected reply")
				if !cont.resume {
					return ts.answer(writeError(w, from, 502, ts.failed), ts.failed)
				}
			} else {
				dec := s.carryReasoning(decoderFor(p, actual, ts.request.Tools), from, actual, sealerIn(r.Context(), p))
				attemptSee := see
				if names := textcalls.ToolNames(ts.request.Tools); names != nil {
					t := &textcalls.Translated{Names: names, See: see}
					attemptSee, held = t.Event, t.Release
				}
				ended := false // the upstream said its reply ended
				var tail chatTail
				var found websearch.Tally // the searches it ran by itself
				// the client is kept alive while the upstream says
				// nothing at all, its first event yet to come too: the
				// upstream's 200 is in, and a holdWriter holds what is
				// written for another candidate to answer still
				var wmu sync.Mutex
				heard, stopKeep := keepThroughSilence(keepaliveEvery, &wmu, func() {
					if ts.failed == "" && !ts.cut && !ts.relooped && sw.Quiet() >= keepaliveEvery/2 {
						enc.keepalive()
					}
				})
				ts.serr = sseio.ReadAlive(rd, func(_, data string) error {
					wmu.Lock()
					defer wmu.Unlock()
					heard()
					tail.see([]byte(data))
					found.See(actual, []byte(data))
					st := upstreamStop([]byte(data))
					u.Add(ir.Usage{Upstream: upstreamOf([]byte(data)), Stop: st, Tier: upstreamTier([]byte(data)), Searches: found.Count()})
					ended = ended || replyEnds(actual, data, st)
					if err := dec(data, attemptSee); err != nil {
						return err
					}
					if ts.cut || ts.relooped {
						return errStreamCut
					}
					if saidOver(actual, data) {
						// the upstream's own end: what the reply has is
						// whole, hold or not (#5936)
						return errDoneSaid
					}
					return nil
				}, func() {
					wmu.Lock()
					defer wmu.Unlock()
					heard()
					alive()
				})
				stopKeep()
				res.Body.Close()
				if errors.Is(ts.serr, errStreamCut) || errors.Is(ts.serr, errDoneSaid) {
					// a cut's error event is in hand; a [DONE] said
					// the reply over: neither is the read's to fail on
					ts.serr = nil
				}
				// a Chat reply that carried nothing at all but counted
				// its usage is an empty one (chatTail.void), told below,
				// not a cut nor one whose finish_reason alone was lost
				if ts.serr == nil && ts.failed == "" && !ended && !ts.relooped &&
					!(actual == provider.Chat && tail.void() && tail.usage) &&
					saysItsEnd(p, actual, model) && r.Context().Err() == nil {
					// an Anthropic stream that just stopped — no
					// stop_reason, no message_stop — or a Responses one
					// with no response.completed is a reply cut short,
					// not a finished one: a relay's (蓝猫 on Discord)
					// read as whole ended the agent's turn a few words
					// in, with nothing to say why, and a Responses reply
					// whole would say completed it never said. A Gemini
					// one is told by its finishReason (geminiEnds, #1643)
					ts.serr = errEndedShort
					if fin := tail.finish(); actual == provider.Chat && fin != "" {
						// Gemini's OpenAI-compatible API lost only the
						// finish_reason after its generation was done
						u.Add(ir.Usage{Stop: fin})
						ts.serr = dec(string(finishChunk(fin)), attemptSee)
					} else if endsAtProbeCap(actual, req.MaxTokens, ts.spent) {
						// a short probe's reply that stopped at its own
						// small limit with no end said (plugins#827):
						// ended at its length, as the vendor should have
						// said
						u.Add(ir.Usage{Stop: "length"})
						ts.serr = nil
						attemptSee(ir.Event{Kind: ir.KStop, Stop: "length"})
					}
				}
			}
		}
		if ts.relooped {
			// the model's reasoning ran into a loop before it said a word
			// (#1359), which DeepSeek v4 flash on WorkBuddy did now and
			// then in a long turn; asked again, it mostly doesn't. The
			// agent keeps the reasoning it has and the next try's follows
			// it, as an empty reply's does (#667); a loop on that try too
			// ends the reply with the loop's error.
			ts.relooped = false
			ts.before, ts.this = ts.before.Plus(ts.this, false), ir.Usage{}
			ts.kept, ts.stop = nil, ""
			enc.keepalive()
			select {
			case <-time.After(retryPause):
			case <-r.Context().Done():
			}
			continue
		}
		if ts.serr == nil && ts.failed == "" {
			if held != nil {
				held()
			}
			if (ts.empty || ts.counts && uncounted(ts.this) || ts.voids && ts.stop == "") && !ts.said && answersNothing(ts.stop) {
				if ts.empties < emptyRetries(w, r.Context()) && r.Context().Err() == nil && !p.PassesErrors() {
					// asked again here first, for the agent to have the
					// answer rather than the error: Gemini on a long
					// conversation now and then ends with only its
					// reasoning several times running, and an agent told
					// the error stops its run (#667, Pi). What reasoning
					// the client has stays, the next try's follows it.
					ts.empties++
					ts.before, ts.this = ts.before.Plus(ts.this, false), ir.Usage{}
					ts.kept, ts.stop = nil, ""
					enc.keepalive()
					select {
					case <-time.After(retryPause << (ts.empties - 1)):
					case <-r.Context().Done():
					}
					continue
				}
				// as an error it is asked again, or of another account,
				// and an agent told it tries again rather than end its
				// turn (#667); a reply that said nothing has nothing to
				// go on from, so it isn't continued
				ts.failed = emptyReplyFailed(p.Name, ts.this)
				break
			}
			if ts.voids && codex.ReplyCheck(r.Context()) == nil && cutVoid(ts.stop, !ts.said, ts.this.Output, ts.request.MaxTokens) {
				// a void cut at its length fails at once, asked again
				// nowhere: its budget is spent, and a second ask at the
				// same max_tokens would mostly spend it twice over before
				// the error (#2972, its review)
				if ts.request.MaxTokens <= 0 && s.noteVoid(p, model, ts.this.Output) && r.Context().Err() == nil {
					// the request named no limit, and the API's own
					// default cut it: asked again here, once, for the
					// room the model has (voidRoom), the reasoning the
					// client has staying and the next try's following it
					if n := roomedOutput(s.voidRoomOf(p.ID, model), contextOf(p, model), estimate(ts.request)); n > 0 {
						roomed := *ts.request
						roomed.MaxTokens, ts.request = n, &roomed
						ts.before, ts.this = ts.before.Plus(ts.this, false), ir.Usage{}
						ts.kept, ts.stop = nil, ""
						enc.keepalive()
						continue
					}
				}
				ts.failed = cutVoidFailed(p.Name, named)
				break
			}
			for _, ev := range ts.kept {
				enc.event(ev)
			}
			if zen != nil {
				zen.end(enc.event)
			}
			if u.Searches > 0 {
				enc.event(ir.Event{Kind: ir.KUsage, Usage: ir.Usage{Searches: u.Searches}})
			}
			enc.finish()
			return ts.answer(200, "")
		}
		// an error the client already has ends the reply: nothing of it
		// goes on after it (a group member's mid-reply error fails the
		// try at once, for the group's next member, #733)
		if ts.errSent || p.PassesErrors() || !cont.again(ts.failedStatus, ts.failedCode, again, r.Context()) {
			if held != nil {
				// what was held goes as the text it is, as it used to;
				// a reply that goes on reads it again instead
				held()
			}
			break
		}
		ts.before, ts.this = ts.before.Plus(ts.this, false), ir.Usage{}
		enc.keepalive() // the client waits while the same conversation is asked again
		select {
		case <-time.After(retryPause << again):
		case <-r.Context().Done():
		}
	}
	return false
}

// sayFailed ends a reply that failed with its error in the client's own
// protocol, booked as the status the upstream named, or as Antigravity's
// refusal.
func (ts *translatedStream) sayFailed() {
	w, p, u := ts.w, ts.p, ts.u
	enc := ts.enc
	if ts.serr != nil && ts.failed == "" {
		// the upstream died mid-reply: say so in the client's own
		// protocol instead of finishing as if all went well
		ts.failed = cutMidReply(p.Name, ts.serr)
		if errors.Is(ts.serr, errEndedShort) {
			ts.failed = p.Name + ": " + errEndedShort.Error()
		}
	}
	if ts.failed != "" && markAntigravityRefused(w, p, ts.request.System, ts.failed) {
		// the same refusal as the 429's, said inside the reply
		if hint := antigravity.Hint(ts.request.System); !strings.HasSuffix(ts.failed, hint) {
			ts.failed += " — " + hint
		}
		u.ErrType = antigravity.TurnedAwayErrType
	} else if ts.errNamed >= 400 && ts.errNamed < 600 && (ts.serr == nil || ts.errSent) {
		// the upstream's error event named its own status (Google's 400
		// INVALID_ARGUMENT in a 200 stream): the failure is booked and
		// rested as it, a request's fault as one, as a relayed stream's
		// is (namedStatusHeader, #4855). Antigravity's turning a prompt
		// away is its own, above. An error the agent was sent is the
		// try's last word: the holdWriter that read it stops the
		// upstream, and the read's "context canceled" after it is not
		// how the try failed (plugins#1563: agy-cli's 403 for an account
		// Google suspended was booked as a 502, so the account was asked
		// again and again)
		noteSaidStatus(w, ts.errNamed)
	}
	if !ts.errSent {
		enc.event(ir.Event{Kind: ir.KError, Text: ts.failed, Code: ts.failedCode, Status: ts.errNamed, VendorCode: ts.failedVendor})
	}
}

// saidOver reports whether an upstream event is its protocol's own last
// word on a reply that went well: Chat's [DONE], Anthropic's message_stop,
// Responses' completed, incomplete or failed. A relay that holds the
// connection after it must not hold the translated reply's end (#5936).
func saidOver(proto provider.Protocol, data string) bool {
	switch proto {
	case provider.Chat:
		return strings.TrimSpace(data) == "[DONE]"
	case provider.Anthropic:
		return eventType(data) == "message_stop"
	case provider.Responses:
		switch eventType(data) {
		case "response.completed", "response.incomplete", "response.failed":
			return true
		}
	}
	return false
}

package gateway

import (
	"bytes"
	"cmp"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// refusalAfter reads the events of a reply that has begun, for the safety
// filter's refusal in one of them. The reply goes through as it comes, so
// the scan that reads a stream held for its first content never sees an
// event that comes after it, and the filter refusing a turn it had begun
// is no failure of the account, as one it refuses before any of it is said
// is not (#248). A refusal that is the vendor's own finish code — Chat
// Completions' content_filter, Anthropic's stop_reason refusal — on a
// client reading Chat chunks hands the try over (#5075, handOffAfter):
// the line the vendor put out first stays, as the reasoning of a
// handed-over try does. What is read is kept only as far as the event it
// is in is whole, as a write may end in the middle of one.
func (h *holdWriter) refusalAfter(b []byte) {
	// Every write is read, not only one that looks like a refusal: an
	// event's name may come in one write and its data in the next (#2400).
	// Only an unfinished event's bytes are kept.
	if !h.calls {
		h.calls = mayCall(b)
	}
	buf := b
	if len(h.after) > 0 {
		h.after = append(h.after, b...)
		buf = h.after
	}
	at := len(buf) - len(b) // where this write's bytes begin in buf
	gone := 0               // how much of buf whole events have taken
	for {
		end := sseio.EventEnd(buf[gone:])
		if end < 0 {
			break
		}
		ev := buf[gone : gone+end]
		gone += end
		if mayRefuse(ev) {
			if kind, status, msg := streamEvent(ev); kind == replyread.EventRefusal || kind == replyread.EventRefusalError {
				h.refusedAfter = true
				// an error event mid-reply is a stream's accident, kept as
				// it came (#733); the finish code is the vendor's word that
				// the turn it had begun was never answered (#5075)
				if kind == replyread.EventRefusal && h.handsOff() {
					// what of this write went by before the code — the
					// reply's last words — goes out with the rest; the
					// code, and what came with it, does not
					if start := gone - len(ev); start > at {
						pre := buf[at:start]
						h.sent(pre)
						h.w.Write(pre)
					}
					h.handOffAfter(status, msg)
					return
				}
			}
		}
	}
	buf = buf[gone:]
	if len(buf) == 0 || len(buf) > holdMost {
		h.after = nil
		return
	}
	h.after = append([]byte(nil), buf...)
}

// mayCall says whether a write of the reply carries a tool call of some
// kind: Chat's delta.tool_calls or its legacy function_call, Anthropic's
// tool_use, Responses' function_call. A word of it in plain text counts
// too — the cost of missing one, a call the agent would run beside the
// next member's, is the greater.
func mayCall(b []byte) bool {
	return fastjson.BodyHas(b, `"tool_calls"`) ||
		fastjson.BodyHas(b, `"tool_use"`) ||
		fastjson.BodyHas(b, `"function_call"`)
}

// mayRefuse is whether an event may be the safety filter's refusal, by the
// words its shapes carry, before it is read as JSON at all: every event of
// a reply that has begun goes through this.
func mayRefuse(ev []byte) bool {
	for _, w := range refusalSays {
		if fastjson.BodyHasBytes(ev, w) {
			return true
		}
	}
	return false
}

// refusalSays are the words the events a vendor's filter refuses a reply
// with carry: an error's code, or its event's name (event: error, with
// only a message for data), a stop reason's, a finish reason's, a Gemini
// block reason's.
var refusalSays = [][]byte{
	[]byte(`error`), []byte(`failed`), []byte(`refusal`), []byte(`filter`),
	[]byte(`incomplete`), []byte(`finishReason`), []byte(`blockReason`),
	[]byte(`"sensitive"`), // Zhipu's finish_reason
}

// flow lets a held stream through, and what follows it.
func (h *holdWriter) flow() {
	if h.handedOver {
		return
	}
	h.pass()
	if h.overActive() {
		held := bytes.Clone(h.held.Bytes())
		h.held.Reset()
		h.passOver(held)
		return
	}
	h.sent(h.held.Bytes())
	h.w.Write(h.held.Bytes())
	h.held.Reset()
	h.flush()
}

func (h *holdWriter) Flush() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.flush()
}

func (h *holdWriter) flush() {
	if f, ok := h.w.(http.Flusher); ok && h.passing {
		f.Flush()
	}
}

// code is the status a try failed with: the reply's, or its stream's
// error's.
func (h *holdWriter) code() int {
	if h.failure != 0 {
		return h.failure
	}
	return h.status
}

// errBody is what the vendor said of the failure.
func (h *holdWriter) errBody() []byte {
	if h.failure != 0 {
		return []byte(h.failMsg)
	}
	if len(h.arrivalError) > 0 {
		return h.arrivalError
	}
	return h.held.Bytes()
}

// settle reads a reply held, once the try is over, for a refusal with
// nothing said: a reply held whole, or an error status that is one.
func (h *holdWriter) settle() {
	defer h.settleLegal()
	if h.passing || h.failure != 0 {
		return
	}
	if h.status >= 400 {
		// an error status saying the safety filter refused it: OpenAI's
		// 400 bio_policy, which Codex was handed with the next account
		// never asked (#248)
		if msg := h.header.Get(refusedHeader); msg != "" {
			h.failure, h.failMsg, h.refused = replyread.RefusedStatus, msg, true
		} else if msg, ok := replyread.PolicyRefusal(h.held.Bytes()); ok {
			h.failure, h.failMsg, h.refused = replyread.RefusedStatus, msg, true
		}
		return
	}
	if h.wantWhole && h.stream && h.status < 400 && !h.ended && (h.ctx == nil || h.ctx.Err() == nil) {
		// a reply wanted whole that stopped before its last event, with
		// no error said (#2274)
		h.failure, h.failMsg = http.StatusBadGateway, errEndedShort.Error()
		return
	}
	if !h.whole {
		return
	}
	msg, refused, empty := replyread.Whole(h.held.Bytes())
	if refused {
		h.failure, h.failMsg, h.refused = replyread.RefusedStatus, msg, true
		return
	}
	if empty && h.emptyFails && h.status < 400 {
		// a reply given whole that said nothing at all (replyread.EmptyEnded), read
		// in the same parse as for a refusal
		h.failure, h.failMsg = http.StatusBadGateway, replyread.EmptyEnded
		return
	}
	if h.status < 400 {
		// a 200 that is only an error fails as that error's own status
		// would (errorReply): asked again, or of the next, not handed on
		// as an answer
		if status, msg, ok := errorReply(h.held.Bytes()); ok {
			h.failure, h.failMsg = status, msg
			return
		}
	}
	if h.alive != nil && h.alive.sent && h.status < 400 && wholeEvents(h.alive.proto, h.held.Bytes()) == nil {
		// a 200 that is no reply of the protocol's, once the agent has a
		// stream's headers: it can't go as that stream, so it failed, as
		// a translated reply that didn't stream does, for the next to
		// answer
		h.failure, h.failMsg = http.StatusBadGateway, didNotStream+": "+provider.APIError(h.held.Bytes(), "unexpected reply")
	}
}

// settleLegal reads a try that failed with a 451 (legalRefused) as the
// vendor refusing the request: its error status, a 200 carrying such an
// error, or a stream's error event naming it, before any of it went to
// the agent or once it was handed over. The refusal goes to the group's
// next member, as replyread.PolicyRefusal's do (#248), and its account
// doesn't rest: Winnie7572 on X had a group end at its first member's
// bare 451, tries=1, while five members stood ready.
func (h *holdWriter) settleLegal() {
	if h.passing || h.refused || h.code() != http.StatusUnavailableForLegalReasons {
		return
	}
	if body := h.errBody(); legalRefused(h.code(), body) {
		h.failure, h.failMsg, h.refused = replyread.RefusedStatus, legalNote(body), true
	}
}

// failed reports a held error another provider could answer instead.
func (h *holdWriter) failed() bool {
	if h.refused {
		return !h.passing
	}
	return !h.passing && h.code() >= 400 && (retryable(h.code(), h.errBody()) || h.modelState || failwords.WorkBuddyModelState(h.p, h.code(), h.errBody()))
}

// mayAskAgain tells whether a failure now is still held, for the request
// to ask again or of another: nothing of the try has reached the agent.
func (h *holdWriter) mayAskAgain() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hold && !h.passing
}

// thoughtOnly tells whether the try went through on its reasoning while
// it was still held for the request to ask again (thoughtThrough).
func (h *holdWriter) thoughtOnly() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.thoughtThrough
}

// sawThinking tells whether the try reasoned at all, held or as it came.
func (h *holdWriter) sawThinking() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.thinking || h.thoughtThrough
}

// handBack sends a refusal held with nothing said as the vendor's own
// reply, a 200 that ends with its stop reason, and says whether it could:
// not a refusal said as an error status or event, which is no reply.
func (h *holdWriter) handBack() bool {
	if !h.refused || h.passing || h.status == 0 || h.status >= 400 || h.held.Len() == 0 {
		return false
	}
	h.failure, h.failMsg = 0, ""
	h.release()
	return true
}

// refusalAsksAgain says whether a request refused n times by the vendor's
// safety filter is asked of the next account or member left: as many
// times as Settings' RefusalRetries says, every one left when it is unset
// (#248).
func refusalAsksAgain(n int) bool {
	retries := settings.Shared().RefusalRetries
	return retries == nil || *retries < 0 || n <= *retries
}

// release sends a held reply after all: nobody else is left to try.
func (h *holdWriter) release() {
	h.releaseWithQuotaReset(time.Time{})
}

func (h *holdWriter) releaseWithQuotaReset(back time.Time) {
	if h.passing || h.status == 0 {
		return
	}
	if h.alive != nil && h.alive.sent && !h.stream {
		h.passing = true
		switch {
		case h.failure != 0:
			// a 200 that is no reply of the protocol's (settle)
			who := cmp.Or(h.header.Get(providerHeader), "the provider")
			streamError(h.w, h.alive.proto, h.alive.model, h.failure, who+" "+h.failMsg)
		case h.status >= 400:
			// an error status, once the agent has a stream: told as its error
			streamError(h.w, h.alive.proto, h.alive.model, h.status, retellText(h.retold, provider.APIError(h.held.Bytes(), http.StatusText(h.status))))
		default:
			// a reply given whole by a vendor that ignored stream:true,
			// after the agent was kept alive: sent as the stream it asked
			// for, not as an error "OK" with the reply in it
			wholeAsStream(h.w, h.alive.proto, h.held.Bytes())
		}
		return
	}
	b := retell(h.retold, h.held.Bytes())
	if h.status == http.StatusTooManyRequests && !back.IsZero() {
		if hinted := withQuotaResetHint(b, back); !bytes.Equal(hinted, b) {
			h.header.Del("Content-Length")
			b = hinted
		}
	}
	h.pass()
	h.w.Write(b)
	h.flush()
}

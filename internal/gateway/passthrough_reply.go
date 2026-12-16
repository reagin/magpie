package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/textcalls"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// vendorError gathers a stream asked for one body, and writes the
// vendor's error for a status of 400 or over.
func (t *passTurn) vendorError() bool {
	s, p, proto, model, u := t.s, t.p, t.proto, t.model, t.u
	wholeMessages := t.wholeMessages
	u.RequestID = requestID(t.res.Header)
	if wholeMessages && t.res.StatusCode < 400 {
		// the stream a client that asked for one body was relayed
		// (wholeMessages), gathered into that body: the reply, or the
		// error its stream ended with as the status a JSON reply would
		// have had, and from here on either is read as one
		// (gather_messages.go)
		gb, sse := eventStream(t.res)
		if !sse {
			t.res.Body = io.NopCloser(gb)
		} else {
			message, status, err := gatherMessages(gb)
			if err != nil {
				msg := media.NameOnce(p, err.Error())
				if t.r.Context().Err() != nil {
					status = 499
				}
				return t.answer(writeError(t.w, proto, status, msg), msg, true)
			}
			t.res.StatusCode = status
			t.res.Status = strings.TrimSpace(strconv.Itoa(status) + " " + http.StatusText(status))
			t.res.ContentLength = int64(len(message))
			t.res.Header.Set("Content-Type", "application/json")
			t.res.Body = io.NopCloser(bytes.NewReader(message))
		}
	}
	if t.res.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(t.res.Body, 1<<20))
		msg := explained(p, model, t.res, b)
		if s.noChannelElsewhere(p, model, proto, t.res.StatusCode, b) {
			s.markNoChannel(p.ID, model, proto)
			u.RequestID = ""
			return t.answer(t.res.StatusCode, msg, false)
		}
		if wrongEndpoint(t.res.StatusCode, b) {
			s.markUnfit(p.ID, model, proto)
			s.markAPI(p.ID, proto, t.res.StatusCode, b)
			if len(s.usable(p, model)) > 0 {
				u.RequestID = "" // another endpoint answers, with its own id
				return t.answer(t.res.StatusCode, msg, false)
			}
			msg += wrongAPINote(p, model, t.res, b)
		}
		if p.VendorPreset() == "openrouter" && failwords.OpenRouterSharedPool(b) {
			markOpenRouterSharedPool(t.w)
		}
		keepRetry(t.w.Header(), t.res.Header, b)
		u.ErrType = provider.ErrorType(b)
		if codex.OutRefusal(p, proto, t.res.StatusCode, b) {
			return t.answer(writeCodexOut(t.w, t.res.Header, t.res.StatusCode, msg, b), msg, true)
		}
		return t.answer(writeVendorErrorFrom(t.w, proto, proto, p, t.res, msg, b), msg, true)
	}
	return false
}

// startReply writes the reply's status and headers, unless it is held to
// its end, and starts reading its usage.
func (t *passTurn) startReply() {
	proto := t.proto
	t.rd, t.sse = eventStream(t.res)
	t.client = t.w
	if t.gather != nil {
		t.w = t.gather
	}
	h := t.w.Header()
	for _, k := range []string{"Content-Type", "Request-Id", "X-Request-Id"} {
		if v := t.res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	if t.sse {
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
	}
	// a Chat reply asked whole is written once it has ended: whether it
	// was a void cut at its length (#2972) is told at its end, and the
	// error said in its place wants the status too
	t.wholeHold = proto == provider.Chat && !t.sse
	if !t.wholeHold {
		t.w.WriteHeader(t.res.StatusCode)
	}
	t.f, _ = t.w.(http.Flusher)
	t.sniff = newSniffer(proto, t.res.Header.Get("Content-Type"))
	if t.sse && t.gather == nil && endsAtProbeCap(proto, t.capped, true) {
		t.sniff.probe = &probeTail{proto: proto}
	}
}

// filters sets up what the reply passes through on its way to the client,
// each for the vendors and clients that need it.
func (t *passTurn) filters() {
	p, proto, model := t.p, t.proto, t.model
	upstream, sse := t.upstream, t.sse
	if proto == provider.Chat && sse {
		t.tidy = &chatTidy{object: p.Account != nil && p.Account.Agent == "copilot"}
	}
	if names := textcalls.ChatToolNames(t.body); proto == provider.Chat && sse && names != nil {
		t.written = &textcalls.Chat{Names: names}
	} else if proto == provider.Anthropic && names != nil {
		// a Messages reply, streamed or whole (textcalls/anthropic.go)
		t.written = &textcalls.Anthropic{Names: names, SSE: sse}
	} else if proto == provider.Responses && names != nil {
		// a Responses reply, streamed or whole (textcalls/relay.go)
		t.written = &textcalls.Responses{Names: names, SSE: sse, Seq: -1}
	} else if names := textcalls.GeminiToolNames(t.body); proto == provider.Gemini && names != nil {
		// a Gemini reply, streamed or whole (textcalls/relay.go)
		t.written = &textcalls.Gemini{Names: names, SSE: sse}
	}
	if ct := t.res.Header.Get("Content-Type"); proto == provider.Chat && !sse && (strings.Contains(ct, "json") || ct == "" || strings.HasPrefix(ct, "text/plain")) {
		t.whole = &chatWhole{names: textcalls.ChatToolNames(t.body)}
	}
	if proto == provider.Chat && (sse || t.whole != nil || wire.GeminiCompat(p.VendorHost(), model)) {
		// a call a Chat upstream signed, Gemini's API or a relay serving
		// Gemini under any host (Mamba_asr on X): its id carries the
		// signature, which goes back to that upstream (chatCallSignatures).
		// A reply that is neither a stream nor held whole already
		// (chatWhole) isn't held for it, past Gemini's own
		t.sigs = &sigTidy{sse: sse, by: p.ID}
	} else if proto == provider.Gemini {
		// a Gemini client keeps the signatures itself: noted as p's
		t.sigs = &sigTidy{sse: sse, by: p.ID, native: true}
	}
	if t.searchFn && sse {
		t.search = &searchTidy{}
	}
	if t.named != nil || t.renamed != nil {
		t.spaces = &nsTidy{named: t.named, back: t.renamed, sse: sse}
	}
	if proto == provider.Responses {
		t.made = &reasoningTidy{sse: sse}
	}
	if proto == provider.Responses || proto == provider.Chat || proto == provider.Anthropic {
		t.ints = &toolschema.IntTidy{Proto: proto, SSE: sse}
	}
	if (proto == provider.Responses || proto == provider.Chat || proto == provider.Anthropic) && (glmFlash(model) || glmFlash(upstream)) {
		t.crArgs = &crTidy{proto: proto, sse: sse}
	}
	if (proto == provider.Responses || proto == provider.Chat || proto == provider.Anthropic) && (toolschema.GeminiNamed(model) || toolschema.GeminiNamed(upstream)) {
		if tools := toolschema.FreeObjectPathsOf(t.body); len(tools) > 0 {
			t.free = &toolschema.FreeTidy{Proto: proto, SSE: sse, Tools: tools}
		}
	}
	if proto == provider.Responses {
		t.phases = &phaseTidy{sse: sse}
	}
	if proto == provider.Responses && sse {
		t.ids = &idTidy{}
	}
	if proto == provider.Anthropic {
		t.thinkSigs = &sigFieldTidy{sse: sse}
	}
	if proto == provider.Anthropic {
		t.toolIDs = &toolUseIDs{seen: t.toolSeen, sse: sse}
	}
	if proto == provider.Responses && sse && !fromCodex(t.r.Header) && agentOf(t.r) != "codex" {
		t.enumTidy = &responsesEnumTidy{}
	}
	// out is what a filter let through, through ids, phases, toolIDs and
	// thinkSigs
	t.out = func(b []byte) []byte {
		if t.ids != nil {
			b = t.ids.write(b)
		}
		if t.phases != nil {
			b = t.phases.write(b)
		}
		if t.toolIDs != nil {
			b = t.toolIDs.write(b)
		}
		if t.thinkSigs != nil {
			b = t.thinkSigs.write(b)
		}
		return b
	}
}

// stream relays the reply as it comes: whole lines through the filters,
// the half line held back.
func (t *passTurn) stream() bool {
	p, proto := t.p, t.proto
	upstream, rd, sse, f, sniff := t.upstream, t.rd, t.sse, t.f, t.sniff
	buf := t.buf
	// atLine says whether what the client has ends a line, so what is
	// appended below begins one of its own: appended after a line still
	// pending, an event's name lands inside that line's data, and the
	// client reads one event it can't parse where the protocol's error was
	// meant (TestPassthroughStreamCutMidLine)
	atLine := true
	// a message_start that counts no prompt tells the request's estimate
	// (start_usage.go): Grok Build reads the prompt from it alone
	fill := startFillFor(proto, sse && t.gather == nil, t.body)
	t.write = func(b []byte) (int, error) {
		if t.wholeHold {
			if len(t.heldBody)+len(b) <= 8<<20 {
				t.heldBody = append(t.heldBody, b...)
				return len(b), nil
			}
			// more than we hold for a verdict: the reply goes as it came,
			// and no void is failed in it
			t.wholeHold = false
			t.w.WriteHeader(t.res.StatusCode)
			t.w.Write(t.heldBody)
			t.heldBody = nil
		}
		if !sse {
			if len(b) > 0 {
				atLine = b[len(b)-1] == '\n'
			}
			return t.w.Write(b)
		}
		if t.holdTail {
			t.heldTail = append(t.heldTail, b...)
			return len(b), nil
		}
		t.pending = append(t.pending, b...)
		i := bytes.LastIndexByte(t.pending, '\n')
		var err error
		if i >= 0 {
			lines := t.pending[:i+1]
			if fill != nil {
				lines = fill.lines(lines)
			}
			_, err = t.w.Write(lines)
			t.pending = t.pending[i+1:]
			atLine = true
		}
		return len(b), err
	}
	// unheld puts out the half line a whole reply ended inside: it goes
	// as it came, as a stream the upstream itself ended short
	t.unheld = func() {
		if len(t.pending) > 0 {
			t.w.Write(t.pending)
			t.pending = nil
		}
	}
	// dropHalf throws the line still pending away, unless it is a whole
	// event's data the upstream stopped short of ending (its JSON parses,
	// or [DONE]): that one is no half event, and goes out as before, with
	// apart putting the blank line after it
	t.dropHalf = func() {
		if l := bytes.TrimSpace(t.pending); bytes.HasPrefix(l, []byte("data:")) {
			if d := bytes.TrimSpace(l[5:]); string(d) == "[DONE]" || json.Valid(d) {
				t.unheld()
				atLine = false
				return
			}
		}
		t.pending = t.pending[:0]
		atLine = true
	}
	// apart is what goes before an event magpie appends: a blank line,
	// after the line still pending if the upstream's last write stopped
	// inside one
	t.apart = func() []byte {
		if atLine {
			return []byte("\n")
		}
		return []byte("\n\n")
	}
	for {
		n, err := rd.Read(buf)
		if n > 0 {
			sniff.write(buf[:n])
			if proto == provider.Chat && sse && t.gather == nil && sniff.u.Stop != "" && !sniff.tail.said() {
				// the reply's end is in this or a later read, and nothing
				// has been said in it: hold what follows for the void's
				// verdict (#2972). A reply that has said something is
				// never held: its cut is the truncation it always was.
				t.holdTail = true
			}
			if proto == provider.Chat && sse && t.gather == nil && sniff.ended && sniff.failed == "" && sniff.u.Stop == "" && sniff.tail.void() &&
				(sniff.tail.usage || !saysItsEnd(p, proto, upstream)) {
				// [DONE] with nothing before it, not even a finish_reason:
				// held, for the empty reply's error to go in its place
				// (chatTail.void), not after the end a client stops at
				t.holdTail = true
			}
			out := buf[:n]
			if t.tidy != nil {
				out = t.tidy.write(out)
			}
			// spaces before written: a whole reply (no sse) is held by the
			// first filter that takes it, and the call's namespace must be
			// worded for Codex before the text calls are read out of the
			// message items (#3183)
			if t.spaces != nil {
				out = t.spaces.write(out)
			}
			if t.written != nil {
				out = t.written.Write(out)
			}
			if t.whole != nil {
				out = t.whole.write(out)
			}
			if t.search != nil {
				out = t.search.write(out)
			}
			// crArgs before ints: ints runs on every reply now and holds
			// one that came whole to its own flush, which crArgs, after it,
			// would never see (#3152 beside #4256's glm-5.3-flash routes)
			if t.crArgs != nil {
				out = t.crArgs.write(out)
			}
			if t.free != nil {
				out = t.free.Write(out)
			}
			if t.made != nil {
				out = t.made.write(out)
			}
			if t.ints != nil {
				out = t.ints.Write(out)
			}
			if t.sigs != nil {
				out = t.sigs.write(out)
			}
			if t.ids != nil {
				out = t.ids.write(out)
			}
			if t.phases != nil {
				out = t.phases.write(out)
			}
			if t.toolIDs != nil {
				out = t.toolIDs.write(out)
			}
			if t.thinkSigs != nil {
				out = t.thinkSigs.write(out)
			}
			if t.enumTidy != nil {
				out = t.enumTidy.write(out)
			}
			if _, werr := t.write(out); werr != nil {
				return t.answer(t.res.StatusCode, "", true)
			}
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			t.rerr = err
			break
		}
	}
	return false
}

// drain puts out what the filters still hold once the reply has ended.
func (t *passTurn) drain() {
	sse, sniff, out, write := t.sse, t.sniff, t.out, t.write
	// what's held at the end goes through the filters after the one
	// that held it
	sign := func(b []byte) []byte {
		if t.crArgs != nil {
			b = t.crArgs.write(b)
		}
		if t.free != nil {
			b = t.free.Write(b)
		}
		if t.made != nil {
			b = t.made.write(b)
		}
		if t.ints != nil {
			b = t.ints.Write(b)
		}
		if t.sigs != nil {
			b = t.sigs.write(b)
		}
		return out(b)
	}
	if t.tidy != nil {
		out := t.tidy.flush()
		if t.written != nil {
			out = append(t.written.Write(out), t.written.Flush()...)
		}
		write(sign(out))
	} else if t.written != nil {
		write(sign(t.written.Flush()))
	}
	if t.whole != nil {
		out := t.whole.flush()
		if t.spaces != nil {
			out = t.spaces.write(out)
		}
		write(sign(out))
	}
	if t.search != nil {
		out := t.search.flush()
		if t.spaces != nil {
			out = t.spaces.write(out)
		}
		write(sign(out))
	}
	if t.spaces != nil {
		write(sign(t.spaces.flush()))
	}
	if t.crArgs != nil {
		b := t.crArgs.flush()
		if t.free != nil {
			// free, after crArgs, holds what it can't say yet to its own
			// drain below
			b = t.free.Write(b)
		}
		if t.made != nil {
			// made holds a whole reply until its own drain below, as ints
			// does: a reply crArgs held to its end goes through it too
			b = t.made.write(b)
		}
		if t.ints != nil {
			// ints holds a whole reply until its own drain below, so the
			// tail ints has not seen goes through it here first
			b = t.ints.Write(b)
		}
		if t.sigs != nil {
			b = t.sigs.write(b)
		}
		write(out(b))
	}
	if t.free != nil {
		// past crArgs, drained above: what free held goes on through the
		// filters after it
		b := t.free.Flush()
		if t.made != nil {
			b = t.made.write(b)
		}
		if t.ints != nil {
			b = t.ints.Write(b)
		}
		if t.sigs != nil {
			b = t.sigs.write(b)
		}
		write(out(b))
	}
	if t.made != nil {
		// past crArgs, drained above: what made held goes on through the
		// filters after it only
		b := t.made.flush()
		if t.ints != nil {
			b = t.ints.Write(b)
		}
		if t.sigs != nil {
			b = t.sigs.write(b)
		}
		write(out(b))
	}
	if t.ints != nil {
		b := t.ints.Flush()
		if t.sigs != nil {
			b = t.sigs.write(b)
		}
		write(out(b))
	}
	if t.sigs != nil {
		write(out(t.sigs.flush()))
	}
	if t.ids != nil {
		b := t.ids.flush()
		if t.phases != nil {
			b = t.phases.write(b)
		}
		write(b)
	}
	if t.phases != nil {
		write(t.phases.flush())
	}
	if t.toolIDs != nil {
		// the salted tail goes on through thinkSigs, which holds a whole
		// reply until its own drain below
		b := t.toolIDs.flush()
		if t.thinkSigs != nil {
			b = t.thinkSigs.write(b)
		}
		write(b)
	}
	if t.thinkSigs != nil {
		write(t.thinkSigs.flush())
	}
	if t.enumTidy != nil {
		write(t.enumTidy.flush())
	}
	if sse {
		sniff.drain()
	} else {
		sniff.settleWhole()
	}
}

// endReply ends the relay: a reply that failed, was cut or came empty
// says so in its place, and a reply held to its end goes out.
func (t *passTurn) endReply() bool {
	s, p, proto, model := t.s, t.p, t.proto, t.model
	upstream, sse, client, f := t.upstream, t.sse, t.client, t.f
	sniff, write, unheld, dropHalf := t.sniff, t.write, t.unheld, t.dropHalf
	apart := t.apart
	if sniff.failedNamed != 0 {
		// the stream's error frame named its own status: the failure is
		// booked and rested as it (saidStatusHeader, #4855), while the
		// frame itself goes to the client as it came
		noteSaidStatus(t.w, sniff.failedNamed)
	}
	if t.gather != nil {
		// the gathered stream is read here, not by the client: it gets
		// every byte, a last line the upstream never ended included, as
		// sseio.Read reads an event that ends with the body
		unheld()
		cut := ""
		if t.rerr != nil && t.rerr != io.EOF {
			cut = cutMidReply(p.Name, t.rerr)
		}
		status, msg := t.gather.finish(client, p, sse, cut, sniff.failed)
		return t.answer(status, msg, true)
	}
	if sniff.probe != nil && !sniff.ended && sniff.failed == "" && sniff.u.Stop == "" &&
		(t.rerr == nil || t.rerr == io.EOF) && t.r.Context().Err() == nil {
		next := sniff.resp.next
		if rc, ok := t.written.(*textcalls.Responses); ok && int64(rc.Seq) >= next {
			next = int64(rc.Seq) + 1
		}
		if tail := sniff.probe.end(next, sniff.u); len(tail) > 0 {
			dropHalf()
			t.w.Write(append(apart(), tail...))
			if f != nil {
				f.Flush()
			}
			sniff.u.Stop = "length"
			return t.answer(t.res.StatusCode, "", true)
		}
	}
	if proto == provider.Chat && sse && sniff.failed == "" && sniff.u.Stop == "" && sniff.tail.void() &&
		(sniff.tail.usage || !saysItsEnd(p, proto, upstream)) &&
		(t.rerr == nil || t.rerr == io.EOF) && t.r.Context().Err() == nil {
		// a 200 that ended, [DONE] or not, having carried nothing — no
		// text, no call, no reasoning, no finish_reason — is no reply: an
		// empty one, as a translated Chat reply is (28b8244d4). Relayed
		// as it came, dsh read it as "Stream ended without
		// finish_reason" (@yuushabu_buyinn on X, Copilot's
		// gemini-4-hydrogen). The held end is dropped and the error said
		// in its place, [DONE] after: held, the try fails for the next
		// candidate as an empty reply, resting nobody; let through, the
		// client is told why its reply ended. Read before the Gemini
		// fill-in below, which gave such a reply a "stop" for its usage.
		// Where a reply says its end (saysItsEnd), one that counted no
		// usage either was cut, not empty: Command Code's killed worker
		// ends after its role chunk, told below as a cut
		msg := emptyReplyFailed(p.Name, sniff.u)
		// the line left pending is a usage frame's or [DONE]: dropped too
		t.holdTail, t.heldTail, t.pending = false, nil, nil
		t.w.Write(append(apart(), streamFailure(provider.Chat, msg)...))
		t.w.Write([]byte("data: [DONE]\n\n"))
		if f != nil {
			f.Flush()
		}
		return t.answer(t.res.StatusCode, msg, true)
	}
	// a Chat stream of Gemini's OpenAI-compatible API is whole only with
	// its finish_reason, [DONE] or not (saysItsEnd)
	unfinished := proto == provider.Chat && sniff.failed == "" && sniff.u.Stop == "" && saysItsEnd(p, proto, upstream)
	if fin := sniff.tail.finish(); sse && unfinished && fin != "" && (t.rerr == nil || t.rerr == io.EOF) && t.r.Context().Err() == nil {
		// only the finish_reason was lost, after the generation was done
		// (chatTail): the client gets it, and the reply is whole. The
		// event the upstream began and never ended has no rest coming:
		// dropped when it is nothing a client can parse (dropHalf)
		dropHalf()
		t.w.Write(append(apart(), "data: "+string(finishChunk(fin))+"\n\n"...))
		if !sniff.ended {
			t.w.Write([]byte("data: [DONE]\n\n"))
		}
		if f != nil {
			f.Flush()
		}
		sniff.u.Stop, unfinished = fin, false
	}
	if sse && t.r.Context().Err() == nil && (!sniff.whole() || unfinished) {
		// the upstream died mid-reply, or ended it short of its last
		// event: say so in the stream rather than end it as if whole,
		// which a client reads as a reply cut off for no reason (#370:
		// dsh's "stream ended before message_stop", not retried). A Chat
		// stream may end without [DONE] and be whole, so only a read that
		// failed counts there, Gemini's own aside; a Gemini one ends on a
		// candidate's finishReason (#1644).
		var failed string
		switch {
		case t.rerr != nil && t.rerr != io.EOF:
			failed = cutMidReply(p.Name, t.rerr)
		case proto == provider.Anthropic || proto == provider.Responses || proto == provider.Gemini || unfinished:
			failed = p.Name + ": " + errEndedShort.Error()
		}
		if failed != "" {
			// what is appended begins after a blank line, as an event of
			// its own (TestPassthroughStreamEndsOnLineEnd); the half
			// event the upstream left is dropped (#2580): a client
			// reading it dies on its JSON before the error is reached
			dropHalf()
			tail := sniff.resp
			if rc, ok := t.written.(*textcalls.Responses); ok && int64(rc.Seq) >= tail.next {
				// the stream's events were numbered again on their way
				// out: the failure follows the last the client got
				tail.next = int64(rc.Seq) + 1
			}
			tail.model = cmp.Or(sniff.served, model)
			t.w.Write(append(apart(), streamFailureAt(proto, failed, tail)...))
			if proto == provider.Chat && t.rerr != nil && t.rerr != io.EOF {
				// a Chat stream the upstream severed ends on [DONE] too: a
				// client that reads to it stops there and says the error it
				// read, instead of waiting on a connection that only
				// closes (#3197). One that ended cleanly ends at the error,
				// as a cut reply is not to end as if whole
				// (TestGeminiCompatRelayEndedShort).
				t.w.Write([]byte("data: [DONE]\n\n"))
			}
			if f != nil {
				f.Flush()
			}
			return t.answer(t.res.StatusCode, failed, true)
		}
	}
	if t.holdTail {
		if cutVoid(sniff.u.Stop, !sniff.tail.said(), sniff.u.Output, t.capped) &&
			codex.ReplyCheck(t.r.Context()) == nil {
			// a void cut at its length, and nothing the agent acts on in
			// it: the held end is dropped, the error said in its place,
			// [DONE] after — no reply that ended as it should with nothing
			// in it, and no ask again for the budget to burn twice (#2972)
			if t.capped <= 0 {
				s.noteVoid(p, model, sniff.u.Output)
			}
			msg := cutVoidFailed(p.Name, t.capped)
			dropHalf()
			t.w.Write(append(apart(), streamFailure(provider.Chat, msg)...))
			t.w.Write([]byte("data: [DONE]\n\n"))
			if f != nil {
				f.Flush()
			}
			return t.answer(t.res.StatusCode, msg, true)
		}
		// not a void, or a short probe's answer: the end goes as it came
		t.holdTail = false
		if _, err := write(t.heldTail); err != nil {
			return t.answer(t.res.StatusCode, "", true)
		}
		if f != nil {
			f.Flush()
		}
		t.heldTail = nil
	}
	if t.wholeHold {
		// the reply was held whole: its own words tell the verdict
		sniff.tail.see(t.heldBody)
		var v struct {
			Usage *cUsage `json:"usage"`
		}
		spent := 0
		if json.Unmarshal(t.heldBody, &v) == nil && v.Usage != nil {
			spent = v.Usage.CompletionTokens
		}
		if cutVoid(upstreamStop(t.heldBody), !sniff.tail.said(), spent, t.capped) &&
			codex.ReplyCheck(t.r.Context()) == nil {
			if t.capped <= 0 {
				s.noteVoid(p, model, spent)
			}
			msg := cutVoidFailed(p.Name, t.capped)
			return t.answer(writeError(t.w, proto, 502, msg), msg, true)
		}
		t.w.WriteHeader(t.res.StatusCode)
		t.w.Write(t.heldBody)
		t.heldBody = nil
	}
	if sse {
		unheld()
	}
	return false
}

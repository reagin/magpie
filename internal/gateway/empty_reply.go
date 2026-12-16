package gateway

import (
	"bytes"
	"fmt"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

// emptyReply is what a reply that says nothing fails with.
const emptyReply = "an empty reply (the model answered nothing; try again)"

// emptyReplyFailed is what p's reply that said nothing fails with: the
// empty reply's error, and, when its usage counted output tokens, how
// many, of them how many reasoning. Copilot's gemini-4-hydrogen ended a
// reply with no text, call or finish_reason having counted 2351 reasoning
// tokens of its 2359, six times running for one conversation
// (yuushabu_buyinn on X), and "try again" alone said nothing of that. The
// words are only what the usage counted: what to do when trying again
// ends the same way is said as a choice, not as the cause.
func emptyReplyFailed(name string, u ir.Usage) string {
	msg := name + ": " + emptyReply
	switch {
	case u.Reasoning > 0 && u.Output >= u.Reasoning:
		msg += fmt.Sprintf(" — the model reasoned for %d of the %d output tokens it counted, and its reply carried no text or tool call", u.Reasoning, u.Output)
	case u.Reasoning > 0:
		msg += fmt.Sprintf(" — the model counted %d reasoning tokens, and its reply carried no text or tool call", u.Reasoning)
	case u.Output > 0:
		msg += fmt.Sprintf(" — the model counted %d output tokens, and its reply carried no text or tool call", u.Output)
	default:
		return msg
	}
	return msg + "; if trying again ends the same way, switch to another model or compact the conversation"
}

// emptyFails tells whether a reply in proto that says nothing is a
// failure. Gemini's, Antigravity's among them, now and then ends with
// nothing, or only reasoning, and a STOP — or with no finishReason at all
// — which went to the agent as a turn ended as it should, content [] and
// no usage, and the agent's run stopped mid-task (#667). Gemini CLI takes
// such a stream for an invalid one and asks again. Claude ending a turn
// with nothing after a tool's result is its answer, so no other
// protocol's is.
func emptyFails(proto provider.Protocol) bool {
	return proto == provider.CodeAssist || proto == provider.Gemini
}

// repliesCounted tells whether every whole reply in proto counts its tokens:
// Anthropic's message_start counts the prompt, Responses' response.completed
// its usage. One of these that says nothing and counted nothing is no reply
// at all, whatever its end says: #2086's proxy ended a Codex turn with a
// stop and no tokens, which went to Codex as a completed turn with no
// message, and Codex didn't ask again. Claude's own empty end_turn counts
// its prompt and stays an answer.
func repliesCounted(proto provider.Protocol) bool {
	return proto == provider.Anthropic || proto == provider.Responses
}

// uncounted tells whether a reply's usage counted no token at all.
func uncounted(u ir.Usage) bool {
	return u.Input+u.Output+u.CacheRead+u.CacheWrite == 0
}

// answersNothing tells whether a reply with nothing said ended for no
// reason of its own: not cut at its length (all reasoning), nor by a
// safety filter (told as a refusal, #248).
func answersNothing(stop string) bool {
	return stop != "length" && stop != "filter"
}

// cutVoidTokens is a short probe's worth of output tokens. A reply capped
// at, or cut having spent no more than, this said nothing because it was
// asked for little — a title's, a probe's (probeTranslated asks 16) —
// not because the model went void (#2972 review).
const cutVoidTokens = 1024

// cutVoidAt tells whether a reply in proto cut at its length that says
// nothing is a void: a Chat upstream's is (#2972: qoder/dfmodel ended
// four replies of one turn with 48,000 tokens each, every one of them
// reasoning, and the agent, told the output limit was reached, went on
// at the user's "continue" and burned the same void again). A Gemini's
// and a Code Assist's goes as it came (#667), and a title, description
// or prediction asked of the reply keeps the response.incomplete it was
// (#1466): its cut is wanted, a small budget at a time.
func cutVoidAt(proto provider.Protocol) bool {
	return proto == provider.Chat
}

// cutVoid says whether this reply was one: cut at its length having said
// nothing — no text and no call, only thinking, or nothing at all — and
// no short probe's answer: the reply spent past a probe's worth, or the
// request hadn't capped its reply small (#2972 review).
func cutVoid(stop string, saidNothing bool, spent, cappedAt int) bool {
	return saidNothing && stop == "length" &&
		(spent > cutVoidTokens || cappedAt <= 0 || cappedAt > cutVoidTokens)
}

// cutVoidWords is what says a reply was cut at its length having said
// nothing: the same failure every ask, so the same one is not asked again
// after a moment for it (passing), though a group's next member still is.
const cutVoidWords = "cut at its length, the whole output spent on reasoning"

// CutVoid tells whether a failed reply's body is a reply cut at its length
// having said nothing (cutVoidFailed), for a caller inside magpie that can
// ask again with more room.
func CutVoid(body []byte) bool { return bytes.Contains(body, []byte(cutVoidWords)) }

// cutVoidFailed is what a reply cut at its length that said nothing fails
// with: the empty reply's error — a group asks its next member for one
// and rests nobody (#1221) — said with why, for the agent to try again or
// ask for less reasoning rather than go on (#2972).
func cutVoidFailed(name string, cappedAt int) string {
	msg := name + ": " + emptyReply + " — " + cutVoidWords
	if cappedAt > 0 {
		// the limit the request itself named, and what to do about it
		msg += fmt.Sprintf(" (the request's limit was %d tokens: raise max_tokens in the agent, or ask for less reasoning)", cappedAt)
	}
	return msg
}

// saysSomething tells whether an event is any of a reply an agent shows or
// acts on: text, a call, a search, an image.
func saysSomething(ev ir.Event) bool {
	switch ev.Kind {
	case ir.KText:
		return ev.Text != ""
	case ir.KToolStart, ir.KSearch, ir.KImage, ir.KAdvice, ir.KFetch:
		return true
	}
	return false
}

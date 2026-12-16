package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/ir"
)

// SelfContainedCalls says no result in msgs answers a call before msgs.
func SelfContainedCalls(msgs []ir.Message) bool {
	calls := map[string]bool{}
	for _, m := range msgs {
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolCall:
				calls[p.ID] = true
			case p.Kind == ir.ToolResult && !calls[p.CallID]:
				return false
			}
		}
	}
	return true
}

// LocalResumeReply is the assistant message Claude Code adds to a
// conversation itself, not the upstream's (NO_RESPONSE_REQUESTED in its
// source): after a turn its user cancelled, and on a native resume.
func LocalResumeReply(m ir.Message) bool {
	return m.Role == "assistant" && len(m.Parts) == 1 && m.Parts[0].Kind == ir.Text && m.Parts[0].Text == "No response requested."
}

// LooseTurn is a conversation a run waits at, as a client may send it
// back rewritten (#912): Alma takes the [Context: …] it gave a turn's user
// message out of it once the turn is over, and the notification block at
// the end of a reply, its own, out of the reply, so the next turn's
// conversation is never the one the run had (turnKey), and each turn was
// told to a new Claude Code in one message, all of it written to the
// prompt cache again. key is the settings, tools aside, and the
// conversation up to its last turn, which must be as they were; turn is
// that turn's messages, its reply last, of which the client may have cut
// the user's messages and the reply's end (rewrote).
type LooseTurn struct {
	Key  string
	Turn []TurnWords
	// settings is key without the conversation, and all the conversation
	// as MediaMoved compares it (#1382): sealed as a run keeps it, with its
	// words as a request has it. A client may take the images out of any
	// turn, or send them back, which changes the conversation before the
	// last turn as key has it.
	Settings string
	All      []HeardRun
}

// TurnWords is a message of a turn as HashMessages reads it: its role,
// its words, and whether it calls a tool or carries a result.
type TurnWords struct {
	Role, Words string
	Tools       bool
}

// Rewrote says now's turn is the one l kept as a client sends it back:
// the same messages, calls and results, a user's message no more than cut
// (a part of it taken out, but not all), and the reply's start (its end
// taken out, but not all of it); or the same conversation, with the same
// settings, whose images were taken out of any turn or put back, and only
// those (MediaMoved, #1382).
func (l *LooseTurn) Rewrote(now *LooseTurn) bool {
	if l.Key == now.Key && l.cut(now.Turn) {
		return true
	}
	return l.Settings == now.Settings && len(now.All) == len(l.All) && MediaMoved(l.All, now.All)
}

// cut is rewrote for a client that cut a user's message or the reply.
func (l *LooseTurn) cut(turn []TurnWords) bool {
	if len(turn) != len(l.Turn) {
		return false
	}
	for i, m := range turn {
		was := l.Turn[i]
		switch {
		case m.Role != was.Role || m.Tools != was.Tools:
			return false
		case m.Words == was.Words:
		case m.Tools || m.Words == "":
			return false
		case i == len(turn)-1:
			if !strings.HasPrefix(was.Words, m.Words) {
				return false
			}
		case m.Role != "user" || !cutFrom(was.Words, m.Words):
			return false
		}
	}
	return true
}

// cutFrom says s is was with one part of it taken out: was's start and
// end, which meet.
func cutFrom(was, s string) bool {
	if len(s) >= len(was) {
		return false
	}
	n := 0
	for n < len(s) && s[n] == was[n] {
		n++
	}
	return strings.HasSuffix(was, s[n:])
}

// ToolsCover says tools has every one of names: a session resumed with
// them has no call of a tool it isn't told of.
func ToolsCover(tools []ir.Tool, names map[string]bool) bool {
	for name := range names {
		if !slices.ContainsFunc(tools, func(t ir.Tool) bool { return t.Name == name }) {
			return false
		}
	}
	return true
}

// CallsTool says m calls a tool.
func CallsTool(m ir.Message) bool {
	for _, p := range m.Parts {
		if p.Kind == ir.ToolCall {
			return true
		}
	}
	return false
}

// ConversationKeys is the conversation so far as it stood after each of
// its replies, for the account alone — not the model, its effort or the
// tools — so a run left waiting at one of them is known whatever the model
// that turn was asked of.
func ConversationKeys(owner string, msgs []ir.Message) []string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", owner)
	var keys []string
	HashMessages(h, msgs, func(i int) {
		if msgs[i].Role == "assistant" {
			keys = append(keys, hex.EncodeToString(h.Sum(nil)))
		}
	})
	return keys
}

// HistoryKey is a conversation's messages, as HashMessages reads them.
func HistoryKey(msgs []ir.Message) string {
	h := sha256.New()
	HashMessages(h, msgs, nil)
	return hex.EncodeToString(h.Sum(nil))
}

// HashMessages writes the messages' words, tool calls and results to h,
// calling after, when set, once each message is in. A call is told by its
// place among the conversation's calls, and a result by the call it
// answers, not by their ids: a client may name the calls it was told with
// ids of its own, the same in every request after (AmpCode's TU-…), and its
// conversation is the same one all the same.
//
// Its words have no whitespace in them at all (MessageWords), so where a
// reply's text is split into blocks is left out too: the run keeps its
// reply as the one text it said, and the client as Anthropic's stream told
// it, a block for each run of words between a thinking block, a web search
// or an attempt Claude Code asked again. Read with a space where its blocks
// met ("Looking at it: Here" for "Looking at it:Here"), the client's
// conversation was none the run had, and the next turn was told to a new
// Claude Code, all of it written to the cache again (#5705).
func HashMessages(h hash.Hash, msgs []ir.Message, after func(i int)) {
	role := ""
	for i, words := range MessageWords(msgs) {
		if words != "" {
			if m := msgs[i]; m.Role != role {
				role = m.Role
				fmt.Fprintf(h, "\x00%s:", role)
			}
			h.Write([]byte(words))
		}
		if after != nil {
			after(i)
		}
	}
}

// MessageWords is each message's words, tool calls and results, as
// HashMessages reads them: with no whitespace, so neither how the client
// spaced them nor where it split them into blocks or messages counts.
func MessageWords(msgs []ir.Message) []string {
	out := make([]string, len(msgs))
	for i, parts := range messageParts(msgs) {
		var b strings.Builder
		for _, p := range parts {
			for _, f := range strings.Fields(p.words) {
				b.WriteString(f)
			}
		}
		out[i] = b.String()
	}
	return out
}

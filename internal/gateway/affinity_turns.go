package gateway

import (
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

// turnOf counts the user's turns in a request's conversation, and says
// whether it is the agent handing tool results back within one.
func turnOf(from provider.Protocol, body []byte) (turn int, within bool) {
	f := factsOf(from, body)
	return f.turn, f.within
}

// turnIn is turnOf for a request already parsed. The last of the user's
// messages tells whether the turn goes on: an agent may put its own notes
// after it (Claude Code a system message after the tool results).
//
// A turn begins with what the user said (userSaid) or an image or file of
// theirs. A user message the agent wrote alone — a task notification, a
// todo nudge, an agent list, Codex's context — begins none: after an
// answer it carries the turn on, and right after the user's own message
// it leaves that as it was.
//
// An image beside the turn's tool results without user text is the
// result's, as the bridge tells it (match): a client whose tool messages hold text only sends it
// in a user message after (pi's "Attached image(s) from tool result:").
// It carries the turn on, a turn of the user's own begun none (#5767):
// counted one, the router re-decided the conversation's account at every
// image result, and the bridge let the waiting run go under the other
// owner ("tool results account changed"), a new Claude Code told the
// whole conversation, the prompt cache rewritten each time.
func turnIn(req *Request) (turn int, within bool) {
	turn, within, _ = turnBegun(req)
	return turn, within
}

// turnAt is where in a request's messages its user's turn began: the
// message, and the part of it (a message mergeTurns joined after tool
// results begins at its opens part).
type turnAt struct{ msg, part int }

// turnBegun is turnIn, and where the turn the request is in began: the
// zero turnAt when the user said nothing yet.
func turnBegun(req *Request) (turn int, within bool, at turnAt) {
	answered, results := false, false
	read := func(m ir.Message, here turnAt) {
		said, result := saysAnything(m), false
		for _, p := range m.Parts {
			switch p.Kind {
			case ir.Image, ir.File:
				said = true
			case ir.ToolResult:
				result = true
			}
		}
		switch {
		case result:
			within = true
			results = true
		case results && claude.ToolImages(m):
			// The user's own words and screenshots begin a new turn.
			within = true
		case said:
			turn++
			within = false
			at = here
		case answered:
			within = turn > 0
		}
		answered = false
	}
	for n, m := range req.Messages {
		if m.Role == "assistant" {
			answered = true
			results = false
			continue
		}
		if m.Role != "user" {
			continue
		}
		// a message of its own the parse joined after the results (opens)
		// is read as the message it was: Codex's next message after a turn
		// that ended on its tool results, read as one with them, was the
		// tool loop going on, and the user's new turn was kept where the
		// old one was, its rules never asked (zyh6036 on X)
		from := 0
		for i, p := range m.Parts {
			if p.Opens && i > from {
				read(ir.Message{Role: m.Role, Parts: m.Parts[from:i]}, turnAt{n, from})
				from = i
			}
		}
		read(ir.Message{Role: m.Role, Parts: m.Parts[from:]}, turnAt{n, from})
	}
	return turn, within, at
}

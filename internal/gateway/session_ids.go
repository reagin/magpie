package gateway

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// sessionHeaders are where agents already name their conversation: OpenCode
// (to its own gateway, and to everyone else), Pi, Codex, Claude Code,
// WorkBuddy / CodeBuddy (X-Conversation-ID), DSH (#2505) and Grok Build
// (grokSessionHeader). Read through sessionIn, which knows the one request
// that carries a session's header and is not its turn.
var sessionHeaders = []string{
	"x-opencode-session", "x-session-affinity", "x-session-id",
	"session_id", "session-id", "x-claude-code-session-id",
	"x-conversation-id", "x-deepseek-harness-session-id",
	grokSessionHeader, claudeSessionHeader,
}

// grokSessionHeader is where Grok Build names its session. A turn's
// requests, and the title it asks with the whole conversation, send
// x-grok-conv-id alike. The summary it asks after a turn sends the
// session's id with a conv id of its own ("turn-summary-…") on the turn's
// own model: it is no turn of the conversation, and named for it, its
// short answer would be kept as the conversation's (the account's record
// under stickKey, which every answered call writes over). So it names no
// session, and is told apart by how it opens, as it was before the header
// was read.
const grokSessionHeader = "x-grok-session-id"

// sessionIn is the session header h names in in, "" for none: the
// header's value, and none for Grok's summary after a turn.
func sessionIn(in http.Header, h string) string {
	v := strings.TrimSpace(in.Get(h))
	if v != "" && h == grokSessionHeader {
		if c := strings.TrimSpace(in.Get("x-grok-conv-id")); c != "" && c != v {
			return ""
		}
	}
	return v
}

// dshCompactHeader is how DSH marks a request that compacts its context
// (#2505). Only the mark says so: a request without it is never taken for
// one by what its prompt says.
const dshCompactHeader = "x-deepseek-harness-compact"

// dshCompacts reports whether h carries DSH's compaction mark, set.
func dshCompacts(h http.Header) bool {
	switch strings.ToLower(strings.TrimSpace(h.Get(dshCompactHeader))) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// SessionHeader names the session a call is part of, for the usage log to
// tell several sessions on one model apart; without it, the session an
// agent names itself in sessionHeaders is taken.
const SessionHeader = "X-Magpie-Session"

// AccountHeader pins a request to one of a subscription's accounts or one
// of a provider's keys, by its user (an email, a login), a key's name, its
// id in the routing trace, or its stable id as AccountsPath lists it
// ("<provider>/<id>", pinTargets), percent-encoded
// when it isn't ASCII (pinnedName): only it is tried, and when it can't take the request the caller is told why rather
// than another account answering — a probe of one account needs that one.
// One the user turned off is reached too (pinOff), from this machine or
// by a gateway key held to nothing. It goes no further than magpie.
const AccountHeader = "X-Magpie-Account"

// sessionOf is the session a request names, "" when it names none.
func sessionOf(in http.Header) string {
	for _, h := range append([]string{SessionHeader}, sessionHeaders...) {
		if v := sessionIn(in, h); v != "" {
			if len(v) > 128 {
				v = v[:128]
			}
			return v
		}
	}
	return ""
}

// subagentOf is the subagent a request is of, and the subagent that
// spawned that one, as Claude Code names them to a gateway
// (x-claude-code-agent-id, x-claude-code-parent-agent-id; neither is sent
// for the conversation's own turns). Its session header stays the
// conversation's, so the call is told apart within it, not from it.
func subagentOf(in http.Header) (agent, parent string) {
	agent = strings.TrimSpace(in.Get("x-claude-code-agent-id"))
	if agent == "" {
		return "", ""
	}
	parent = strings.TrimSpace(in.Get("x-claude-code-parent-agent-id"))
	return agent[:min(len(agent), 128)], parent[:min(len(parent), 128)]
}

// subOf is the subagent a request is of, as subagentOf has it.
func subOf(in http.Header) string {
	sub, _ := subagentOf(in)
	return sub
}

// nativeSessionOf keeps the client session even when magpie's header overrides it.
func nativeSessionOf(in http.Header) string {
	for _, h := range sessionHeaders {
		if v := sessionIn(in, h); v != "" {
			return v[:min(len(v), 128)]
		}
	}
	return ""
}

// conversationID is a stable id for the conversation a request belongs to.
// It is the agent's own session id when it sends one; otherwise it is derived
// from how the conversation opens, which every later turn repeats: its first
// user message, or, when the agent wrote that one alone, the user messages
// from it through the first that holds anything of the user's own
// (conversationOpening). One message is hashed as the request has it, as
// it always was; several are hashed as writeOpening reads them, so the
// cache mark an agent moves on from turn to turn doesn't move the id.
// affinityID is the conversation a turn's account is kept for: an agent's
// own session (conversationID), else the caller's X-Magpie-Session, else
// the conversation's hash. Two callers that send the same opening with
// their own X-Magpie-Session are two conversations (#5242). It is magpie's
// own key and never goes upstream: conversationID, which a vendor or a
// plugin is sent (Kilo, ConversationHeader), doesn't read X-Magpie-Session.
func affinityID(in http.Header, body []byte) string {
	return affinityIDOf(in, func() string { return conversationID(in, body) })
}

func affinityIDOf(in http.Header, conv func() string) string {
	for _, h := range sessionHeaders {
		if v := sessionIn(in, h); v != "" {
			return v
		}
	}
	if v := strings.TrimSpace(in.Get(SessionHeader)); v != "" {
		return v
	}
	return conv()
}

func conversationID(in http.Header, body []byte) string {
	for _, h := range sessionHeaders {
		if v := sessionIn(in, h); v != "" {
			return v
		}
	}
	var m struct {
		Messages json.RawMessage `json:"messages"`
		Input    json.RawMessage `json:"input"`
		Contents json.RawMessage `json:"contents"`
	}
	// An undecodable body still gets an id: the hash of the whole body.
	_ = fastjson.DecodeView(body, &m)
	// The turns are the body's own bytes, not a copy of each: this runs on
	// every request, and a 1.5 MB conversation's copy was ~2.8 MB of each
	// request's allocations (yg6888 on X).
	list, geminiContents := json.RawMessage(nil), false
	switch {
	case fastjson.HasElements(m.Messages):
		list = m.Messages
	case fastjson.HasElements(m.Contents):
		// Gemini generateContent repeats the first user turn.
		list, geminiContents = m.Contents, true
	case fastjson.HasElements(m.Input):
		list = m.Input
	}
	opening, first := conversationOpening(list, geminiContents)
	if opening == nil {
		if first == nil {
			first = m.Input
		}
		if len(first) == 0 {
			first = body
		}
		opening = [][]byte{first}
	}
	h := sha256.New()
	if len(opening) == 1 {
		h.Write(opening[0])
	} else {
		w := bufio.NewWriterSize(h, 512)
		for i, msg := range opening {
			if i > 0 {
				w.WriteByte('\n') // two messages never hash as one message's bytes
			}
			writeOpening(w, msg)
		}
		w.Flush()
	}
	return "magpie-" + hex.EncodeToString(h.Sum(nil)[:12])
}

// dshLastConvs are the ids of the user messages a dsh request's turn
// carries, newest first: the run of user messages its newest one ends,
// at most four (sessions' dshTurnKept), each hashed as sessions' TurnConvs
// spell it (dshConvs' first, the message with its text alone). A fork
// copies its source's opening, so the opening names both; the turn's own
// messages, which the branch's file has before the request goes out, are
// what tell a request still answering which one it is of (Route.LastConvs,
// gui's ownerLast). The typed message is not always the newest: dsh sends
// its runtime context after it, the same in every session of a folder. nil
// for another agent, or a newest message that isn't text alone.
func dshLastConvs(agent string, body []byte) []string {
	if !isDshAgent(agent) {
		return nil
	}
	var m struct {
		Messages json.RawMessage `json:"messages"`
	}
	if fastjson.DecodeView(body, &m) != nil {
		return nil
	}
	items := fastjson.ElementsOf(m.Messages)
	var out []string
	for i := len(items) - 1; i >= 0 && len(out) < 4; i-- {
		// read by its members, not decoded: a long run of tool steps is
		// passed over on the way to the turn's messages
		user, content := false, []byte(nil)
		if it := items[i]; len(it) > 0 && it[0] == '{' {
			fastjson.EachMember(it, func(k, v []byte) bool {
				switch {
				case fastjson.KeyIs(k, "role"):
					user = string(v) == `"user"`
				case fastjson.KeyIs(k, "content"):
					content = v
				}
				return true
			})
		}
		if !user {
			if out != nil {
				break // the run of the turn's user messages ends here
			}
			continue
		}
		t, ok := oneTextPart(content)
		if !ok {
			c := fastjson.Trim(content)
			if out == nil && toolResultsOnly(c) {
				continue // Messages' answer to a tool call, the turn's step
			}
			if len(c) == 0 || c[0] != '"' {
				if out != nil {
					break
				}
				return nil
			}
			t = c
		}
		sum := sha256.Sum256(joinBytes(`{"role":"user","content":`, t, `}`))
		out = append(out, "magpie-"+hex.EncodeToString(sum[:12]))
	}
	return out
}

// toolResultsOnly says content, a user message's, is a list of
// tool_result parts and nothing else: the Messages API's answer to a tool
// call, which a turn's later steps end on.
func toolResultsOnly(content []byte) bool {
	if len(content) == 0 || content[0] != '[' {
		return false
	}
	n, ok := 0, true
	fastjson.EachElement(content, func(el []byte) bool {
		n++
		typed := false
		if len(el) > 0 && el[0] == '{' {
			fastjson.EachMember(el, func(k, v []byte) bool {
				if fastjson.KeyIs(k, "type") {
					typed = string(v) == `"tool_result"`
					return false
				}
				return true
			})
		}
		ok = typed
		return ok
	})
	return ok && n > 0
}

// joinBytes is a, b and c in one slice: the spelling above is written as
// it goes, the request's own text bytes between them.
func joinBytes(a string, b []byte, c string) []byte {
	out := make([]byte, 0, len(a)+len(b)+len(c))
	out = append(out, a...)
	out = append(out, b...)
	return append(out, c...)
}

// writeOpening writes msg, one message of an opening of several
// (conversationOpening), the way their hash reads it: every object's
// members in key order with no space between, without a cache mark at any
// depth, and a content of one text part as that part's text. An agent
// marks its newest user message for the cache and moves the mark on to the
// next turn's, some spelling the message as a list of one marked part
// while it is the newest and as a plain string after (dsh does). Strings,
// numbers and the rest go as the request spells them, read in place.
func writeOpening(w *bufio.Writer, msg []byte) {
	msg = fastjson.Trim(msg)
	switch {
	case len(msg) == 0:
	case msg[0] == '{':
		type member struct{ key, val []byte }
		var ms []member
		fastjson.EachMember(msg, func(k, v []byte) bool {
			if !fastjson.KeyIs(k, "cache_control") {
				ms = append(ms, member{k, v})
			}
			return true
		})
		slices.SortStableFunc(ms, func(a, b member) int { return bytes.Compare(a.key, b.key) })
		w.WriteByte('{')
		for i, m := range ms {
			if i > 0 {
				w.WriteByte(',')
			}
			w.Write(m.key)
			w.WriteByte(':')
			if fastjson.KeyIs(m.key, "content") {
				if text, ok := oneTextPart(m.val); ok {
					m.val = text
				}
			}
			writeOpening(w, m.val)
		}
		w.WriteByte('}')
	case msg[0] == '[':
		w.WriteByte('[')
		n := 0
		fastjson.EachElement(msg, func(el []byte) bool {
			if n > 0 {
				w.WriteByte(',')
			}
			n++
			writeOpening(w, el)
			return true
		})
		w.WriteByte(']')
	default:
		w.Write(msg)
	}
}

// oneTextPart is the text of content, a message's, when it is a list of
// one text part and nothing else beside a cache mark: the string literal
// as the request has it.
func oneTextPart(content []byte) ([]byte, bool) {
	content = fastjson.Trim(content)
	if len(content) == 0 || content[0] != '[' {
		return nil, false
	}
	var part []byte
	n := 0
	fastjson.EachElement(content, func(el []byte) bool {
		part, n = el, n+1
		return n < 2
	})
	if n != 1 || part[0] != '{' {
		return nil, false
	}
	var text []byte
	typed, ok := false, true
	fastjson.EachMember(part, func(k, v []byte) bool {
		switch {
		case fastjson.KeyIs(k, "cache_control"):
		case fastjson.KeyIs(k, "type"):
			typed = string(v) == `"text"` || string(v) == `"input_text"`
			ok = typed
		case fastjson.KeyIs(k, "text") && v[0] == '"':
			text = v
		default:
			ok = false
		}
		return ok
	})
	return text, ok && typed && text != nil
}

// conversationOpening is how a conversation opens, from its first user
// message on (gemini: Gemini's contents, where an omitted role is the
// user's). A first message that holds anything of the user's
// own (userOpens) opens it alone, and the id is what it always was. One the
// agent wrote alone opens it with the user messages after it, through the
// first that holds the user's own: some agents open every conversation on
// such a message, the same in every conversation started in one folder (an
// <environment_context> block, an instruction file), and send what the
// user typed after it. Hashed alone, every such conversation was one, kept
// on the account that answered the first and never moved on by rotate
// (keeyangyy, #3938). A system or developer message between them is the
// agent's instructions, passed over. A reply, a call, its output or a
// tool's result ends the opening; with nothing of the user's before it,
// the first message alone is the opening, as before. A history that starts
// with a tool's result was cut by its client: its opening is gone, and
// what follows the cut moves with it.
//
// list is the conversation's turns, an array with an element or nil, and
// first is its first turn (nil without one). opening is nil when no turn
// is the user's. The turns are walked only as far as the opening goes,
// never listed: a list of every turn was some 10 KB a 300-turn request.
func conversationOpening(list []byte, gemini bool) (opening [][]byte, first []byte) {
	if list == nil {
		return nil, nil
	}
	whole, i := false, 0
	fastjson.EachElement(list, func(it []byte) bool {
		if i == 0 {
			first = it
		}
		i++
		var r struct {
			Role string `json:"role"`
		}
		if opening == nil {
			// its first user message; Gemini treats an omitted role as
			// user, Chat and Responses do not
			if fastjson.DecodeView(it, &r) == nil && (r.Role == "user" || (gemini && r.Role == "")) {
				opening = [][]byte{it}
			}
			return true
		}
		if fastjson.DecodeView(it, &r) != nil {
			return false
		}
		if r.Role == "system" || r.Role == "developer" {
			return true
		}
		if r.Role != "user" && !(gemini && r.Role == "") {
			return false
		}
		if len(opening) == 1 {
			// read only once another user message follows: most
			// conversations open on one, which goes alone either way
			if theirs, result := userOpens(opening[0]); theirs || result {
				return false
			}
		}
		theirs, result := userOpens(it)
		if result {
			return false
		}
		opening = append(opening, it)
		whole = theirs
		return !theirs
	})
	if !whole && opening != nil {
		opening = opening[:1]
	}
	return opening, first
}

// userMedia are the content types of an image, a file or a recording a
// user sends in a message of theirs: Chat's, Messages' and Responses'.
var userMedia = []string{"image", "image_url", "input_image", "document", "file", "input_file", "input_audio"}

// userOpens is whether a user message, raw as its request has it, holds
// anything of the user's own: their words (userWords, which tells them
// from what the agent put in) or an image, a file or a recording. result
// is whether it holds a tool's result. One that can't be read is taken as
// the user's.
func userOpens(msg []byte) (theirs, result bool) {
	var m struct {
		Content json.RawMessage `json:"content"`
		Parts   json.RawMessage `json:"parts"` // Gemini's
	}
	if fastjson.DecodeView(msg, &m) != nil {
		return true, false
	}
	var s string
	if fastjson.DecodeView(m.Content, &s) == nil {
		return userWords(s) != "", false
	}
	for _, parts := range [][]json.RawMessage{fastjson.ElementsOf(m.Content), fastjson.ElementsOf(m.Parts)} {
		for _, p := range parts {
			var b struct {
				Type             string          `json:"type"`
				Text             string          `json:"text"`
				Thought          bool            `json:"thought"`
				InlineData       json.RawMessage `json:"inlineData"`
				FileData         json.RawMessage `json:"fileData"`
				FunctionResponse json.RawMessage `json:"functionResponse"`
			}
			if fastjson.DecodeView(p, &b) != nil {
				continue
			}
			switch {
			case b.Type == "tool_result" || b.FunctionResponse != nil:
				result = true
			case b.InlineData != nil || b.FileData != nil || slices.Contains(userMedia, b.Type):
				theirs = true
			case b.Type == "text" || b.Type == "input_text" || b.Type == "" && !b.Thought:
				theirs = theirs || userWords(b.Text) != ""
			}
		}
	}
	return theirs, result
}

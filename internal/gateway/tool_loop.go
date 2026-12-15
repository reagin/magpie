package gateway

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/maphash"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// A model can also loop across turns: it asks for the same tool call, the
// agent runs it and sends back the same result, and the model asks for it
// again. Codex Desktop on WorkBuddy's deepseek-v4-pro read the same code
// 308 times in half an hour, and 340 times that evening, 537 credits for
// nothing (audie on Discord). Every turn of such a loop carries the whole
// conversation, so the loop is in the request itself: its newest turns are
// the same calls with the same arguments answered with the same results.
//
// toolLoopGuard first tells the model: a request whose last
// toolLoopRepeats turns are all that one exchange goes on to the model
// with a short line added to its newest tool result, saying the call has
// come back the same that many times and to change course (yummypyrus on
// X: a pause ended a task the model could have turned around itself).
// The agent keeps the result as it ran it, so its next request carries
// the same turns without the line: if the model asks for the same call
// again and gets the same result, that request (toolLoopStops turns) is
// answered here, in the agent's own API, with a notice that ends the
// agent's turn, and sent nowhere. A turn that got a different result (a
// poll whose answer moved, a file that changed) is progress and starts
// the count again, as does anything the user says: the notice itself is
// a turn without calls, so the user's next word goes on with the
// conversation. Both are on with Settings' Stop looping replies
// (settings.NoLoopGuard off), as loopGuard is.

// toolLoopRepeats is how many turns in a row of the same calls answered
// with the same results have the model told so, on the next request.
const toolLoopRepeats = 8

// toolLoopStops is how many such turns stop the next request: the one
// after the model was told, which it asked the same call again.
const toolLoopStops = toolLoopRepeats + 1

// toolLoopWho is who answered such a turn, as the Routing view names it.
const toolLoopWho = "Tool loop stopped"

// toolResultMarks are what each API's tool result is written with, for a
// body with fewer than toolLoopRepeats of them to be let by unparsed.
var toolResultMarks = map[provider.Protocol][][]byte{
	provider.Responses: {[]byte(`_output"`)}, // function_call_output, custom_tool_call_output, …
	provider.Chat:      {[]byte(`"tool_call_id"`)},
	provider.Anthropic: {[]byte(`"tool_result"`)},
	provider.Gemini:    {[]byte(`"functionResponse"`), []byte(`"function_response"`)},
}

// toolLoopGuard is body as r goes on, with the model told of the tool
// loop its conversation is in, or stopped true when r was answered here,
// its loop having gone on after the model was told.
func (s *Server) toolLoopGuard(w http.ResponseWriter, r *http.Request, from provider.Protocol, body []byte) (_ []byte, stopped bool) {
	if settings.Shared().NoLoopGuard || !mayLoop(from, body) {
		return body, false
	}
	req, loop, ok := loopIn(from, body)
	if !ok {
		return body, false
	}
	if loop.turns < toolLoopStops {
		if told, ok := nudged(from, body, fmt.Sprintf(toolLoopNudge, loop.turns)); ok {
			log.Printf("gateway: tool loop: the same tool call got the same result %d turns in a row (%s); the model is told so on its newest result", loop.turns, loop.called())
			return told, false
		}
		// a result nothing can be added to: stopped, as before the
		// model was told first
	}
	why := loop.why()
	s.answeredHere(r, from, body, toolLoopWho, why, func() {
		writeLocalText(w, from, req, loop.notice(conversationLang(from, body)))
	})
	return body, true
}

func loopIn(from provider.Protocol, body []byte) (*Request, toolLoop, bool) {
	tail := readToolTail(from, body)
	if peek, ok := tail.peek(conversationKey[from]); ok {
		if req, err := parse(from, peek); err == nil && !mayRepeat(req.Messages) && tail.canSkipFullParse(from, req.Messages) {
			return nil, toolLoop{}, false
		}
	}
	full := tail.full()
	if (from == provider.Anthropic || from == provider.Chat) && !textToolNotes(full) {
		return nil, toolLoop{}, false
	}
	req, err := parse(from, full)
	if err != nil {
		return nil, toolLoop{}, false // serve says what is wrong with it
	}
	loop, ok := toolLoopOf(req.Messages)
	if !ok {
		return nil, toolLoop{}, false
	}
	return req, loop, true
}

// mayLoop: body has results enough to hold a loop.
func mayLoop(from provider.Protocol, body []byte) bool {
	n := 0
	for _, m := range toolResultMarks[from] {
		n += bytes.Count(body, m)
	}
	return n >= toolLoopRepeats
}

// textToolNotes checks the raw notes before the parser can leave an
// unfamiliar block out. Only text or a genuinely empty marker can be
// compared safely; an instruction in any other shape lets this turn by.
func textToolNotes(body []byte) bool {
	known := true
	fastjson.GetIn(body, "messages").ForEach(func(_, m gjson.Result) bool {
		if role := m.Get("role").String(); role != "system" && role != "developer" {
			return true
		}
		content := m.Get("content")
		if content.Type == gjson.String {
			return true
		}
		if !content.IsArray() {
			known = false
			return false
		}
		content.ForEach(func(_, p gjson.Result) bool {
			known = p.Get("type").String() == "text" && p.Get("text").Type == gjson.String
			return known
		})
		return known
	})
	return known
}

// conversationKey is where each API keeps a request's conversation.
var conversationKey = map[provider.Protocol]string{
	provider.Responses: "input",
	provider.Chat:      "messages",
	provider.Anthropic: "messages",
	provider.Gemini:    "contents",
}

// tailItems is how many of a conversation's newest messages (a Responses
// input's items) are read for a loop: toolLoopStops turns are 18
// messages, or 63 Responses items with reasoning and three calls a turn.
// A loop of more calls a turn than fit isn't seen.
const tailItems = 8 * toolLoopStops

const peekItems = 16

type toolTailItem struct {
	raw   string
	index int
}

type toolTail struct {
	body []byte
	list gjson.Result
	ring [tailItems]toolTailItem
	n    int
}

// tailOf is body with only the newest tailItems of its conversation, for
// the guard to parse a turn's end and not the whole of a long one, which
// took ~30ms and 20MB a turn of 1.5MB; gjson finds the items without
// decoding them. A body whose conversation isn't such a list is as it came.
func tailOf(from provider.Protocol, body []byte) []byte {
	tail := readToolTail(from, body)
	return tail.full()
}

func readToolTail(from provider.Protocol, body []byte) toolTail {
	list := fastjson.GetIn(body, conversationKey[from])
	t := toolTail{body: body, list: list}
	if list.IsArray() && list.Index > 0 {
		list.ForEach(func(_, v gjson.Result) bool {
			t.ring[t.n%tailItems] = toolTailItem{v.Raw, v.Index}
			t.n++
			return true
		})
	}
	return t
}

func (t *toolTail) full() []byte {
	if t.n <= tailItems {
		return t.body
	}
	head, rest := t.body[:t.list.Index], t.body[t.list.Index+len(t.list.Raw):]
	out := make([]byte, 0, len(head)+t.listSize(tailItems)+len(rest))
	out = append(out, head...)
	out = t.appendList(out, tailItems)
	return append(out, rest...)
}

// peek builds a request containing only the newest conversation items.
// A short conversation can go straight to the full read.
func (t *toolTail) peek(key string) ([]byte, bool) {
	if t.n <= peekItems {
		return nil, false
	}
	out := make([]byte, 0, len(key)+5+t.listSize(peekItems))
	out = append(out, `{"`...)
	out = append(out, key...)
	out = append(out, `":`...)
	out = t.appendList(out, peekItems)
	return append(out, '}'), true
}

func (t *toolTail) listSize(keep int) int {
	first, last := t.ring[(t.n-keep)%tailItems], t.ring[(t.n-1)%tailItems]
	return last.index + len(last.raw) - first.index + 2
}

func (t *toolTail) appendList(out []byte, keep int) []byte {
	out = append(out, '[')
	for i := t.n - keep; i < t.n; i++ {
		if i > t.n-keep {
			out = append(out, ',')
		}
		out = append(out, t.ring[i%tailItems].raw...)
	}
	return append(out, ']')
}

// canSkipFullParse checks the context a conversation-only parse omits.
// Only inspect headers here. The larger tool results and request metadata
// are decoded only when the peek cannot settle the decision.
func (t *toolTail) canSkipFullParse(from provider.Protocol, msgs []ir.Message) bool {
	if !singleToolConversation(from, t.body) {
		return false
	}
	first := max(0, t.n-tailItems)
	end := t.n - peekItems
	switch from {
	case provider.Anthropic:
		// An advisor declaration can rewrite text anywhere in the history.
		for _, m := range msgs {
			for _, p := range m.Parts {
				if p.Kind == ir.Text && strings.Contains(p.Text, advisorNote) {
					return false
				}
			}
		}
	case provider.Chat:
		// liftMessageTools can rewrite messages together with the tools.
		if strings.Contains(t.list.Raw, `"tools"`) {
			return false
		}
	case provider.Responses:
		// Lifting tools can flatten call namespaces. Restoring search
		// rounds can depend on the tools and on preceding reasoning.
		if bytes.Contains(t.body, []byte(`"additional_tools"`)) {
			return false
		}
		end = t.n
	case provider.Gemini:
		return t.completeGeminiPairs(first)
	}
	for i := first; i < end; i++ {
		item := t.ring[i%tailItems]
		raw := t.body[item.index : item.index+len(item.raw)]
		if unsafeToolHistoryItem(from, raw) {
			return false
		}
	}
	return true
}

// Different spellings of the conversation key can address the same field
// during decoding. A peek needs to read the only occurrence of that field.
func singleToolConversation(from provider.Protocol, body []byte) bool {
	valid, members := fastjson.LongBody(body)
	if !valid {
		return false
	}
	body = fastjson.Trim(body)
	key := conversationKey[from]
	n := 0
	for _, m := range members {
		k := body[m.K0:m.K1]
		name, ok := fastjson.FactStringView(k)
		if !ok && json.Unmarshal(k, &name) != nil {
			return false
		}
		if from == provider.Gemini {
			name = strings.ReplaceAll(name, "_", "")
		}
		if strings.EqualFold(name, key) {
			n++
		}
	}
	return n == 1
}

// A nameless call in the skipped prefix can remove a result in the peek.
// Messages also removes the results of magpie's own search and fetch cards.
func unsafeToolHistoryItem(from provider.Protocol, raw []byte) bool {
	switch from {
	case provider.Anthropic:
		var m struct{ Content json.RawMessage }
		if fastjson.DecodeFacts(raw, &m) != nil {
			return true
		}
		content := fastjson.Trim(m.Content)
		if len(content) == 0 || content[0] != '[' {
			return false
		}
		var blocks []struct{ Type, Name, ID string }
		if fastjson.DecodeFacts(content, &blocks) != nil {
			return true
		}
		for _, b := range blocks {
			if b.Type == "tool_use" && (b.Name == "" || ownCardCall(b.Name, b.ID)) {
				return true
			}
		}
	case provider.Chat:
		var m struct {
			Role      string
			ToolCalls []struct{ Function struct{ Name string } } `json:"tool_calls"`
		}
		if fastjson.DecodeFacts(raw, &m) != nil {
			return true
		}
		if m.Role == "assistant" {
			for _, call := range m.ToolCalls {
				if call.Function.Name == "" {
					return true
				}
			}
		}
	case provider.Responses:
		var item struct{ Type, Name string }
		if fastjson.DecodeFacts(raw, &item) != nil {
			return true
		}
		return item.Type == "web_search_call" || ((item.Type == "function_call" || item.Type == "custom_tool_call") && item.Name == "")
	}
	return false
}

// Gemini can pair a result without an ID to a call before the peek. A
// sequence of single, completed pairs has no such dependence. Whole-body
// casing normalization can also reserialize a structured response, so
// only text responses are safe to compare in the peek.
func (t *toolTail) completeGeminiPairs(first int) bool {
	var name, id string
	for i := first; i < t.n; i++ {
		if i == t.n-peekItems && name != "" {
			return false
		}
		parts, ok := geminiPeekField(gjson.Parse(t.ring[i%tailItems].raw), "parts")
		if !ok || parts.Exists() && !parts.IsArray() {
			return false
		}
		parts.ForEach(func(_, part gjson.Result) bool {
			call, callOK := geminiPeekField(part, "functionCall")
			result, resultOK := geminiPeekField(part, "functionResponse")
			if !callOK || !resultOK || call.Exists() && result.Exists() {
				ok = false
				return false
			}
			if !call.Exists() && !result.Exists() {
				return true
			}
			fn := call
			if result.Exists() {
				fn = result
			}
			n, nameOK := geminiPeekField(fn, "name")
			c, idOK := geminiPeekField(fn, "id")
			if !nameOK || !idOK || n.Type != gjson.String || n.String() == "" || c.Exists() && c.Type != gjson.String {
				ok = false
				return false
			}
			if call.Exists() && name == "" {
				args, argsOK := geminiPeekField(fn, "args")
				if !argsOK || args.Exists() && !args.IsObject() {
					ok = false
					return false
				}
				name, id = n.String(), c.String()
				return true
			}
			if result.Exists() && n.String() == name && (c.String() == "" || c.String() == id) {
				if i >= t.n-peekItems && !geminiPeekTextResponse(fn) {
					ok = false
					return false
				}
				name, id = "", ""
				return true
			}
			ok = false
			return false
		})
		if !ok {
			return false
		}
	}
	return name == ""
}

func geminiPeekTextResponse(fn gjson.Result) bool {
	parts, partsOK := geminiPeekField(fn, "parts")
	response, responseOK := geminiPeekField(fn, "response")
	if !partsOK || parts.Exists() || !responseOK {
		return false
	}
	if !response.Exists() || response.Type == gjson.String {
		return true
	}
	count := 0
	response.ForEach(func(k, v gjson.Result) bool {
		if v.Type != gjson.String || k.String() != "output" && k.String() != "error" {
			count = 2
			return false
		}
		count++
		return count < 2
	})
	return count == 1
}

func geminiPeekField(obj gjson.Result, key string) (value gjson.Result, ok bool) {
	ok = true
	obj.ForEach(func(k, v gjson.Result) bool {
		name := k.String()
		if strings.EqualFold(strings.ReplaceAll(name, "_", ""), key) {
			if name != key || value.Exists() {
				ok = false
				return false
			}
			value = v
		}
		return true
	})
	return value, ok
}

// toolLoop is a conversation's newest exchange and how many turns in a row
// it was made.
type toolLoop struct {
	calls []ir.Part // the turn's calls, for the notice to name
	turns int
}

// toolLoopOf is the loop msgs end in, when their last toolLoopRepeats
// turns are one exchange: the same calls answered with the same results.
func toolLoopOf(msgs []ir.Message) (toolLoop, bool) {
	runs := turnRuns(msgs)
	if len(runs) < 2*toolLoopRepeats {
		return toolLoop{}, false
	}
	last, n := repeatedExchanges(runs, len(runs))
	if n < toolLoopRepeats {
		return toolLoop{}, false
	}
	return toolLoop{calls: last.calls, turns: n}, true
}

// The first run may be cut short. Only compare the newest two exchanges
// once there is a whole run between them and the start of the peek.
func mayRepeat(msgs []ir.Message) bool {
	runs := turnRuns(msgs)
	if len(runs) < 5 {
		return true
	}
	_, n := repeatedExchanges(runs, 2)
	return n >= 2
}

// repeatedExchanges sums turns newest first until an exchange differs.
func repeatedExchanges(runs []turnRun, limit int) (last exchange, n int) {
	for i := len(runs) - 1; i >= 1 && n < limit; i -= 2 {
		said, asked := runs[i], runs[i-1]
		if said.role != "user" || asked.role != "assistant" {
			break
		}
		e, ok := exchangeOf(asked.parts, said.parts)
		if !ok {
			break
		}
		if n == 0 {
			if allWaits(e.calls) {
				return exchange{}, 0
			}
			last = e
		} else if e.sum != last.sum {
			break
		}
		n++
	}
	return last, n
}

// A call made to wait (clock__sleep {"duration_ms":60000} while CI runs)
// is asked again with the same arguments and answered the same by design;
// the time it takes is the progress, which a request doesn't carry. A turn
// whose calls are all waits is never a loop. A turn that waits and also
// runs another call is judged as before.

// waitWords are the words in a tool's name that make it a wait.
var waitWords = map[string]bool{"sleep": true, "wait": true, "delay": true, "pause": true, "poll": true}

// durationKeys are the argument names of a bare wait.
var durationKeys = map[string]bool{"duration": true, "duration_ms": true, "duration_s": true, "duration_seconds": true, "ms": true, "milliseconds": true, "seconds": true, "secs": true, "sec": true, "timeout": true, "timeout_ms": true, "delay": true, "delay_ms": true, "minutes": true}

func allWaits(calls []ir.Part) bool {
	for _, c := range calls {
		if !isWait(c) {
			return false
		}
	}
	return len(calls) > 0
}

// isWait: the tool's own name (after any server__ or namespace prefix, so
// a server called "wait" doesn't make its tools waits) has a wait word, or
// its arguments are only a duration.
func isWait(c ir.Part) bool {
	name := c.Name
	for _, sep := range []string{"__", ".", "/", ":"} {
		if i := strings.LastIndex(name, sep); i >= 0 {
			name = name[i+len(sep):]
		}
	}
	// split on anything but a letter, and before a capital (waitForCi)
	var words []string
	cur := []rune{}
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for _, r := range name {
		switch {
		case r >= 'A' && r <= 'Z':
			flush()
			cur = append(cur, r)
		case r >= 'a' && r <= 'z':
			cur = append(cur, r)
		default:
			flush()
		}
	}
	flush()
	for _, w := range words {
		if waitWords[w] {
			return true
		}
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(c.Args, &args) != nil || len(args) == 0 {
		return false
	}
	for k, v := range args {
		var n float64
		if !durationKeys[strings.ToLower(k)] || json.Unmarshal(v, &n) != nil {
			return false
		}
	}
	return true
}

// exchange is one turn of tool use: the assistant's calls and the results
// the agent sent back, summed without their ids, which differ every turn.
type exchange struct {
	sum   uint64
	calls []ir.Part
}

type turnRun struct {
	role  string
	parts []ir.Part
}

// turnRuns groups consecutive messages of one role. Text-only system and
// developer notes after results belong to the preceding user run. Clip
// borrowed parts so appending to a run leaves the parsed request intact.
func turnRuns(msgs []ir.Message) []turnRun {
	runs := make([]turnRun, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			if len(m.Parts) == 0 {
				continue // a Claude effort marker, with no message content
			}
			if n := len(runs); n > 0 && runs[n-1].role == "user" && !slices.ContainsFunc(m.Parts, func(p ir.Part) bool { return p.Kind != ir.Text }) {
				for _, p := range m.Parts {
					p.Kind = ir.Kind(m.Role) // a side note, not user text or a result
					runs[n-1].parts = append(runs[n-1].parts, p)
				}
				continue
			}
		}
		if n := len(runs); n > 0 && runs[n-1].role == m.Role {
			runs[n-1].parts = append(runs[n-1].parts, m.Parts...)
			continue
		}
		runs = append(runs, turnRun{m.Role, slices.Clip(m.Parts)})
	}
	return runs
}

var loopSeed = maphash.MakeSeed()

// exchangeOf sums one turn: each call by its name and arguments, with the
// result the agent gave it, and anything else the user's side said beside
// the results (a reminder an agent adds to each, a word of the user's).
// Sort the call hashes so call order does not matter. Write results and
// attachments to the hash in place, keeping each call's result order.
func exchangeOf(asked, said []ir.Part) (exchange, bool) {
	var calls []ir.Part
	for _, p := range asked {
		if p.Kind == ir.ToolCall {
			calls = append(calls, p)
		}
	}
	if len(calls) == 0 {
		return exchange{}, false
	}
	results := map[string][]int{}
	for i, p := range said {
		if p.Kind == ir.ToolResult {
			results[p.CallID] = append(results[p.CallID], i)
		}
	}
	if len(results) == 0 {
		return exchange{}, false
	}
	var h maphash.Hash
	h.SetSeed(loopSeed)
	keys := make([]uint64, 0, len(calls)+len(results))
	writeResults := func(indices []int) {
		for i, at := range indices {
			if i > 0 {
				h.WriteByte(1)
			}
			writeResultSum(&h, said[at])
		}
	}
	for _, c := range calls {
		h.Reset()
		h.WriteString(c.Name)
		h.WriteByte(0)
		h.WriteString(steadyArgs(c.Args))
		h.WriteByte(0)
		writeResults(results[c.ID])
		keys = append(keys, h.Sum64())
		delete(results, c.ID)
	}
	for _, got := range results { // results of no call here
		h.Reset()
		h.WriteString("\x00\x00")
		writeResults(got)
		keys = append(keys, h.Sum64())
	}
	slices.Sort(keys)
	h.Reset()
	var key [8]byte
	for _, k := range keys {
		binary.LittleEndian.PutUint64(key[:], k)
		h.Write(key[:])
		h.WriteByte(0xff)
	}
	for _, p := range said {
		switch p.Kind {
		case ir.ToolResult:
			continue
		case ir.Text:
			h.WriteString("text\x00")
			h.WriteString(p.Text)
		default:
			h.WriteString(string(p.Kind))
			h.WriteByte(0)
			h.WriteString(p.Text)
			h.WriteString(p.Data)
			h.WriteString(p.URL)
		}
		h.WriteByte(0xfe)
	}
	return exchange{sum: h.Sum64(), calls: calls}, true
}

// steadyArgs is a call's arguments with their keys in one order, as two
// turns asking the same may write them differently.
func steadyArgs(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// writeResultSum hashes the result's text without run metadata, followed
// by its images and audio.
func writeResultSum(h *maphash.Hash, p ir.Part) {
	if p.IsError {
		h.WriteString("error\x00")
	}
	h.WriteString(steadyResult(p.Text))
	for _, media := range [2][]ir.Part{p.Images, p.Audio} {
		for _, p := range media {
			h.WriteByte(0)
			h.WriteString(p.MediaType)
			h.WriteString(p.Data)
			h.WriteString(p.URL)
		}
	}
}

// runNoise is what an agent's result says of the run, which differs every
// time the same command is run: Codex's wall time ("Wall time: 0.0246
// seconds", its exec's "Wall time 0.1 seconds"), its unified exec's chunk
// id, and its shell's duration_seconds.
var runNoise = []struct {
	mark string // in a result the expression may change
	re   *lazyre.RE
	with string
}{
	{"Wall time", lazyre.New(`(?m)^(Wall time:? )[0-9.]+( seconds?)`), "${1}#${2}"},
	{"Chunk ID: ", lazyre.New(`(?m)^(Chunk ID: )\S+`), "${1}#"},
	{`"duration_seconds"`, lazyre.New(`("duration_seconds"\s*:\s*)[0-9.eE+-]+`), "${1}#"},
}

func steadyResult(s string) string {
	for _, n := range runNoise {
		if strings.Contains(s, n.mark) {
			s = n.re.ReplaceAllString(s, n.with)
		}
	}
	return s
}

// called is a turn's calls as the notice names them, each cut short.
func (l toolLoop) called() string {
	names := make([]string, 0, len(l.calls))
	for _, c := range l.calls {
		args := steadyArgs(c.Args)
		if r := []rune(args); len(r) > 120 {
			args = string(r[:120]) + "…"
		}
		names = append(names, c.Name+" "+args)
	}
	return strings.Join(names, "; ")
}

// why is what the Routing, Usage and Sessions views say of the turn.
func (l toolLoop) why() string {
	return fmt.Sprintf("tool loop: the same tool call got the same result %d turns in a row (%s); answered by magpie, sent nowhere", l.turns, l.called())
}

// notice is what the agent shows the user, as the turn's answer, in lang
// (conversationLang). It goes to the vendor with the conversation's next
// turn, so it names neither magpie nor a vendor's limits; the setting is
// named as the GUI in that language names it (Korean, which the GUI
// hasn't, as English does).
func (l toolLoop) notice(lang string) string {
	f, ok := toolLoopNotices[lang]
	if !ok {
		f = toolLoopNotices[langEN]
	}
	return fmt.Sprintf(f, l.turns, l.called())
}

// toolLoopNotices are the notice in each language, given the turns and
// the calls.
var toolLoopNotices = map[string]string{
	langEN:   "This turn was stopped before it reached the model: the agent ran the same tool call %d times in a row and got the same result every time (%s). The model is stuck repeating it, and each further turn would be one more request with no progress, so this turn was sent nowhere. Tell the agent how to go on and the conversation continues; Settings › Models › Replies › Stop looping replies turns this check off.",
	langZH:   "这一轮在发给模型之前已被停止：Agent 连续 %d 次调用了同一个工具，每次得到的结果都一样（%s）。模型陷入了重复，再继续每一轮都只是多一次请求而没有进展，所以这一轮没有发出。告诉 Agent 接下来怎么做，对话就会继续；在 设置 › 模型 › 回复 › 停止循环的回复 中可以关闭这项检查。",
	langZHTW: "這一輪在送給模型之前已被停止：Agent 連續 %d 次呼叫了同一個工具，每次得到的結果都一樣（%s）。模型陷入了重複，再繼續每一輪都只是多一次請求而沒有進展，所以這一輪沒有送出。告訴 Agent 接下來怎麼做，對話就會繼續；在 設定 › 模型 › 回覆 › 停止循環的回覆 中可以關閉這項檢查。",
	langJA:   "このターンはモデルに送る前に止めました：エージェントが同じツール呼び出しを %d 回続けて実行し、毎回同じ結果を受け取りました（%s）。モデルが同じことを繰り返しており、続けても進展のないリクエストが増えるだけなので、このターンはどこにも送っていません。次にどうするかをエージェントに伝えれば会話は続きます。設定 › モデル › 応答 › ループする応答を止める でこのチェックをオフにできます。",
	langKO:   "이 턴은 모델에 보내기 전에 중단되었습니다: 에이전트가 같은 도구 호출을 %d번 연속으로 실행했고 매번 같은 결과를 받았습니다(%s). 모델이 같은 일을 반복하고 있어 계속해도 진전 없이 요청만 늘어나므로, 이 턴은 어디에도 보내지 않았습니다. 에이전트에게 어떻게 진행할지 알려 주면 대화가 이어집니다. Settings › Models › Replies › Stop looping replies 에서 이 검사를 끌 수 있습니다.",
	langDE:   "Dieser Zug wurde angehalten, bevor er das Modell erreichte: Der Agent hat denselben Tool-Aufruf %d-mal hintereinander ausgeführt und jedes Mal dasselbe Ergebnis erhalten (%s). Das Modell wiederholt sich, und jeder weitere Zug wäre eine weitere Anfrage ohne Fortschritt, daher wurde dieser Zug nirgendwohin gesendet. Sag dem Agenten, wie es weitergeht, und das Gespräch läuft weiter; Einstellungen › Modelle › Antworten › Schleifende Antworten beenden schaltet diese Prüfung aus.",
}

// toolLoopNudge is the line the model is told on its newest tool result,
// given the turns. It goes to the vendor as part of the result, so it
// names neither magpie nor a vendor's limits, and says only what the
// conversation itself shows; English, as a tool's own words often are.
const toolLoopNudge = "[This tool call has now been made %d times in a row with the same arguments and returned the same result each time. Making it again will not change the result: take a different approach, or stop and tell the user what is in the way.]"

// nudged is body with note added to the newest tool result of its
// conversation, where from's API keeps a result's text: after a string's
// text, as a text part at the end of a list of parts, or as the whole of
// a result with none. Only that result is written again; the rest of
// body is as it came. False when no result there takes text (a computer
// call's screenshot, a body not as parse read it).
func nudged(from provider.Protocol, body []byte, note string) ([]byte, bool) {
	list := fastjson.GetIn(body, conversationKey[from])
	if !list.IsArray() {
		return body, false
	}
	var items []gjson.Result
	list.ForEach(func(_, v gjson.Result) bool {
		items = append(items, v)
		return true
	})
	// at, the object the result's text is in, and edit, which adds the
	// note to it
	var at gjson.Result
	var edit func(map[string]json.RawMessage) bool
	textPart := map[provider.Protocol]string{provider.Responses: "input_text", provider.Chat: "text", provider.Anthropic: "text"}[from]
	addTo := func(key string) func(map[string]json.RawMessage) bool {
		return func(o map[string]json.RawMessage) bool {
			v, ok := withNote(o[key], note, textPart)
			if ok {
				o[key] = v
			}
			return ok
		}
	}
	switch from {
	case provider.Responses:
		for i := len(items) - 1; i >= 0 && !at.Exists(); i-- {
			switch items[i].Get("type").String() {
			case "function_call_output", "custom_tool_call_output":
				at, edit = items[i], addTo("output")
			}
		}
	case provider.Chat:
		for i := len(items) - 1; i >= 0 && !at.Exists(); i-- {
			if items[i].Get("role").String() == "tool" {
				at, edit = items[i], addTo("content")
			}
		}
	case provider.Anthropic:
		for i := len(items) - 1; i >= 0; i-- {
			if role := items[i].Get("role").String(); role == "system" || role == "developer" {
				continue // the scan already counted these notes with the result
			}
			items[i].Get("content").ForEach(func(_, b gjson.Result) bool {
				if b.Get("type").String() == "tool_result" {
					at, edit = b, addTo("content")
				}
				return true
			})
			break
		}
	case provider.Gemini:
		if len(items) > 0 {
			items[len(items)-1].Get("parts").ForEach(func(_, p gjson.Result) bool {
				for _, k := range []string{"functionResponse", "function_response"} {
					if r := p.Get(k); r.IsObject() {
						at = r
						edit = func(o map[string]json.RawMessage) bool {
							var res map[string]json.RawMessage
							if json.Unmarshal(o["response"], &res) != nil || res == nil {
								return false
							}
							key := "output"
							if _, ok := res[key]; !ok {
								key = "note"
							}
							v, ok := withNote(res[key], note, "")
							if !ok {
								return false
							}
							res[key] = v
							o["response"] = fastjson.RawOf(res)
							return o["response"] != nil
						}
					}
				}
				return true
			})
		}
	}
	if !at.IsObject() || at.Index <= 0 || at.Index+len(at.Raw) > len(body) || string(body[at.Index:at.Index+len(at.Raw)]) != at.Raw {
		return body, false
	}
	var o map[string]json.RawMessage
	if json.Unmarshal([]byte(at.Raw), &o) != nil || !edit(o) {
		return body, false
	}
	raw := fastjson.RawOf(o)
	if raw == nil {
		return body, false
	}
	out := make([]byte, 0, len(body)+len(raw)-len(at.Raw))
	out = append(out, body[:at.Index]...)
	out = append(out, raw...)
	return append(out, body[at.Index+len(at.Raw):]...), true
}

// withNote is a result's text v with note after it: a string's two lines
// on, a list's new part of type part (none: no list is taken), or the
// note alone for no text.
func withNote(v json.RawMessage, note, part string) (json.RawMessage, bool) {
	t := bytes.TrimSpace(v)
	switch {
	case len(t) == 0 || string(t) == "null":
		return fastjson.RawOf(note), true
	case t[0] == '"':
		var s string
		if json.Unmarshal(t, &s) != nil {
			return nil, false
		}
		if s != "" {
			s += "\n\n"
		}
		return fastjson.RawOf(s + note), true
	case t[0] == '[' && part != "":
		var parts []json.RawMessage
		if json.Unmarshal(t, &parts) != nil {
			return nil, false
		}
		return fastjson.RawOf(append(parts, fastjson.RawOf(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{part, note}))), true
	}
	return nil, false
}

// writeLocalText answers req with text in from's API, as a whole reply or
// a stream as it asked: a finished assistant turn with no call in it.
func writeLocalText(w http.ResponseWriter, from provider.Protocol, req *Request, text string) {
	events := make(chan ir.Event, 4)
	events <- ir.Event{Kind: ir.KStart, MsgID: fmt.Sprintf("msg_magpie_%d", time.Now().UnixNano()), Model: req.Model}
	events <- ir.Event{Kind: ir.KText, Text: text}
	events <- ir.Event{Kind: ir.KStop, Stop: "stop"}
	close(events)
	relayStatus(w, from, "magpie", req, events, &ir.Usage{}, func() {})
}

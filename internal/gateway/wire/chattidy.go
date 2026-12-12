package wire

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
)

var (
	emptyReasoning    = []byte(`"reasoning_content":""`)
	emptyFinishReason = []byte(`"finish_reason":""`)
	emptyToolName     = []byte(`"name":""`)
	emptyToolCalls    = []byte(`"tool_calls":[]`)
	ContentParts      = []byte(`"content":[`)
	ContentPartsSpace = []byte(`"content": [`)
	ToolCallsField    = []byte(`"tool_calls"`)
	functionCallField = []byte(`"function_call":{`)
)

// NeedsTidy reports whether a line carries any of the shapes chatTidy
// mends.
func NeedsTidy(line []byte) bool {
	return fastjson.BodyHasBytes(line, emptyReasoning) ||
		fastjson.BodyHasBytes(line, emptyFinishReason) ||
		fastjson.BodyHasBytes(line, emptyToolName) ||
		fastjson.BodyHasBytes(line, emptyToolCalls) ||
		fastjson.BodyHasBytes(line, ContentParts) ||
		fastjson.BodyHasBytes(line, ContentPartsSpace) ||
		fastjson.BodyHasBytes(line, ToolCallsField) ||
		fastjson.BodyHasBytes(line, functionCallField)
}

var choicesField = []byte(`"choices"`)

// MissingChatObject is whether any data line of b is a chunk with a
// choices array and no top-level object: each line is read, so one with
// its object in the same read doesn't hide a neighbour without (#8298).
func MissingChatObject(b []byte) bool {
	if !bytes.Contains(b, choicesField) {
		return false
	}
	for len(b) > 0 {
		line, rest, _ := bytes.Cut(b, []byte("\n"))
		b = rest
		data, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok || !bytes.Contains(data, choicesField) {
			continue
		}
		chunk := gjson.ParseBytes(data)
		if !chunk.Get("object").Exists() && chunk.Get("choices").IsArray() {
			return true
		}
	}
	return false
}

var (
	usageField          = []byte(`"usage"`)
	magpieSearchesField = []byte(`"magpie_searches"`)
	cachedTokensField   = []byte(`"cached_tokens"`)
	// the names other than OpenAI's that cUsage reads a cache in
	otherCacheFields = [][]byte{[]byte(`"prompt_cache_hit_tokens"`), []byte(`"num_cached_tokens"`),
		[]byte(`"cache_read_input_tokens"`), []byte(`"cache_creation_input_tokens"`)}
)

// MayMendUsage reports whether b has a usage that may tell its cache in
// names other than OpenAI's, which openAIUsage may have to tell again:
// DeepSeek's, Mistral's or Anthropic's, or Moonshot's top-level cached_tokens beside
// prompt_tokens_details' own; or a magpie_searches ToldSearches may tell
// again. A usage in OpenAI's names alone, every OpenAI reply, is left
// unread.
func MayMendUsage(b []byte) bool {
	if !fastjson.BodyHasBytes(b, usageField) {
		return false
	}
	if fastjson.BodyHasBytes(b, magpieSearchesField) {
		return true // ToldSearches
	}
	for _, f := range otherCacheFields {
		if fastjson.BodyHasBytes(b, f) {
			return true
		}
	}
	return bytes.Count(b, cachedTokensField) > 1
}

// ToldSearches is a relayed Chat usage whose magpie_searches is told as
// websearch.Tally counts it (#9584): left as it came when it is a positive
// whole number, the plugin's own count; left out when it counts none, as
// Usage.chat leaves it out at zero; otherwise the number websearch.Tally read
// from it. It is never added to: the plugin's count is the reply's.
func ToldSearches(raw json.RawMessage) (json.RawMessage, bool) {
	if !fastjson.BodyHasBytes(raw, magpieSearchesField) {
		return raw, false
	}
	v := gjson.GetBytes(raw, "magpie_searches")
	if !v.Exists() {
		return raw, false
	}
	n := v.Int() // as websearch.Tally reads it
	if n > 0 && v.Type == gjson.Number && v.Raw == strconv.FormatInt(n, 10) {
		return raw, false
	}
	var m map[string]json.RawMessage
	if fastjson.Decode(raw, &m) != nil || m == nil {
		return raw, false
	}
	if n > 0 {
		m["magpie_searches"], _ = fastjson.MarshalPlain(n)
	} else {
		delete(m, "magpie_searches")
	}
	out, err := fastjson.MarshalPlain(m)
	if err != nil {
		return raw, false
	}
	return out, true
}

var FinishReasonField = []byte(`"finish_reason"`)

// EmptyFunctionCall reports whether raw is a legacy function_call
// carrying nothing: a name and arguments both empty strings or nulls,
// either absent (#4659). A null is the contract's own nothing and is not
// this; a name or arguments of another kind than a string is not read,
// and the call goes as it came.
func EmptyFunctionCall(raw json.RawMessage) bool {
	if string(bytes.TrimSpace(raw)) == "null" {
		return false
	}
	var fc struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	return fastjson.Decode(raw, &fc) == nil && fc.Name == "" && fc.Arguments == ""
}

// FullFunctionCall reports whether raw is a legacy function_call a client
// may still be reading: a name or arguments that hold something (#4659).
// A null is the contract's own nothing and an unreadable shape is no call
// a client reads.
func FullFunctionCall(raw json.RawMessage) bool {
	if string(bytes.TrimSpace(raw)) == "null" {
		return false
	}
	var fc struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	return fastjson.Decode(raw, &fc) == nil && (fc.Name != "" || fc.Arguments != "")
}

// WithoutEmptyNames drops the empty "name" on a delta's tool-call
// fragments and reports whether any was dropped. A fragment whose
// function carries no name at all is left as it is; one with a real name
// keeps it.
func WithoutEmptyNames(raw json.RawMessage) (json.RawMessage, bool) {
	var calls []map[string]json.RawMessage
	if fastjson.Decode(raw, &calls) != nil {
		return raw, false
	}
	changed := false
	for _, call := range calls {
		var fn map[string]json.RawMessage
		if fastjson.Decode(call["function"], &fn) != nil {
			continue
		}
		if string(fn["name"]) != `""` {
			continue
		}
		delete(fn, "name")
		call["function"], _ = json.Marshal(fn)
		changed = true
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(calls)
	if err != nil {
		return raw, false
	}
	return out, true
}

// StreamCallIndexes is what chatTidy keeps to give a streamed tool call
// the upstream sent no index for one: each choice's open call.
type StreamCallIndexes map[int]*openCall

// openCall is a choice's open tool call: its id, the index it goes by,
// and the next index to give.
type openCall struct {
	open        bool
	id          string
	index, next int
	// an upstream index's call: the index it goes by and its id, and the
	// indexes given, for a stream that sends a new call on an index an
	// earlier call has (renumber)
	up   map[int]int
	upID map[int]string
	used map[int]bool
}

// renumber is the index a fragment the upstream sent at n goes by. An
// upstream that turns Responses into Chat itself (OpenDesign's
// amr-link, jiezhengj on Discord) sometimes sends a second parallel call
// on the first one's index, 0,0,1 for three: a client that adds up a
// call's fragments by index (OpenAI's and Vercel's SDKs) wrote the two
// calls' arguments into one, invalid JSON, and the turn ended. A new id
// on an index another call has, and each later fragment at that index,
// goes by the next free one; the calls after it, by one of their own.
// Only a fragment that names its function starts a call: one that
// carries only arguments goes on with its index's call, whatever id it
// has. The calls are numbered 0, 1, 2 in the order they start, whatever
// the upstream numbered them by: one that passes Responses' output_index
// on starts its first call at 1 when a text item took 0 (1,1,2,3,
// hixonchan on X), and a client that keeps calls in an array by index
// broke on it. A stream already numbered from 0 in order goes as it came.
func (o *openCall) renumber(n int, id string, starts bool) int {
	if o.up == nil {
		o.up, o.upID, o.used = map[int]int{}, map[int]string{}, map[int]bool{}
	}
	out, known := o.up[n]
	if !known || starts && id != "" && o.upID[n] != "" && id != o.upID[n] {
		// the calls count from 0 in the order they start, whatever
		// index the upstream numbered them by: a Responses
		// output_index has the reply's text at 0, and the first call
		// at 1 (#4900)
		out = o.next
		o.next++
		o.up[n], o.used[out] = out, true
	}
	if id != "" {
		o.upID[n] = id
	}
	return out
}

// Give gives each fragment of a delta's tool_calls with no index (none,
// or null) the index of the call it belongs to, and reports whether it
// gave any. A fragment with an id other than the open call's, or after
// the first in its delta, starts the next call, as chatDecoder reads a
// call with a new id; any other goes on with the open one. So two calls
// in chunks of their own are 0 and 1: given both 0, by their place, OpenAI's
// node SDK merged them into one call. A fragment with an index keeps it,
// unless another call had it first (renumber), and the next one given
// comes after it.
func (s StreamCallIndexes) Give(choice int, raw json.RawMessage) (json.RawMessage, bool) {
	var calls []map[string]json.RawMessage
	if fastjson.Decode(raw, &calls) != nil {
		return raw, false
	}
	o := s[choice]
	if o == nil {
		o = &openCall{}
		s[choice] = o
	}
	changed := false
	for k, c := range calls {
		id := callID(c["id"])
		if v, ok := c["index"]; ok && string(v) != "null" {
			var n int
			if fastjson.Decode(v, &n) == nil {
				out := o.renumber(n, id, namesFunction(c["function"]))
				o.open, o.id, o.index = true, cmp.Or(id, o.id), out
				o.next = max(o.next, out+1)
				if out != n {
					c["index"], _ = fastjson.MarshalPlain(out)
					changed = true
				}
			}
			continue
		}
		if !o.open || k > 0 || id != "" && id != o.id {
			o.open, o.id, o.index = true, id, o.next
			o.next++
			if o.used == nil {
				o.up, o.upID, o.used = map[int]int{}, map[int]string{}, map[int]bool{}
			}
			o.used[o.index] = true
		}
		c["index"], _ = fastjson.MarshalPlain(o.index)
		changed = true
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(calls)
	if err != nil {
		return raw, false
	}
	return out, true
}

// namesFunction reports whether a call fragment's function has a name.
func namesFunction(raw json.RawMessage) bool {
	var fn struct {
		Name string `json:"name"`
	}
	return fastjson.Decode(raw, &fn) == nil && fn.Name != ""
}

// PartsText reads a content that is an array of typed parts: its text,
// and the text of its thinking parts. ok is false for any other content,
// a string or null.
func PartsText(raw json.RawMessage) (text, think string, ok bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return "", "", false
	}
	var parts []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking json.RawMessage `json:"thinking"`
	}
	if fastjson.Decode(raw, &parts) != nil {
		return "", "", false
	}
	var tb, kb strings.Builder
	for _, p := range parts {
		switch p.Type {
		case "text":
			tb.WriteString(p.Text)
		case "thinking":
			// Mistral's is a list of text parts; a plain string is taken too
			var s string
			if fastjson.Decode(p.Thinking, &s) == nil {
				kb.WriteString(s)
				continue
			}
			var inner []struct {
				Text string `json:"text"`
			}
			fastjson.Decode(p.Thinking, &inner)
			for _, in := range inner {
				kb.WriteString(in.Text)
			}
		}
	}
	return tb.String(), kb.String(), true
}

// FlattenContent turns a delta's or message's content of typed parts into
// a string content, and its thinking into reasoning_content after any
// already there, and reports whether it did. A delta with no text left
// goes without content; a whole message keeps an empty one.
func FlattenContent(m map[string]json.RawMessage, whole bool) bool {
	text, think, ok := PartsText(m["content"])
	if !ok {
		return false
	}
	if text != "" || whole {
		m["content"], _ = json.Marshal(text)
	} else {
		delete(m, "content")
	}
	if think != "" {
		var had string
		fastjson.Decode(m["reasoning_content"], &had)
		m["reasoning_content"], _ = json.Marshal(had + think)
	}
	return true
}

// MessageReasoning are the fields a Chat client sends an earlier
// assistant turn's thinking back in: reasoning_content (DeepSeek's, which
// OpenCode and most clients send), reasoning (OpenRouter's),
// reasoning_text (GitHub Copilot's Gemini models, #7959) and
// reasoning_details (OpenRouter's structured one). DeepSeek, Kimi and the
// like want it back; Mistral turns each away as extra_forbidden (#494).
var MessageReasoning = []string{"reasoning_content", "reasoning", "reasoning_text", "reasoning_details"}

// ReasoningText is the thinking a message carries in MessageReasoning:
// reasoning_content, else reasoning, else reasoning_text, else
// reasoning_details' text.
func ReasoningText(m map[string]json.RawMessage) string {
	return ChatReasoning(m["reasoning_content"], m["reasoning"], m["reasoning_text"], m["reasoning_details"])
}

// ChatReasoning is ReasoningText of a message's four fields as they are,
// with no map to make for each assistant turn a parse reads, and a field
// the message hasn't is passed over, not handed to encoding/json to fail
// on as empty (an error made for each).
func ChatReasoning(content, reasoning, text, details json.RawMessage) string {
	for _, raw := range [...]json.RawMessage{content, reasoning, text} {
		var s string
		if len(raw) > 0 && fastjson.Decode(raw, &s) == nil && s != "" {
			return s
		}
	}
	if len(details) == 0 {
		return ""
	}
	var parts []struct {
		Text    string `json:"text"`
		Summary string `json:"summary"`
	}
	fastjson.Decode(details, &parts)
	var b strings.Builder
	for _, d := range parts {
		if d.Text != "" {
			b.WriteString(d.Text)
		} else {
			b.WriteString(d.Summary)
		}
	}
	return b.String()
}

// NoReasoning is the reasoning_content a tool call goes to an upstream
// that wants it back (ChatWantsReasoning) with, when the client has none
// for it: a turn another model made, or one whose thinking the client
// didn't keep. DeepSeek turns the whole request away when a tool call of
// the turn being continued has none ("The `reasoning_content` in the
// thinking mode must be passed back to the API", #1462). Its Chat API
// takes an empty one, but a relay that leaves empty fields out would send
// none, and its Responses API turns an empty reasoning_text away, so it is
// a space.
const NoReasoning = " "

// WithReasoningOnToolTurns gives each assistant message of a Chat request
// that has tool calls, or that follows a tool message of its turn, and no
// reasoning_content one: the thinking it sent back in another field
// (reasoning, reasoning_details), else NoReasoning. DeepSeek turns away a
// reply after a tool result with none as it does a call (checked against
// api.deepseek.com on 2026-10-12, #1822). Thinking taken from reasoning
// goes in reasoning_content alone (AsReasoningContent). A message with
// reasoning_content of its own keeps it, any other reply is left as it is
// (DeepSeek doesn't ask for its thinking), and a body with no tool calls
// comes back byte for byte.
func WithReasoningOnToolTurns(body []byte) []byte {
	afterTool := false
	return EditMessages(body, []string{"tool_calls"}, func(m map[string]json.RawMessage) bool {
		var role string
		var calls []json.RawMessage
		fastjson.Decode(m["role"], &role)
		switch role {
		case "tool":
			afterTool = true
		case "user":
			afterTool = false
		}
		if raw, ok := m["tool_calls"]; ok && fastjson.Decode(raw, &calls) != nil {
			return false
		}
		if role != "assistant" || len(calls) == 0 && !afterTool {
			return false
		}
		var own *string
		if fastjson.Decode(m["reasoning_content"], &own) == nil && own != nil {
			return false
		}
		think := ReasoningText(m)
		if think == "" {
			think = NoReasoning
		}
		AsReasoningContent(m, think)
		return true
	})
}

// AsReasoningContent puts think in a message's reasoning_content and
// leaves its reasoning out: a server that reads the two as one field (a
// self-hosted DeepSeek, as pi sends its thinking back in reasoning) turns
// a message with both away as "duplicate field reasoning", so the thinking
// goes once. reasoning_details stays: it is a list of typed entries, not
// another name for the text, and can hold what the text can't (an
// encrypted entry, a signature); an upstream that refuses it has it taken
// out (ReasoningDetailsAsContent, WithoutMessageReasoning).
func AsReasoningContent(m map[string]json.RawMessage, think string) {
	m["reasoning_content"], _ = fastjson.MarshalPlain(think)
	delete(m, "reasoning")
}

// SilentAssistantsOut is WithoutSilentAssistants for a Chat request
// relayed as the client sent it (#2599): an agent that speaks Chat keeps
// the turn it cut off as {"role":"assistant","content":""} (or null, with
// reasoning_content alone) and sends it again on every later turn. A body
// without such a turn comes back byte for byte.
func SilentAssistantsOut(body []byte) []byte {
	if !fastjson.BodyHas(body, `"assistant"`) {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil || !anySilentAssistant(q["messages"]) {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(q["messages"]))
	dec.UseNumber()
	var msgs []map[string]any
	if dec.Decode(&msgs) != nil {
		return body
	}
	msgs, changed := WithoutSilentAssistants(msgs)
	if !changed {
		return body
	}
	q["messages"], _ = fastjson.MarshalPlain(msgs)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// anySilentAssistant says whether a Chat request's messages hold a turn
// silentAssistant leaves out, decoding only the assistant turns to see.
// SilentAssistantsOut runs on every attempt of every Chat request relayed
// as sent, and almost none has such a turn: decoding every message to
// look made it the gateway's largest allocation after the body itself
// (~4 MB a request for a 1.5 MB conversation, yg6888 on X).
func anySilentAssistant(msgs json.RawMessage) bool {
	if len(msgs) == 0 || msgs[0] != '[' { // valid: fastjson.Decode checked the body it is in
		return false
	}
	found := false
	fastjson.EachElement(msgs, func(el []byte) bool {
		if el[0] != '{' {
			return true
		}
		assistant, said, called := false, false, false
		fastjson.EachMember(el, func(key, val []byte) bool {
			switch {
			case fastjson.StringIs(key, "role"):
				assistant = fastjson.StringIs(val, "assistant")
			case fastjson.StringIs(key, "content"):
				said = textSaysSomething(val)
			case fastjson.StringIs(key, "tool_calls"):
				// anything but null or an empty list, as silentAssistant
				// reads it; a key given twice is read at its last, as
				// the map it decodes into keeps it
				called = !bytes.Equal(val, fastjson.Null) && !(val[0] == '[' && val[fastjson.SkipSpace(val, 1)] == ']')
			}
			return true
		})
		if !assistant || said || called {
			// a turn with text or calls in it is never left out: most
			// assistant turns are only calls, whose arguments were
			// decoded whole to see that
			return true
		}
		dec := json.NewDecoder(bytes.NewReader(el))
		dec.UseNumber()
		var m map[string]any
		found = dec.Decode(&m) == nil && silentAssistant(m)
		return !found
	})
	return found
}

// textSaysSomething says whether q, a valid JSON value, is a string with
// an ASCII character in it that isn't a space: text strings.TrimSpace
// leaves. Escapes are passed over, so "\n" and an escaped U+3000 say
// nothing here, and what it can't tell is false, for silentAssistant to
// look at.
func textSaysSomething(q []byte) bool {
	if len(q) < 2 || q[0] != '"' {
		return false
	}
	for i := 1; i < len(q)-1; i++ {
		switch c := q[i]; {
		case c == '\\':
			if q[i+1] == 'u' {
				i += 5
			} else {
				i++
			}
		case c > ' ' && c < 0x7f:
			return true
		}
	}
	return false
}

// ReasoningDetailsAsContent leaves reasoning_details out of every message
// of a Chat request, its thinking kept in reasoning_content when the
// message has none: Kimi's API turns reasoning_details away in whatever
// shape it comes, OpenRouter's reasoning.text with a stream's index in it
// (as another vendor's turn has it) or without ("the reasoning_details at
// position 2 entry 0 must not contain streaming index", "… has an invalid
// type", #1765), and takes reasoning_content.
func ReasoningDetailsAsContent(body []byte) []byte {
	return EditMessages(body, []string{"reasoning_details"}, func(m map[string]json.RawMessage) bool {
		if _, ok := m["reasoning_details"]; !ok {
			return false
		}
		var own string
		if fastjson.Decode(m["reasoning_content"], &own) != nil || own == "" {
			if think := ReasoningText(m); think != "" {
				AsReasoningContent(m, think)
			}
		}
		delete(m, "reasoning_details")
		return true
	})
}

// WithoutMessageReasoning leaves the thinking fields an upstream refused
// out of every message of a Chat request; reasoning_details' thinking
// stays in reasoning_content unless that was refused too.
func WithoutMessageReasoning(body []byte, fields []string) []byte {
	if slices.Contains(fields, "reasoning_details") && !slices.Contains(fields, "reasoning_content") {
		body = ReasoningDetailsAsContent(body)
	}
	return withoutMessageFields(body, fields...)
}

// EditMessages hands each message of a Chat request whose JSON names any
// of fields to edit, and puts back those edit reports it changed; every
// other message keeps its bytes. The body comes back as it was if nothing
// changed. What it decodes shares body's bytes (fastjson.DecodeView): an edit
// replaces a member, never writes into one, and keeps none past its
// return, and a changed body is marshalled anew. A copy of each level
// was ~3.8 MB a request for a 2 MB Chat conversation.
func EditMessages(body []byte, fields []string, edit func(m map[string]json.RawMessage) bool) []byte {
	has := false
	for _, f := range fields {
		has = has || fastjson.BodyHas(body, `"`+f+`"`)
	}
	if !has {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return body
	}
	var msgs []json.RawMessage
	if fastjson.DecodeView(q["messages"], &msgs) != nil {
		return body
	}
	changed := false
	for i, raw := range msgs {
		var m map[string]json.RawMessage
		if fastjson.DecodeView(raw, &m) != nil || !edit(m) {
			continue
		}
		if nb, err := fastjson.MarshalPlain(m); err == nil {
			msgs[i], changed = nb, true
		}
	}
	if !changed {
		return body
	}
	// the messages written once into a copy of body, every other byte as
	// it came: encoding the list and then the whole body again, each value
	// compacted on the way, was three copies of a conversation on every
	// request of a Gemini agent (~2.4% of all a busy gateway allocated)
	if at, ok := offsetIn(body, q["messages"]); ok {
		n := len(body) - len(q["messages"]) + 2
		for _, m := range msgs {
			n += len(m) + 1
		}
		out := make([]byte, 0, n)
		out = append(out, body[:at]...)
		out = append(out, '[')
		for i, m := range msgs {
			if i > 0 {
				out = append(out, ',')
			}
			out = append(out, m...)
		}
		out = append(out, ']')
		return append(out, body[at+len(q["messages"]):]...)
	}
	q["messages"], _ = fastjson.MarshalPlain(msgs)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// offsetIn is where inner, a slice of outer's bytes, starts in it.
func offsetIn(outer, inner []byte) (int, bool) {
	if len(inner) == 0 || len(outer) == 0 {
		return 0, false
	}
	o := uintptr(unsafe.Pointer(unsafe.SliceData(outer)))
	p := uintptr(unsafe.Pointer(unsafe.SliceData(inner)))
	if p < o || p+uintptr(len(inner)) > o+uintptr(len(outer)) {
		return 0, false
	}
	return int(p - o), true
}

// withoutMessageFields leaves fields out of every message of a Chat
// request.
func withoutMessageFields(body []byte, fields ...string) []byte {
	return EditMessages(body, fields, func(m map[string]json.RawMessage) bool {
		changed := false
		for _, f := range fields {
			if _, ok := m[f]; ok {
				delete(m, f)
				changed = true
			}
		}
		return changed
	})
}

// MistralThinking puts an assistant turn's thinking, sent back in
// reasoning_content (or reasoning, reasoning_details) as OpenCode does,
// into the typed thinking part Mistral itself returns it in, ahead of the
// turn's content: Mistral turns those fields away with 422 extra_forbidden
// (#494) and takes the part, so the thinking stays in context. A turn
// with tool calls and no text has the thinking part alone for content.
func MistralThinking(body []byte) []byte {
	return EditMessages(body, MessageReasoning, func(m map[string]json.RawMessage) bool {
		had := false
		for _, f := range MessageReasoning {
			_, ok := m[f]
			had = had || ok
		}
		if !had {
			return false
		}
		think := ReasoningText(m)
		for _, f := range MessageReasoning {
			delete(m, f)
		}
		var role string
		fastjson.Decode(m["role"], &role)
		// a whitespace-only thinking is the placeholder a DeepSeek
		// replay puts on a tool turn that had none (#1462): dropped, not
		// sent as a blank thinking part (#4906)
		if strings.TrimSpace(think) == "" || role != "assistant" {
			return true
		}
		thinking, _ := fastjson.MarshalPlain(map[string]any{"type": "thinking",
			"thinking": []map[string]string{{"type": "text", "text": think}}})
		parts := []json.RawMessage{thinking}
		c := bytes.TrimSpace(m["content"])
		var list []json.RawMessage
		var s string
		switch {
		case len(c) > 0 && c[0] == '[' && fastjson.Decode(c, &list) == nil:
			parts = append(parts, list...)
		case fastjson.Decode(c, &s) == nil && s != "":
			text, _ := fastjson.MarshalPlain(map[string]string{"type": "text", "text": s})
			parts = append(parts, text)
		}
		m["content"], _ = fastjson.MarshalPlain(parts)
		return true
	})
}

// ToolPairsOut is PairToolMessages for a Chat request relayed as the
// client sent it. Kimi's Chat API, like OpenAI's, turns the whole request
// away when its tool exchange doesn't pair: a call with no tool message
// answering it ("an assistant message with 'tool_calls' must be followed
// by tool messages responding to each 'tool_call_id'. The following
// tool_call_ids did not have response messages: …"), and a tool message
// with no call before it ("tool_call_id  is not found"), both checked
// against api.kimi.com/coding on 2026-10-26. A Chat agent's history holds
// such a turn after a fork at an earlier turn, a reply stopped with its
// call out, or a call split over two assistant messages, and every later
// request of the conversation was refused (Paidaixinbao on X, Qoder on
// Kimi Code). The translations had it mended (#554); the relay sent it
// as it came. A turn's calls split over consecutive assistant messages
// join into one first, as ir.JoinSplitCalls does for the translations. A
// body whose exchange pairs comes back byte for byte.
func ToolPairsOut(body []byte) []byte {
	if !fastjson.BodyHas(body, `"tool`) {
		return body
	}
	if paired, ok := rawToolsPaired(body); ok && paired {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.Decode(body, &q) != nil {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(q["messages"]))
	dec.UseNumber()
	var msgs []map[string]any
	if dec.Decode(&msgs) != nil {
		return body
	}
	for _, m := range msgs {
		if m == nil {
			return body
		}
		raw, ok := m["tool_calls"]
		if !ok || raw == nil {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			return body
		}
		calls := make([]map[string]any, 0, len(list))
		for _, c := range list {
			cm, ok := c.(map[string]any)
			if !ok {
				return body
			}
			calls = append(calls, cm)
		}
		m["tool_calls"] = calls
	}
	if toolsPaired(msgs) {
		return body
	}
	q["messages"], _ = fastjson.MarshalPlain(PairToolMessages(joinSplitChatCalls(msgs)))
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// chatCalls is a Chat message's tool calls, as ToolPairsOut typed them.
func chatCalls(m map[string]any) []map[string]any {
	calls, _ := m["tool_calls"].([]map[string]any)
	return calls
}

// toolsPaired reports whether every assistant message's tool calls are
// answered, each once, by the tool messages right after it, and every
// tool message answers such a call: what Kimi and OpenAI hold a Chat
// request to.
func toolsPaired(msgs []map[string]any) bool {
	var pending map[string]bool
	closed := func() bool {
		for _, open := range pending {
			if open {
				return false
			}
		}
		pending = nil
		return true
	}
	for _, m := range msgs {
		if m["role"] == "tool" {
			id := toolMsgID(m)
			if !pending[id] {
				return false
			}
			pending[id] = false
			continue
		}
		if !closed() {
			return false
		}
		if m["role"] == "assistant" {
			if calls := chatCalls(m); len(calls) > 0 {
				pending = map[string]bool{}
				for _, c := range calls {
					id, _ := c["id"].(string)
					if _, twice := pending[id]; twice {
						return false
					}
					pending[id] = true
				}
			}
		}
	}
	return closed()
}

// rawToolsPaired is toolsPaired read from the body as it came, without
// decoding the conversation into maps: what nearly every request with
// tools needs, since its calls are paired already. ok is false for any
// shape the decoding path would read differently or turn away (a message
// that isn't an object, tool_calls that aren't a list of objects), which
// leaves the answer to that path. A key named twice counts as its last,
// as decoding into a map does.
func rawToolsPaired(body []byte) (paired, ok bool) {
	msgs, found, valid := fastjson.TopMember(body, "messages")
	if !valid || !found || len(msgs) == 0 || msgs[0] != '[' {
		return false, false
	}
	type msg struct {
		role, toolID string
		ids          []string
	}
	str := func(v []byte) string {
		if len(v) == 0 || v[0] != '"' {
			return ""
		}
		s, _ := fastjson.Unquote(v)
		return s
	}
	var list []msg
	ok = true
	fastjson.EachElement(msgs, func(el []byte) bool {
		if el[0] != '{' {
			ok = false
			return false
		}
		var m msg
		var calls []byte
		fastjson.EachMember(el, func(k, v []byte) bool {
			switch {
			case fastjson.KeyIs(k, "role"):
				m.role = str(v)
			case fastjson.KeyIs(k, "tool_call_id"):
				m.toolID = str(v)
			case fastjson.KeyIs(k, "tool_calls"):
				calls = v
			}
			return true
		})
		if len(calls) > 0 && string(calls) != "null" {
			if calls[0] != '[' {
				ok = false
				return false
			}
			m.ids = []string{}
			fastjson.EachElement(calls, func(c []byte) bool {
				if c[0] != '{' {
					ok = false
					return false
				}
				id := ""
				fastjson.EachMember(c, func(k, v []byte) bool {
					if fastjson.KeyIs(k, "id") {
						id = str(v)
					}
					return true
				})
				m.ids = append(m.ids, id)
				return true
			})
		}
		list = append(list, m)
		return ok
	})
	if !ok {
		return false, false
	}
	var pending map[string]bool
	closed := func() bool {
		for _, open := range pending {
			if open {
				return false
			}
		}
		pending = nil
		return true
	}
	for _, m := range list {
		if m.role == "tool" {
			if !pending[m.toolID] {
				return false, true
			}
			pending[m.toolID] = false
			continue
		}
		if !closed() {
			return false, true
		}
		if m.role == "assistant" && len(m.ids) > 0 {
			pending = map[string]bool{}
			for _, id := range m.ids {
				if _, twice := pending[id]; twice {
					return false, true
				}
				pending[id] = true
			}
		}
	}
	return closed(), true
}

// joinSplitChatCalls joins a turn's calls split over consecutive
// assistant messages into the first, as ir.JoinSplitCalls does for the
// translations (#1275): the second message's calls follow the first's,
// its text and thinking join the first's where both are strings, and
// stand in for the first's when that has none.
func joinSplitChatCalls(msgs []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		n := len(out)
		if n == 0 || m["role"] != "assistant" || out[n-1]["role"] != "assistant" || len(chatCalls(out[n-1])) == 0 || len(chatCalls(m)) == 0 {
			out = append(out, m)
			continue
		}
		prev := out[n-1]
		prev["tool_calls"] = append(chatCalls(prev), chatCalls(m)...)
		for _, k := range []string{"content", "reasoning_content"} {
			was, isText := prev[k].(string)
			add, _ := m[k].(string)
			if strings.TrimSpace(add) == "" || prev[k] != nil && !isText {
				continue
			}
			if strings.TrimSpace(was) != "" {
				add = was + "\n\n" + add
			}
			prev[k] = add
		}
	}
	return out
}

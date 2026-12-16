package gateway

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/textcalls"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// chatTidy mends a Chat Completions stream relayed as it is. WorkBuddy's
// (copilot.tencent.com) keeps sending "reasoning_content": "" in every
// delta once the model has done thinking; its own CLI ignores an empty one
// after the thinking is over, Cline does too, but Qoder takes each for
// the thinking starting again and each piece of text after it for a new
// message, so a reply read one word to a line. An empty reasoning_content
// says nothing, so it is left out.
//
// Two more of the stream's shapes are mended with it. Every chunk that
// hasn't finished carries "finish_reason": "" where the OpenAI contract
// has null; an empty string is not one of the field's values and a strict
// client (the AI SDK) rejects the chunk for it, so it becomes null. And
// every tool-call argument fragment after the first repeats
// "function": {"name": ""} although the real name went with the first
// fragment; a client that merges a delta by overwriting any field it
// carries (the grok CLI) assembles a tool call named "" and fails it with
// "Tool not found", so the empty duplicate is dropped and the real name
// is only sent once.
//
// And every delta carries "tool_calls": [], text and thinking too. An
// empty list says nothing, but Qoder (qodercli 1.1.65's stream adapter
// tests delta.tool_calls for being there, not for holding any) closes its
// text block on each one, so each piece of text after it opened a block
// of its own and a reply read a word to a line ("我来 / 看 / 一下 / …");
// the empty list is left out.
//
// And Mistral sends a reasoning model's thinking (GLM on api.mistral.ai)
// as typed parts: "content": [{"type": "thinking", "thinking": [{"type":
// "text", "text": "…"}]}, {"type": "text", "text": "ok"}], thinking and
// text sometimes in one delta. The contract has a string or null there,
// and the AI SDK OpenCode reads Chat with turns the first such chunk away
// ("Invalid … stream event", #483), so the thinking goes to
// reasoning_content, as other upstreams send it, and the text to a string
// content.
//
// And an upstream that sometimes sends a tool call's first fragment with
// no id (OpenCode Zen's free DeepSeek) has the agent keep the call as "",
// which a strict upstream it is sent to later turns away (#2611): such a
// fragment is given an id, and a later fragment's empty one is left out.
//
// And a choice that made calls and ended "stop" ends "tool_calls": told
// it stopped, a client that reads finish_reason ends its turn there with
// the calls not run (喜欢一个人 on Discord, a relay in front of
// deepseek-v4.1-flash), as the translations' collector already has it.
//
// And Gemini's OpenAI-compatible API sends its tool calls with no "index"
// (Linka's frames in gemini_compat_cut_test.go), where the contract has
// one on every fragment. The AI SDK's OpenAI provider, which Cursor's
// Private Inference reads Chat with, turns such a chunk away ("expected
// number, received undefined" at tool_calls[0].index), and the call is
// never made (#3386). A fragment with none is given its call's: a new id,
// or a later place in its delta, is the next call.
//
// And a usage that tells the cache only in another vendor's names
// (Anthropic's cache_read_input_tokens from a relay in front of a model,
// DeepSeek's prompt_cache_hit_tokens, Mistral's num_cached_tokens or
// Moonshot's cached_tokens beside a 0 in prompt_tokens_details) is told in OpenAI's too (openAIUsage): the
// gateway counted the hit, but an agent on pi-ai (DeepSeek Harness), which
// reads prompt_tokens_details.cached_tokens first, showed none.
//
// And a call whose first fragment names no function in a JSON string —
// no name, null, another kind — is dropped, its later fragments with it,
// and a finish of tool_calls with no call left ends stop (#1475): a
// client that checks the shape of every frame refuses the chunk for it
// and the whole reply with it, the turn not retryable and the call
// already in the history, so the session is dead — while the gateway's
// own log says the reply went (AricRedemption). A nameless call runs
// nowhere, so it is no call, as a written block naming no offered tool
// is; a name of another kind on a later fragment is left out, the first
// one's kept. And a finish of tool_calls no delta ever carried a call
// for (#4944, Hermes: a reply of text alone whose upstream ends it
// "tool_calls" all the same) ends stop too — a client that reads
// finish_reason took the turn for one whose calls were dropped and
// re-prompted, three times a reply.
//
// And a legacy function_call that carries nothing — a name and arguments
// both empty — is left out too (#4659): WorkBuddy's stream ends a reply
// of plain text on a frame with "function_call":{"name":"","arguments":""}
// where the contract has null, and a client that checks the shape of
// every frame reads the empty object for a legacy call and refuses the
// whole turn, so every text reply a tools-carrying request got was a
// turn lost (jinccc-ctrl). An empty one runs nowhere, as a nameless call
// is no call; a null goes as it came, and a call whose name or arguments
// hold something is one a client may still be reading.
//
// And on Copilot's stream (object), a chunk with a choices array and no
// top-level object (#7115, #8298, yhdhaidong) is given
// "object":"chat.completion.chunk": a strict Chat client refuses it
// without. An object it has, a null too, goes as it came, and a line
// given one and nothing else keeps the rest of its bytes. Other
// vendors' streams go byte for byte, as they came.
//
// And a usage's magpie_searches, the web searches a plugin's vendor ran
// in the reply (#9584), is told as magpie counted it (wire.ToldSearches): a
// positive whole number goes as it came, one that counts none (0, a
// negative) is left out, as a translated reply leaves it out (Usage.chat),
// and any other value is told as the number websearch.Tally read from it, so
// a client billing on it reads what magpie booked.
//
// Lines pass whole, as they came, unless one has any of them.
type chatTidy struct {
	buf     []byte
	ids     wire.StreamCallIDs
	indexes wire.StreamCallIndexes
	called  map[int]bool    // the choices that made a call
	named   map[int]bool    // the choices with a call whose name a client reads
	seen    map[[2]int]bool // the streamed calls, to know a first fragment
	bad     map[[2]int]bool // the calls naming no function, with their later fragments
	object  bool            // a chunk with no object is given one: Copilot's stream
}

// write takes what was read and gives back what to send on: every line
// that is complete, mended.
func (t *chatTidy) write(b []byte) []byte {
	t.buf = append(t.buf, b...)
	i := bytes.LastIndexByte(t.buf, '\n')
	if i < 0 {
		return nil
	}
	out := t.lines(t.buf[:i+1])
	t.buf = append(t.buf[:0], t.buf[i+1:]...)
	return out
}

// flush is what's left once the stream ends.
func (t *chatTidy) flush() []byte {
	out := t.lines(t.buf)
	t.buf = nil
	return out
}

func (t *chatTidy) lines(b []byte) []byte {
	if !t.needs(b) {
		return append([]byte(nil), b...)
	}
	var out []byte
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line, b = b[:i+1], b[i+1:]
		} else {
			b = nil
		}
		out = append(out, t.line(line)...)
	}
	return out
}

// needs is wire.NeedsTidy, a finish_reason once a choice made a call, a
// usage that may tell its cache in names OpenAI's clients don't read, and
// on Copilot's stream a chunk with no object, read last as it parses each
// line.
func (t *chatTidy) needs(b []byte) bool {
	return wire.NeedsTidy(b) || len(t.called) > 0 && fastjson.BodyHasBytes(b, wire.FinishReasonField) || wire.MayMendUsage(b) || t.object && wire.MissingChatObject(b)
}

// tidyUsage is a relayed Chat usage mended: its cache told in OpenAI's
// names (openAIUsage) and its search count as magpie counted it
// (wire.ToldSearches).
func tidyUsage(raw json.RawMessage) (json.RawMessage, bool) {
	out, mended := openAIUsage(raw)
	out, told := wire.ToldSearches(out)
	return out, mended || told
}

// openAIUsage is a Chat usage whose cache cUsage reads in names other than
// OpenAI's (Anthropic's from a relay, DeepSeek's prompt_cache_hit_tokens,
// Mistral's num_cached_tokens, Moonshot's cached_tokens), told in OpenAI's as well: what was read in
// prompt_tokens_details.cached_tokens, what was written in its
// cache_write_tokens (OpenRouter's), and prompt_tokens counting both, as
// OpenAI's does. An agent reads prompt_tokens_details first, pi-ai (DeepSeek
// Harness) even a 0 there over DeepSeek's hit, and the AI SDK nothing else.
// Every field the upstream sent stays; a usage that already says it in
// OpenAI's names, or tells no cache, comes back as it was, and so does one
// that isn't an object.
func openAIUsage(raw json.RawMessage) (json.RawMessage, bool) {
	var cu cUsage
	if fastjson.Decode(raw, &cu) != nil {
		return raw, false
	}
	u := cu.usage()
	if u.CacheRead == 0 && u.CacheWrite == 0 {
		return raw, false
	}
	in := u.Prompt()
	if d := cu.PromptTokensDetails; d != nil && d.CachedTokens == u.CacheRead && d.CacheWriteTokens == u.CacheWrite && cu.PromptTokens == in {
		return raw, false
	}
	var m map[string]json.RawMessage
	if fastjson.Decode(raw, &m) != nil || m == nil {
		return raw, false
	}
	var details map[string]json.RawMessage
	if fastjson.Decode(m["prompt_tokens_details"], &details) != nil || details == nil {
		details = map[string]json.RawMessage{}
	}
	details["cached_tokens"], _ = fastjson.MarshalPlain(u.CacheRead)
	if _, had := details["cache_write_tokens"]; had || u.CacheWrite > 0 {
		details["cache_write_tokens"], _ = fastjson.MarshalPlain(u.CacheWrite)
	}
	m["prompt_tokens_details"], _ = fastjson.MarshalPlain(details)
	if cu.PromptTokens != in {
		m["prompt_tokens"], _ = fastjson.MarshalPlain(in)
		if _, had := m["total_tokens"]; had {
			m["total_tokens"], _ = fastjson.MarshalPlain(cu.TotalTokens + in - cu.PromptTokens)
		}
	}
	out, err := fastjson.MarshalPlain(m)
	if err != nil {
		return raw, false
	}
	return out, true
}

// tidyLine mends one line as the first of a stream.
func tidyLine(line []byte) []byte { return (&chatTidy{}).line(line) }

func (t *chatTidy) line(line []byte) []byte {
	if !t.needs(line) {
		return line
	}
	body := bytes.TrimRight(line, "\r\n")
	end := line[len(body):]
	data, ok := bytes.CutPrefix(body, []byte("data:"))
	if !ok {
		return line
	}
	var chunk map[string]json.RawMessage
	if fastjson.Decode(data, &chunk) != nil || chunk == nil {
		return line
	}
	objectMended := false
	if _, ok := chunk["object"]; !ok && t.object {
		if cs := bytes.TrimSpace(chunk["choices"]); len(cs) > 0 && cs[0] == '[' {
			chunk["object"], objectMended = json.RawMessage(`"chat.completion.chunk"`), true
		}
	}
	usageMended := false
	if raw, ok := chunk["usage"]; ok {
		chunk["usage"], usageMended = tidyUsage(raw)
	}
	var choices []map[string]json.RawMessage
	if fastjson.Decode(chunk["choices"], &choices) != nil {
		choices = nil
		if !usageMended && !objectMended {
			return line
		}
	}
	changed := false
	for k, c := range choices {
		if string(c["finish_reason"]) == `""` {
			c["finish_reason"] = json.RawMessage("null")
			changed = true
		}
		choice := k
		fastjson.Decode(c["index"], &choice)
		var delta map[string]json.RawMessage
		if fastjson.Decode(c["delta"], &delta) != nil {
			continue
		}
		inDelta := wire.FlattenContent(delta, false)
		if string(delta["reasoning_content"]) == `""` {
			delete(delta, "reasoning_content")
			inDelta = true
		}
		if calls, ok := delta["tool_calls"]; ok && string(calls) == "[]" {
			delete(delta, "tool_calls")
			inDelta = true
		}
		if fc, ok := delta["function_call"]; ok {
			if wire.FullFunctionCall(fc) {
				// a legacy call a client may still be reading (#4659)
				// keeps a finish that says the turn ended in a call
				if t.named == nil {
					t.named = map[int]bool{}
				}
				t.named[choice] = true
			} else if wire.EmptyFunctionCall(fc) {
				delete(delta, "function_call")
				inDelta = true
			}
		}
		if calls, ok := delta["tool_calls"]; ok {
			if t.indexes == nil {
				t.indexes = wire.StreamCallIndexes{}
			}
			if given, chg := t.indexes.Give(choice, calls); chg {
				calls, delta["tool_calls"] = given, given
				inDelta = true
			}
			if t.called == nil {
				t.called = map[int]bool{}
			}
			t.called[choice] = true
			if kept, chg := t.nameless(choice, calls); chg {
				if kept == nil {
					delete(delta, "tool_calls")
					// the fragments went with the drop: none is left for the
					// id mend to give an id to, or the dropped call would
					// come back as one with a fresh id and no name (#1475)
					calls = nil
				} else {
					calls, delta["tool_calls"] = kept, kept
				}
				inDelta = true
			}
			if calls != nil {
				if t.ids == nil {
					t.ids = wire.StreamCallIDs{}
				}
				if mended, chg := t.ids.Mend(choice, calls); chg {
					calls, delta["tool_calls"] = mended, mended
					inDelta = true
				}
				if mended, chg := wire.WithoutEmptyNames(calls); chg {
					delta["tool_calls"] = mended
					inDelta = true
				}
			}
		}
		if inDelta {
			c["delta"], _ = json.Marshal(delta)
			changed = true
		}
		switch end := string(bytes.TrimSpace(c["finish_reason"])); end {
		case `"stop"`:
			if t.called[choice] && t.named[choice] {
				c["finish_reason"] = json.RawMessage(`"tool_calls"`)
				changed = true
			}
		case `"tool_calls"`:
			if !t.named[choice] {
				// the call the finish named named no function, or no call
				// was ever made and no delta carried the key (#4944): it
				// ends stop, as a reply that made no call (#1475)
				c["finish_reason"] = json.RawMessage(`"stop"`)
				changed = true
			}
		}
	}
	if !changed && !usageMended {
		if objectMended {
			// the object goes in first, the rest of the line as it came
			i := bytes.IndexByte(line, '{')
			return slices.Concat(line[:i+1], []byte(`"object":"chat.completion.chunk",`), line[i+1:])
		}
		return line
	}
	if changed {
		chunk["choices"], _ = json.Marshal(choices)
	}
	nb, err := json.Marshal(chunk)
	if err != nil {
		return line
	}
	return append(append([]byte("data: "), nb...), end...)
}

// nameless drops the fragments of a streamed call whose first one names
// no function in a JSON string — no name, null, another kind — with the
// later fragments of the same call (#1475): a client that checks the
// shape of every frame refuses the chunk for it and the whole reply with
// it, the turn not retryable and the call already in the history, so the
// session is dead. A nameless call runs nowhere, so it is no call, as a
// written block naming no offered tool is. A name of another kind on a
// later fragment only loses the field, the first one's kept. It reports
// the fragments kept, nil when none, and whether any was dropped.
func (t *chatTidy) nameless(choice int, raw json.RawMessage) (json.RawMessage, bool) {
	var calls []map[string]json.RawMessage
	if fastjson.Decode(raw, &calls) != nil {
		return raw, false
	}
	var kept []map[string]json.RawMessage
	changed := false
	for _, call := range calls {
		idx := 0
		fastjson.Decode(call["index"], &idx)
		key := [2]int{choice, idx}
		if t.bad[key] {
			changed = true
			continue
		}
		first := !t.seen[key]
		if t.seen == nil {
			t.seen = map[[2]int]bool{}
		}
		t.seen[key] = true
		var fn map[string]json.RawMessage
		var name json.RawMessage
		var has bool
		if fastjson.Decode(call["function"], &fn) == nil {
			name, has = fn["name"]
		}
		switch {
		case has && aName(name):
			if t.named == nil {
				t.named = map[int]bool{}
			}
			t.named[choice] = true
			kept = append(kept, call)
		case has && !first:
			// it would write itself over the name the first fragment
			// carried, as an empty one would
			delete(fn, "name")
			call["function"], _ = json.Marshal(fn)
			kept = append(kept, call)
			changed = true
		default:
			if !first {
				// a later fragment: the name went with the first
				kept = append(kept, call)
				continue
			}
			// no name the client reads, and a call's name goes with its
			// first fragment: no fragment of this call will name it
			if t.bad == nil {
				t.bad = map[[2]int]bool{}
			}
			t.bad[key] = true
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	if kept == nil {
		return nil, true
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return raw, false
	}
	return out, true
}

// chatWhole mends a Chat Completions reply that came whole, not streamed:
// a message whose content is typed parts (Mistral's thinking, #483) goes
// on with a string content and its thinking in reasoning_content, and,
// when the request offered tools (names), calls the model wrote into its
// text are made the calls they are, as textcalls.Chat makes them in a
// stream (#1845), and a call the upstream gave no id is given one, as
// chatTidy gives it in a stream (#2611), and a usage that tells its cache
// in other names is told in OpenAI's too (openAIUsage). It is held until it
// ends; any other reply passes byte for byte.
type chatWhole struct {
	names map[string]bool
	buf   []byte
}

func (t *chatWhole) write(b []byte) []byte {
	t.buf = append(t.buf, b...)
	return nil
}

func (t *chatWhole) flush() []byte {
	b := t.buf
	t.buf = nil
	parts := fastjson.BodyHasBytes(b, wire.ContentParts) || fastjson.BodyHasBytes(b, wire.ContentPartsSpace)
	if !parts && !textcalls.MayWrite(b, t.names) && !fastjson.BodyHasBytes(b, wire.ToolCallsField) && !wire.MayMendUsage(b) {
		return b
	}
	var reply map[string]json.RawMessage
	if fastjson.Decode(b, &reply) != nil || reply == nil {
		return b
	}
	usageMended := false
	if raw, ok := reply["usage"]; ok {
		reply["usage"], usageMended = tidyUsage(raw)
	}
	var choices []map[string]json.RawMessage
	if fastjson.Decode(reply["choices"], &choices) != nil {
		choices = nil
		if !usageMended {
			return b
		}
	}
	changed := false
	for _, c := range choices {
		var msg map[string]json.RawMessage
		if fastjson.Decode(c["message"], &msg) != nil {
			continue
		}
		mended := parts && wire.FlattenContent(msg, true)
		// a call the upstream gave no id (#2611)
		mended = wire.WholeCallIDs(msg) || mended
		// a call naming no function runs nowhere and no client can read
		// it (#1475)
		dropped := wholeNameless(msg)
		mended = dropped || mended
		if wrote, called := textcalls.Whole(msg, t.names); wrote {
			if called {
				c["finish_reason"] = json.RawMessage(`"tool_calls"`)
			}
			mended = true
		}
		// calls the upstream made, ended "stop" (chatTidy)
		var native []json.RawMessage
		if string(bytes.TrimSpace(c["finish_reason"])) == `"stop"` && fastjson.Decode(msg["tool_calls"], &native) == nil && len(native) > 0 {
			c["finish_reason"] = json.RawMessage(`"tool_calls"`)
			changed = true
		}
		// the call the finish named naming no function, it ends stop, as a
		// reply that made no call (#1475)
		if dropped && string(bytes.TrimSpace(c["finish_reason"])) == `"tool_calls"` && !wholeNamedCall(msg) {
			c["finish_reason"] = json.RawMessage(`"stop"`)
			changed = true
		}
		if !mended {
			continue
		}
		c["message"], _ = fastjson.MarshalPlain(msg)
		changed = true
	}
	if !changed && !usageMended {
		return b
	}
	if changed {
		reply["choices"], _ = fastjson.MarshalPlain(choices)
	}
	nb, err := fastjson.MarshalPlain(reply)
	if err != nil {
		return b
	}
	return nb
}

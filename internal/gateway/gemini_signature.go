package gateway

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// Gemini's thought signatures on tool calls (#687). Gemini 3 signs the
// first function call of each step it thinks through, and turns the next
// request away without the signature back on that call: 400 "Function call
// is missing a thought_signature in functionCall parts". Its
// OpenAI-compatible API gives the signature beside the call, in
// tool_calls[].extra_content.google.thought_signature, and takes it back
// there. A Chat client knows no such field (Pi's openai-completions drops
// it, as the AI SDK does), but every client sends a call's id back as it
// was given. So the signature rides in the id the client is given,
// <id>__ts<n>__<signature, base64url>, and comes off it on the way back:
// into extra_content for Gemini, and for any other upstream that gave it
// there (a relay serving Gemini on a host of its own), and left out
// otherwise, the upstream getting the id the call had.
//
// n is how many characters the signature has in the id. Some clients
// shorten an id they were given (one caps them at 40 characters, #1536),
// and what is left of a signature often still decodes as base64, so only
// n tells a shortened signature from a whole one. A signature that isn't
// whole is none: Gemini answers a partial one with 400 "Corrupted thought
// signature".
//
// A call with no signature to give back — made by another model, or an
// id a client shortened — goes to Gemini with the value Google documents
// for history it didn't sign, skip_thought_signature_validator, as the
// Code Assist path sends every call.
//
// A signature grows with the step's thinking, to several KB, and an id
// that long broke a client that indexes ids (#2411, liangxyz: LobeHub's
// PostgreSQL index takes 2704 bytes). So the signature itself is kept in
// magpie's folder (sigStore) and the id carries a short reference to it,
// <id>__tsk16__<key>. A reference magpie no longer has reads as no
// signature, as a shortened id does.

// unsignCalls takes the signatures off a parsed request's call ids: a tool
// call keeps its own id and has the signature as its Signature, a result
// answers that id. Messages are copied before they change.
func unsignCalls(r *Request) {
	for i, m := range r.Messages {
		var parts []ir.Part
		for j, p := range m.Parts {
			switch p.Kind {
			case ir.ToolCall:
				id, sig := wire.UnsignedID(p.ID)
				if sig == "" {
					continue
				}
				p.ID = id
				if p.Signature == "" {
					p.Signature = sig
				}
			case ir.ToolResult:
				id, sig := wire.UnsignedID(p.CallID)
				if sig == "" {
					continue
				}
				p.CallID = id
			default:
				continue
			}
			if parts == nil {
				parts = slices.Clone(m.Parts)
			}
			parts[j] = p
		}
		if parts != nil {
			r.Messages[i].Parts = parts
		}
	}
}

// Gemini's signature on its text (KTextSig) has no call id to ride in. A
// Chat client is given it as an entry of the reply's reasoning_details,
// the field OpenRouter's clients keep and send back with the turn (pi-ai's
// openai-completions keeps the list and replays it for the same model; it
// never reads extra_content): an encrypted entry whose data is magpie's
// mark, as wire.SignedID writes it after an id, so it refers to the kept
// signature rather than carrying several KB of it. Read back (readChat),
// it goes on the turn's text, and to Gemini as that text's
// thoughtSignature. data without the mark (OpenRouter's own, another
// gateway's) is no signature of magpie's and is never sent to Google. A
// thought part's signature isn't carried: magpie never sends thinking
// back to Google with one, and Gemini 3 signs the last part, a text or a
// call, not the thought before it.

// chatCallSignatures is a Chat request relayed as it is to provider by
// with the signatures off its call ids: for Gemini (gemini) each call has
// its own in extra_content, or skip_thought_signature_validator in a turn
// with none; for another upstream the ids are only the calls' own again,
// a call it signed itself (signerOf) with its signature in extra_content.
// A signature another provider gave (foreignSignature) goes to none, nor
// does any when keep is false (signatureRefused: asked again without).
// A text's signature magpie gave in reasoning_details (wire.TextSigDetail) goes
// to no upstream: Google's OpenAI-compatible API documents no place for
// one, and to any other it is no reasoning of its own.
func chatCallSignatures(body []byte, gemini bool, by string, keep bool) []byte {
	signed := fastjson.BodyHas(body, wire.SigMark)
	if !signed && !(gemini && fastjson.BodyHas(body, `"tool_calls"`)) {
		return body
	}
	return wire.EditMessages(body, []string{"tool_calls", "tool_call_id", "reasoning_details"}, func(m map[string]json.RawMessage) bool {
		changed := false
		if raw, ok := m["reasoning_details"]; ok {
			if rest, had := wire.WithoutSigCarriers(raw); had {
				if rest == nil {
					delete(m, "reasoning_details")
				} else {
					m["reasoning_details"] = rest
				}
				changed = true
			}
		}
		if raw, ok := m["tool_call_id"]; ok {
			var id string
			if json.Unmarshal(raw, &id) == nil {
				if own, sig := wire.UnsignedID(id); sig != "" {
					m["tool_call_id"], _ = fastjson.MarshalPlain(own)
					changed = true
				}
			}
		}
		var calls []map[string]json.RawMessage
		if fastjson.DecodeView(m["tool_calls"], &calls) != nil || len(calls) == 0 {
			return changed
		}
		sigs := make([]string, len(calls))
		signedStep := false
		for i, c := range calls {
			var id string
			json.Unmarshal(c["id"], &id)
			own, sig := wire.UnsignedID(id)
			if sig != "" {
				c["id"], _ = fastjson.MarshalPlain(own)
				changed = true
			}
			if s := wire.GoogleSignature(c["extra_content"]); s != "" {
				sig = s
			}
			if sig != "" && (!keep || foreignSignature(sig, by)) {
				// another provider's, or one turned away: the call goes
				// as one this provider didn't sign
				sig = ""
				if wire.GoogleSignature(c["extra_content"]) != "" {
					delete(c, "extra_content")
					changed = true
				}
			}
			sigs[i] = sig
			signedStep = signedStep || sig != ""
		}
		if !gemini {
			// another upstream: a signature it gave itself, in
			// extra_content, as a relay serving Gemini on a host of its
			// own does (Mamba_asr on X), goes back to it there
			for i, c := range calls {
				sig := sigs[i]
				if sig == "" || wire.GoogleSignature(c["extra_content"]) == sig || signerOf(sig) != by {
					continue
				}
				c["extra_content"], _ = fastjson.MarshalPlain(wire.GoogleExtra(sig))
				changed = true
			}
		} else {
			for i, c := range calls {
				sig := sigs[i]
				if sig == "" && signedStep {
					continue // a later call of a signed step: Gemini signs the first
				}
				if sig == "" {
					sig = wire.GeminiSkipSignature
				}
				if wire.GoogleSignature(c["extra_content"]) == sig {
					continue
				}
				c["extra_content"], _ = fastjson.MarshalPlain(wire.GoogleExtra(sig))
				changed = true
			}
		}
		if changed {
			m["tool_calls"], _ = fastjson.MarshalPlain(calls)
		}
		return changed
	})
}

// sigTidy gives, in a Chat reply from Gemini relayed as it is, each tool
// call that came with a thought signature an id carrying it (wire.SignedID).
// Lines, or a whole reply, pass as they came unless one has a signature.
//
// Each signature is noted as provider by's (noteSigner). For a Gemini
// client's reply (native), which carries its signatures where Gemini
// gives them, the signatures are only noted, and the reply goes as it
// came.
type sigTidy struct {
	sse    bool
	by     string
	native bool
	buf    []byte
}

func (t *sigTidy) write(b []byte) []byte {
	if t.native {
		// the reply goes on as it comes; what it signed is read off a
		// copy, by its lines on a stream, whole at the end otherwise
		if !t.sse && len(t.buf)+len(b) > wire.NativeNoteBytes {
			t.buf, t.by = nil, ""
		}
		if t.by != "" {
			t.buf = append(t.buf, b...)
		}
		if t.sse {
			if i := bytes.LastIndexByte(t.buf, '\n'); i >= 0 {
				noteGeminiSigners(t.buf[:i+1], t.by)
				t.buf = append(t.buf[:0], t.buf[i+1:]...)
			}
		}
		return b
	}
	t.buf = append(t.buf, b...)
	if !t.sse {
		return nil
	}
	i := bytes.LastIndexByte(t.buf, '\n')
	if i < 0 {
		return nil
	}
	out := t.lines(t.buf[:i+1])
	t.buf = append(t.buf[:0], t.buf[i+1:]...)
	return out
}

func (t *sigTidy) flush() []byte {
	b := t.buf
	t.buf = nil
	if t.native {
		noteGeminiSigners(b, t.by)
		return nil
	}
	if !t.sse {
		if out, ok := signReply(b, t.by); ok {
			return out
		}
		return b
	}
	return t.lines(b)
}

func (t *sigTidy) lines(b []byte) []byte {
	if !fastjson.BodyHasBytes(b, wire.ThoughtSignatureField) {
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
		body := bytes.TrimRight(line, "\r\n")
		data, ok := bytes.CutPrefix(body, []byte("data:"))
		if !ok || !fastjson.BodyHasBytes(data, wire.ThoughtSignatureField) {
			out = append(out, line...)
			continue
		}
		nb, ok := signReply(data, t.by)
		if !ok {
			out = append(out, line...)
			continue
		}
		out = append(append(append(out, "data: "...), nb...), line[len(body):]...)
	}
	return out
}

// signReply is a chunk, or a whole reply, with the signed calls' ids
// carrying their signatures, noted as provider by's, and whether there
// was one.
func signReply(data []byte, by string) ([]byte, bool) {
	if !fastjson.BodyHasBytes(data, wire.ThoughtSignatureField) {
		return nil, false
	}
	var reply map[string]json.RawMessage
	if json.Unmarshal(data, &reply) != nil {
		return nil, false
	}
	var choices []map[string]json.RawMessage
	if json.Unmarshal(reply["choices"], &choices) != nil {
		return nil, false
	}
	changed := false
	for _, c := range choices {
		for _, k := range []string{"delta", "message"} {
			var msg map[string]json.RawMessage
			if json.Unmarshal(c[k], &msg) != nil {
				continue
			}
			var calls []map[string]json.RawMessage
			if json.Unmarshal(msg["tool_calls"], &calls) != nil {
				continue
			}
			signed := false
			for _, call := range calls {
				sig := wire.GoogleSignature(call["extra_content"])
				if sig == "" {
					continue
				}
				noteSigner(sig, by)
				var id string
				json.Unmarshal(call["id"], &id)
				if _, had := wire.UnsignedID(id); had != "" {
					continue
				}
				call["id"], _ = fastjson.MarshalPlain(wire.SignedID(id, sig))
				signed = true
			}
			if signed {
				msg["tool_calls"], _ = fastjson.MarshalPlain(calls)
				c[k], _ = fastjson.MarshalPlain(msg)
				changed = true
			}
		}
	}
	if !changed {
		return nil, false
	}
	reply["choices"], _ = fastjson.MarshalPlain(choices)
	out, err := fastjson.MarshalPlain(reply)
	if err != nil {
		return nil, false
	}
	return out, true
}

// A signature goes back only to the provider that gave it (mimi001234 on
// Discord: Pi on a group of Vertex AI and AI Studio; Vertex cooled down
// on turn 15 and AI Studio was sent Vertex's signatures, and answered
// every turn with 400 "Corrupted thought signature"). Google documents
// skip_thought_signature_validator for a function call it didn't sign
// ("when transferring history from a model that does not include thought
// signatures"), which a step's first call is given in place of another
// provider's signature; a text part's signature only helps, and goes.

// signersNoted is dec with each signature in its events noted as provider
// by's: a tool call's, which rides in its id (wire.SignedID), and a text's.
func signersNoted(dec func(string, func(ir.Event)) error, by string) func(string, func(ir.Event)) error {
	return func(data string, emit func(ir.Event)) error {
		return dec(data, func(ev ir.Event) {
			switch ev.Kind {
			case ir.KToolStart:
				if _, sig := wire.UnsignedID(ev.ID); sig != "" {
					noteSigner(sig, by)
				}
			case ir.KTextSig:
				noteSigner(ev.Text, by)
			}
			emit(ev)
		})
	}
}

// ownSignatures is req for provider by with no signature another provider
// gave on its calls and texts (foreignSignature). Messages are copied
// before they change.
func ownSignatures(req *Request, by string) *Request {
	return dropSignatures(req, func(sig string) bool { return foreignSignature(sig, by) })
}

// dropSignatures is req with the Gemini signatures drop says on its calls
// and texts taken off. Claude's signed thinking is no Gemini signature,
// and stays.
func dropSignatures(req *Request, drop func(sig string) bool) *Request {
	var msgs []ir.Message
	for i, m := range req.Messages {
		var parts []ir.Part
		for j, p := range m.Parts {
			if (p.Kind != ir.ToolCall && p.Kind != ir.Text) || p.Signature == "" || !drop(p.Signature) {
				continue
			}
			if parts == nil {
				parts = slices.Clone(m.Parts)
			}
			parts[j].Signature = ""
		}
		if parts == nil {
			continue
		}
		if msgs == nil {
			msgs = slices.Clone(req.Messages)
		}
		msgs[i].Parts = parts
	}
	if msgs == nil {
		return req
	}
	r := *req
	r.Messages = msgs
	return &r
}

// signsOwn says req, built for chat completions to provider by, carries
// a signature by gave: a relay serving Gemini under a host of its own,
// which takes back the signatures it gave (buildChat) and may turn one
// away as Google does.
func signsOwn(req *Request, by string) bool {
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.Kind == ir.ToolCall && p.Signature != "" && signerOf(p.Signature) == by {
				return true
			}
		}
	}
	return false
}

// noteGeminiSigners notes each thoughtSignature in a Gemini reply, a chunk
// or a whole one (an object, or streamGenerateContent's array of them),
// as provider by's.
func noteGeminiSigners(b []byte, by string) {
	if !fastjson.BodyHasBytes(b, wire.GeminiSignatureField) {
		return
	}
	note := func(r gjson.Result) {
		for _, c := range r.Get("candidates").Array() {
			for _, p := range c.Get("content.parts").Array() {
				noteSigner(p.Get("thoughtSignature").String(), by)
			}
		}
		for _, c := range r.Get("response.candidates").Array() {
			for _, p := range c.Get("content.parts").Array() {
				noteSigner(p.Get("thoughtSignature").String(), by)
			}
		}
	}
	all := func(r gjson.Result) {
		if r.IsArray() {
			r.ForEach(func(_, v gjson.Result) bool { note(v); return true })
		} else {
			note(r)
		}
	}
	if gjson.ValidBytes(b) {
		// a whole reply, however it is laid out
		all(gjson.ParseBytes(b))
		return
	}
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line, b = b[:i], b[i+1:]
		} else {
			b = nil
		}
		line = bytes.TrimSpace(line)
		if d, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			line = bytes.TrimSpace(d)
		}
		if !fastjson.BodyHasBytes(line, wire.GeminiSignatureField) {
			continue
		}
		all(gjson.ParseBytes(line))
	}
}

// geminiBodySignatures is a Gemini client's request relayed as it is to
// provider by with no signature another provider gave (foreignSignature),
// nor any when keep is false: a function call that had one goes waved
// through (wire.GeminiSkipSignature), a text without.
func geminiBodySignatures(body []byte, by string, keep bool) []byte {
	if !fastjson.BodyHasBytes(body, wire.GeminiSignatureField) {
		return body
	}
	var q map[string]json.RawMessage
	var contents []map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil || json.Unmarshal(q["contents"], &contents) != nil {
		return body
	}
	changed := false
	for _, c := range contents {
		var parts []map[string]json.RawMessage
		if json.Unmarshal(c["parts"], &parts) != nil {
			continue
		}
		edited := false
		for _, p := range parts {
			var sig string
			if json.Unmarshal(p["thoughtSignature"], &sig) != nil || sig == "" || sig == wire.GeminiSkipSignature {
				continue
			}
			if keep && !foreignSignature(sig, by) {
				continue
			}
			if _, call := p["functionCall"]; call {
				p["thoughtSignature"], _ = fastjson.MarshalPlain(wire.GeminiSkipSignature)
			} else {
				delete(p, "thoughtSignature")
			}
			edited = true
		}
		if edited {
			c["parts"], _ = fastjson.MarshalPlain(parts)
			changed = true
		}
	}
	if !changed {
		return body
	}
	q["contents"], _ = fastjson.MarshalPlain(contents)
	out, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return out
}

package wire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

const (
	// SigMark begins the signature in an id: __ts<n>__ for the signature's
	// own bytes, __tsr<n>__ for one that isn't canonical base64, its text.
	// Ids magpie gave before #1536 have no n (__ts__, __tsr__); they are
	// still read, with nothing to check them by.
	SigMark = "__ts"
	SigRaw  = "r"
	SigKept = "k"
	SigEnd  = "__"
)

// SignedID is a tool call's id carrying its thought signature.
func SignedID(id, sig string) string {
	if sig == "" {
		return id
	}
	if id == "" {
		id = "call_" + NewID()
	}
	if key := KeepSignature(sig); key != "" {
		return id + SigMark + SigKept + strconv.Itoa(len(key)) + SigEnd + key
	}
	kind, enc := SigRaw, base64.RawURLEncoding.EncodeToString([]byte(sig))
	if b, err := base64.StdEncoding.DecodeString(sig); err == nil && base64.StdEncoding.EncodeToString(b) == sig {
		kind, enc = "", base64.RawURLEncoding.EncodeToString(b)
	}
	return id + SigMark + kind + strconv.Itoa(len(enc)) + SigEnd + enc
}

// UnsignedID splits an id SignedID made into the call's own id and its
// signature; any other id, or one whose signature was cut short, comes
// back as it is, with no signature.
func UnsignedID(id string) (string, string) {
	for at := 1; at < len(id); {
		i := strings.Index(id[at:], SigMark)
		if i < 0 {
			break
		}
		i += at
		at = i + 1
		rest := id[i+len(SigMark):]
		raw := strings.HasPrefix(rest, SigRaw)
		if raw {
			rest = rest[len(SigRaw):]
		}
		kept := !raw && strings.HasPrefix(rest, SigKept)
		if kept {
			rest = rest[len(SigKept):]
		}
		d := 0
		for d < len(rest) && rest[d] >= '0' && rest[d] <= '9' {
			d++
		}
		enc, ok := strings.CutPrefix(rest[d:], SigEnd)
		if !ok {
			continue // not a mark: part of the call's own id
		}
		if kept && d == 0 {
			continue // a kept signature's mark always has its length
		}
		// the first mark decides: a signature cut short is none
		if d > 0 && rest[:d] != strconv.Itoa(len(enc)) {
			return id, ""
		}
		if kept {
			if sig := KeptSignature(enc); sig != "" {
				return id[:i], sig
			}
			return id, ""
		}
		b, err := base64.RawURLEncoding.DecodeString(enc)
		if err != nil || len(b) == 0 {
			return id, ""
		}
		if raw {
			return id[:i], string(b)
		}
		return id[:i], base64.StdEncoding.EncodeToString(b)
	}
	return id, ""
}

// GoogleSignature is the thought signature in a tool call's extra_content.
func GoogleSignature(extra json.RawMessage) string {
	if len(extra) == 0 {
		return ""
	}
	var v struct {
		Google struct {
			ThoughtSignature string `json:"thought_signature"`
		} `json:"google"`
	}
	json.Unmarshal(extra, &v)
	return v.Google.ThoughtSignature
}

// GoogleExtra is extra_content carrying a thought signature.
func GoogleExtra(sig string) map[string]any {
	return map[string]any{"google": map[string]any{"thought_signature": sig}}
}

// TextSigFormat is the format of a text signature's reasoning_details
// entry: OpenRouter's name for Gemini's thought signatures.
const TextSigFormat = "google-gemini-v1"

// TextSigDetail is the reasoning_details entry carrying a text's
// signature, index its place in the list.
func TextSigDetail(sig string, index int) map[string]any {
	return map[string]any{"type": "reasoning.encrypted", "data": strings.TrimPrefix(SignedID("x", sig), "x"),
		"format": TextSigFormat, "index": index}
}

// sigCarrier says whether a reasoning_details entry's data is magpie's
// mark, whether or not the signature it refers to is still kept.
func sigCarrier(data string) bool {
	return strings.HasPrefix(data, SigMark)
}

// CarriedSignature is the signature a reasoning_details entry's data
// refers to (TextSigDetail): "" for data magpie didn't write, or a
// signature it no longer has.
func CarriedSignature(data string) string {
	if !sigCarrier(data) {
		return ""
	}
	if own, sig := UnsignedID("x" + data); own == "x" {
		return sig
	}
	return ""
}

// TextSignature is the text signature a message's reasoning_details
// carries (TextSigDetail), the last if more than one.
func TextSignature(details json.RawMessage) string {
	if len(details) == 0 || !bytes.Contains(details, []byte(SigMark)) {
		return ""
	}
	var list []struct {
		Type string `json:"type"`
		Data string `json:"data"`
	}
	if json.Unmarshal(details, &list) != nil {
		return ""
	}
	sig := ""
	for _, d := range list {
		if d.Type != "reasoning.encrypted" {
			continue
		}
		if s := CarriedSignature(d.Data); s != "" {
			sig = s
		}
	}
	return sig
}

// WithoutSigCarriers is a message's reasoning_details with magpie's text
// signature entries left out, nil when none is left, and whether one was:
// they are magpie's own, and go to no upstream as they are.
func WithoutSigCarriers(details json.RawMessage) (json.RawMessage, bool) {
	if len(details) == 0 || !bytes.Contains(details, []byte(SigMark)) {
		return details, false
	}
	var list []json.RawMessage
	if json.Unmarshal(details, &list) != nil {
		return details, false
	}
	kept := list[:0:0]
	for _, raw := range list {
		var d struct {
			Type string `json:"type"`
			Data string `json:"data"`
		}
		if json.Unmarshal(raw, &d) == nil && d.Type == "reasoning.encrypted" && sigCarrier(d.Data) {
			continue
		}
		kept = append(kept, raw)
	}
	if len(kept) == len(list) {
		return details, false
	}
	if len(kept) == 0 {
		return nil, true
	}
	out, err := fastjson.MarshalPlain(kept)
	if err != nil {
		return details, false
	}
	return out, true
}

// WithoutGoogleExtra takes Gemini's signature (extra_content.google) off
// every tool call of a Chat body, for a backend that takes no google field
// (GoogleFieldsRefused, #7935).
func WithoutGoogleExtra(body []byte) []byte {
	return EditMessages(body, []string{"tool_calls"}, func(m map[string]json.RawMessage) bool {
		var calls []map[string]json.RawMessage
		if json.Unmarshal(m["tool_calls"], &calls) != nil {
			return false
		}
		changed := false
		for _, c := range calls {
			if GoogleSignature(c["extra_content"]) != "" {
				delete(c, "extra_content")
				changed = true
			}
		}
		if changed {
			m["tool_calls"], _ = fastjson.MarshalPlain(calls)
		}
		return changed
	})
}

var ThoughtSignatureField = []byte(`"thought_signature"`)

// NativeNoteBytes bounds the copy of a whole Gemini reply kept to note
// its signatures: one past it has none noted, and its signatures go back
// as before signers were kept.
const NativeNoteBytes = 8 << 20

// SignatureRefused is Google turning a signature away as one it didn't
// give: Vertex AI's 400 "Invalid thought signature.", AI Studio's 400
// "Corrupted thought signature.". It is about the request's history, not
// the account: the request is asked again without signatures, and no
// account rests for it.
var SignatureRefused = lazyre.New(`(?i)\b(invalid|corrupted) thought signature`)

// SignaturesReach says a request built for provider p on API to carries
// Gemini's signatures there: Gemini's own API (Vertex AI, AI Studio, Code
// Assist) or its OpenAI-compatible one.
func SignaturesReach(p provider.Provider, to provider.Protocol, model string) bool {
	return to == provider.Gemini || to == provider.CodeAssist || p.IsVertex() || to == provider.Chat && GeminiCompat(p.VendorHost(), model)
}

var GeminiSignatureField = []byte(`"thoughtSignature"`)

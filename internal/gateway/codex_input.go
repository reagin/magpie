package gateway

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/bridge/claudeseal"
	"github.com/yetone/magpie/internal/bridge/codexsummary"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// codexInput restores summaries magpie made. For a magpie model, it also
// replaces Codex's compaction trigger with a request to summarise the input.
// OpenAI's own models keep the trigger for their backend to handle.
func codexInput(body []byte, magpieModel bool) (_ []byte, compact bool) {
	return codexInputAs(body, magpieModel, false)
}

// codexInputAs is codexInput, the trigger kept for a magpie model too
// when native says its provider compacts natively (NativeCompaction,
// #1099): the summaries magpie made before are still restored.
func codexInputAs(body []byte, magpieModel, native bool) (_ []byte, compact bool) {
	if !fastjson.AnyInputItem(body, func(it []byte) bool { return codex.InputItemChanges(it, magpieModel, native) }) {
		return body, false
	}
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return body, false
	}
	var items []map[string]any
	if json.Unmarshal(q["input"], &items) != nil {
		return body, false
	}
	changed := false
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		switch it["type"] {
		case "compaction", "compaction_summary":
			enc, _ := it["encrypted_content"].(string)
			msg, ours := codexsummary.Message(enc)
			if !ours {
				out = append(out, it) // OpenAI's own, for OpenAI
				continue
			}
			changed = true
			if msg != nil {
				out = append(out, msg)
			}
		case "compaction_trigger":
			if !magpieModel || native {
				out = append(out, it)
				continue
			}
			changed, compact = true, true
			out = append(out, codex.UserMessage(codex.CompactPrompt))
		case "reasoning":
			// OpenAI accepts no reasoning content parts in replayed input.
			// Drop the item so its encrypted_content cannot fail there too.
			if !magpieModel {
				if content, present := it["content"]; present && content != nil {
					parts, ok := content.([]any)
					if !ok || len(parts) > 0 {
						changed = true
						continue
					}
				}
				// Nor reasoning with nothing sealed in it — another vendor's,
				// only an id (rs_…): OpenAI, which keeps nothing (store is
				// false), looks the id up and answers 404 "Item … not found".
				// Nor Claude's block magpie carried in one (claudeseal),
				// which OpenAI would refuse as invalid_encrypted_content:
				// before magpie carried it, the item had nothing sealed
				if enc, _ := it["encrypted_content"].(string); enc == "" || claudeseal.Is(enc) {
					changed = true
					continue
				}
			}
			out = append(out, it)
		default:
			out = append(out, it)
		}
	}
	if !changed {
		return body, false
	}
	if compact {
		// Responses Lite offers Codex's tools as an additional_tools input
		// item, not in tools (codex/gpt-6-astra's entry is Codex's own):
		// left in, the summary request still offered every one of them,
		// and the model could call one rather than write the summary
		// (likely WuSix's "the model wrote no summary", 3 times in a row,
		// on Discord)
		kept := out[:0]
		for _, it := range out {
			if it["type"] != additionalToolsItem {
				kept = append(kept, it)
			}
		}
		out = kept
	}
	b, _ := json.Marshal(out)
	q["input"] = b
	if compact {
		// the summary is text; a tool call would be no summary, so it
		// offers none. Otherwise it goes as Codex asks for its own summary
		// from a provider it reaches itself: "tools": [] (not left out,
		// #1511), streamed with its tool_choice — a relay in front of the
		// ChatGPT backend turns away one that isn't ("invalid codex
		// request", #292)
		q["tools"] = json.RawMessage("[]")
		q["tool_choice"] = json.RawMessage(`"auto"`)
		q["parallel_tool_calls"] = json.RawMessage("false")
		if cm, ok := codex.LocalCompactionMeta(q["client_metadata"]); ok {
			q["client_metadata"] = cm
		}
	}
	nb, err := fastjson.Marshal(q)
	if err != nil {
		return body, false
	}
	return nb, compact
}

// refusesInput is a 400 refusing a Responses request over its input: the
// error's param is the input, as OpenAI's own is for an item it can't find
// and a relay in front of it passes on with a message of its own ("bad
// response status code 400", #1044), or the error names an item by id.
func refusesInput(status int, b []byte) bool {
	if !badRequest(status) {
		return false
	}
	var e struct {
		Error struct {
			Param any `json:"param"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil {
		if p, _ := e.Error.Param.(string); p == "input" || strings.HasPrefix(p, "input[") || strings.HasPrefix(p, "input.") {
			return true
		}
	}
	return codex.UnreadableItem.Match(b)
}

// refusesReasoningText is a 400 refusing the reasoning text in a Responses
// request: the item the refusal names is reasoning with text in it.
func refusesReasoningText(status int, b, body []byte) bool {
	if !badRequest(status) {
		return false
	}
	m := codex.ReasoningContentRefusal.FindSubmatch(b)
	if m == nil {
		return false
	}
	it := gjson.GetBytes(body, "input."+string(m[1]))
	return it.Get("type").String() == "reasoning" && len(it.Get("content").Array()) > 0
}

// refusesCitationOffsets is a 400 refusing a Responses request over a
// citation that lacks the offsets OpenAI's schema wants.
func refusesCitationOffsets(status int, b []byte) bool {
	return badRequest(status) && codex.CitationOffsetRefusal.Match(b)
}

// withoutOffsetlessCitations is a Responses request without the
// output_text annotations that lack the offsets OpenAI's schema wants on
// every one, as another vendor's Responses reply wrote them (Volcengine
// Ark's url_citation, #4921): Codex stored the reply magpie relayed, and
// where that schema holds — the ChatGPT backend, OpenAI's API, a relay in
// front of them — the replay was refused whole, every turn of the thread
// with it. Such an annotation goes; the text, and a citation with its
// offsets, stay as they came.
func withoutOffsetlessCitations(body []byte) []byte {
	if !fastjson.BodyHas(body, `"annotations"`) || !fastjson.AnyInputItem(body, itemCitesWithoutOffsets) {
		return body
	}
	q, err := fastjson.RawObject(body)
	if err != nil {
		return body
	}
	items, err := fastjson.RawArray(q["input"])
	if err != nil {
		return body
	}
	changed := false
	for i, raw := range items {
		if !itemCitesWithoutOffsets(raw) {
			continue
		}
		it, err := fastjson.RawObject(raw)
		if err != nil {
			continue
		}
		parts, err := fastjson.RawArray(it["content"])
		if err != nil {
			continue
		}
		itemChanged := false
		for j, p := range parts {
			part, err := fastjson.RawObject(p)
			if err != nil || string(part["type"]) != `"output_text"` {
				continue
			}
			notes := fastjson.ElementsOf(part["annotations"])
			if notes == nil {
				continue
			}
			kept := notes[:0]
			dropped := false
			for _, a := range notes {
				if annotationLacksOffsets(a) {
					dropped = true
					continue
				}
				kept = append(kept, a)
			}
			if dropped {
				part["annotations"], _ = fastjson.MarshalPlain(kept)
				parts[j], _ = fastjson.MarshalPlain(part)
				itemChanged = true
			}
		}
		if itemChanged {
			it["content"], _ = fastjson.MarshalPlain(parts)
			items[i], _ = fastjson.MarshalPlain(it)
			changed = true
		}
	}
	if !changed {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(items)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// itemCitesWithoutOffsets is whether it, an input item, carries an
// output_text annotation without the offsets OpenAI's schema wants, read
// as the scan reads it, without decoding the conversation.
func itemCitesWithoutOffsets(it []byte) bool {
	if !fastjson.BodyHas(it, `"annotations"`) {
		return false
	}
	for _, part := range fastjson.ElementsOf(fastjson.MemberOrNil(it, "content")) {
		if typ, _ := fastjson.StringBytes(fastjson.MemberOrNil(part, "type")); string(typ) != "output_text" {
			continue
		}
		for _, a := range fastjson.ElementsOf(fastjson.MemberOrNil(part, "annotations")) {
			if annotationLacksOffsets(a) {
				return true
			}
		}
	}
	return false
}

// plainItemIDs is a Responses request whose input items' ids are of
// [A-Za-z0-9_-] only and of codex.ItemIDCap characters at most, as OpenAI takes
// them, and the rest of the request byte for byte. Another vendor's reply
// can hand the agent an item whose id has more in it — Muse Spark on
// OpenCode's reasoning id is two joined with a colon ("rs_6aca…:rs_01a1…")
// — and the agent sends it back on every later turn, after a switch too,
// where OpenAI and Copilot turn the whole request away over it (echo_ts).
// Such reasoning goes: an upstream that checks ids never made it, so its
// encrypted_content is another vendor's, which it couldn't read either.
// Reasoning of the characters they take, but longer than they take
// (Copilot's own, #4525), keeps its place, its id bound; any other item (a
// message, a call) keeps what it says, its id left out when it was long and
// may be (codex.IDOptional), bound when it was long and may not (codex.BoundItemID), or
// with each other character as "_"; a call's call_id, which its output
// names it by, stays as it was.
func plainItemIDs(body []byte) []byte {
	if !fastjson.BodyHas(body, `"id"`) {
		return body
	}
	if !fastjson.AnyInputItem(body, func(it []byte) bool {
		id, _ := fastjson.StringBytes(fastjson.MemberOrNil(it, "id"))
		return len(id) > codex.ItemIDCap || len(id) > 0 && !fastjson.SafeID(id)
	}) {
		return body
	}
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return body
	}
	var items []json.RawMessage
	if json.Unmarshal(q["input"], &items) != nil {
		return body
	}
	changed := false
	kept := items[:0:0]
	for _, raw := range items {
		var it map[string]json.RawMessage
		var typ, id string
		if json.Unmarshal(raw, &it) != nil || json.Unmarshal(it["id"], &id) != nil || id == "" ||
			len(id) <= codex.ItemIDCap && wire.SafeIDChars.MatchString(id) {
			kept = append(kept, raw)
			continue
		}
		changed = true
		// another vendor's reasoning goes; the vendor's own, only too
		// long, stays with its seal
		if json.Unmarshal(it["type"], &typ) == nil && typ == "reasoning" && !wire.SafeIDChars.MatchString(id) {
			continue
		}
		switch {
		case len(id) > codex.ItemIDCap && codex.IDOptional[typ]:
			delete(it, "id")
		case len(id) > codex.ItemIDCap:
			it["id"], _ = json.Marshal(codex.BoundItemID(id, typ))
		default:
			it["id"], _ = json.Marshal(wire.UnsafeToolID.ReplaceAllString(id, "_"))
		}
		b, err := fastjson.MarshalPlain(it)
		if err != nil {
			return body
		}
		kept = append(kept, b)
	}
	if !changed {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(kept)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// forVendor is a Responses request as Codex sends it to a provider not
// OpenAI's: without its messages' internal metadata, a call's
// encrypted_function_args, stream_options' reasoning_summary_delivery,
// configuration_update items (the last one's effort at the top instead),
// unknown historical items Codex writes as other,
// output.encrypted_content in its include,
// and the sealed output (encrypted_content) on a message or call that an
// OpenAI model wrote earlier in the conversation; and, for a summary ask
// of magpie's own (compaction, codexCompact), with its developer messages
// as the system ones they are (codex.DeveloperItemsAsSystem) — Codex's own turns
// keep the role, which a relay may be checking them by (#350, #1758).
// A relay that checks it is Codex's turned the lot away ("invalid codex
// request", #292), and Copilot the include (echo_ts). OpenAI's API and the
// ChatGPT backend get it as it came; so does anything else, byte for byte,
// when none of them is in it.
func forVendor(p provider.Provider, body []byte, compaction bool) []byte {
	if p.Account != nil && p.Account.Agent == "codex" || strings.HasSuffix(p.VendorHost(), "openai.com") {
		return body
	}
	if compaction {
		body = codex.DeveloperItemsAsSystem(body)
	}
	if !slices.ContainsFunc(codex.OpenaiOnly, func(k []byte) bool { return fastjson.BodyHasBytes(body, k) }) || !codex.ForVendorChanges(body) {
		return body
	}
	q, err := fastjson.RawObject(body)
	if err != nil {
		return body
	}
	changed := false
	// Codex's stream_options holds reasoning_summary_delivery alone; another
	// client's other options stay
	if so, err := fastjson.RawObject(q["stream_options"]); err == nil {
		if _, ok := so["reasoning_summary_delivery"]; ok {
			changed = true
			delete(so, "reasoning_summary_delivery")
			if q["stream_options"], _ = fastjson.MarshalPlain(so); len(so) == 0 {
				delete(q, "stream_options")
			}
		}
	}
	var include []string
	if fastjson.Decode(q["include"], &include) == nil && slices.Contains(include, codex.OutputReplay) {
		changed = true
		if include = slices.DeleteFunc(include, func(v string) bool { return v == codex.OutputReplay }); len(include) == 0 {
			delete(q, "include")
		} else {
			q["include"], _ = fastjson.MarshalPlain(include)
		}
	}
	if items, err := fastjson.RawArray(q["input"]); err == nil {
		updated := "" // the effort the agent changed to mid-thread
		out := items[:0]
		for _, raw := range items {
			it, err := fastjson.RawObject(raw)
			if err != nil {
				out = append(out, raw)
				continue
			}
			if string(it["type"]) == `"configuration_update"` {
				changed = true
				if e := updateEffort(raw); e != "" {
					updated = e
				}
				continue
			}
			if string(it["type"]) == `"other"` {
				changed = true
				continue
			}
			_, meta := it["internal_chat_message_metadata_passthrough"]
			_, sealed := it["encrypted_function_args"]
			_, replay := it["encrypted_content"]
			replay = replay && !codex.KeepsSeal[string(it["type"])]
			if meta || sealed || replay {
				changed = true
				delete(it, "internal_chat_message_metadata_passthrough")
				delete(it, "encrypted_function_args")
				if replay {
					delete(it, "encrypted_content")
				}
				raw, _ = fastjson.MarshalPlain(it)
			}
			out = append(out, raw)
		}
		if changed {
			q["input"], _ = fastjson.MarshalPlain(out)
		}
		// the items go, the change they made stays: at the top, which is
		// all this vendor reads
		if reasoning, err := fastjson.RawObject(q["reasoning"]); updated != "" && err == nil && reasoning != nil {
			reasoning["effort"], _ = json.Marshal(updated)
			q["reasoning"], _ = fastjson.MarshalPlain(reasoning)
		}
	}
	if !changed {
		return body
	}
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// keepsAccessPrograms says a Responses request to p goes with its top-level
// access_programs, the Cyber program a request asks the model under
// (OpenAI's Daybreak, magpie-releases#18): to the ChatGPT backend, to
// OpenAI's API, to another magpie (whose own upstream decides), and to a
// relay that takes Codex's requests as Codex sent them (CodexAsSent). Codex
// itself sends the field to nobody else: only with a ChatGPT sign-in, or an
// API key on its provider named "openai" (codex-rs cyber_access_program.rs,
// for_auth and for_provider), which is how it comes to magpie. OpenCode Go
// answers it, for DeepSeek and GLM, with a 503 "Endpoint is unavailable"
// that says nothing of the field (#3172), and no other vendor has a program
// to read in it.
func keepsAccessPrograms(p provider.Provider, in http.Header) bool {
	return p.Account != nil && p.Account.Agent == "codex" ||
		strings.HasSuffix(p.VendorHost(), "openai.com") ||
		p.IsRemoteMagpie() ||
		p.CodexAsSent && p.Account == nil && fromCodex(in)
}

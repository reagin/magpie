package codex

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/bridge/claudeseal"
	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/bridge/codexsummary"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// CodexPath is where Codex's built-in OpenAI provider reaches magpie, as its
// `openai_base_url`. Codex keeps its own sign-in and sends what it would send
// the ChatGPT backend: a request for one of its own models goes on there as
// it came, one for a magpie model (a catalog id, provider/model) is served
// like any other, and the model list is OpenAI's with magpie's added. Ending
// in /backend-api/codex keeps Codex treating it as that backend.
const CodexPath = "/backend-api/codex"

// APIBase is where a Codex signed in with an API key sends its requests;
// its model list still comes from the ChatGPT backend. A var so tests can
// point it elsewhere.
var APIBase = "https://api.openai.com/v1"

// MagpieCompaction marks a compaction item magpie made: its summary, which
// only magpie reads back (codexsummary).
const MagpieCompaction = codexsummary.Mark

var NativeSealedAgentPayload = lazyre.New(`^gAAAAA[A-Za-z0-9_-]+={0,2}$`)

// CompactPrompt and SummaryPrefix are Codex's own (Apache-2.0,
// openai/codex, prompts/templates/compact).
const CompactPrompt = `You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Be concise, structured, and focused on helping the next LLM seamlessly continue the work.`

const SummaryPrefix = codexsummary.Prefix

// SummaryUnder is a summary request (one with a compaction_trigger) over
// limit with its inline images as a note and its long tool outputs
// clipped as ItemText clips them, when that brings it to limit; any other
// body, or one still over, as it came.
func SummaryUnder(body []byte, limit int64) []byte {
	input := fastjson.GetIn(body, "input")
	if !input.IsArray() || !fastjson.AnyInputItem(body, func(item []byte) bool {
		return fastjson.GetIn(item, "type").String() == "compaction_trigger"
	}) {
		return body
	}
	const imageNote = `{"type":"input_text","text":"[Historical image omitted for compaction]"}`
	type span struct {
		start, end  int
		replacement string
	}
	var edits []span
	size := int64(len(body))
	add := func(value gjson.Result, replacement string) {
		end := value.Index + len(value.Raw)
		if len(replacement) >= len(value.Raw) || !fastjson.Located(body, value) {
			return
		}
		edits = append(edits, span{value.Index, end, replacement})
		size -= int64(len(value.Raw) - len(replacement))
	}
	validItems := true
	input.ForEach(func(_, item gjson.Result) bool {
		if !item.IsObject() {
			validItems = false
			return false
		}
		field := "content"
		switch item.Get("type").String() {
		case "function_call_output", "custom_tool_call_output":
			field = "output"
		case "", "message":
		default:
			return true
		}
		v := item.Get(field)
		if field == "output" && v.Type == gjson.String && len(v.Raw) > plainCompactMax {
			text := v.String()
			if len(text) > 4000 {
				b, _ := json.Marshal(clipMiddle(text))
				add(v, string(b))
			}
		}
		if v.IsArray() {
			v.ForEach(func(_, part gjson.Result) bool {
				if part.Get("type").String() == "input_image" && strings.HasPrefix(part.Get("image_url").Raw, `"data:image/`) {
					add(part, imageNote)
				}
				return true
			})
		}
		return true
	})
	if !validItems || size > limit || len(edits) == 0 {
		return body
	}
	out := make([]byte, 0, size)
	last := 0
	for _, e := range edits {
		out = append(out, body[last:e.start]...)
		out = append(out, e.replacement...)
		last = e.end
	}
	return append(out, body[last:]...)
}

// clipMiddle is a long tool output's first and last 2000 bytes, never
// cutting a character in half.
func clipMiddle(text string) string {
	const edge = 2000
	headEnd := edge
	for headEnd > 0 && !utf8.RuneStart(text[headEnd]) {
		headEnd--
	}
	tailStart := len(text) - edge
	for tailStart < len(text) && !utf8.RuneStart(text[tailStart]) {
		tailStart++
	}
	return text[:headEnd] + "\n…\n" + text[tailStart:]
}

// SealedTaskError is what a subagent is told whose task its lead sealed
// when nothing model names can read it. lead is the provider that
// answered the lead, "" when magpie didn't (the lead was one of Codex's
// own models) or has no record of it in the last SealerKeep. A task
// already sealed opens only where it was sealed, so the way on with it
// is said too (#1367). earlier is a provider that answered the lead's
// earlier turns but can't have sealed the task (CanSeal): the lead moved
// on to Codex's own model, whose turns magpie keeps no record of, and the
// task was sealed there (plugins#70). Each says what is sealed: the task
// itself, which fork_turns="none" doesn't change (#1855).
func SealedTaskError(model, lead, earlier string) string {
	if earlier != "" {
		return fmt.Sprintf("This subagent's task was sealed by the ChatGPT backend, which answered the agent that sent it on one of Codex's own models (a subagent of this thread put there, or the lead after a switch), and only a ChatGPT account can open it. %s can't. %s answered the lead's earlier turns, but it neither seals a task nor opens one. "+sealedTaskItself+" Set Codex's subagent model on magpie's Agents page to a model of a ChatGPT account added in magpie, or to one that isn't served by the ChatGPT backend, so subagents get tasks they can read. To go on with this task, have it spawned again from an agent that isn't on Codex's own models."+sealedWayOut(), model, earlier)
	}
	if lead != "" {
		return fmt.Sprintf("This subagent's task was sealed by the server that answered its lead (%s), and only that server can open it; %s can't. "+sealedTaskItself+" Give the subagent the lead's model, or a lead model that isn't served by the ChatGPT backend, so its subagents get a task they can read. To go on with this task, use a model on %s for the lead and the subagent, or have the lead spawn the subagent again."+sealedWayOut(), lead, model, lead)
	}
	return fmt.Sprintf("This subagent's task was sealed by the ChatGPT backend that answered its lead, and only that backend can open it: a ChatGPT account, or the Responses API provider that answered the lead. %s is neither: magpie has no record of it answering the lead in the last 30 days. "+sealedTaskItself+" Give the subagent the lead's model, or a lead model that isn't served by the ChatGPT backend, so its subagents get a task they can read. To go on with this task, use the lead's model, or have the lead spawn the subagent again."+sealedWayOut(), model)
}

// sealedWayOut is the way to subagents on any model from a lead on
// Codex's own models (#2245): "Codex subagents on any model", in Codex's
// settings on the Agents page (settings.CodexAgentsV1, #141), has the
// lead hand its subagents their tasks as text. Off, the refusal names
// it; on, a thread still sealing its tasks is on V2 all the same: begun
// before it was on, or held there by Codex's own features.multi_agent_v2.
func sealedWayOut() string {
	if settings.Shared().CodexAgentsV1 {
		return ` "Codex subagents on any model" is on in Codex's settings on magpie's Agents page, but this thread runs Codex's multi-agent V2, whose tasks are sealed: it began before the setting was turned on, or Codex's own features.multi_agent_v2 is on in its config. Start a new thread, with features.multi_agent_v2 off.`
	}
	return ` For subagents on any model while the lead is on a ChatGPT model, turn on "Codex subagents on any model" in Codex's settings on magpie's Agents page and start a new thread: the lead then hands its subagents their tasks as text.`
}

// sealedTaskItself says what a sealed task is (#1855): spawn_agent's
// message, which the backend that answered the lead returns sealed (its
// function call's encrypted_function_args), and which Codex hands the
// subagent as it came, as its NEW_TASK (codex-rs multi_agents_v2.rs
// agent_message_from_tool). fork_turns="none" leaves only the lead's
// history out of the subagent's first request; the task is still sealed.
const sealedTaskItself = `What is sealed is the task itself: the message the agent that spawned this subagent wrote in spawn_agent, which Codex hands on as the backend sealed it. fork_turns="none" keeps the lead's earlier turns out of the subagent, but not the seal on its task, so it doesn't help here.`

// CanSeal says whether the provider id names could have sealed a
// subagent's task, as sealedReader has who can open one: a ChatGPT
// account, or a provider of no sign-in serving the Responses API (a relay
// of the ChatGPT backend, #1109). One magpie can't find is taken as one
// that could.
func CanSeal(id string) bool {
	p, err := provider.Find(id)
	if err != nil || p == nil {
		return true
	}
	if p.Account != nil {
		return p.Account.Agent == "codex"
	}
	return provider.CodexMaySeal(*p)
}

// SealerKeep is how far back the usage log is read for who answered a
// lead whose answerer affinity no longer remembers (#1367).
const SealerKeep = 30 * 24 * time.Hour

// LoggedAnswer is who the usage log has answering a conversation: the
// provider, and the key or account as candidate.who names it ("" when the
// record doesn't tell).
type LoggedAnswer struct {
	Provider, Who string
	At            time.Time
}

// Only native sealed agent tasks need this guidance. Other encrypted_content
// fields (including ordinary model history) keep their existing handling.
//
// It is asked of every Responses request, up to three times, and almost
// none has an agent message. The input is walked in place (fastjson.InputItems), not
// listed, and an item is decoded only when its bytes could spell
// agent_message: the type's letters and underscore are written as they
// are or escaped as \uXXXX, so an item with neither can't have that type.
// Decoding every item cost a long Codex request about 560 KB each time.
func HasSealedAgentMessage(body []byte) bool {
	found := false
	fastjson.InputItems(body, func(raw []byte) bool {
		found = mayBeAgentMessage(raw) && SealedAgentItem(raw)
		return !found
	})
	return found
}

// mayBeAgentMessage says raw, an input item, holds agent_message as it is
// or a \u escape that could write one of its characters.
func mayBeAgentMessage(raw []byte) bool {
	return bytes.Contains(raw, agentMessageBytes) || bytes.Contains(raw, unicodeEscape)
}

var agentMessageBytes, unicodeEscape = []byte("agent_message"), []byte(`\u`)

// SealedAgentItem says raw, an input item, is an agent message with a
// native sealed payload.
func SealedAgentItem(raw []byte) bool {
	var item struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if fastjson.DecodeView(raw, &item) != nil || item.Type != "agent_message" {
		return false
	}
	for _, content := range fastjson.ElementsOf(fastjson.Trim(item.Content)) {
		var part struct {
			Type             string `json:"type"`
			EncryptedContent string `json:"encrypted_content"`
		}
		if fastjson.Decode(content, &part) == nil && part.Type == "encrypted_content" && NativeSealedAgentPayload.MatchString(part.EncryptedContent) {
			return true
		}
	}
	return false
}

// WithoutSealedMessages is a request's input with each sealed agent message
// that is not a task left out, a note in its place; ok says one was. In
// MultiAgentV2 an agent on one of Codex's own models has its send_message
// sealed by the ChatGPT backend, and Codex hands it on as encrypted_content
// under a plain header (codex-rs protocol.rs to_model_input_item: "Message
// Type: MESSAGE" for a message, NEW_TASK for a task, spawn_agent's or
// followup_task's). A lead or subagent served by a model that can't open
// it was turned away whole, though all it lost was that message: the
// sender's final result reaches its lead as text all the same (#1613). A
// task is kept, and still turned away (serve): the subagent would have
// nothing to do. An item whose header says neither is taken as a task.
func WithoutSealedMessages(body []byte) ([]byte, bool) {
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return body, false
	}
	var items []json.RawMessage
	if json.Unmarshal(q["input"], &items) != nil {
		return body, false
	}
	changed := false
	for i, raw := range items {
		if b, ok := WithoutSealedAgentMessage(raw, NativeSealedAgentPayload.MatchString); ok {
			items[i], changed = b, true
		}
	}
	if !changed {
		return body, false
	}
	var err error
	if q["input"], err = fastjson.MarshalPlain(items); err != nil {
		return body, false
	}
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body, false
	}
	return nb, true
}

// WithoutSealedAgentMessage is a single agent_message input item with each
// matching encrypted_content part replaced by an explanatory note when the
// item carries Message Type: MESSAGE (leaving NEW_TASK and unlabeled tasks
// untouched). A nil strip matches any non-empty encrypted_content.
func WithoutSealedAgentMessage(raw []byte, strip func(string) bool) ([]byte, bool) {
	var item map[string]json.RawMessage
	if json.Unmarshal(raw, &item) != nil || string(item["type"]) != `"agent_message"` {
		return nil, false
	}
	var parts []map[string]any
	if json.Unmarshal(item["content"], &parts) != nil {
		return nil, false
	}
	matches := func(c string) bool { return c != "" && (strip == nil || strip(c)) }
	message, sealed := false, false
	for _, p := range parts {
		switch p["type"] {
		case "input_text":
			t, _ := p["text"].(string)
			message = message || strings.HasPrefix(t, "Message Type: MESSAGE\n")
		case "encrypted_content":
			c, _ := p["encrypted_content"].(string)
			sealed = sealed || matches(c)
		}
	}
	if !message || !sealed {
		return nil, false
	}
	var from string
	json.Unmarshal(item["author"], &from)
	if from == "" {
		from = "another agent"
	}
	// The note goes upstream in the input, to whichever vendor serves the
	// turn (OpenAI's own on a foreign-seal retry, #7830), so it names
	// neither magpie nor a vendor: the server that sealed the message is
	// a third-party Responses provider as often as the ChatGPT backend.
	note := "[This message from " + from + " was sealed by the server that answered that agent, and only that server can open it, so it was left out here. An agent's final result still reaches the agent that spawned it as text.]"
	for j, p := range parts {
		if c, _ := p["encrypted_content"].(string); p["type"] == "encrypted_content" && matches(c) {
			parts[j] = map[string]any{"type": "input_text", "text": note}
		}
	}
	b, err := fastjson.MarshalPlain(parts)
	if err != nil {
		return nil, false
	}
	item["content"] = b
	b, err = fastjson.MarshalPlain(item)
	if err != nil {
		return nil, false
	}
	return b, true
}

// codexAccounts is what a request for one of Codex's own models is served
// as when Codex is signed in to ChatGPT and more of its accounts are on in
// magpie: the codex subscription's model (codex/<model>), which goes to the
// account Codex is signed in to and, when that one is out of its allowance
// or rate limited, on to the next — as it can't when relayed as it came.
// A gateway key held to some models or accounts (#882, #905) is served
// through it always, alone no less: the relay would spend Codex's own
// sign-in with nothing of the key asked, its accounts and its models both.
// HeldKnown is provider.CodexUsedUpKnown, which tests set.
var HeldKnown = provider.CodexUsedUpKnown

// WithModel is a request body asking for another model; a body of null
// goes as it came (it was a panic, writing into no map).
func WithModel(body []byte, model string) []byte {
	q, err := fastjson.RawObject(body)
	if err != nil || q == nil {
		return body
	}
	q["model"], _ = json.Marshal(model)
	b, err := fastjson.Marshal(q)
	if err != nil {
		return body
	}
	return b
}

// HandedOnKey carries, in a request codexFallBack hands on, what its
// agent was sent while it waited.
type HandedOnKey struct{}

// handedOnOf is what the agent of a request codexFallBack handed on was
// sent while it waited, nil for any other request.
// pickedKey marks a request whose model magpie put a provider on
// (codexAccounts' codex/<model>), the client having asked it bare.
type pickedKey struct{}

func ProviderPicked(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), pickedKey{}, true))
}

// NamedProvider is whether the client named the provider of the model it
// asked for ("claude/claude-opus-5-5", a flat or aliased spelling of one),
// rather than a bare model magpie put on a provider. A provider named so
// is the one asked: past its usage cap it goes on to its own fallbacks
// only, never to a routing group that merely has the model in it
// (Anotiaww on X).
func NamedProvider(r *http.Request, asked string) bool {
	picked, _ := r.Context().Value(pickedKey{}).(bool)
	return strings.Contains(asked, "/") && !picked
}

// Served is who a relay through codexUpstreamOn is recorded as.
// Codex's own ChatGPT sign-in is the codex account, and a compaction
// signed by another of its accounts (compactOn) is that account, so the
// account card's window counts the call. A call sent to OpenAI's API
// with Codex's key stays openai with no account. With no sign-in to
// name, or a request whose chatgpt-account-id isn't the sign-in's, it
// stays openai too, rather than a codex row that names the wrong account.
// Rows already written are not rewritten.
func Served(base string, h http.Header, on *provider.Provider) (id, account string) {
	p, ok := RelayedAccount(base, h, on)
	if !ok {
		return "openai", ""
	}
	return p.ID, p.Account.User
}

// RelayedAccount is the ChatGPT account of magpie's that a relay
// through codexUpstreamOn went out on: the one it was signed with (on),
// or Codex's own sign-in when the request names it; false for a call to
// OpenAI's API, or one signed by an account magpie doesn't have.
func RelayedAccount(base string, h http.Header, on *provider.Provider) (provider.Provider, bool) {
	if base != provider.CodexBase || APIKey(h) {
		return provider.Provider{}, false
	}
	if on != nil && on.Account != nil && on.Account.User != "" {
		return *on, true
	}
	// the token went out as Codex sent it: it is the sign-in magpie reads
	// only when it names the same ChatGPT account. A Codex in WSL, or
	// under another CODEX_HOME, signs with its own, which isn't named here
	if acct := h.Get("chatgpt-account-id"); acct != "" && acct != provider.CodexSignedInAccount() {
		return provider.Provider{}, false
	}
	p, err := provider.Find("codex")
	if err != nil || p.Account == nil || p.Account.User == "" {
		return provider.Provider{}, false
	}
	return *p, true
}

// UnreadableItem is the item a refusal names: sealed content OpenAI
// can't verify, or an id it doesn't have ("Item with id 'rs_…' not
// found"), which a relay in front of one answers in words of its own
// ("Referenced reasoning item 'rs_…' was not found or has expired",
// #3062).
var UnreadableItem = lazyre.New(`(?i)(?:encrypted content for item|item with id|referenced reasoning item) '?([A-Za-z]+_[A-Za-z0-9_-]+)'?`)

// AgentMessageRefused is the ChatGPT backend turning an agent_message
// input item away: a MultiAgentV2 item (a subagent's task, or an agent's
// message to another) that a model not running V2 doesn't take
// ("Unsupported input item: agent_message", cyberestro on X). Each plain
// one is asked again as the user's turn, as Grok's backend's same refusal
// is handled (grokAgentMessage, plugins#61).
var AgentMessageRefused = lazyre.New(`(?i)unsupported input item\s*:?\s*["']?agent_message`)

// WithoutAgentMessages is a request's input with each plain agent_message
// item rewritten as the user's message a Responses backend takes, and ok
// set when one was. A sealed, empty, or otherwise-shaped agent_message is
// left as it came: magpie reads no sealed task, and the sealed-task guard
// (HasSealedAgentMessage) still sees it. Only a plain one, whose content
// the model can read, is turned into a message.
func WithoutAgentMessages(body []byte) ([]byte, bool) {
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return body, false
	}
	var items []json.RawMessage
	if json.Unmarshal(q["input"], &items) != nil {
		return body, false
	}
	changed := false
	for i, raw := range items {
		var item map[string]any
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		msg, ok := agentMessageAsUser(item)
		if !ok {
			continue
		}
		b, err := fastjson.MarshalPlain(msg)
		if err != nil {
			continue
		}
		items[i], changed = b, true
	}
	if !changed {
		return body, false
	}
	var err error
	if q["input"], err = fastjson.MarshalPlain(items); err != nil {
		return body, false
	}
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body, false
	}
	return nb, true
}

// agentMessageAsUser is a plain Codex agent_message as the user's message a
// Responses backend takes — "From <author> to <recipient>" first, then its
// text and images as they came — true when it is one; nil, false for a
// sealed, empty, or other-shaped item, left as it came. It mirrors the Grok
// plugin's grokAgentMessage (plugins#61).
func agentMessageAsUser(item map[string]any) (map[string]any, bool) {
	if item["type"] != "agent_message" {
		return nil, false
	}
	if _, sealed := item["encrypted_content"]; sealed {
		return nil, false
	}
	parts, _ := item["content"].([]any)
	if len(parts) == 0 {
		return nil, false
	}
	for _, p := range parts {
		pm, ok := p.(map[string]any)
		if !ok {
			return nil, false
		}
		if _, sealed := pm["encrypted_content"]; sealed {
			return nil, false
		}
		_, isText := pm["text"].(string)
		_, isURL := pm["image_url"].(string)
		if !(pm["type"] == "input_text" && isText || pm["type"] == "input_image" && isURL) {
			return nil, false
		}
	}
	from, _ := item["author"].(string)
	to, _ := item["recipient"].(string)
	header := ""
	switch {
	case from != "" && to != "":
		header = "From " + from + " to " + to
	case from != "":
		header = "From " + from
	case to != "":
		header = "To " + to
	}
	content := parts
	if header != "" {
		content = append([]any{map[string]any{"type": "input_text", "text": header + "\n\n"}}, parts...)
	}
	return map[string]any{"type": "message", "role": "user", "content": content}, true
}

// WithoutItem is a Responses request without the input item of this id.
// A compaction of magpie's own (cmp_magpie_…, hey_boyce on X: one that
// reached OpenAI as it was written) goes as the summary it holds, so
// the turn keeps what came before.
func WithoutItem(body []byte, id string) ([]byte, bool) {
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return nil, false
	}
	var items []json.RawMessage
	if json.Unmarshal(q["input"], &items) != nil {
		return nil, false
	}
	kept, found := items[:0:0], false
	for _, it := range items {
		var t struct {
			ID        string `json:"id"`
			Type      string `json:"type"`
			Encrypted string `json:"encrypted_content"`
		}
		if json.Unmarshal(it, &t) == nil && t.ID == id {
			found = true
			if t.Type == "compaction" {
				if msg, ours := codexsummary.Message(t.Encrypted); ours && msg != nil {
					if b, err := json.Marshal(msg); err == nil {
						kept = append(kept, b)
					}
				}
			}
			continue
		}
		kept = append(kept, it)
	}
	if !found {
		return nil, false
	}
	q["input"], _ = json.Marshal(kept)
	b, err := fastjson.Marshal(q)
	return b, err == nil
}

// KeyRefused says why a model of Codex's own failed with 401: what
// OpenAI said, and what to do about it.
func KeyRefused(msg []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	said := strings.TrimSpace(string(msg))
	if json.Unmarshal(msg, &e) == nil && e.Error.Message != "" {
		said = e.Error.Message
	}
	return "OpenAI refused the API key Codex is signed in with (" + said + "). " +
		"This is one of Codex's own models, which goes to OpenAI with Codex's own sign-in: " +
		"pick one of magpie's models in Codex (provider/model, or set it in magpie's Agents view), " +
		"or sign Codex in with ChatGPT, or with an OpenAI API key"
}

// DroppedUnanswered says whether err, a request's that got no reply, is
// one that may pass when asked again: the connection closed or reset
// before a byte of a reply, or couldn't be made. Not the caller gone, nor
// a wait for the reply that ran out, which a second try would wait out
// again.
func DroppedUnanswered(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ne interface{ Timeout() bool }
	return !errors.As(err, &ne) || !ne.Timeout()
}

// Unreached says why a model of Codex's own failed with 502: OpenAI,
// where it goes with Codex's own sign-in, couldn't be reached — often from
// a Codex whose only sign-in is a relay's key, whose own models it still
// lists (#322) — and what to do about it.
func Unreached(model string, err error) string {
	return "OpenAI can't be reached (" + err.Error() + "). " + model + " is one of Codex's own models, " +
		"which goes to OpenAI with Codex's own sign-in: pick one of magpie's models in Codex " +
		"(provider/model, or set it in magpie's Agents view), or let Codex reach OpenAI"
}

// FailedEmpty says why a model of Codex's own failed when OpenAI gave
// an error status and nothing else: where it went, and what to do — a
// Codex left on its own model while magpie's Agents view picked another
// for it sends the turn to OpenAI, not to that one (#409).
func FailedEmpty(model, status string) string {
	return "OpenAI answered " + status + " and said nothing more. " + model + " is one of Codex's own models, " +
		"which goes to OpenAI with Codex's own sign-in, not to a provider in magpie: pick one of magpie's models in Codex " +
		"(provider/model, or set it in magpie's Agents view), or try again later"
}

// Who names who a request relayed to OpenAI went to: Codex's own
// sign-in, its API key, or one of magpie's ChatGPT accounts (on).
func Who(base string, on *provider.Provider) string {
	switch {
	case on != nil && on.Account != nil && on.Account.User != "":
		return "OpenAI (" + on.AccountShown(on.Account.User) + ")"
	case base == APIBase:
		return "OpenAI's API"
	}
	return "OpenAI"
}

// APIKey reports whether Codex signed in with an API key rather than a
// ChatGPT account.
func APIKey(h http.Header) bool {
	return strings.HasPrefix(strings.TrimPrefix(h.Get("Authorization"), "Bearer "), "sk-")
}

func HopHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Keep-Alive", "Proxy-Connection", "Transfer-Encoding", "Upgrade", "Te", "Trailer", "Content-Length":
		return true
	}
	return false
}

// CodexHeader is one of the headers Codex tells the ChatGPT backend about
// a request by, which go on with it when a pool account signs it as they
// do when Codex's own sign-in does (codexUpstream): x-openai-subagent (a
// guardian review, a thread's title, memories, a compaction…), the turn's
// x-codex-turn-metadata, its installation, window and parent thread, and
// the session. Never a sign-in: the account's own goes in its place, and
// Codex's device attestation is its own sign-in's. Nor what holds for
// Codex's own account alone: x-openai-codex-luna-reserve, which says its
// plan's allowance is used up (another account's may not be),
// x-codex-turn-state, the backend's routing of the turn for that account,
// and x-openai-account-routing-override, the data residency of its
// workspace (codex-rs sends it for "us" and "us_cr"), which a pool
// account's workspace may not have (#9325).
func CodexHeader(k string) bool {
	k = strings.ToLower(k)
	if strings.Contains(k, "authorization") || k == "x-oai-attestation" ||
		k == "x-openai-codex-luna-reserve" || k == "x-codex-turn-state" ||
		k == "x-openai-account-routing-override" {
		return false
	}
	switch k {
	case "session-id", "thread-id", "session_id", "conversation_id", "x-client-request-id", "version":
		return true
	}
	return strings.HasPrefix(k, "x-openai-") || strings.HasPrefix(k, "x-codex-")
}

// ThreadSource is the source Codex's turn metadata gives the thread a call
// was made on, when that isn't the user's conversation or a subagent's
// (which x-openai-subagent names): a feature's own thread, as Codex's
// ThreadSource has it — "thread_title", "guardian_review",
// "memory_consolidation".
func ThreadSource(meta string) string {
	if !strings.Contains(meta, "thread_source") {
		return ""
	}
	var m struct {
		Source string `json:"thread_source"`
	}
	if json.Unmarshal([]byte(meta), &m) != nil {
		return ""
	}
	switch s := strings.TrimSpace(m.Source); s {
	case "", "user", "subagent":
		return ""
	default:
		return s
	}
}

// ModelsWait is how long the ChatGPT backend is given for its model
// list. Codex gives the whole request 5 s (MODELS_REFRESH_TIMEOUT in its
// models endpoint) and then keeps the list it was built with, magpie's
// models nowhere in it; a backend slow to answer, or not reachable at all
// on a network that drops chatgpt.com's packets rather than refusing
// them, held magpie's answer past that (#539). A var so tests can say.
var ModelsWait = 3 * time.Second

// ListFor is how long the backend's list is handed out again without
// asking it; past that it is still handed out at once while it is asked
// again (#3734). A var so tests can say.
var ListFor = time.Minute

// ListFetch bounds one ask of the backend, which goes on past
// ModelsWait for the callers after.
const ListFetch = 30 * time.Second

// Lists is the backend's last list for each sign-in. Twenty Codex
// app-servers asked it at once, each on its own and each given up at
// ModelsWait, so a backend slower than that never got a list through
// and Codex fell back to its own metadata, without tool_search for
// magpie's groups, and inlined every Apps tool: ~500K tokens a turn
// (#3734, 1,906 timeouts in a day).
var Lists = struct {
	sync.Mutex
	At map[string]*Listed
	// asking is the asks going, for tests to wait on
	Asking sync.WaitGroup
}{At: map[string]*Listed{}}

type Listed struct {
	Body []byte // the list as the backend said it, nil for none yet
	Etag string
	Got  time.Time
	// deny is a 401 or 403 the last ask got, Codex's to see
	Deny     *http.Response
	DenyBody []byte
	// asked is closed when the ask going ends; nil when none is
	Asked chan struct{}
}

// ListKey is whose list it is: the backend's, the account's (a
// token renewed is the same account), the version Codex says.
func ListKey(r *http.Request) string {
	who := r.Header.Get("chatgpt-account-id")
	if who == "" {
		who = r.Header.Get("Authorization")
	}
	return provider.CodexBase + "\x00" + who + "\x00" + r.URL.RawQuery
}

// ListAuth keeps the client's ChatGPT sign-in apart from the gateway
// key identifyCaller replaces with its internal token (#5197).
type ListAuth struct{}

// ModelsEtag is the X-Models-Etag of a backend reply as Codex should read
// it: with magpie's models in it, as the list's own ETag has them, so a
// change to either has Codex ask for the list again.
func ModelsEtag(h http.Header) {
	if v := h.Get("X-Models-Etag"); v != "" {
		h.Set("X-Models-Etag", codexcat.WithTag(v, ListTag()))
	}
}

// CatalogReply marks a request whose reply's X-Models-Etag is
// magpie's model list's, above a vendor's passed one.
type CatalogReply struct{}

// CachedListEtag is the backend's tag for r's sign-in and client
// version's last model list, or "" when none is cached. A turn on a
// magpie model has no ChatGPT reply headers to carry it, and this never
// asks the backend for a list (#7129).
func CachedListEtag(r *http.Request) string {
	lookup := *r
	if auth, kept := r.Context().Value(ListAuth{}).(string); kept {
		if auth == "" {
			return ""
		}
		lookup.Header = r.Header.Clone()
		lookup.Header.Set("Authorization", auth)
	}
	u := *r.URL
	lookup.URL = &u
	q := url.Values{}
	if version := r.Header.Get("Version"); version != "" {
		q.Set("client_version", version)
	}
	u.RawQuery = q.Encode()
	Lists.Lock()
	defer Lists.Unlock()
	if e := Lists.At[ListKey(&lookup)]; e != nil && e.Body != nil {
		return e.Etag
	}
	return ""
}

// ListTag is the tag of the list codexModels hands out now.
func ListTag() string {
	// with the models Codex used, which codexcat.Fit brings to the top
	tag := provider.CodexListTag()
	if used := usage.CodexUsed(); len(used) > 0 {
		tag += "." + codexcat.UsedTag(used)
	}
	return tag
}

// InputItemChanges reports whether codexInputAs would put another in
// the place of it, an input item, or leave it out: read as the rewrite
// reads it (a map[string]any), without decoding the conversation.
func InputItemChanges(it []byte, magpieModel, native bool) bool {
	typ, _ := fastjson.StringBytes(fastjson.MemberOrNil(it, "type"))
	switch {
	case string(typ) == "compaction" || string(typ) == "compaction_summary":
		enc, _ := fastjson.StringBytes(fastjson.MemberOrNil(it, "encrypted_content"))
		return fastjson.HasPrefix(enc, MagpieCompaction)
	case string(typ) == "compaction_trigger":
		return magpieModel && !native
	case string(typ) == "reasoning":
		if magpieModel {
			return false
		}
		if c := fastjson.MemberOrNil(it, "content"); c != nil && string(c) != "null" {
			if c[0] != '[' {
				return true
			}
			empty := true
			fastjson.EachElement(c, func([]byte) bool { empty = false; return false })
			if !empty {
				return true
			}
		}
		enc, _ := fastjson.StringBytes(fastjson.MemberOrNil(it, "encrypted_content"))
		return len(enc) == 0 || fastjson.HasPrefix(enc, claudeseal.Mark)
	}
	return false
}

// TurnMetadataHeader is where Codex says what a request is for, as it does
// in client_metadata's x-codex-turn-metadata too.
const TurnMetadataHeader = "X-Codex-Turn-Metadata"

// LocalCompactionTurn is Codex's turn metadata for a compaction magpie
// summarises itself, as Codex says it of the summary it asks a provider
// for: compaction.implementation "responses", not the remote
// "responses_compaction_v2" Codex named when it sent a compaction_trigger
// (Codex 0.162.1 under a provider named "OpenAI" and under another, both
// captured). The trigger is gone from what magpie sends, so the request
// said remote compaction and carried none, a shape Codex itself never
// sends. A relay that only takes Codex's own requests refused magpie's
// compaction with "invalid codex request" (#2352, #1171). Everything
// else stays byte for byte; false when there's nothing to change.
func LocalCompactionTurn(meta string) (string, bool) {
	if !strings.Contains(meta, `"compaction"`) {
		return meta, false
	}
	var m struct {
		Compaction *struct {
			Implementation *string `json:"implementation"`
		} `json:"compaction"`
	}
	if json.Unmarshal([]byte(meta), &m) != nil || m.Compaction == nil || m.Compaction.Implementation == nil {
		return meta, false
	}
	impl := *m.Compaction.Implementation
	if impl == "responses" {
		return meta, false
	}
	was, _ := json.Marshal(impl)
	old := `"implementation":` + string(was)
	if strings.Count(meta, old) != 1 {
		return meta, false
	}
	return strings.Replace(meta, old, `"implementation":"responses"`, 1), true
}

// PreviousModelCompaction is whether a compaction is the one Codex runs
// before a turn on another model, on the model the thread was on: a
// switch to a model with a smaller window (compaction.reason
// "model_downshift") or of another compaction hash ("comp_hash_changed"),
// the only places Codex names either (codex-rs core/src/session/turn.rs,
// maybe_run_previous_model_inline_compact). When it fails Codex asks the
// turn's own model instead, but only under its provider named "OpenAI"
// (compact_model_fallback.rs); under magpie's, the provider Codex has
// while its sign-in is used up (codex.out), the failure is the turn's,
// and every turn of the thread asks the old model again.
func PreviousModelCompaction(r *http.Request, body []byte) bool {
	meta := r.Header.Get(TurnMetadataHeader)
	if meta == "" {
		meta = gjson.GetBytes(body, "client_metadata.x-codex-turn-metadata").Str
	}
	if !strings.Contains(meta, `"compaction"`) {
		return false
	}
	switch gjson.Get(meta, "compaction.reason").Str {
	case "model_downshift", "comp_hash_changed":
		return true
	}
	return false
}

// LocalCompactionMeta is a request's client_metadata with its
// x-codex-turn-metadata made LocalCompactionTurn's.
func LocalCompactionMeta(raw json.RawMessage) (json.RawMessage, bool) {
	var cm map[string]json.RawMessage
	var meta string
	if json.Unmarshal(raw, &cm) != nil || json.Unmarshal(cm["x-codex-turn-metadata"], &meta) != nil {
		return raw, false
	}
	turn, ok := LocalCompactionTurn(meta)
	if !ok {
		return raw, false
	}
	cm["x-codex-turn-metadata"], _ = fastjson.MarshalPlain(turn)
	out, err := fastjson.MarshalPlain(cm)
	if err != nil {
		return raw, false
	}
	return out, true
}

// BareReasoningRefused is how unfit remembers a provider turning away, for
// model, reasoning items with nothing sealed in them (WithoutBareReasoning).
func BareReasoningRefused(model string) string { return "bare reasoning\x00" + model }

// WithoutBareReasoning is a Responses request without the reasoning items
// that have nothing sealed in them, where store isn't true: an id and a
// summary only, as magpie gives Codex in a translated reply (rs_ and
// newID). OpenAI's API and Azure OpenAI's look such an item up among the
// items they stored, and with store false they stored none, so the whole
// request goes back 400 "Item with id 'rs_…' not found" (#1008); its
// summary was the model's notes to itself, which no model reads back.
func WithoutBareReasoning(body []byte) []byte {
	if !fastjson.BodyHas(body, `"reasoning"`) || !fastjson.AnyInputItem(body, func(it []byte) bool {
		r := reasoningOf(it)
		return r.typeOK && r.encOK && r.reasoning && !r.sealed
	}) {
		return body
	}
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return body
	}
	var store bool
	if json.Unmarshal(q["store"], &store) == nil && store {
		return body
	}
	var items []json.RawMessage
	if json.Unmarshal(q["input"], &items) != nil {
		return body
	}
	kept := items[:0:0]
	for _, it := range items {
		var t struct {
			Type string `json:"type"`
			Enc  string `json:"encrypted_content"`
		}
		if json.Unmarshal(it, &t) == nil && t.Type == "reasoning" && t.Enc == "" {
			continue
		}
		kept = append(kept, it)
	}
	if len(kept) == len(items) {
		return body
	}
	q["input"], _ = fastjson.Marshal(kept)
	b, err := fastjson.Marshal(q)
	if err != nil {
		return body
	}
	return b
}

// reasoningLook is what decoding an input item into the structs the
// reasoning rewrites read it by gives: its type is reasoning, something
// is sealed in it, it has its text; and whether a decode of its type
// beside each other field succeeds.
type reasoningLook struct {
	reasoning, sealed, text  bool
	typeOK, encOK, contentOK bool
}

// reasoningOf is reasoningLook of it, an input item. Its keys are matched
// as encoding/json matches a field's name (bytes.EqualFold), the last one
// standing. A plain item is read where it lies, nothing decoded; one with
// a key escaped or past ASCII, a type that is, or a null where a field
// is, is decoded.
func reasoningOf(it []byte) reasoningLook {
	if len(it) == 0 {
		return reasoningLook{}
	}
	switch it[0] {
	case 'n':
		return reasoningLook{typeOK: true, encOK: true, contentOK: true}
	case '{':
	default:
		return reasoningLook{}
	}
	r := reasoningLook{typeOK: true, encOK: true, contentOK: true}
	slow := false
	fastjson.EachMember(it, func(k, v []byte) bool {
		name := k[1 : len(k)-1]
		if !fastjson.PlainASCII(name) {
			slow = true
			return false
		}
		field := bytes.EqualFold(name, []byte("type")) || bytes.EqualFold(name, []byte("encrypted_content")) || bytes.EqualFold(name, []byte("content"))
		if field && v[0] == 'n' {
			slow = true
			return false
		}
		switch {
		case bytes.EqualFold(name, []byte("type")):
			if v[0] != '"' {
				r.typeOK = false
				return true
			}
			typ := v[1 : len(v)-1]
			if !fastjson.PlainASCII(typ) {
				slow = true
				return false
			}
			r.reasoning = string(typ) == "reasoning"
		case bytes.EqualFold(name, []byte("encrypted_content")):
			r.encOK = r.encOK && v[0] == '"'
			r.sealed = len(v) > 2
		case bytes.EqualFold(name, []byte("content")):
			r.contentOK = r.contentOK && v[0] == '['
			r.text = false
			fastjson.EachElement(v, func([]byte) bool { r.text = true; return false })
		}
		return true
	})
	if !slow {
		return r
	}
	var te struct {
		Type string `json:"type"`
		Enc  string `json:"encrypted_content"`
	}
	var tc struct {
		Type    string            `json:"type"`
		Content []json.RawMessage `json:"content"`
	}
	errE, errC := fastjson.Decode(it, &te), fastjson.Decode(it, &tc)
	var tt struct {
		Type string `json:"type"`
	}
	errT := fastjson.Decode(it, &tt)
	return reasoningLook{reasoning: tt.Type == "reasoning", sealed: te.Enc != "", text: len(tc.Content) > 0,
		typeOK: errT == nil, encOK: errE == nil, contentOK: errC == nil}
}

// ReasoningTextRefused is how unfit remembers a provider turning away, for
// model, reasoning items with their text in them (WithoutReasoningText).
func ReasoningTextRefused(model string) string { return "reasoning text\x00" + model }

// ReasoningContentRefusal is OpenAI's refusal of a reasoning item with its
// text in it, naming the item: "Invalid 'input[1].content': array too
// long. Expected an array with maximum length 0, but got an array with
// length 1 instead." (the ChatGPT backend's; a relay's may word the rest
// otherwise, #1411)
var ReasoningContentRefusal = lazyre.New(`input\[(\d+)\]\.content'?:? array too long`)

// WithoutReasoningText is a Responses request without the reasoning items
// that carry their text (content parts), as another vendor's model wrote
// them: DeepSeek's, which a routing group handed Codex with its own
// encrypted_content beside the text. OpenAI's API, the ChatGPT backend and
// a relay in front of them take a reasoning item's content only empty, and
// turn the whole request away over one (#1411); its seal is no more theirs
// than its text, so the item goes, as codexInput leaves it out for one of
// Codex's own models.
func WithoutReasoningText(body []byte) []byte {
	if !fastjson.BodyHas(body, `"reasoning"`) || !fastjson.AnyInputItem(body, func(it []byte) bool {
		r := reasoningOf(it)
		return r.typeOK && r.contentOK && r.reasoning && r.text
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
	kept := items[:0:0]
	for _, it := range items {
		var t struct {
			Type    string            `json:"type"`
			Content []json.RawMessage `json:"content"`
		}
		if json.Unmarshal(it, &t) == nil && t.Type == "reasoning" && len(t.Content) > 0 {
			continue
		}
		kept = append(kept, it)
	}
	if len(kept) == len(items) {
		return body
	}
	q["input"], _ = fastjson.Marshal(kept)
	b, err := fastjson.Marshal(q)
	if err != nil {
		return body
	}
	return b
}

// CitationOffsetRefused is how unfit remembers a provider turning away,
// for model, a citation without the offsets OpenAI's schema wants
// (withoutOffsetlessCitations).
func CitationOffsetRefused(model string) string { return "citation offsets\x00" + model }

// CitationOffsetRefusal is the ChatGPT backend's refusal of an annotation
// the offsets its schema wants are missing from, as a relay in front of
// it passes it on: "Invalid response.create payload: Missing required
// parameter: 'input[221].content[0].annotations[0].start_index'."
// (#4921)
var CitationOffsetRefusal = lazyre.New(`input\[\d+\]\.content\[\d+\]\.annotations\[\d+\]\.(?:start|end)_index`)

// OpenaiItemPrefix is the id prefix OpenAI takes for each kind of call item
// a vendor's reply may have handed Codex with another: magpie, or the
// vendor, gave a tool search's and a custom tool's call a function_call's
// id (fc_…), and Codex hands the item back on every later turn. OpenAI's
// own models and the ChatGPT backend turn the whole request away ("Invalid
// 'input[98].id': 'fc_…'. Expected an ID that begins with 'tsc'", "…with
// 'ctc'"), Codex's compaction with it.
var OpenaiItemPrefix = map[string]string{
	"tool_search_call": "tsc_",
	"custom_tool_call": "ctc_",
}

// CallItemIDs is a Responses request whose call items have ids OpenAI
// takes (OpenaiItemPrefix): fc_X goes as tsc_X or ctc_X, the call_id the
// call's output names it by as it was, and the rest of the request byte
// for byte.
func CallItemIDs(body []byte) []byte {
	if !fastjson.BodyHas(body, `"tool_search_call"`) && !fastjson.BodyHas(body, `"custom_tool_call"`) {
		return body
	}
	if !fastjson.AnyInputItem(body, func(it []byte) bool {
		typ, _ := fastjson.StringBytes(fastjson.MemberOrNil(it, "type"))
		prefix := OpenaiItemPrefix[string(typ)]
		id, _ := fastjson.StringBytes(fastjson.MemberOrNil(it, "id"))
		return prefix != "" && len(id) > 0 && !fastjson.HasPrefix(id, prefix)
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
	for i, raw := range items {
		var it map[string]json.RawMessage
		var typ, id string
		if json.Unmarshal(raw, &it) != nil || json.Unmarshal(it["type"], &typ) != nil {
			continue
		}
		prefix := OpenaiItemPrefix[typ]
		if prefix == "" || json.Unmarshal(it["id"], &id) != nil || id == "" || strings.HasPrefix(id, prefix) {
			continue
		}
		if _, rest, ok := strings.Cut(id, "_"); ok && rest != "" {
			id = prefix + rest
		} else {
			id = prefix + id
		}
		it["id"], _ = json.Marshal(id)
		if b, err := fastjson.MarshalPlain(it); err == nil {
			items[i], changed = b, true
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

// ItemIDRefusal is OpenAI's refusal of an input item whose id has a
// character other than [A-Za-z0-9_-], which Copilot passes on as it is
// (echo_ts, Codex moved from Muse Spark on OpenCode to GPT on Copilot):
// "Invalid 'input[1].id': 'rs_6aca2fc7533c979d5f0e4f7a:rs_01a125caa544754e9a3c70080100b009'.
// Expected an ID that contains letters, numbers, underscores, or dashes,
// but this value contained additional characters."
// or one longer than the 64 an id may have (isnine's 420, #4525,
// ghjkllasdf-fake's 444, #4527, JaxWeng's 428, #5812), which a relay
// that checks as OpenAI does turns the whole turn away over — "string
// too long. Expected a string with maximum length 64, but got a string
// with length 428 instead." — and, the tail being the character
// refusal's alone, every turn of the session after it the same way.
// A call_id over the 64 is refused in the same words under
// 'input[n].call_id' ("got a string with length 87", IotXws97689 on X),
// which BoundCallIDs mends as plainItemIDs mends an id.
// It is the tail within 1000 characters of the head: the regexp
// .{0,1000}? it was unrolled to 88kB of program, held from start to exit.
func ItemIDRefusal(b []byte) bool {
	for _, at := range itemIDRefusalHead.FindAllIndex(b, -1) {
		rest, end := b[at[1]:], 0
		for n := 0; n < 1000 && end < len(rest); n++ {
			_, w := utf8.DecodeRune(rest[end:])
			end += w
		}
		for _, tail := range itemIDRefusalTails {
			if bytes.Contains(rest[:min(len(rest), end+len(tail))], tail) {
				return true
			}
		}
	}
	return false
}

var itemIDRefusalHead = lazyre.New(`Invalid 'input\[\d+\]\.(?:call_)?id'`)

// itemIDRefusalTails are the tails an item id refusal words itself in:
// the id had a character OpenAI's don't have, or was longer than they
// take. The length tail is OpenAI's own for a string over its schema's
// bound, which the head's input[n].id and input[n].call_id hold to ids
// alone.
var itemIDRefusalTails = [][]byte{
	[]byte("Expected an ID that contains letters, numbers, underscores, or dashes"),
	[]byte("Expected a string with maximum length"),
}

// ItemIDsRefused is how unfit remembers a provider turning away, for
// model, an input item id with another character in it (plainItemIDs).
func ItemIDsRefused(model string) string { return "item ids\x00" + model }

// ValidatesItemIDs reports whether p checks a Responses input item's id
// as OpenAI does, without having to be told by a refusal: OpenAI's API,
// Azure OpenAI's, the ChatGPT backend behind a Codex sign-in, and Copilot's
// /responses in front of them.
func ValidatesItemIDs(p provider.Provider) bool {
	return strings.HasSuffix(p.VendorHost(), "openai.com") || p.IsAzure() ||
		p.Account != nil && (p.Account.Agent == "codex" || p.Account.Agent == "copilot")
}

// ItemIDCap is the most characters an input item's id may have: OpenAI's
// API, the ChatGPT backend, and Copilot's /responses in front of them turn
// a longer one away — "Invalid 'input[1].id': string too long. Expected a
// string with maximum length 64, but got a string with length 420
// instead" (isnine, #4525; ghjkllasdf-fake's 444 alike, #4527: Copilot
// gives its items ids hundreds of characters long, and Codex carries each
// one back on every later turn). A call's call_id is another field's to
// bound, as BoundCallID does.
const ItemIDCap = 64

// BoundItemID is id, of at most ItemIDCap characters, as an upstream that
// checks item ids takes it: one longer goes as its kind's prefix and the
// sha256 of the whole of it, cut to fit. The kind comes from typ
// (ItemKindPrefix, OpenaiItemPrefix's for a call), and only an item of another
// kind takes a prefix from its id: Copilot's own ids can be opaque, + and
// / in them and no prefix at the front, and a bare digest passed the
// length and the characters and still had the whole request turned away
// with an empty "invalid_request_body" (#5266). The same id goes to the
// same shorter one every turn, and no two ids land on one (a plain cut
// could: ids of a vendor can begin alike).
func BoundItemID(id, typ string) string {
	sum := sha256.Sum256([]byte(id))
	digest := hex.EncodeToString(sum[:])
	prefix := OpenaiItemPrefix[typ]
	if prefix == "" {
		prefix = ItemKindPrefix[typ]
	}
	if prefix == "" {
		if i := strings.IndexByte(id, '_'); i > 0 && i <= 4 && fastjson.SafeID([]byte(id[:i])) {
			prefix = id[:i+1]
		}
	}
	return prefix + digest[:ItemIDCap-len(prefix)]
}

// IdOptional are the kinds of input item whose id OpenAI's /responses
// takes left out ("" is a message given with no type), as OpenAI's own SDK
// has them (openai-go v3.42.0's ResponseInputItemUnionParam: the id is
// param.Opt on each of these, required on the rest). One of these with an
// id too long goes without it, which every upstream that checks ids takes:
// Copilot answered a message's and a call's overlong id left out with 200,
// and the same id as a bare digest with an empty 400 "invalid_request_body"
// (isnine on #4525, echo_ts after Codex's compaction). A call and its
// output keep their call_id, which pairs them.
var IdOptional = map[string]bool{
	"": true, "message": true,
	"function_call": true, "function_call_output": true,
	"custom_tool_call": true, "custom_tool_call_output": true,
	"tool_search_call": true, "tool_search_output": true,
	"computer_call_output": true,
	"shell_call":           true, "shell_call_output": true,
	"apply_patch_call": true, "apply_patch_call_output": true,
	"mcp_approval_response": true,
	"additional_tools":      true,
	"compaction":            true,
}

// ItemKindPrefix is the prefix OpenAI gives the id of each kind of input
// item that can't go without one (openai-go's id "required"), which
// BoundItemID binds an overlong id under. Copilot hands these out opaque
// too: a web_search_call's id ~450 characters of Base64 with no ws_ at the
// front, which as a bare digest had the whole request turned away with the
// same empty 400 "invalid_request_body" (echo_ts, native web search on
// Copilot). A kind not here (local_shell_call, item_reference, program)
// keeps the prefix its own id has.
var ItemKindPrefix = map[string]string{
	"reasoning":             "rs_",
	"web_search_call":       "ws_",
	"file_search_call":      "fs_",
	"computer_call":         "cu_",
	"image_generation_call": "ig_",
	"code_interpreter_call": "ci_",
	"mcp_call":              "mcp_",
	"mcp_list_tools":        "mcpl_",
	"mcp_approval_request":  "mcpr_",
}

// longCallID finds a call_id longer than the ChatGPT backend takes.
var longCallID = lazyre.New(`"call_id"\s*:\s*"[^"]{65,}"`)

// BoundCallIDs is a Responses request with every call_id longer than 64
// characters as provider.BoundCallID has it, the rest of the request byte
// for byte (#732, congee949): a conversation that had a foreign provider's
// tool calls (two ids joined, 86 or 87 characters) went on Codex's own
// ChatGPT sign-in as it came, and the backend turned it away with 400
// "input[7].call_id … maximum length 64". A call and its output get the
// same id, on every request.
func BoundCallIDs(body []byte) []byte {
	if !longCallID.Match(body) {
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
	for i, raw := range items {
		var it map[string]json.RawMessage
		var id string
		if json.Unmarshal(raw, &it) != nil || json.Unmarshal(it["call_id"], &id) != nil {
			continue
		}
		b := codex.BoundCallID(id)
		if b == id {
			continue
		}
		it["call_id"], _ = json.Marshal(b)
		if nb, err := fastjson.MarshalPlain(it); err == nil {
			items[i], changed = nb, true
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

// OpenaiOnly are the parts of a Responses request Codex sends only to a
// provider named "OpenAI": its built-in one (signed in, through
// openai_base_url), or CC Switch's table so named for remote compaction.
// Under any other name Codex leaves them out itself (client.rs, !is_openai):
// output token replay's include and the sealed output it carries back on a
// message or call (encrypted_content on any item but reasoning and a
// compaction).
var OpenaiOnly = [][]byte{[]byte(`"internal_chat_message_metadata_passthrough"`),
	[]byte(`"encrypted_function_args"`), []byte(`"stream_options"`), []byte(`"configuration_update"`), []byte(`"other"`),
	[]byte(`"` + OutputReplay + `"`), []byte(`"encrypted_content"`)}

// OutputReplay is what Codex asks OpenAI for with output token replay on
// (client.rs): each message's and call's own sealed copy. Copilot's
// /responses refuses it ("Invalid value: 'output.encrypted_content'",
// echo_ts), as an API that isn't OpenAI's may.
const OutputReplay = "output.encrypted_content"

// KeepsSeal are the input items whose encrypted_content Codex sends any
// provider (ResponseItem::clear_encrypted_content leaves only these): a
// reasoning item's, which foreignReasoning takes out once refused, and a
// compaction's.
var KeepsSeal = map[string]bool{`"reasoning"`: true, `"compaction"`: true, `"compaction_summary"`: true, `"context_compaction"`: true}

// WithoutAccessPrograms is body without its top-level access_programs, the
// rest byte for byte (fastjson.WithoutTopMember).
func WithoutAccessPrograms(body []byte) []byte {
	if !fastjson.BodyHas(body, `"access_programs"`) {
		return body
	}
	return fastjson.WithoutTopMember(body, "access_programs")
}

// ForVendorChanges reports whether forVendor has anything to leave out of
// body, read as it reads it, without decoding the conversation: Codex
// sends what the rewrite looks for by name in every request, and its
// metadata on every message, so a word in the body said little.
func ForVendorChanges(body []byte) bool {
	so, found, ok := fastjson.TopMember(body, "stream_options")
	if !ok {
		return false
	}
	if found && len(so) > 0 && so[0] == '{' {
		if _, has := fastjson.MemberOf(so, "reasoning_summary_delivery"); has {
			return true
		}
	}
	if inc, found, ok := fastjson.TopMember(body, "include"); !ok {
		return false
	} else if found && fastjson.BodyHas(inc, `"`+OutputReplay+`"`) {
		return true
	}
	return fastjson.AnyInputItem(body, func(it []byte) bool {
		if len(it) == 0 || it[0] != '{' {
			return false
		}
		typ := string(fastjson.MemberOrNil(it, "type"))
		if typ == `"configuration_update"` || typ == `"other"` {
			return true
		}
		_, meta := fastjson.MemberOf(it, "internal_chat_message_metadata_passthrough")
		_, sealed := fastjson.MemberOf(it, "encrypted_function_args")
		_, replay := fastjson.MemberOf(it, "encrypted_content")
		return meta || sealed || replay && !KeepsSeal[typ]
	})
}

// DeveloperItemsAsSystem turns the developer messages of a Responses
// request into system ones, where they stand. A provider that isn't
// OpenAI's may not take the role: its Responses answered a Codex
// compaction 400 "developer is not one of ['system', 'assistant', 'user',
// 'tool', 'function']", the chat-only vendor behind it knowing chat roles
// alone (#2955) — every retry Codex made failed the same, while the turns
// around it, carrying no developer message, passed. Zed's cloud turned
// the whole request away over one (ZedBody), and a Chat Completions
// upstream is given the messages as system for the same reason
// (developerAsSystem). A developer message says what a system one says,
// and every Responses backend takes system; the ChatGPT backend, which
// takes developer alone, never comes here. The message stays where it
// stood, so a thread's cached prefix keeps its shape (#502).
func DeveloperItemsAsSystem(body []byte) []byte {
	if !fastjson.BodyHas(body, `"developer"`) {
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
	out := make([]json.RawMessage, 0, len(items))
	for _, raw := range items {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber() // a number goes back as it came, not as a float
		var it map[string]any
		if dec.Decode(&it) == nil && (it["type"] == nil || it["type"] == "message") && it["role"] == "developer" {
			it["role"] = "system"
			if b, err := fastjson.MarshalPlain(it); err == nil {
				raw, changed = b, true
			}
		}
		out = append(out, raw)
	}
	if !changed {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(out)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

func UserMessage(text string) map[string]any { return codexsummary.UserMessage(text) }

// CompactWithin is how long a compaction's summary is waited for before
// magpie's own goes in its place. Codex hears nothing while the summary is
// made, and gives up on a stream that says nothing for 300s
// (stream_idle_timeout_ms; agentQuietMost): a summary later than that is
// never read, and the local one written after it reached nobody, so Codex
// sent the same ~3MB history again, each time waiting 300s (#5275,
// hayden4608: a slow uplink still sending it at 299s). A minute short of
// it, as agentQuietMost.
var CompactWithin = 4 * time.Minute

// CompactFailed is what Codex is told of a summary request that failed:
// that it was the compaction's, who answered it and what they said —
// never nothing, which Codex shows as "Unknown error".
func CompactFailed(who string, status int, msg string) string {
	if strings.TrimSpace(msg) == "" {
		msg = "nothing more"
	}
	return fmt.Sprintf("compaction: %s answered the summary request %d %s: %s", who, status, http.StatusText(status), msg)
}

// LacksEndpoint is a status saying the provider has no summary request to
// answer at that address: 404, 405 (a relay that takes GETs there) or 501.
// The summary is asked again as plain text, and made without a model when
// that fails too, as for a relay's 404 (#866).
func LacksEndpoint(status int) bool {
	return status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented
}

var UpstreamFailedWords = lazyre.New(`(?i)upstream request failed`)

var SystemRefusedWords = lazyre.New(`(?i)system messages are not allowed`)

// ItemNotFound is a 400 refusing an item of the input by its id, as Azure
// OpenAI's and OpenAI's API answer one they never stored ("Item with id
// 'rs_…' not found", #1008), which a relay in front of them passes on.
func ItemNotFound(rec *Recorder) bool {
	b := rec.Body.Bytes()
	return rec.Status == http.StatusBadRequest && UnreadableItem.Match(b) && fastjson.BodyHas(bytes.ToLower(b), "not found")
}

// InputKindRefused is a summary request turned away for a kind of item in
// its input the provider doesn't take, whatever else the conversation
// holds: Command Code's /responses takes messages, function calls, their
// outputs and reasoning, and answers anything else 400
// "unsupported_input_item" with param "input" (#5181, Edward4226; #5259,
// Mmx233, a Codex subagent's history), and Grok's backend an
// agent_message 422 "unknown item type", and a local Qwen server's
// Responses API 400 "Unsupported input item: agent_message" (cyberestro
// on X). It comes as that status, as
// another magpie's message in front of it ("Remote magpie: Command Code:
// {…}", a 400 or its 502), or as an error event in the summary's stream.
// The conversation as text is messages alone, which it takes. A refusal
// of the key or account (401, 403, 429) is no such answer.
func InputKindRefused(rec *Recorder, err error) bool {
	switch rec.Status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusBadGateway:
	default:
		if err == nil || rec.Status >= 400 {
			return false
		}
	}
	return InputKindWords.Match(rec.Body.Bytes())
}

var InputKindWords = lazyre.New(`(?i)unsupported[ _]input[ _]item|unknown item type|invalid value:\s*'[^']+'\.?\s*supported values are:\s*(?:'[^']+'\s*,\s*)*(?:and\s+)?'message'`)

// CompactItems is a summary request and its input's items.
func CompactItems(body []byte) (map[string]json.RawMessage, []map[string]any) {
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return nil, nil
	}
	var items []map[string]any
	json.Unmarshal(q["input"], &items)
	return q, items
}

// ItemText is what an input item says, as text: a message's text parts, a
// call's name and arguments, a call's output (its middle left out when
// long), reasoning's summary.
func ItemText(it map[string]any) (role, text string) {
	str := func(v any) string { s, _ := v.(string); return s }
	parts := func(v any) string {
		if s, ok := v.(string); ok {
			return s
		}
		var ts []string
		ps, _ := v.([]any)
		for _, p := range ps {
			if m, ok := p.(map[string]any); ok && str(m["text"]) != "" {
				ts = append(ts, str(m["text"]))
			}
		}
		return strings.Join(ts, "\n")
	}
	switch str(it["type"]) {
	case "message", "":
		return cmp.Or(str(it["role"]), "user"), parts(it["content"])
	case "agent_message":
		// a Codex subagent's task, or a message between agents: the
		// user's turn for the agent that receives it, as a translated
		// request reads it (#5259)
		return "user", parts(it["content"])
	case "function_call", "custom_tool_call":
		return "tool call", str(it["name"]) + " " + cmp.Or(str(it["arguments"]), str(it["input"]))
	case "function_call_output", "custom_tool_call_output":
		out := parts(it["output"])
		if len(out) > 4000 {
			out = clipMiddle(out)
		}
		return "tool output", out
	case "reasoning":
		return "reasoning", parts(it["summary"])
	}
	return "", ""
}

// PlainCompact is a summary request with the conversation in it as text, in
// one user message, and Codex's request to summarise it after: no item ids,
// sealed reasoning or calls a provider may look up and not find.
func PlainCompact(body []byte) []byte {
	q, items := CompactItems(body)
	if q == nil {
		return body
	}
	var b strings.Builder
	for _, it := range items {
		role, text := ItemText(it)
		if strings.TrimSpace(text) == "" || text == CompactPrompt {
			continue
		}
		fmt.Fprintf(&b, "[%s]\n%s\n\n", role, text)
	}
	t := b.String()
	if len(t) > plainCompactMax {
		t = "…\n" + t[len(t)-plainCompactMax:]
	}
	q["input"], _ = json.Marshal([]map[string]any{
		UserMessage("This is the conversation so far:\n\n" + t),
		UserMessage(CompactPrompt),
	})
	delete(q, "previous_response_id")
	nb, err := fastjson.Marshal(q)
	if err != nil {
		return body
	}
	return nb
}

// plainCompactMax bounds the conversation's text a plain summary request
// carries; the oldest of it is left out.
const plainCompactMax = 400_000

// LocalSummaryMax bounds the user's messages a local summary keeps, the
// latest of them, as Codex's own compaction does.
const LocalSummaryMax = 80_000

type CompactOutput struct {
	Type      string `json:"type"`
	Name      string `json:"name"`      // a call's tool
	CallID    string `json:"call_id"`   // a function_call's, the id its answer names (#4942)
	Arguments string `json:"arguments"` // a function_call's, as the model wrote them
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type CompactResult struct {
	ID     string          `json:"id"`
	Output []CompactOutput `json:"output"`
	Usage  json.RawMessage `json:"usage"`
	// Status is how the response ended ("completed", "incomplete"), and
	// IncompleteDetails why when it was cut short: max_output_tokens (#1466)
	Status            string          `json:"status"`
	IncompleteDetails json.RawMessage `json:"incomplete_details"`
	Error             *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Summary is the text of a summary reply's messages.
func (res CompactResult) Summary() string {
	var b strings.Builder
	for _, o := range res.Output {
		if o.Type != "message" {
			continue
		}
		for _, c := range o.Content {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// CalledTool is whether a summary reply called a tool: a function_call,
// custom_tool_call, tool_search_call, a hosted tool's call.
func CalledTool(out []CompactOutput) bool {
	return slices.ContainsFunc(out, func(o CompactOutput) bool { return strings.HasSuffix(o.Type, "_call") })
}

// AnsweredWith says what a summary reply without a summary held instead
// — " (it answered with function_call shell)", " (it answered with
// reasoning)", " (it answered with nothing)" — so the failure says whether
// the model called a tool, only thought, or said nothing.
func AnsweredWith(out []CompactOutput) string {
	if len(out) == 0 {
		return " (it answered with nothing)"
	}
	var kinds []string
	for _, o := range out {
		k := cmp.Or(o.Type, "an untyped item")
		if o.Name != "" {
			k += " " + o.Name
		}
		if !slices.Contains(kinds, k) {
			kinds = append(kinds, k)
		}
	}
	return " (it answered with " + strings.Join(kinds, ", ") + ")"
}

// CompactReply reads the summary's reply, a Responses stream as Codex asks
// for it or a response as a whole: the items from output_item.done (the
// ChatGPT backend's completed response lists none), usage from completed.
func CompactReply(b []byte) (CompactResult, error) {
	var res CompactResult
	t := bytes.TrimSpace(b)
	if len(t) > 0 && t[0] == '{' {
		err := json.Unmarshal(t, &res)
		return res, err
	}
	var items []CompactOutput
	var failed string
	sseio.Read(bytes.NewReader(b), func(_, data string) error {
		var ev struct {
			Type     string         `json:"type"`
			Item     CompactOutput  `json:"item"`
			Response *CompactResult `json:"response"`
			Message  string         `json:"message"` // an error event's
			Error    *struct {
				Message string `json:"message"`
			} `json:"error"` // or nested in its error, as the ChatGPT backend's (#1270)
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			return nil
		}
		if ev.Response != nil && ev.Response.ID != "" {
			res.ID = ev.Response.ID
		}
		switch ev.Type {
		case "response.output_item.done":
			items = append(items, ev.Item)
		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				res.Output, res.Usage = ev.Response.Output, ev.Response.Usage
				res.Status, res.IncompleteDetails = ev.Response.Status, ev.Response.IncompleteDetails
			}
			if res.Status == "" {
				res.Status = strings.TrimPrefix(ev.Type, "response.")
			}
		case "response.failed", "error":
			failed = ev.Message
			if failed == "" && ev.Error != nil {
				failed = ev.Error.Message
			}
			failed = cmp.Or(failed, "the model failed")
			if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
				failed = ev.Response.Error.Message
			}
		}
		return nil
	})
	if failed != "" {
		return res, errors.New(failed)
	}
	if len(items) > 0 {
		res.Output = items
	}
	return res, nil
}

// Recorder keeps a reply for a second look.
type Recorder struct {
	header http.Header
	Status int
	Body   bytes.Buffer
}

// NewRecorder is a recorder answering 200 until told otherwise.
func NewRecorder() *Recorder { return &Recorder{header: http.Header{}, Status: 200} }

func (r *Recorder) Header() http.Header { return r.header }

func (r *Recorder) WriteHeader(status int) { r.Status = status }

func (r *Recorder) Write(b []byte) (int, error) { return r.Body.Write(b) }

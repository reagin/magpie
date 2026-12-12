package wire

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider/grok"
)

type ResponsesItem struct {
	Type    string          `json:"type,omitempty"`
	Role    string          `json:"role,omitempty"`
	Content json.RawMessage `json:"content,omitempty"`
	// function_call / function_call_output
	ID        string          `json:"id,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Namespace string          `json:"namespace,omitempty"`
	Arguments rArgs           `json:"arguments,omitempty"`
	Input     string          `json:"input,omitempty"` // custom_tool_call's
	Output    json.RawMessage `json:"output,omitempty"`
	Status    string          `json:"status,omitempty"`
	// tool_search_output: the tools Codex's search found, which the model
	// may call from then on
	Tools []ResponsesTool `json:"tools,omitempty"`
	// input_file as a standalone item: its file_data and filename sit on
	// the item itself, flat (a PDF the client drops straight into the
	// input array, #5452)
	FileData string `json:"file_data,omitempty"`
	FileID   string `json:"file_id,omitempty"`
	Filename string `json:"filename,omitempty"`
	// configuration_update's: an effort changed mid-thread
	Reasoning *struct {
		Effort string `json:"effort"`
	} `json:"reasoning,omitempty"`
	// reasoning
	Summary          []ResponsesText `json:"summary,omitempty"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
	// web_search_call
	Action *struct {
		Query   string `json:"query"`
		Sources []struct {
			URL string `json:"url"`
		} `json:"sources"`
	} `json:"action,omitempty"`
}

// rArgs is a call's arguments: a JSON string on a function_call, an object
// on Codex's tool_search_call.
type rArgs string

func (a *rArgs) UnmarshalJSON(b []byte) error {
	var s string
	if fastjson.Decode(b, &s) == nil {
		*a = rArgs(s)
	} else if string(b) != "null" {
		*a = rArgs(b)
	}
	return nil
}

type ResponsesText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ResponsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
	Tools       []ResponsesTool `json:"tools,omitempty"` // a namespace's
	Execution   string          `json:"execution,omitempty"`
	Format      *rFormat        `json:"format,omitempty"` // a custom tool's
	// ExternalWebAccess is a web_search tool's mode: false is Codex's
	// "cached", true its "live"
	ExternalWebAccess json.RawMessage `json:"external_web_access,omitempty"`
	// Filters / AllowedDomains / BlockedDomains scope a web_search tool by domain.
	Filters *struct {
		AllowedDomains []string `json:"allowed_domains,omitempty"`
		BlockedDomains []string `json:"blocked_domains,omitempty"`
	} `json:"filters,omitempty"`
	AllowedDomains []string `json:"allowed_domains,omitempty"`
	BlockedDomains []string `json:"blocked_domains,omitempty"`
}

// rFormat is what a custom (freeform) tool's input is: "text", or a
// "grammar" in a syntax ("lark", "regex") with its definition.
type rFormat struct {
	Type       string `json:"type"`
	Syntax     string `json:"syntax,omitempty"`
	Definition string `json:"definition,omitempty"`
}

// CustomSchema is the arguments a custom tool is offered as taking.
var CustomSchema = json.RawMessage(`{"type":"object","properties":{"input":{"type":"string","description":"The tool's free-form input, the whole of it, exactly as it is to be run."}},"required":["input"],"additionalProperties":false}`)

// CustomDescription is a custom tool's description as a function's: its
// own, what its input is, and the grammar the input follows.
func CustomDescription(t ResponsesTool) string {
	d := strings.TrimSpace(t.Description)
	if d != "" {
		d += "\n\n"
	}
	d += "Put the tool's whole free-form input, as it is to be run, in the `input` string; it is passed on as written, so it is not itself JSON."
	if f := t.Format; f != nil && f.Type == "grammar" && strings.TrimSpace(f.Definition) != "" {
		syntax := f.Syntax
		if syntax == "" {
			syntax = "the"
		}
		d += "\n\nThe input follows this " + syntax + " grammar:\n" + strings.TrimSpace(f.Definition)
	}
	return d
}

// CustomInput is the free-form input of a call the model made to a custom
// tool offered as a function: its input argument, else what it gave.
func CustomInput(args string) string {
	var a struct {
		Input *string `json:"input"`
	}
	if fastjson.Decode([]byte(args), &a) == nil && a.Input != nil {
		return *a.Input
	}
	var str string
	if fastjson.Decode([]byte(args), &str) == nil {
		return str
	}
	return args
}

// ToolSearch is Codex's tool search. With it Codex names its MCP tools (the
// ChatGPT apps' among them) and its sub-agent tools only in the search's
// description, and hands the model the ones it searched for in a
// tool_search_output, instead of every schema on every request (#258).
// Codex runs the search itself ("execution": "client"): a model magpie
// translates for is offered it as the function it is, and its call goes
// back to Codex as the tool_search_call Codex runs.
const ToolSearch = "tool_search"

// SearchFound is what a model reads of a tool search's result: the tools it
// may call now, by the names it is offered them under.
func SearchFound(tools []ResponsesTool) string {
	names := FoundNames(tools)
	if len(names) == 0 {
		return "No tools matched the search."
	}
	return "These tools are now available to call: " + strings.Join(names, ", ")
}

// FoundNames are the names the tools a search found are offered under, a
// namespace's flat (FlatName), to say where they load (Part.Loads).
func FoundNames(tools []ResponsesTool) []string {
	var names []string
	for _, t := range tools {
		switch t.Type {
		case "function", "custom":
			names = append(names, t.Name)
		case "namespace":
			for _, nt := range t.Tools {
				if nt.Type == "function" || nt.Type == "custom" {
					names = append(names, FlatName(t.Name, nt.Name))
				}
			}
		}
	}
	return names
}

// FlatName is the name a namespaced tool is offered to a model under,
// namespace__name, the same a Grok subscription is offered it under.
// unsealed is a tool's parameters without the "encrypted" marks Codex puts
// on some (spawn_agent's message): a translated request's calls go back to
// Codex as unsealed (callTo's encrypted_function_args), so an upstream that
// honours the mark must not seal them (#613).
func Unsealed(schema json.RawMessage) json.RawMessage {
	if !fastjson.BodyHas(schema, `"encrypted"`) {
		return schema
	}
	var v any
	if fastjson.Decode(schema, &v) != nil {
		return schema
	}
	var strip func(any)
	strip = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if _, ok := x["encrypted"].(bool); ok {
				delete(x, "encrypted")
			}
			for _, c := range x {
				strip(c)
			}
		case []any:
			for _, c := range x {
				strip(c)
			}
		}
	}
	strip(v)
	out, err := fastjson.MarshalPlain(v)
	if err != nil {
		return schema
	}
	return out
}

// AsksSealing is a Responses request whose tools mark a parameter
// "encrypted" (MultiAgentV2's spawn_agent message): an upstream that
// honours the mark answers the call with that argument sealed.
func AsksSealing(body []byte) bool {
	if !fastjson.BodyHas(body, `"encrypted"`) {
		return false
	}
	var q struct {
		Tools []struct {
			Parameters json.RawMessage `json:"parameters"`
			Tools      []struct {
				Parameters json.RawMessage `json:"parameters"`
			} `json:"tools"`
		} `json:"tools"`
	}
	if fastjson.Decode(body, &q) != nil {
		return false
	}
	var mark func(any) bool
	mark = func(v any) bool {
		switch x := v.(type) {
		case map[string]any:
			if b, ok := x["encrypted"].(bool); ok && b {
				return true
			}
			for _, c := range x {
				if mark(c) {
					return true
				}
			}
		case []any:
			for _, c := range x {
				if mark(c) {
					return true
				}
			}
		}
		return false
	}
	marked := func(schema json.RawMessage) bool {
		var v any
		return fastjson.BodyHas(schema, `"encrypted"`) && fastjson.Decode(schema, &v) == nil && mark(v)
	}
	for _, t := range q.Tools {
		if marked(t.Parameters) {
			return true
		}
		for _, nt := range t.Tools {
			if marked(nt.Parameters) {
				return true
			}
		}
	}
	return false
}

func FlatName(namespace, name string) string {
	return grok.FlatName(namespace, name)
}

type ResponsesRequest struct {
	Model             string          `json:"model"`
	Instructions      string          `json:"instructions,omitempty"`
	Input             json.RawMessage `json:"input"`
	Tools             []ResponsesTool `json:"tools,omitempty"`
	ToolChoice        json.RawMessage `json:"tool_choice,omitempty"`
	MaxOutputTokens   int             `json:"max_output_tokens,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	Stream            bool            `json:"stream,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	ServiceTier       string          `json:"service_tier,omitempty"`
	PromptCacheKey    string          `json:"prompt_cache_key,omitempty"`
	// PromptCacheRetention is OpenAI's "in_memory" or "24h": the client's
	// own say over how long its prompt stays cached (hourMarks)
	PromptCacheRetention string          `json:"prompt_cache_retention,omitempty"`
	Include              []string        `json:"include,omitempty"`
	ClientMetadata       json.RawMessage `json:"client_metadata,omitempty"`
	AccessPrograms       json.RawMessage `json:"access_programs,omitempty"`
	Text                 json.RawMessage `json:"text,omitempty"`
	Reasoning            *struct {
		Effort  string `json:"effort,omitempty"`
		Summary string `json:"summary,omitempty"`
	} `json:"reasoning,omitempty"`
}

// SentRaw is a raw field the client sent, unless it sent null.
func SentRaw(v json.RawMessage) json.RawMessage {
	if t := strings.TrimSpace(string(v)); t == "" || t == "null" {
		return nil
	}
	return v
}

// SearchRoundsBack puts back the search rounds magpie ran for a Claude
// reply (searchRounds), which its client keeps only as web_search_call
// items. Claude wrote the thinking before a search in a message that
// ended with magpie's web_search call, and what it wrote after the
// result in a message of its own; told as one message, the thinking
// blocks of the latest assistant message aren't where Claude wrote them,
// and an upstream that checks them refuses the turn: Claude on Bedrock
// answered 400 "thinking or redacted_thinking blocks in the latest
// assistant message cannot be modified", and Codex retried it until the
// stream gave up (oreoft on Discord). An assistant message with Claude's
// signed thinking is split at each search into the call and its result,
// the query and the pages found, as what the search said was never kept.
// A search with no Claude thinking beside it is left out, as before.
func SearchRoundsBack(msgs []ir.Message, name string) []ir.Message {
	if !slices.ContainsFunc(msgs, func(m ir.Message) bool { return slices.ContainsFunc(m.Parts, isSearch) }) {
		return msgs
	}
	out := make([]ir.Message, 0, len(msgs))
	n := 0
	for _, m := range msgs {
		if !slices.ContainsFunc(m.Parts, isSearch) {
			out = append(out, m)
			continue
		}
		if m.Role != "assistant" || !slices.ContainsFunc(m.Parts, claudeSigned) {
			m.Parts = slices.DeleteFunc(slices.Clone(m.Parts), isSearch)
			if len(m.Parts) > 0 {
				out = append(out, m)
			}
			continue
		}
		var cur []ir.Part
		for _, p := range m.Parts {
			if !isSearch(p) {
				cur = append(cur, p)
				continue
			}
			n++
			id := p.ID
			if id == "" {
				id = fmt.Sprintf("call_search_back_%d", n)
			}
			args, _ := json.Marshal(map[string]string{"query": p.Text})
			result := "Searched the web for: " + p.Text
			if len(p.Hits) > 0 {
				result += "\nPages found:"
				for _, h := range p.Hits {
					result += "\n- " + h.URL
				}
			}
			cur = append(cur, ir.Part{Kind: ir.ToolCall, ID: id, Name: name, Args: args})
			out = append(out, ir.Message{Role: "assistant", Parts: cur},
				ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult, CallID: id, Text: result}}})
			cur = nil
		}
		if len(cur) > 0 {
			out = append(out, ir.Message{Role: "assistant", Parts: cur})
		}
	}
	return MergeTurns(out)
}

func isSearch(p ir.Part) bool { return p.Kind == ir.Search }

func IsResult(p ir.Part) bool { return p.Kind == ir.ToolResult }

// claudeSigned is thinking Claude signed, or its redacted_thinking.
func claudeSigned(p ir.Part) bool {
	return p.Kind == ir.Thinking && (p.SignedBy == ir.SealAnthropic && p.Signature != "" || p.IsSealedBy(ir.SealAnthropic))
}

// toolCallItem is a Responses input item that makes a tool call, and
// toolResultItem one that answers a call.
func toolCallItem(t string) bool {
	switch t {
	case "function_call", "custom_tool_call", "tool_search_call":
		return true
	}
	return false
}

func toolResultItem(t string) bool {
	switch t {
	case "function_call_output", "custom_tool_call_output", "tool_search_output":
		return true
	}
	return false
}

// JoinToolRuns moves an item that sits inside a run of tool calls and
// results — after a result of the run and before the last result that
// answers one of its calls — to the end of that run. An upstream that
// checks the exchange, on the chat form it turns a relayed request into or
// on the Responses input itself, reads the run as ended there and refuses
// it: Volcengine's coding plan answers 400 "An assistant message with
// 'tool_calls' must be followed by tool messages responding to each
// 'tool_call_id'", the same refusal PairToolItems mends a missing result
// for (#1341), and OpenCode Zen/Go answers "No tool output found for tool
// call <id>". An agent writes an item between one batch's results itself:
// Codex writes its <image_resize_notice> right after each result that held
// an image it resized (image_preparation.rs, prepare_response_items), so a
// batch of two calls has it between their results (#1752, #1822).
//
// An item that carries a call_id is part of an exchange and never moves,
// whatever its type. Before the run's first result, what the model wrote
// between its own calls is its step: reasoning and a hosted tool's call
// stay, and its text (an assistant message) goes ahead of the run's first
// call, with the reasoning right before it, so the step's calls stand
// together. OpenCode Go turns a relayed request into chat with each
// assistant message after a call opening a new assistant message, so
// [text, call_a, text, call_b, out_a, out_b], what Codex keeps when the
// model wrote a line before each call of a batch, reached it as two
// messages with tool_calls and the first answered by nothing: "No tool
// output found for tool call call_a" (#2100). Anything else there (a
// subagent's agent_message, a note) moves as it would between the results. A call opens the run only when a
// result after it answers it: a call nothing answers is PairToolItems'
// (#1341), and one answered before it is not waited on. An item between two
// whole exchanges stays where it is, and a request with nothing inside a
// run comes back byte for byte.
func JoinToolRuns(body []byte) []byte {
	if !fastjson.BodyHas(body, `_call"`) {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return body
	}
	input, isList := fastjson.InputList(q["input"])
	if !isList {
		return body
	}
	type item struct {
		Type   string `json:"type"`
		Role   string `json:"role"`
		CallID string `json:"call_id"`
	}
	items := make([]item, len(input))
	for i, raw := range input {
		if fastjson.DecodeView(raw, &items[i]) != nil {
			items[i] = item{}
		}
	}
	result := func(it item) bool { return it.CallID != "" && strings.HasSuffix(it.Type, "_output") }
	// answeredLater[i]: the call at i has a result after it
	answeredLater := make([]bool, len(input))
	ahead := map[string]bool{}
	for i := len(items) - 1; i >= 0; i-- {
		switch it := items[i]; {
		case result(it):
			ahead[it.CallID] = true
		case it.CallID != "":
			answeredLater[i] = ahead[it.CallID]
		}
	}
	modelsOwn := func(it item) bool {
		return it.Type == "reasoning" || it.Type == "message" && it.Role == "assistant" ||
			strings.HasSuffix(it.Type, "_call")
	}
	out := make([]json.RawMessage, 0, len(input))
	kinds := make([]item, 0, len(input)) // what each item of out is
	var held []json.RawMessage
	moved := false
	// open: calls of the run in progress whose result is still ahead;
	// answering: a result of the run has come; first: where in out the
	// run's first call is
	open := map[string]bool{}
	answering := false
	first := 0
	for i, raw := range input {
		it := items[i]
		switch {
		case result(it):
			if open[it.CallID] {
				delete(open, it.CallID)
				answering = true
			}
		case it.CallID != "":
			if answeredLater[i] {
				if len(open) == 0 {
					first = len(out)
				}
				open[it.CallID] = true
			}
		case len(open) > 0 && (answering || !modelsOwn(it)):
			held, moved = append(held, raw), true
			continue
		case len(open) > 0 && it.Type == "message":
			// the model's text between its calls goes ahead of the
			// first, the reasoning it follows with it
			from := len(out)
			for from > first && kinds[from-1].Type == "reasoning" {
				from--
			}
			seg := append(append([]json.RawMessage(nil), out[from:]...), raw)
			segKinds := append(append([]item(nil), kinds[from:]...), it)
			out = slices.Insert(out[:from], first, seg...)
			kinds = slices.Insert(kinds[:from], first, segKinds...)
			first += len(seg)
			moved = true
			continue
		}
		out = append(out, raw)
		kinds = append(kinds, it)
		if len(open) == 0 {
			out = append(out, held...)
			kinds = append(kinds, make([]item, len(held))...)
			held, answering = nil, false
		}
	}
	out = append(out, held...)
	if !moved {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(out)
	encoded, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return encoded
}

// PairToolItems gives a Responses request's tool call that no result after
// it answers its result, as PairToolMessages does for a Chat request: an
// upstream that checks the exchange on the chat form it turns the request
// into refuses a lone call — Volcengine's coding plan answers 400 "An
// assistant message with 'tool_calls' must be followed by tool messages
// responding to each 'tool_call_id'" (#1341), and OpenAI's own Responses
// API and the ChatGPT backend "No tool output found for function call
// <id>" — on every turn of the conversation after it.
//
// A call is answered by a result after it with its id; a result before
// every call of its id answers none. A context-compression proxy in front
// of Pi (JiYiice on X) sent its own call's result before the call, and a
// call id used again after its first exchange is the same shape: a result
// anywhere in the input counted as the call's answer, so the call went to
// the ChatGPT backend unanswered and every retry was refused. Such a call
// takes the latest result of its kind and id before it that answers
// nothing, moved, so what the tool said is kept and no id is answered
// twice; with none, a synthetic one ("the turn was interrupted"). The
// result goes at the end of the run of calls and results the call is in,
// where a chat form has its tool messages. A result with no call is left
// to orphanedToolOutputs, and one naming a call another request carried
// (previous_response_id) stays as it is. A request whose every call is
// answered after it comes back byte for byte.
func PairToolItems(body []byte) []byte {
	if !fastjson.BodyHas(body, `_call"`) {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return body
	}
	input, isList := fastjson.InputList(q["input"])
	if !isList {
		return body
	}
	type item struct {
		Type   string `json:"type"`
		CallID string `json:"call_id"`
	}
	items := make([]item, len(input))
	for i, raw := range input {
		if fastjson.DecodeView(raw, &items[i]) != nil {
			items[i] = item{}
		}
	}
	// resultOf is the kind of result a call of type t is answered by, ""
	// for an item that isn't such a call
	resultOf := func(t string) string {
		switch t {
		case "function_call":
			return "function_call_output"
		case "custom_tool_call":
			return "custom_tool_call_output"
		}
		return ""
	}
	isResult := func(t string) bool { return t == "function_call_output" || t == "custom_tool_call_output" }
	// later[i]: a result after the call at i names its id; spare: the
	// results, by id, that no call before them names
	later := make([]bool, len(items))
	after := map[string]bool{}
	for i := len(items) - 1; i >= 0; i-- {
		switch it := items[i]; {
		case it.CallID == "":
		case isResult(it.Type):
			after[it.CallID] = true
		case resultOf(it.Type) != "":
			later[i] = after[it.CallID]
		}
	}
	called := map[string]bool{}
	spare := map[string][]int{}
	owed := map[int]json.RawMessage{} // a call's index → the result it takes
	moved := map[int]bool{}           // results that go after their call
	for i, it := range items {
		switch {
		case it.CallID == "":
		case isResult(it.Type):
			if !called[it.CallID] {
				spare[it.CallID] = append(spare[it.CallID], i)
			}
		case resultOf(it.Type) != "":
			called[it.CallID] = true
			if later[i] {
				continue
			}
			kind := resultOf(it.Type)
			taken := -1
			for _, r := range spare[it.CallID] {
				if !moved[r] && items[r].Type == kind {
					taken = r
				}
			}
			if taken >= 0 {
				moved[taken] = true
				owed[i] = input[taken]
				continue
			}
			owed[i], _ = fastjson.MarshalPlain(map[string]any{"type": kind, "call_id": it.CallID, "output": InterruptedTool})
		}
	}
	if len(owed) == 0 {
		return body
	}
	exchange := func(t string) bool {
		return toolCallItem(t) || toolResultItem(t)
	}
	// runEnds: no item of the exchange comes next, a moved result left out
	runEnds := func(i int) bool {
		for j := i + 1; j < len(items); j++ {
			if !moved[j] {
				return !exchange(items[j].Type)
			}
		}
		return true
	}
	out := make([]json.RawMessage, 0, len(input)+len(owed))
	var due []json.RawMessage // results owed by the run in progress
	for i, raw := range input {
		if moved[i] {
			continue
		}
		out = append(out, raw)
		if r, ok := owed[i]; ok {
			due = append(due, r)
		}
		if len(due) > 0 && exchange(items[i].Type) && runEnds(i) {
			out = append(out, due...)
			due = nil
		}
	}
	q["input"], _ = fastjson.MarshalPlain(out)
	encoded, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return encoded
}

// WithoutSearchCalls is a Responses request with its input's
// web_search_call items left out, for a relay to a provider that doesn't
// run web search itself (relaySearchCalls). Such a provider turns the
// request into chat for its model, and a web_search_call becomes an
// assistant tool call that no tool message answers: Command Code's
// Provider API answered Codex's summary request for a thread that had
// searched (52 function calls and their outputs, 8 web searches magpie
// ran for the model) 400 "An assistant message with 'tool_calls' must be
// followed by tool messages responding to each 'tool_call_id'"
// (mxmllln on Discord, deepseek-v4-flash-vision-exp). A turn offering
// web_search is translated for magpie's search and leaves them out there
// already (searchedForIt, SearchRoundsBack); a request with no web_search
// offered — Codex's compaction, magpie's summary request, a turn with
// search off — was relayed with them. The item holds the query and the
// pages, never what they said, and the reply after it says what was
// found, so nothing the model read is lost.
func WithoutSearchCalls(body []byte) []byte {
	if !fastjson.BodyHas(body, `"web_search_call"`) {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return body
	}
	input, isList := fastjson.InputList(q["input"])
	if !isList {
		return body
	}
	out := make([]json.RawMessage, 0, len(input))
	for _, raw := range input {
		var it struct {
			Type string `json:"type"`
		}
		if fastjson.DecodeView(raw, &it) == nil && it.Type == "web_search_call" {
			continue
		}
		out = append(out, raw)
	}
	if len(out) == len(input) {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(out)
	encoded, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return encoded
}

// MergeTurns joins consecutive messages of the same role, since the
// Responses API splits an assistant turn into one item per part. A user
// message joined after tool results is marked where it begins (opens): the
// message Codex sends next after a turn that ended on its tool results —
// interrupted, or failed with no answer — is the user's next turn, as a
// message after a Chat tool message or an Anthropic tool_result message
// is, and turnIn tells it so.
//
// Each run of messages it joins gets one slice of its parts' sum, and out
// is made for the runs: grown an append at a time they were copied again
// and again, ~670 KB of a long Codex turn's reading. A joined message's
// parts are always a slice of their own, so nothing is written into one
// of msgs'.
func MergeTurns(msgs []ir.Message) []ir.Message {
	joins := func(i int) bool {
		r := msgs[i].Role
		return i > 0 && msgs[i-1].Role == r && (r == "user" || r == "assistant")
	}
	runs := 0
	for i := range msgs {
		if !joins(i) {
			runs++
		}
	}
	if runs == 0 {
		return nil
	}
	out := make([]ir.Message, 0, runs)
	for i := 0; i < len(msgs); {
		j := i + 1
		for j < len(msgs) && joins(j) {
			j++
		}
		if j == i+1 {
			out = append(out, msgs[i])
			i = j
			continue
		}
		n := 0
		for _, m := range msgs[i:j] {
			n += len(m.Parts)
		}
		if n == 0 {
			// nothing to join: the first one's parts as they were, nil or not
			out = append(out, msgs[i])
			i = j
			continue
		}
		parts := make([]ir.Part, 0, n)
		for k, m := range msgs[i:j] {
			at := len(parts)
			parts = append(parts, m.Parts...)
			if k > 0 && m.Role == "user" && len(m.Parts) > 0 && !slices.ContainsFunc(m.Parts, IsResult) && slices.ContainsFunc(parts[:at], IsResult) {
				parts[at].Opens = true
			}
		}
		out = append(out, ir.Message{Role: msgs[i].Role, Parts: parts})
		i = j
	}
	return out
}

// ReplaysReasoning is whether model, served by host's Responses API, wants
// a turn's reasoning text back between tool calls (DeepSeek: "The
// reasoning_text in the thinking mode must be passed back", #388). OpenAI's,
// xAI's, Copilot's and Azure's read only their own sealed reasoning.
func ReplaysReasoning(model, host string) bool {
	return strings.Contains(strings.ToLower(model), "deepseek") &&
		!slices.Contains([]string{"chatgpt.com", "api.openai.com", "api.x.ai", "api.githubcopilot.com"}, host) &&
		!strings.HasSuffix(host, ".openai.azure.com")
}

// WithReasoningText gives each reasoning item in a Responses request that
// carries no reasoning_text its summary as one, else NoReasoning, and has
// each step that needs one lead with a reasoning item (ReasonFirst), for an
// upstream that wants the reasoning back (ReplaysReasoning). Codex sends an
// item back as it got it: one from a turn magpie translated has only a
// summary, one the ChatGPT backend sealed has only encrypted_content, and a
// turn another model in a mixed group served may have no reasoning item at
// all. DeepSeek refuses the whole request over any of them, and over an
// empty reasoning_text, with "The `reasoning_text` in the thinking mode must
// be passed back to the API" (#1104, #1592, #1822). A body with nothing to
// give comes back byte for byte.
func WithReasoningText(body []byte) []byte {
	if !fastjson.BodyHas(body, `"reasoning"`) && !fastjson.BodyHas(body, `_call"`) &&
		!fastjson.BodyHas(body, `_output"`) {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return body
	}
	items, isList := fastjson.InputList(q["input"])
	if !isList {
		return body
	}
	changed := false
	kinds := make([]StepKind, len(items))
	for i, raw := range items {
		var it struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Summary []ResponsesText `json:"summary"`
			Content []ResponsesText `json:"content"`
		}
		if fastjson.DecodeView(raw, &it) != nil {
			continue
		}
		kinds[i] = StepKindOf(it.Type, it.Role)
		if it.Type != "reasoning" ||
			slices.ContainsFunc(it.Content, func(c ResponsesText) bool { return c.Type == "reasoning_text" && c.Text != "" }) {
			continue
		}
		var b strings.Builder
		for _, s := range it.Summary {
			b.WriteString(s.Text)
		}
		if b.Len() == 0 {
			b.WriteString(NoReasoning)
		}
		var m map[string]json.RawMessage
		if fastjson.DecodeView(raw, &m) != nil {
			continue
		}
		m["content"], _ = json.Marshal([]map[string]string{{"type": "reasoning_text", "text": b.String()}})
		if nb, err := fastjson.Marshal(m); err == nil {
			items[i], changed = nb, true
		}
	}
	none, _ := json.Marshal(NoReasoningItem())
	if led, ok := ReasonFirst(items, kinds, json.RawMessage(none)); ok {
		items, changed = led, true
	}
	if !changed {
		return body
	}
	q["input"], _ = fastjson.Marshal(items)
	nb, err := fastjson.Marshal(q)
	if err != nil {
		return body
	}
	return nb
}

// StepKind is what a Responses input item is to a step of the model's: its
// reasoning, something it said or a call it made, what answered a call, or
// a message of the user's (or the system's) that starts a turn.
type StepKind int

const (
	stepOther StepKind = iota
	stepReasoning
	stepSaid
	stepCall
	stepOutput
	stepTurn
)

func StepKindOf(typ, role string) StepKind {
	switch {
	case typ == "reasoning":
		return stepReasoning
	case strings.HasSuffix(typ, "_output"):
		return stepOutput
	case strings.HasSuffix(typ, "_call"):
		return stepCall
	case (typ == "message" || typ == "") && role == "assistant":
		return stepSaid
	case typ == "message" || typ == "" && role != "":
		return stepTurn
	}
	return stepOther
}

// NoReasoningItem is the reasoning item a step leads with when it has none
// of its own (ReasonFirst).
func NoReasoningItem() map[string]any {
	return map[string]any{"type": "reasoning", "summary": []any{},
		"content": []map[string]any{{"type": "reasoning_text", "text": NoReasoning}}}
}

// ReasonFirst has each step of the model's (a run of its reasoning, what it
// said and the calls it made, between a user message or a tool output and
// the next) that makes a call, or that follows a tool output, lead with a
// reasoning item: the step's first one moved ahead of the rest, else none.
// DeepSeek's /v1/responses reads a step as one assistant message whose
// thinking is the reasoning item it starts with, and turns the whole
// request away ("The `reasoning_text` in the thinking mode must be passed
// back to the API") when a step of the turn being continued starts with
// anything else: a call (#1592), or what the model said, as Codex sends a
// step that said something before its call with its reasoning between them,
// or with none, which magpie put between them (#1822). Checked against
// api.deepseek.com on 2026-10-12: [text, reasoning, call] and [output,
// text] are refused, [reasoning, text, call] and [output, reasoning, text]
// are taken. ok is false, and items comes back as it is, when every such
// step leads with one already.
func ReasonFirst[T any](items []T, kinds []StepKind, none T) (led []T, ok bool) {
	step := func(k StepKind) bool { return k == stepReasoning || k == stepSaid || k == stepCall }
	afterOutput := false
	for i := 0; i < len(items); {
		if !step(kinds[i]) {
			switch kinds[i] {
			case stepOutput:
				afterOutput = true
			case stepTurn:
				afterOutput = false
			}
			if ok {
				led = append(led, items[i])
			}
			i++
			continue
		}
		j, calls, first := i, false, -1
		for ; j < len(items) && step(kinds[j]); j++ {
			calls = calls || kinds[j] == stepCall
			if kinds[j] == stepReasoning && first < 0 {
				first = j
			}
		}
		if (calls || afterOutput) && first != i {
			if !ok {
				led, ok = append(make([]T, 0, len(items)+1), items[:i]...), true
			}
			if first < 0 {
				led = append(led, none)
			} else {
				led = append(led, items[first])
			}
			for x := i; x < j; x++ {
				if x != first {
					led = append(led, items[x])
				}
			}
		} else if ok {
			led = append(led, items[i:j]...)
		}
		i = j
	}
	if !ok {
		return items, false
	}
	return led, true
}

// SealedReasoning is a reasoning item a Responses API sealed, fit to go
// back to one as it came: encrypted_content in it, and no reasoning text
// (which OpenAI and the ChatGPT backend refuse in input, #1411; one with
// text goes as before).
func SealedReasoning(p ir.Part) bool {
	if !p.IsSealedBy(ir.SealResponses) {
		return false
	}
	var it struct {
		Enc     string            `json:"encrypted_content"`
		Content []json.RawMessage `json:"content"`
	}
	return fastjson.Decode(p.Sealed, &it) == nil && it.Enc != "" && len(it.Content) == 0
}

// ResponsesFunctionTool is t as a Responses function tool. strict is said, as
// Codex says it: left out, the ChatGPT backend holds the schema to strict
// mode's rules and refuses a pattern with a lookaround (MiniMax Code's
// path, #383).
func ResponsesFunctionTool(t ir.Tool) map[string]any {
	tool := map[string]any{"type": "function", "name": t.Name, "description": t.Description, "strict": t.Strict}
	if len(t.Schema) > 0 {
		tool["parameters"] = t.Schema
	}
	return tool
}

func ResponsesUsage(u ir.Usage) map[string]any {
	in := u.Prompt()
	out := map[string]any{"input_tokens": in, "output_tokens": u.Output, "total_tokens": in + u.Output,
		"input_tokens_details":  map[string]any{"cached_tokens": u.CacheRead, "cache_write_tokens": u.CacheWrite},
		"output_tokens_details": map[string]any{"reasoning_tokens": u.Reasoning}}
	if d := u.Deferred; d != nil && d.Prompt()+d.Output > 0 {
		out["magpie_deferred"] = map[string]any{"input_tokens": d.Prompt(), "output_tokens": d.Output,
			"cached_tokens": d.CacheRead, "cache_write_tokens": d.CacheWrite}
	}
	return out
}

// ResponsesCall is a function_call item added before its arguments came (#3985):
// an upstream may add every call of a turn before any is argued, and a
// start given then would close the call before it with none of its own.
// Its lines are kept as they came and read when its own first arguments
// or its item done arrives.
type ResponsesCall struct {
	ItemID string
	Index  int      // the output_index its events name
	Lines  []string // its added, argument and item done lines
	Ended  bool     // its output_item.done came
}

// JSONWhole follows a stream of JSON text, a piece at a time, for whether
// what came so far is a whole object or array.
type JSONWhole struct {
	depth    int
	str, esc bool
	began    bool
}

// Feed reads the next piece and says whether the text is whole after it.
func (j *JSONWhole) Feed(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case j.esc:
			j.esc = false
		case j.str:
			if c == '\\' {
				j.esc = true
			} else if c == '"' {
				j.str = false
			}
		case c == '"':
			j.str = true
			if j.depth == 0 {
				j.began = false
			}
		case c == '{' || c == '[':
			j.depth++
			j.began = true
		case c == '}' || c == ']':
			j.depth--
		case c != ' ' && c != '\t' && c != '\n' && c != '\r' && j.depth == 0:
			j.began = false // a value that isn't one, or after one
		}
	}
	return j.began && j.depth == 0 && !j.str
}

// PickArgs is the fuller of a call's arguments as streamed and as its done
// events give them, JSON first.
func PickArgs(streamed, done string) string {
	s, f := strings.TrimSpace(streamed), strings.TrimSpace(done)
	switch sv, fv := json.Valid([]byte(s)), json.Valid([]byte(f)); {
	case fv && (!sv || len(f) > len(s)):
		return done
	case sv || f == "":
		return streamed
	default:
		return done
	}
}

// RequestRefused is 400 and the vendor's error, as {"error":{…}}, when a
// Responses stream's error event or failed response says the request
// itself is at fault (type invalid_request_error): the ChatGPT backend
// answers an access program the workspace doesn't have with a 200 stream
// whose error event is access_program_not_enabled (magpie-releases#18).
// Asked again, on this account or another, it is refused the same way, so
// it is neither retried nor resumed, and a client answered whole gets its
// code and param. Read by the error object's type, never by its words.
func RequestRefused(data string) (int, json.RawMessage) {
	for _, path := range []string{"error", "response.error"} {
		e := gjson.Get(data, path)
		if e.IsObject() && e.Get("type").String() == "invalid_request_error" {
			return http.StatusBadRequest, json.RawMessage(`{"error":` + e.Raw + `}`)
		}
	}
	return 0, nil
}

// SaidError puts the type, code and param of the vendor's own error (an
// Event's Said) on the error a stream encoder writes, so a request the
// vendor refused reads as refused (invalid_request_error) to the agent and
// to the hold that decides whether to ask again, not as magpie's api_error
// (magpie-releases#18). Without Said it is left as it was.
func SaidError(failed map[string]any, said json.RawMessage) {
	e := fastjson.TopGet(said, "error")
	for _, k := range []string{"type", "code", "param"} {
		if v := e.Get(k); v.Type == gjson.String && v.String() != "" {
			failed[k] = v.String()
		}
	}
}

// ResetsSaid puts on failed, an error event magpie writes, when the limit
// that refused the request renews, as the upstream said it (Event.Resets,
// in unix seconds, ChatGPT's resets_at): held before the reply began, the
// event is what the rest is read from (resetsIn), and without it a Claude
// Code turn on doubao-work's spent month rested a quarter of an hour
// (aaron0x10 on X).
func ResetsSaid(failed map[string]any, t time.Time) {
	if !t.IsZero() {
		failed["resets_at"] = t.Unix()
	}
}

type HeldEvent struct {
	Typ    string
	Fields map[string]any
}

// ItemPrefix is the prefix of a call item's id, by its type: OpenAI turns
// away a tool_search_call or custom_tool_call whose id isn't its own kind
// ("Invalid 'input[98].id': 'fc_…'. Expected an ID that begins with
// 'tsc'", codex.OpenaiItemPrefix), and Codex hands the item back to it when the
// conversation goes there.
func ItemPrefix(item map[string]any) string {
	if t, _ := item["type"].(string); codex.OpenaiItemPrefix[t] != "" {
		return codex.OpenaiItemPrefix[t]
	}
	return "fc_"
}

// ResponsesSearchItem keeps a completed search in both Responses reply forms.
// Keep query for older clients and queries for clients using the current API.
func ResponsesSearchItem(query string, hits []ir.Hit) map[string]any {
	sources := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		if h.URL != "" {
			sources = append(sources, map[string]any{"type": "url", "url": h.URL})
		}
	}
	return map[string]any{
		"id": "ws_" + NewID(), "type": "web_search_call", "status": "completed",
		"action": map[string]any{"type": "search", "query": query, "queries": []string{query}, "sources": sources},
	}
}

// IsCollaborationMode: p is a Codex collaboration mode block (Default,
// Plan), a part of a developer message, which says the thread's mode from
// there on.
func IsCollaborationMode(p ir.Part) bool {
	return p.Kind == ir.Text && strings.HasPrefix(strings.TrimSpace(p.Text), "<collaboration_mode>")
}

// LatestModeInSystem is system with each collaboration mode block lifted
// into it (sysModes) saying the conversation's latest mode instead. The
// system prompt is the history's first developer messages, so it holds
// the mode the thread started in or was compacted in, and a switch made
// after a reply goes in its turn as a reminder: the system prompt said
// Plan mode "until a developer message explicitly ends it", and the
// Default switch a user turn carried did not end it, so the model kept
// planning on every turn (#6835 after a compaction in Plan mode, through
// the Claude subscription's append.md; #6100 on Chat). The system prompt
// changes when the mode does (a new run for the Claude subscription, a
// cache write anew), not on every turn. Codex's words are kept; only which
// of its blocks the prompt carries is the latest.
func LatestModeInSystem(system string, sysModes []string, mode string) string {
	for _, m := range sysModes {
		if m != mode {
			system = strings.ReplaceAll(system, m, mode)
		}
	}
	return system
}

package wire

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

type ChatToolCall struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
	// Gemini's OpenAI-compatible API gives a call's thought signature
	// here, and wants it back (gemini_signature.go)
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

type ChatRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role             string          `json:"role"`
		Content          json.RawMessage `json:"content"`
		ReasoningContent json.RawMessage `json:"reasoning_content,omitempty"`
		Reasoning        json.RawMessage `json:"reasoning,omitempty"`
		ReasoningText    json.RawMessage `json:"reasoning_text,omitempty"`
		ReasoningDetails json.RawMessage `json:"reasoning_details,omitempty"`
		ToolCalls        []ChatToolCall  `json:"tool_calls,omitempty"`
		ToolCallID       string          `json:"tool_call_id,omitempty"`
	} `json:"messages"`
	Tools []struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description,omitempty"`
			Parameters  json.RawMessage `json:"parameters,omitempty"`
			Strict      *bool           `json:"strict,omitempty"`
		} `json:"function"`
	} `json:"tools,omitempty"`
	ToolChoice          json.RawMessage `json:"tool_choice,omitempty"`
	WebSearchOptions    json.RawMessage `json:"web_search_options,omitempty"`
	MaxTokens           int             `json:"max_tokens,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
	TopP                *float64        `json:"top_p,omitempty"`
	Stop                json.RawMessage `json:"stop,omitempty"`
	Stream              bool            `json:"stream,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	// the level in the other places a relay or a client puts it: new-api
	// and OpenRouter's reasoning object, a Claude client's output_config
	// and thinking budget (ChatEffort)
	Reasoning         json.RawMessage `json:"reasoning,omitempty"`
	OutputConfig      json.RawMessage `json:"output_config,omitempty"`
	Thinking          json.RawMessage `json:"thinking,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	ServiceTier       string          `json:"service_tier,omitempty"`
	PromptCacheKey    string          `json:"prompt_cache_key,omitempty"`
	ResponseFormat    json.RawMessage `json:"response_format,omitempty"`
	// not a Chat field: OpenCode merges a model's options into its body
	// whichever API it speaks, and a Codex model it asks on Chat is asked
	// on Responses (Request.AccessPrograms)
	AccessPrograms json.RawMessage `json:"access_programs,omitempty"`
}

// ChatEffort is the level a Chat request asks: reasoning_effort, and when
// it names none, the places a relay puts the level of a Claude client's
// request it turned into Chat (reasoning.effort, output_config.effort, a
// thinking budget). reasoning_effort, when there, is the client's word.
func ChatEffort(c *ChatRequest) string {
	if e := ir.EffortOf(c.ReasoningEffort); e != "" || strings.TrimSpace(c.ReasoningEffort) != "" {
		return e
	}
	var o struct {
		Effort string `json:"effort"`
	}
	for _, raw := range []json.RawMessage{c.Reasoning, c.OutputConfig} {
		if len(raw) > 0 && fastjson.Decode(raw, &o) == nil {
			if e := ir.EffortOf(o.Effort); e != "" {
				return e
			}
		}
	}
	var th struct {
		Type   string `json:"type"`
		Budget int    `json:"budget_tokens"`
	}
	if len(c.Thinking) > 0 && fastjson.Decode(c.Thinking, &th) == nil && th.Type == "enabled" {
		return ir.EffortOfBudget(th.Budget)
	}
	return ""
}

// AudioType is the media type of a Chat input_audio's format: wav and mp3
// are OpenAI's, a type given whole is kept, and the others are taken as
// audio/<format>, as Gemini names them (audio/aac, audio/flac, audio/ogg).
func AudioType(format string) string {
	f := strings.ToLower(strings.TrimSpace(format))
	switch {
	case f == "":
		return "audio/wav"
	case strings.Contains(f, "/"):
		return f
	case f == "mpeg":
		return "audio/mp3"
	}
	return "audio/" + f
}

// ChatFile is a Chat Completions file part (a PDF, say) as a file of the
// request's, which a Gemini upstream is given as inline data and the
// others are told of (ir.AttachmentText), rather than left out for the model
// to answer as if it had read it (#934). Its data is a data: URL, or the
// bare base64 some clients send; one named only by its OpenAI file id is
// kept as that id.
func ChatFile(data, id, name string) (ir.Part, bool) {
	mt, _, _ := strings.Cut(mime.TypeByExtension(strings.ToLower(path.Ext(name))), ";")
	switch {
	case strings.HasPrefix(data, "data:"):
		if p := ImagePart(data); p.Data != "" {
			return ir.Part{Kind: ir.File, MediaType: cmp.Or(p.MediaType, mt, "application/octet-stream"), Data: p.Data}, true
		}
	case data != "":
		return ir.Part{Kind: ir.File, MediaType: cmp.Or(mt, "application/octet-stream"), Data: data}, true
	}
	if id != "" {
		return ir.Part{Kind: ir.File, MediaType: cmp.Or(mt, "application/octet-stream"), URL: id}, true
	}
	return ir.Part{}, false
}

// ImagePart reads a data: URL into an inline image, or keeps the URL.
func ImagePart(u string) ir.Part {
	if strings.HasPrefix(u, "data:") {
		if meta, data, ok := strings.Cut(strings.TrimPrefix(u, "data:"), ","); ok {
			mt := strings.TrimSuffix(meta, ";base64")
			return ir.Part{Kind: ir.Image, MediaType: mt, Data: data}
		}
	}
	return ir.Part{Kind: ir.Image, URL: u}
}

// ChatImage is an image as a Chat Completions image_url, with the detail
// the client asked for: Chat takes low, high and auto as they are, and
// Responses' original, which Chat lacks, is high, the closest it has.
func ChatImage(p ir.Part) map[string]any {
	u := map[string]any{"url": DataURL(p)}
	if d := chatDetail(p.Detail); d != "" {
		u["detail"] = d
	}
	return map[string]any{"type": "image_url", "image_url": u}
}

// chatDetail is detail as Chat Completions takes it, or "" for none.
func chatDetail(detail string) string {
	switch d := strings.ToLower(strings.TrimSpace(detail)); d {
	case "low", "high", "auto":
		return d
	case "original":
		return "high"
	}
	return ""
}

// ResponsesDetail is detail as a Responses input_image takes it: the
// client's own when the API knows it, else auto.
func ResponsesDetail(detail string) string {
	switch d := strings.ToLower(strings.TrimSpace(detail)); d {
	case "low", "high", "auto", "original":
		return d
	}
	return "auto"
}

func DataURL(p ir.Part) string {
	if p.URL != "" && p.Data == "" {
		return p.URL
	}
	return "data:" + p.MediaType + ";base64," + p.Data
}

// buildChat renders a request for a Chat Completions upstream.
// BuildHost is the host a request for p is built for. Cursor's plugin is
// "cursor" (plugin://cursor) moved or not: a moved one's Host is the
// built-in's, for show, which Cursor's is none, and its fast mode was lost
// on every request magpie translated (#1360).
func BuildHost(p provider.Provider) string {
	if p.IsPlugin() {
		switch id := p.PluginProvider(); id {
		case "cursor", provider.CommandCodePlanID, "devin", "qoder", "qoder-cn":
			// the plugin's own id, never the built-in's API host a moved
			// account shows (api.commandcode.ai), which lost a moved Command
			// Code Go conversation its reasoning
			return id
		}
	}
	return p.VendorHost()
}

// OpenAIToolResultText carries a failed result in its content, since Chat
// tool messages and Responses function outputs have no is_error field.
func OpenAIToolResultText(text string, failed bool) string {
	if !failed {
		return text
	}
	if strings.TrimSpace(text) == "" {
		return "Tool execution failed."
	}
	return "Error: " + text
}

// ChatReplaysReasoning is whether a Chat upstream wants a turn's reasoning
// back in reasoning_content: DeepSeek's models wherever they are served
// (#388), the model named as the provider names it (OpenCode Go's
// deepseek-v4.1-flash, whose host doesn't say so), Command Code's
// plugin, which replays it for a Go key as the built-in did to
// /alpha/generate, Qoder's, which sends it on as Qoder's own client
// does (uk.jent on Discord; plugin 0.2.42), and an official Moonshot or
// Kimi API host (kimiOfficialHost): its thinking models keep a turn's
// reasoning_content on the turns after (Preserved Thinking). Each of
// these is sent noReasoning on a tool turn that has none
// (ChatWantsReasoning).
//
// Devin's plugin reads it too (0.1.36, plugins#703) and gives it to a
// model that isn't Claude as the turn's thinking: swe-2 thinks on a tool
// loop's later steps only when the steps before carry theirs. Measured
// 2026-11-25 on swe-2-high through magpie, five read_file steps then the
// next: a streamed Chat request with each step's reasoning_content
// thought 5 of 5, the same without it 0 of 5, and a Codex Responses body
// with each step's reasoning item, built here without it, 0 of 5
// (@Anotiaww on X). Devin is sent no noReasoning: the plugin would give
// swe-2 a thought it never had.
func ChatReplaysReasoning(host, model string) bool {
	return ChatWantsReasoning(host, model) || host == "devin"
}

// ChatWantsReasoning is whether a Chat upstream that has a turn's
// reasoning back (ChatReplaysReasoning) wants some on every tool turn,
// noReasoning when the client kept none: DeepSeek refuses a request
// without it (#1462), Command Code's and Qoder's plugins read the space
// as none, and an official Moonshot or Kimi host asks for the field
// back in the same words (thinkingBackRefusal).
func ChatWantsReasoning(host, model string) bool {
	return strings.Contains(host, "deepseek") || strings.Contains(strings.ToLower(model), "deepseek") || host == provider.CommandCodePlanID || host == "qoder" || host == "qoder-cn" || kimiOfficialHost(host)
}

// kimiOfficialHost is one of the four official Moonshot or Kimi API
// hosts, whatever its case or port. A hostname with one of their names
// as a label or suffix, and a model whose name contains kimi served from
// there, is not one.
func kimiOfficialHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if name, port, err := net.SplitHostPort(h); err == nil {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
		h = name
	} else if strings.Contains(h, ":") {
		return false
	}
	h = strings.Trim(h, "[]")
	switch h {
	case "api.moonshot.ai", "api.moonshot.cn", "api.kimi.com", "api.kimi.ai":
		return true
	default:
		return false
	}
}

// JoinTexts joins text parts once, at their joined size: a long turn
// is many parts, and a Builder grown part by part copied the turn
// several times over on every request
func JoinTexts(content []map[string]any) string {
	if len(content) == 1 {
		return content[0]["text"].(string)
	}
	n := 0
	for _, c := range content {
		n += len(c["text"].(string))
	}
	var b strings.Builder
	b.Grow(n)
	for _, c := range content {
		b.WriteString(c["text"].(string))
	}
	return b.String()
}

// PairToolMessages mends the tool exchange of a Chat request's messages
// for upstreams that validate it strictly — Kimi answers a mismatch with
// 400 "tool_call_id is not found" or "an assistant message with
// 'tool_calls' must be followed by tool messages…", and OpenAI-style
// upstreams refuse the same shapes. It runs on every request built for a
// Chat upstream (Zed's xAI path included), and on a Chat client's own
// body relayed whose exchange doesn't pair (ToolPairsOut).
//
//   - the tool messages answering an assistant's tool_calls go in the
//     calls' order (an agent returns parallel results out of order);
//   - a second answer to the same call is dropped: the first answer
//     stands;
//   - a tool message answering no pending call — its call was answered
//     and flushed already, compacted away, or never there — becomes a
//     user message, so the result survives with no made-up call and no
//     id used twice, the way the Responses path's orphanedToolOutputs
//     turns an output without a call into a user message;
//   - a call left unanswered gets a synthetic error result, so the turn
//     can go on (an interrupted turn leaves its call pending); a turn's
//     calls split over consecutive assistant messages were joined into
//     one by ir.JoinSplitCalls before, so they are pending together (#1275);
//   - an assistant message with nothing in it — no text, no calls, no
//     reasoning — is dropped inside a pending exchange, where it would
//     sit between calls and their answers. One with neither text nor
//     calls was taken out before, wherever it stood
//     (WithoutSilentAssistants, #2599);
//   - a system or developer message between the calls and their tool
//     messages goes after them: DeepSeek takes it for the message after
//     the calls and refuses the request ("tool_use ids were found
//     without tool_result blocks immediately after"), and read as the
//     turn after them it gave the calls synthetic results and the real
//     ones went as user text.
func PairToolMessages(msgs []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	var pending []string          // calls of the last assistant message with tool_calls
	order := map[string]int{}     // a pending call's place among them
	answered := map[string]bool{} // pending calls a tool message answered
	var tools []map[string]any    // answers to pending, held for sorting
	var held []map[string]any     // system messages after pending's calls

	flushTools := func() {
		if len(tools) == 0 {
			return
		}
		sort.SliceStable(tools, func(i, j int) bool {
			return order[toolMsgID(tools[i])] < order[toolMsgID(tools[j])]
		})
		out = append(out, tools...)
		tools = nil
	}
	flushPending := func() {
		flushTools()
		for _, id := range pending {
			if !answered[id] {
				out = append(out, map[string]any{"role": "tool", "tool_call_id": id,
					"content": "[The result of this tool call is unavailable: the turn was interrupted.]"})
			}
		}
		pending, order, answered = nil, map[string]int{}, map[string]bool{}
		out = append(out, held...)
		held = nil
	}
	// toolAsUser turns a tool message that answers no pending call into a
	// user message carrying its result. A user message just emitted takes
	// the text in, so two user messages never stand in a row (some
	// models' chat templates turn them away).
	toolAsUser := func(m map[string]any) {
		text := contentText(m["content"])
		if strings.TrimSpace(text) == "" {
			text = "Tool result received."
		}
		if n := len(out); n > 0 && out[n-1]["role"] == "user" {
			if s, ok := out[n-1]["content"].(string); ok {
				out[n-1]["content"] = s + "\n\n" + text
				return
			}
		}
		out = append(out, map[string]any{"role": "user", "content": text})
	}

	for _, m := range msgs {
		switch m["role"] {
		case "assistant":
			calls, _ := m["tool_calls"].([]map[string]any)
			if len(calls) == 0 {
				if len(pending) > 0 && emptyAssistant(m) {
					// dropped before it can sit between the pending
					// calls and their answers; the exchange stays open
					continue
				}
				flushPending()
				out = append(out, m)
				continue
			}
			flushPending()
			out = append(out, m)
			for i, c := range calls {
				id, _ := c["id"].(string)
				pending = append(pending, id)
				order[id] = i
			}
		case "tool":
			id := toolMsgID(m)
			if _, ok := order[id]; !ok {
				// answers no pending call: the exchange in flight
				// closes first, so the user message never breaks its
				// adjacency, and the id is used nowhere else
				flushPending()
				toolAsUser(m)
				continue
			}
			if answered[id] {
				continue // a second answer: the first stands
			}
			answered[id] = true
			tools = append(tools, m)
		case "system", "developer":
			if len(pending) > 0 {
				// between the calls and their tool messages, which must
				// follow them at once (DeepSeek, Kimi): it goes after
				// them, and the results it stood before stay results
				held = append(held, m)
				continue
			}
			out = append(out, m)
		default:
			flushPending()
			out = append(out, m)
		}
	}
	flushPending()
	return out
}

// contentText is a Chat message content's text: the string, or its text
// parts joined, as a relayed client's tool message may hold them.
func contentText(c any) string {
	switch c := c.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, p := range c {
			if pm, _ := p.(map[string]any); pm != nil {
				if t, _ := pm["text"].(string); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// toolMsgID is a tool message's tool_call_id.
func toolMsgID(m map[string]any) string {
	id, _ := m["tool_call_id"].(string)
	return id
}

// emptyAssistant reports whether an assistant message carries nothing:
// no text, no tool calls, no reasoning.
func emptyAssistant(m map[string]any) bool {
	if calls, ok := m["tool_calls"].([]map[string]any); ok && len(calls) > 0 {
		return false
	}
	if s, _ := m["reasoning_content"].(string); strings.TrimSpace(s) != "" {
		return false
	}
	s, _ := m["content"].(string)
	return strings.TrimSpace(s) == ""
}

// silentAssistant reports whether a Chat message is an assistant turn
// that says nothing: no content or only blank text, and no tool_calls or
// function_call. It is what an agent keeps of a reply the user cut off
// before it said anything — only its thinking, an empty text, nothing —
// and DeepSeek, Kimi and the like turn the whole request away over it,
// "Invalid assistant message: content or tool_calls must be set", on
// every later turn of the conversation (#2599). reasoning_content is not
// content to them. A prefill to go on from (prefix, partial), a refusal
// and an audio reply say something and stay.
func silentAssistant(m map[string]any) bool {
	if m["role"] != "assistant" {
		return false
	}
	if m["prefix"] == true || m["partial"] == true || m["function_call"] != nil || m["audio"] != nil {
		return false
	}
	if s, _ := m["refusal"].(string); s != "" {
		return false
	}
	switch c := m["tool_calls"].(type) {
	case []map[string]any:
		if len(c) > 0 {
			return false
		}
	case []any:
		if len(c) > 0 {
			return false
		}
	case nil:
	default:
		return false
	}
	switch c := m["content"].(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(c) == ""
	case []any:
		for _, p := range c {
			pm, _ := p.(map[string]any)
			if t, _ := pm["text"].(string); pm == nil || pm["type"] != "text" || strings.TrimSpace(t) != "" {
				return false
			}
		}
		return true
	case []map[string]any:
		for _, pm := range c {
			if t, _ := pm["text"].(string); pm["type"] != "text" || strings.TrimSpace(t) != "" {
				return false
			}
		}
		return true
	}
	return false
}

// WithoutSilentAssistants leaves out of a Chat request's messages every
// assistant turn that says nothing (silentAssistant), and joins the user
// messages it stood between into one, as toolAsUser joins: some models'
// chat templates turn away two user messages in a row. Nothing of the cut
// turn reaches the model, as nothing of it reached the user. Every
// strict-template rule stays kept: a tool message still follows the turn
// with its call, and a tool message followed by the user's is what an
// agent sends whenever the user writes after a tool result. It reports
// whether it changed anything; the messages are edited in place.
func WithoutSilentAssistants(msgs []map[string]any) ([]map[string]any, bool) {
	if !slices.ContainsFunc(msgs, silentAssistant) {
		return msgs, false
	}
	out := make([]map[string]any, 0, len(msgs))
	dropped := false
	for _, m := range msgs {
		if silentAssistant(m) {
			dropped = true
			continue
		}
		if n := len(out); dropped && n > 0 && m["role"] == "user" && out[n-1]["role"] == "user" {
			if joined, ok := joinedUserContent(out[n-1]["content"], m["content"]); ok {
				prev := maps.Clone(out[n-1])
				prev["content"] = joined
				out[n-1] = prev
				continue
			}
		}
		dropped = false
		out = append(out, m)
	}
	return out, true
}

// joinedUserContent is two user messages' content as one: two texts with a
// blank line between them, else the parts of the first and then the
// second's, a text becoming a text part.
func joinedUserContent(a, b any) (any, bool) {
	as, aText := a.(string)
	bs, bText := b.(string)
	if aText && bText {
		return as + "\n\n" + bs, true
	}
	parts := func(c any) ([]any, bool) {
		switch c := c.(type) {
		case string:
			if strings.TrimSpace(c) == "" {
				return nil, true
			}
			return []any{map[string]any{"type": "text", "text": c}}, true
		case []any:
			return c, true
		case []map[string]any:
			out := make([]any, len(c))
			for i, p := range c {
				out[i] = p
			}
			return out, true
		}
		return nil, false
	}
	ap, aok := parts(a)
	bp, bok := parts(b)
	if !aok || !bok {
		return nil, false
	}
	return append(slices.Clip(ap), bp...), true
}

// AIStudioHost is Google AI Studio's Gemini API, whose OpenAI-compatible
// endpoint gives the model's thoughts only when asked for them.
const AIStudioHost = "generativelanguage.googleapis.com"

// GeminiCompat reports whether a Chat upstream at host serving model is
// Gemini's OpenAI-compatible API: AI Studio's own, or for a Gemini model a
// proxy on this machine or the LAN, which is most often one in front of it
// (X @saoyan25's). A relay elsewhere is not assumed to pass thinking_config
// on, or to take it.
func GeminiCompat(host, model string) bool {
	if host == AIStudioHost {
		return true
	}
	if !strings.Contains(strings.ToLower(model), "gemini") {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// ThinkingEffort moves the level the new Kimi Code (2.x) asks a Chat
// request for, inside its thinking switch ({"type":"enabled","effort":
// "high"}, #333), to reasoning_effort: where kimi-cli put it, beside
// thinking's type, and where the gateway and every other Chat API read it.
// A request that says reasoning_effort itself is left as it is.
func ThinkingEffort(body []byte) []byte {
	if !fastjson.BodyHas(body, `"effort"`) {
		return body
	}
	var v struct {
		ReasoningEffort *string        `json:"reasoning_effort"`
		Thinking        map[string]any `json:"thinking"`
	}
	if fastjson.Decode(body, &v) != nil || v.ReasoningEffort != nil {
		return body
	}
	effort, _ := v.Thinking["effort"].(string)
	if effort == "" {
		return body
	}
	delete(v.Thinking, "effort")
	return fastjson.WithFields(body, map[string]any{"reasoning_effort": effort, "thinking": v.Thinking})
}

// CacheKeyCamel names OpenCode 1's camelCase promptCacheKey, which it
// writes into a Chat body when its provider sets setCacheKey (#5468), as
// the prompt_cache_key every Chat API reads: a key of the request's own,
// for every route, and no field an upstream doesn't know. A
// prompt_cache_key the body has already is the one kept.
func CacheKeyCamel(body []byte) []byte {
	if !fastjson.BodyHas(body, `"promptCacheKey"`) {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if dec.Decode(&m) != nil {
		return body
	}
	key, ok := m["promptCacheKey"]
	if !ok {
		return body
	}
	delete(m, "promptCacheKey")
	if _, has := m["prompt_cache_key"]; !has && key != nil {
		m["prompt_cache_key"] = key
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false) // <, > and & as the agent wrote them
	if enc.Encode(m) != nil {
		return body
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n"))
}

// ThinkingConfigRefused is Gemini's thinking_config as unfit remembers a
// model on a provider that refused it: per model so a local multi-backend
// router (OmniRoute, #7821) keeps asking its real Gemini routes for thoughts
// after one backend such as Poe turns google away.
func ThinkingConfigRefused(model string) string { return "thinking_config\x00" + model }

// GoogleFieldsRefused is unfit's note that a Gemini-looking route's backend
// takes no google field at all (Poe's "does not support these request
// fields: google", #7821): it isn't Gemini's API, so its tool calls go
// without the thought signatures Gemini reads from extra_content.google,
// which the same backend turns away or fails on after a tool round
// (#7935). Per model, as ThinkingConfigRefused is. A refusal of
// thinking_config alone (extra_body, thinking) isn't this: a proxy in
// front of Gemini that won't take one still needs the signatures, which
// Gemini 3 turns a tool round away without.
func GoogleFieldsRefused(model string) string { return "google\x00" + model }

// Gemini3Levels are the levels Gemini 3 thinks at, of which a model may
// take only some (gemini-3.8-flash has no minimal): those it is asked at
// where its own aren't known.
var Gemini3Levels = []string{"minimal", "low", "medium", "high"}

// Gemini4Levels are the levels Gemini 4 and later think at where a model's
// own aren't known (Google's thinking reference lists MINIMAL, LOW, MEDIUM,
// HIGH, XHIGH).
var Gemini4Levels = []string{"minimal", "low", "medium", "high", "xhigh"}

// geminiLevelRefused is Gemini turning away a thinking level the model
// hasn't, which names thinking but isn't thinking_config turned away
// (refusesThinkingConfig): gemini-3.8-flash's 400 "Thinking level MINIMAL
// is not supported for this model. Please retry with other thinking level."
// at AI Studio's OpenAI-compatible API, and "Thinking level is unsupported:
// THINKING_LEVEL_MINIMAL" at Vertex AI's, for reasoning_effort minimal and
// thinking_level minimal alike; and gemini-3.1-pro-preview's
// "thinking_level MINIMAL is not supported by this model" at its
// generateContent.
var geminiLevelRefused = lazyre.New(`(?i)thinking[ _]level\W+(?:(minimal|low|medium|high|xhigh)\W+is not supported|is unsupported\W+thinking_level_(minimal|low|medium|high|xhigh))`)

// GeminiRefusedLevel is the thinking level Gemini turned away in body
// (geminiLevelRefused), or "".
func GeminiRefusedLevel(body []byte) string {
	m := geminiLevelRefused.FindSubmatch(body)
	if m == nil {
		return ""
	}
	return strings.ToLower(string(m[1]) + string(m[2]))
}

func ChatUsage(u ir.Usage) map[string]any {
	in := u.Prompt()
	out := map[string]any{"prompt_tokens": in, "completion_tokens": u.Output, "total_tokens": in + u.Output,
		"prompt_tokens_details":     map[string]any{"cached_tokens": u.CacheRead, "cache_write_tokens": u.CacheWrite},
		"completion_tokens_details": map[string]any{"reasoning_tokens": u.Reasoning}}
	if d := u.Deferred; d != nil && d.Prompt()+d.Output > 0 {
		out["magpie_deferred"] = map[string]any{"prompt_tokens": d.Prompt(), "completion_tokens": d.Output,
			"cached_tokens": d.CacheRead, "cache_write_tokens": d.CacheWrite}
	}
	// the web searches that ran in this reply (Usage.searches, page
	// fetches not among them), which Chat has no field of its own for:
	// told as magpie_searches, the name a plugin's relayed reply carries
	// (#9584), for billing only, never context, left out at zero
	if u.Searches > 0 {
		out["magpie_searches"] = u.Searches
	}
	return out
}

// LeadSpace is the white space a leading block of thinking may come
// after: a relay writing Windows line ends puts "\r\n" before its <think>
// (grok2api_python's grok-3-search: "\r\n<think>…</think>\r\n").
const LeadSpace = " \t\r\n"

// ThoughtTags are the tags a leading block of thinking comes between in a
// Chat reply's text, by its opening tag.
var ThoughtTags = map[string]string{"<thought>": "</thought>", "<thinking>": "</thinking>", "<think>": "</think>"}

// MdCode follows whether text read piece by piece is in Markdown code: an
// inline span, taken to end with its line, or a fenced block.
type MdCode struct {
	span  int  // the backticks the open inline span began with; 0 for none
	fence int  // the backticks the open fenced block began with; 0 for none
	mid   bool // past the line's leading spaces
}

// Find gives where close is first outside code in s, read on from the
// pieces before, or -1 and how many bytes at the end of s are held back
// for the next piece: a close tag or a run of backticks that may go on
// there. Unless last, that is; then nothing is held.
func (m *MdCode) Find(s, close string, last bool) (at, hold int) {
	for j := 0; j < len(s); {
		switch c := s[j]; {
		case c == '`':
			k := j
			for k < len(s) && s[k] == '`' {
				k++
			}
			if k == len(s) && !last {
				return -1, len(s) - j
			}
			switch n := k - j; {
			case m.fence > 0:
				if !m.mid && n >= m.fence {
					m.fence = 0
				}
			case m.span > 0:
				if n == m.span {
					m.span = 0
				}
			case !m.mid && n >= 3:
				m.fence = n
			default:
				m.span = n
			}
			m.mid = true
			j = k
		case c == '\n':
			m.span, m.mid = 0, false
			j++
		case c == ' ' || c == '\t':
			j++
		case c == '<' && m.span == 0 && m.fence == 0:
			if strings.HasPrefix(s[j:], close) {
				return j, 0
			}
			if !last && strings.HasPrefix(close, s[j:]) {
				return -1, len(s) - j
			}
			m.mid = true
			j++
		default:
			m.mid = true
			j++
		}
	}
	return -1, 0
}

// AfterThought is t without a leading thinking block (any of ThoughtTags,
// as a streamed reply's is read), a whole reply's thinking where its API
// leaves it in the text; t when it has none. No opening tag is a prefix of
// another's whole tag, so at most one matches.
func AfterThought(t string) string {
	lead := strings.TrimLeft(t, LeadSpace)
	for open, end := range ThoughtTags {
		rest, ok := strings.CutPrefix(lead, open)
		if !ok {
			continue
		}
		var m MdCode
		if i, _ := m.Find(rest, end, true); i >= 0 {
			return strings.TrimSpace(rest[i+len(end):])
		}
		return t
	}
	return t
}

// HeldCall is a tool call whose fragments came by turns with another's,
// held until the reply ends.
type HeldCall struct {
	Index    int
	ID, Sent string // the id the upstream gave, and the one the client is given
	Name     string
	Args     strings.Builder
}

// ChatChoiceIndex accepts numeric indexes and numeric strings without
// changing how a missing or unreadable index is handled. JSON numbers such
// as 1.0 and 1 are the same choice.
func ChatChoiceIndex(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	var text string
	if fastjson.Decode(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	var n json.Number
	if fastjson.Decode(raw, &n) != nil {
		return "", false
	}
	index, err := n.Int64()
	if err != nil {
		var f float64
		if fastjson.Decode(raw, &f) != nil || f < 0 || f != float64(int64(f)) {
			return "", false
		}
		index = int64(f)
	}
	if index < 0 {
		return "", false
	}
	return fmt.Sprint(index), true
}

func StopFromChat(s string) string {
	switch s {
	case "length":
		return "length"
	case "tool_calls", "function_call":
		return "tool"
	case "content_filter", "content-filter", "sensitive": // "sensitive": Zhipu's filter
		return "filter"
	}
	return "stop"
}

func StopToChat(s string) string {
	switch s {
	case "length":
		return "length"
	case "tool":
		return "tool_calls"
	case "filter":
		return "content_filter"
	}
	return "stop"
}

// RenderChat is the non-streaming reply.
func RenderChat(res ir.Result, model string) []byte {
	msg := map[string]any{"role": "assistant", "content": nil}
	var calls []map[string]any
	var think string
	var details []any
	for _, p := range res.Parts {
		switch p.Kind {
		case ir.Text:
			if p.Signature != "" {
				// Gemini's signature on its text, in reasoning_details for
				// the client to send back with the turn (TextSigDetail)
				details = append(details, TextSigDetail(p.Signature, len(details)))
			}
			if p.Text == "" && p.Signature != "" {
				continue // only the signature
			}
			if msg["content"] == nil {
				msg["content"] = p.Text
			} else {
				msg["content"] = msg["content"].(string) + p.Text
			}
		case ir.Thinking:
			think += p.Text
		case ir.ToolCall:
			id := p.ID
			if id == "" {
				id = "call_" + NewID()
			}
			calls = append(calls, map[string]any{"id": id, "type": "function",
				"function": map[string]any{"name": p.Name, "arguments": ir.ArgsString(p)}})
		}
	}
	if len(calls) > 0 {
		msg["tool_calls"] = calls
	}
	if think != "" {
		msg["reasoning_content"] = think
	}
	if len(details) > 0 {
		msg["reasoning_details"] = details
	}
	id := res.ID
	if id == "" {
		id = NewID()
	}
	if !strings.HasPrefix(id, "chatcmpl-") {
		id = "chatcmpl-" + id
	}
	if res.Model != "" {
		model = res.Model
	}
	b, _ := json.Marshal(map[string]any{"id": id, "object": "chat.completion", "created": time.Now().Unix(), "model": model,
		"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": StopToChat(res.Stop)}},
		"usage":   ChatUsage(res.Usage)})
	return b
}

// ChatGoogleTool reads a Chat request's tool that is one of Google's own,
// keyed by its name ({"googleSearch":{}}) or typed with it
// ({"type":"url_context"}, its settings under the same name if any): ok
// when it is one.
func ChatGoogleTool(t gjson.Result) (search bool, kept []json.RawMessage, ok bool) {
	var m map[string]json.RawMessage
	if !t.IsObject() || json.Unmarshal([]byte(t.Raw), &m) != nil {
		return false, nil, false
	}
	if typ := snakeToCamel(t.Get("type").String()); typ != "" {
		if !googleSearchTools[typ] && !googleToolNames[typ] {
			return false, nil, false
		}
		v := m[t.Get("type").String()]
		if len(v) == 0 {
			v = m[typ]
		}
		search, kept = GoogleTools(map[string]json.RawMessage{typ: v}, true)
		return search, kept, true
	}
	delete(m, "type")
	search, kept = GoogleTools(m, true)
	return search, kept, search || len(kept) > 0
}

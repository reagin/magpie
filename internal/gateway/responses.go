package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudeseal"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
)

// ---- OpenAI Responses -------------------------------------------------------

// A custom tool takes free text, not JSON: Codex's apply_patch and, for
// the models its catalog puts in code mode (gpt-6.1-sol, gpt-6-luna…),
// exec, through which every other tool of Codex's is called (#534: offered
// none, the model said it had only the collaboration and wait tools). A
// model magpie translates for is offered it as a function taking the text
// as its one argument, and its call goes back to Codex as the
// custom_tool_call Codex runs, the text as its input.

// textFormat splits a Responses client's text into the rest of it and
// the format it asks the answer in (text.format), which is asked for again
// in each upstream's own words. A format of plain text stays where it was.
func textFormat(text json.RawMessage) (json.RawMessage, *ir.Format) {
	var fields map[string]json.RawMessage
	if fastjson.Decode(text, &fields) != nil {
		return text, nil
	}
	f := openAIFormat(fields["format"])
	if f == nil {
		return text, nil
	}
	delete(fields, "format")
	if len(fields) == 0 {
		return nil, f
	}
	rest, _ := json.Marshal(fields)
	return rest, f
}

func parseResponses(body []byte) (*Request, error) { return readResponses(body, false) }

// readResponses is parseResponses; for facts (readFacts) it leaves out what
// they never read: the assistant's words, its calls' arguments and the
// tools' outputs, each decoded into strings of their own, and the copies
// of raw values a parse kept would need. Run on every request, a long
// Codex conversation's tool outputs were most of the parse (#3394).
func readResponses(body []byte, facts bool) (*Request, error) {
	return readResponsesFor(body, facts, false)
}

// readResponsesFor keeps instruction roles and positions on Responses-to-
// Responses turns. Other APIs keep their existing system/cache mapping.
func readResponsesFor(body []byte, facts, keepInstructions bool) (*Request, error) {
	decode := fastjson.Decode
	if facts {
		decode = fastjson.DecodeFacts
	}
	// Responses Lite's tools, sent as the first input item (#350)
	body = liftAdditionalTools(body)
	var q wire.ResponsesRequest
	if err := decode(body, &q); err != nil {
		return nil, fmt.Errorf("invalid request: %v", err)
	}
	r := &Request{
		Request: ir.Request{
			Model:          q.Model,
			System:         q.Instructions,
			MaxTokens:      q.MaxOutputTokens,
			Temp:           q.Temperature,
			TopP:           q.TopP,
			Stream:         q.Stream,
			Parallel:       q.ParallelToolCalls,
			Fast:           q.ServiceTier == "priority" || q.ServiceTier == "ultrafast",
			Ultrafast:      q.ServiceTier == "ultrafast",
			Tier:           q.ServiceTier,
			CacheKey:       q.PromptCacheKey,
			Include:        q.Include,
			ClientMetadata: wire.SentRaw(q.ClientMetadata),
			AccessPrograms: q.AccessPrograms,
		},
	}
	r.Text, r.Format = textFormat(wire.SentRaw(q.Text))
	if q.Instructions != "" {
		r.systemParts = []string{q.Instructions}
	}
	// a Responses client's turns go to Claude with hour-long cache marks,
	// unless it asked for its prompt to be kept in memory only
	r.hourMarks = q.PromptCacheRetention != "in_memory"
	// the instruction roles the client sent stand where they stood, and go
	// back as they came (#2532)
	r.instructionsKept = keepInstructions
	if q.Reasoning != nil {
		r.Effort = ir.ResponsesEffort(q.Reasoning.Effort)
		r.Thinking = true
		r.ThinkOff = strings.EqualFold(strings.TrimSpace(q.Reasoning.Effort), "none")
	}
	var found []wire.ResponsesTool // what Codex's tool searches found
	var s string
	trimmedIn := fastjson.Trim(q.Input)
	if (len(trimmedIn) == 0 || trimmedIn[0] != '[') && fastjson.Decode(q.Input, &s) == nil {
		r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: s}}})
	} else {
		var items []wire.ResponsesItem
		if err := decode(q.Input, &items); err != nil {
			return nil, fmt.Errorf("invalid input: %v", err)
		}
		// replied: the conversation has had a turn answered. Codex adds a
		// developer message where its context changed (world state, settings,
		// a model switch) and keeps it there; lifted into the system prompt it
		// changed the prompt's very start, so the whole conversation was
		// written to the vendor's cache again (Anthropic's system comes
		// first; a Claude subscription's waiting run is found by it) (#502)
		replied := false
		// mode: the conversation's latest Codex collaboration mode block;
		// sysModes: those lifted into the system prompt (wire.LatestModeInSystem)
		var mode string
		var sysModes []string
		var rawItems []json.RawMessage // decoded only for native standalone outputs and sealed reasoning
		for i, it := range items {
			if it.Role == "assistant" || strings.HasPrefix(it.Type, "function_call") || strings.HasPrefix(it.Type, "custom_tool_call") || strings.HasPrefix(it.Type, "tool_search") || it.Type == "reasoning" {
				replied = true
			}
			switch {
			case it.Type == "input_file":
				// a file part as its own item: dropped whole before, it
				// reached the model only when the request was relayed as
				// sent (#5452). A video rides the video machinery (#6135)
				if mt := videoFileType(it.FileData, it.Filename); mt != "" {
					if v, ok := videoPart(it.FileData, mt, it.Filename); ok {
						r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{v}})
					}
				} else if p, ok := wire.ChatFile(it.FileData, it.FileID, it.Filename); ok {
					r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{p}})
				}
			case it.Type == "message" || (it.Type == "" && it.Role != ""):
				role := "user"
				if it.Role == "assistant" {
					role = "assistant"
				}
				var parts []ir.Part
				if facts {
					if role != "assistant" {
						parts = responsesFactParts(it.Content)
					}
				} else {
					parts = responsesParts(it.Content)
				}
				if it.Role == "system" || it.Role == "developer" {
					for _, p := range parts {
						if p.Kind == ir.Text && p.Text != "" {
							r.systemParts = append(r.systemParts, p.Text)
						}
						if wire.IsCollaborationMode(p) {
							mode = p.Text
							if !replied && !keepInstructions {
								sysModes = append(sysModes, p.Text)
							}
						}
					}
				}
				if keepInstructions && (it.Role == "system" || it.Role == "developer") {
					r.Messages = append(r.Messages, ir.Message{Role: it.Role, Parts: parts})
					continue
				}
				if (it.Role == "system" || it.Role == "developer") && replied {
					// in place, told as the system's, not the user's words
					if t := ir.JoinedText(parts); t != "" {
						r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: "<system-reminder>\n" + t + "\n</system-reminder>"}}})
					}
					continue
				}
				if it.Role == "system" || it.Role == "developer" {
					if t := ir.JoinedText(parts); t != "" {
						if r.System != "" {
							r.System += "\n\n"
						}
						r.System += t
					}
					continue
				}
				r.Messages = append(r.Messages, ir.Message{Role: role, Parts: parts})
			case it.Type == "configuration_update":
				// the agent changed its effort mid-thread: the last
				// change is the one the turn is asked at (effortUpdated)
				if q.Reasoning != nil && it.Reasoning != nil && it.Reasoning.Effort != "" {
					r.Effort = ir.ResponsesEffort(it.Reasoning.Effort)
					r.ThinkOff = strings.EqualFold(strings.TrimSpace(it.Reasoning.Effort), "none")
				}
			case it.Type == "agent_message":
				// MultiAgentV2 hands a subagent its task, and agents their
				// messages to each other, as this item: what it says is the
				// user's turn for the agent that receives it.
				if parts := responsesParts(it.Content); len(parts) > 0 {
					r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: parts})
				}
			case it.Type == "function_call":
				name := it.Name
				if it.Namespace != "" {
					name = wire.FlatName(it.Namespace, it.Name)
				}
				r.Messages = append(r.Messages, ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.ToolCall, ID: it.CallID, Name: name, Args: ir.ParseArgs(string(it.Arguments))}}})
			case it.Type == "custom_tool_call":
				name := it.Name
				if it.Namespace != "" {
					name = wire.FlatName(it.Namespace, it.Name)
				}
				args, _ := json.Marshal(map[string]string{"input": it.Input})
				r.Messages = append(r.Messages, ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.ToolCall, ID: it.CallID, Name: name, Args: args}}})
			case it.Type == "tool_search_call":
				r.Messages = append(r.Messages, ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.ToolCall, ID: it.CallID, Name: wire.ToolSearch, Args: ir.ParseArgs(string(it.Arguments))}}})
			case it.Type == "tool_search_output":
				found = append(found, it.Tools...)
				// the tools it found, loaded here: where the upstream takes
				// them in place (Request.LoadedInPlace) they go after this
				// result, and the tools and earlier items keep the prefix
				r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult, CallID: it.CallID, Text: wire.SearchFound(it.Tools), Loads: wire.FoundNames(it.Tools)}}})
			case (it.Type == "function_call_output" || it.Type == "custom_tool_call_output") && facts:
				r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult, CallID: it.CallID}}})
			case it.Type == "function_call_output" || it.Type == "custom_tool_call_output":
				out, images, audio := toolOutput(it.Output)
				part := ir.Part{Kind: ir.ToolResult, CallID: it.CallID, Text: out, Images: images, Audio: audio}
				if it.CallID == "" {
					// Native account requests may still need translation to
					// collect a streamed response for a non-streaming client.
					// Retain the original notification, including absent IDs.
					if rawItems == nil {
						_ = fastjson.Decode(q.Input, &rawItems)
					}
					_ = fastjson.Decode(rawItems[i], &part.Standalone)
				}
				r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{part}})
			case it.Type == "reasoning":
				// the reasoning itself when the item carries it, else its
				// summary (all magpie gives a client of a translated reply)
				var b strings.Builder
				var content []wire.ResponsesText
				_ = fastjson.Decode(it.Content, &content)
				for _, c := range content {
					if c.Type == "reasoning_text" {
						b.WriteString(c.Text)
					}
				}
				if b.Len() == 0 {
					for _, s := range it.Summary {
						b.WriteString(s.Text)
					}
				}
				part := ir.Part{Kind: ir.Thinking, Text: b.String()}
				if block, ours := claudeseal.Open(it.EncryptedContent); ours {
					// Claude's block, which magpie gave the client to carry
					// back: as Claude wrote it, and never to a Responses API
					// (claude.WithoutSeals). One that can't be read is its
					// summary, as before.
					part = claude.Part(block, part)
				} else if it.EncryptedContent != "" {
					// sealed: the item goes back to a Responses API as it
					// came, id, summary and all (#1445)
					if rawItems == nil {
						_ = fastjson.Decode(q.Input, &rawItems)
					}
					if i < len(rawItems) {
						part.Sealed, part.SealedBy = rawItems[i], ir.SealResponses
					}
				}
				if part.Text != "" || part.Sealed != nil || part.Signature != "" {
					r.Messages = append(r.Messages, ir.Message{Role: "assistant", Parts: []ir.Part{part}})
				}
			case it.Type == "web_search_call" && it.Action != nil && strings.TrimSpace(it.Action.Query) != "":
				// where a search ran in the turn: magpie's own search round
				// for a Claude reply is put back (wire.SearchRoundsBack), and
				// otherwise it goes, as before
				var hits []ir.Hit
				for _, s := range it.Action.Sources {
					if s.URL != "" {
						hits = append(hits, ir.Hit{URL: s.URL})
					}
				}
				r.Messages = append(r.Messages, ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Search, ID: it.ID, Text: it.Action.Query, Hits: hits}}})
			}
		}
		r.System = wire.LatestModeInSystem(r.System, sysModes, mode)
	}
	r.Messages = wire.MergeTurns(r.Messages)
	sent := len(q.Tools)
	offer := func(i int, t ir.Tool, ns ir.NamespacedTool) {
		// a tool searched for twice, or sent as well, is offered once
		if i >= sent && slices.ContainsFunc(r.Tools, func(o ir.Tool) bool { return o.Name == t.Name }) {
			return
		}
		if ns != (ir.NamespacedTool{}) {
			if r.Namespaced == nil {
				r.Namespaced = map[string]ir.NamespacedTool{}
			}
			r.Namespaced[t.Name] = ns
		}
		r.Tools = append(r.Tools, t)
	}
	// the tools Codex's searches found are offered after those it sent, as
	// Codex does not send them again
	for i, t := range append(q.Tools, found...) {
		if strings.HasPrefix(t.Type, "web_search") {
			r.WebSearch = true
			if len(t.ExternalWebAccess) > 0 {
				r.WebAccess = t.ExternalWebAccess
			}
			if len(t.AllowedDomains) > 0 || len(t.BlockedDomains) > 0 ||
				(t.Filters != nil && (len(t.Filters.AllowedDomains) > 0 || len(t.Filters.BlockedDomains) > 0)) {
				r.WebSearchScoped = true
			}
		}
		// a tool a search found is loaded where its result is
		// (Part.Loads), not from the start
		searched := i >= sent
		switch t.Type {
		case "function":
			offer(i, ir.Tool{Name: t.Name, Description: t.Description, Schema: wire.Unsealed(t.Parameters), Strict: t.Strict != nil && *t.Strict, Deferred: searched}, ir.NamespacedTool{})
		case "custom":
			offer(i, ir.Tool{Name: t.Name, Description: wire.CustomDescription(t), Schema: wire.CustomSchema, Deferred: searched}, ir.NamespacedTool{Name: t.Name, Custom: true})
		case "namespace":
			// offered flat, as few models know namespaces; a call is given
			// its namespace back on the way out
			for _, nt := range t.Tools {
				flat := wire.FlatName(t.Name, nt.Name)
				switch nt.Type {
				case "function":
					offer(i, ir.Tool{Name: flat, Description: nt.Description, Schema: wire.Unsealed(nt.Parameters), Strict: nt.Strict != nil && *nt.Strict, Deferred: searched}, ir.NamespacedTool{Namespace: t.Name, Name: nt.Name})
				case "custom":
					offer(i, ir.Tool{Name: flat, Description: wire.CustomDescription(nt), Schema: wire.CustomSchema, Deferred: searched}, ir.NamespacedTool{Namespace: t.Name, Name: nt.Name, Custom: true})
				}
			}
		case wire.ToolSearch:
			if t.Execution == "client" {
				offer(i, ir.Tool{Name: wire.ToolSearch, Description: t.Description, Schema: t.Parameters}, ir.NamespacedTool{Search: true})
			}
		}
	}
	var tc string
	if fastjson.Decode(q.ToolChoice, &tc) == nil {
		r.ToolChoice = tc
	} else {
		var o struct {
			Type  string `json:"type"`
			Name  string `json:"name"`
			Mode  string `json:"mode"`
			Tools []struct {
				Type      string `json:"type"`
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"tools"`
		}
		if fastjson.Decode(q.ToolChoice, &o) == nil {
			switch o.Type {
			case "allowed_tools":
				if o.Mode != "auto" && o.Mode != "required" {
					return nil, fmt.Errorf("invalid allowed_tools mode %q", o.Mode)
				}
				r.ToolChoice = o.Mode
				allowed := make(map[string]bool, len(o.Tools))
				webSearch := false
				for _, tool := range o.Tools {
					switch {
					case (tool.Type == "function" || tool.Type == "custom") && tool.Name != "":
						if tool.Namespace != "" {
							allowed[wire.FlatName(tool.Namespace, tool.Name)] = true
						} else {
							allowed[tool.Name] = true
						}
					case strings.HasPrefix(tool.Type, "web_search"):
						webSearch = true
					}
				}
				r.WebSearch = r.WebSearch && webSearch
				var tools []ir.Tool
				for _, tool := range r.Tools {
					if allowed[tool.Name] {
						tools = append(tools, tool)
					}
				}
				r.Tools = tools
				for name := range r.Namespaced {
					if !allowed[name] {
						delete(r.Namespaced, name)
					}
				}
			case "function":
				if o.Name != "" {
					r.ToolChoice = "name:" + o.Name
				}
			}
		}
	}
	r.Messages = wire.SearchRoundsBack(r.Messages, searchTool(r.Tools).Name)
	return r, nil
}

// orphanedToolOutputs turns a tool result with no call ID into a user message.
// Codex uses standalone outputs for cross-thread notifications. Backends
// requiring paired outputs still need the delivered text, without a fake call ID.
func orphanedToolOutputs(body []byte) []byte {
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return body
	}
	input, isList := fastjson.InputList(q["input"])
	if !isList {
		return body
	}
	changed := false
	out := make([]json.RawMessage, 0, len(input))
	var pending []json.RawMessage
	inCalls, hadResults := false, false
	flush := func() {
		out = append(out, pending...)
		pending = nil
	}
	for _, raw := range input {
		var item struct {
			Type   string          `json:"type"`
			CallID string          `json:"call_id"`
			Output json.RawMessage `json:"output"`
		}
		if fastjson.DecodeView(raw, &item) != nil {
			flush()
			inCalls = false
			out = append(out, raw)
			continue
		}
		isOutput := item.Type == "function_call_output" || item.Type == "custom_tool_call_output"
		if !isOutput || item.CallID != "" {
			switch item.Type {
			case "function_call", "custom_tool_call", "tool_search_call":
				if hadResults {
					flush()
				}
				inCalls, hadResults = true, false
			case "function_call_output", "custom_tool_call_output", "tool_search_output":
				// Keep a run of tool results directly after its calls.
				hadResults = true
			default:
				flush()
				inCalls = false
			}
			out = append(out, raw)
			continue
		}
		// a recording is told of in the text: a Chat upstream's user
		// message takes no audio from magpie (chat.go's File)
		text, images, _ := toolOutput(item.Output)
		content := []map[string]any{}
		if text != "" {
			content = append(content, map[string]any{"type": "input_text", "text": text})
		}
		for _, image := range images {
			content = append(content, map[string]any{"type": "input_image", "detail": wire.ResponsesDetail(image.Detail), "image_url": wire.DataURL(image)})
		}
		if len(content) == 0 {
			content = append(content, map[string]any{"type": "input_text", "text": "Tool result received."})
		}
		message, _ := fastjson.MarshalPlain(map[string]any{"type": "message", "role": "user", "content": content})
		if inCalls {
			// Chat rejects a user message between tool_calls and results,
			// including between the results of parallel calls.
			pending = append(pending, message)
		} else {
			out = append(out, message)
		}
		changed = true
	}
	flush()
	if !changed {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(out)
	encoded, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return encoded
}

// responseInstructions applies the existing cache-preserving mapping only
// at an API that cannot keep native Responses instruction items.
func responseInstructions(r *Request) *Request {
	if !slices.ContainsFunc(r.Messages, func(m ir.Message) bool { return m.Role == "system" || m.Role == "developer" }) {
		return r
	}
	out := *r
	out.Messages = nil
	replied := false
	for _, m := range r.Messages {
		if m.Role == "assistant" || slices.ContainsFunc(m.Parts, func(p ir.Part) bool {
			return p.Kind == ir.ToolCall || p.Kind == ir.ToolResult || p.Kind == ir.Thinking
		}) {
			replied = true
		}
		if m.Role == "system" || m.Role == "developer" {
			if t := ir.JoinedText(m.Parts); t != "" {
				if replied {
					out.Messages = append(out.Messages, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: "<system-reminder>\n" + t + "\n</system-reminder>"}}})
				} else {
					if out.System != "" {
						out.System += "\n\n"
					}
					out.System += t
				}
			}
			continue
		}
		out.Messages = append(out.Messages, m)
	}
	out.Messages = wire.MergeTurns(out.Messages)
	return &out
}

// responsesFactParts reads the part kinds and text of a Responses message for
// readFacts without unquoting or copying inline image/file payloads.
func responsesFactParts(raw json.RawMessage) []ir.Part {
	trimmed := fastjson.Trim(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '"' {
		if s, ok := fastjson.FactStringView(trimmed); ok && s != "" {
			return []ir.Part{{Kind: ir.Text, Text: s}}
		}
		return nil
	}
	if trimmed[0] != '[' {
		return nil
	}
	var out []ir.Part
	fallback := false
	fastjson.EachElement(trimmed, func(el []byte) bool {
		if len(el) == 0 || bytes.Equal(el, []byte("null")) {
			return true
		}
		if el[0] != '{' {
			fallback = true
			return false
		}
		var typ, textRaw, imgRaw, fileData, fileURL, fileID, fileName, fileObj []byte
		fastjson.EachMember(el, func(k, v []byte) bool {
			switch {
			case fastjson.KeyIs(k, "type"):
				if v[0] != '"' && v[0] != 'n' {
					fallback = true
					return false
				}
				if s, ok := fastjson.StringBytes(v); ok {
					typ = s
				}
			case fastjson.KeyIs(k, "text"):
				if v[0] != '"' && v[0] != 'n' {
					fallback = true
					return false
				}
				textRaw = v
			case fastjson.KeyIs(k, "image_url"):
				imgRaw = v
			case fastjson.KeyIs(k, "file_data"):
				fileData = v
			case fastjson.KeyIs(k, "file_url"):
				fileURL = v
			case fastjson.KeyIs(k, "file_id"):
				fileID = v
			case fastjson.KeyIs(k, "filename"):
				fileName = v
			case fastjson.KeyIs(k, "file"):
				fileObj = v
			case fastjson.IsFoldOnlyKey(k, "type"), fastjson.IsFoldOnlyKey(k, "text"),
				fastjson.IsFoldOnlyKey(k, "image_url"), fastjson.IsFoldOnlyKey(k, "file_data"),
				fastjson.IsFoldOnlyKey(k, "file_url"), fastjson.IsFoldOnlyKey(k, "file_id"),
				fastjson.IsFoldOnlyKey(k, "filename"), fastjson.IsFoldOnlyKey(k, "file"):
				fallback = true
				return false
			}
			return true
		})
		if fallback {
			return false
		}
		switch string(typ) {
		case "input_text", "output_text", "text":
			var t string
			if len(textRaw) > 0 && textRaw[0] == '"' {
				var ok bool
				if t, ok = fastjson.FactStringView(textRaw); !ok {
					fallback = true
					return false
				}
			}
			out = append(out, ir.Part{Kind: ir.Text, Text: t})
		case "input_image":
			if fastjson.StringNonEmpty(imgRaw) {
				out = append(out, ir.Part{Kind: ir.Image})
			}
		case "input_file":
			var nestedFD, nestedFID []byte
			if len(fileObj) > 0 && fileObj[0] == '{' {
				fastjson.EachMember(fileObj, func(k, v []byte) bool {
					switch {
					case fastjson.KeyIs(k, "file_data"):
						nestedFD = v
					case fastjson.KeyIs(k, "file_id"):
						nestedFID = v
					case fastjson.IsFoldOnlyKey(k, "file_data"), fastjson.IsFoldOnlyKey(k, "file_id"):
						fallback = true
						return false
					}
					return true
				})
				if fallback {
					return false
				}
			}
			var srcRaw []byte
			switch {
			case fastjson.StringNonEmpty(fileData):
				srcRaw = fileData
			case fastjson.StringNonEmpty(fileURL):
				srcRaw = fileURL
			case fastjson.StringNonEmpty(nestedFD):
				srcRaw = nestedFD
			}
			if len(srcRaw) > 0 {
				if fastjson.DataNonEmpty(srcRaw) {
					out = append(out, ir.Part{Kind: ir.File})
				} else {
					fallback = true
					return false
				}
			} else if fastjson.StringNonEmpty(fileID) || fastjson.StringNonEmpty(nestedFID) {
				var fn string
				if fastjson.StringNonEmpty(fileName) {
					var ok bool
					if fn, ok = fastjson.FactStringView(fileName); !ok {
						fallback = true
						return false
					}
				}
				if videoFileType("", fn) == "" {
					out = append(out, ir.Part{Kind: ir.File})
				}
			}
		}
		return true
	})
	if fallback {
		return responsesParts(raw)
	}
	return out
}

func responsesParts(raw json.RawMessage) []ir.Part {
	trimmed := fastjson.Trim(raw)
	var s string
	if (len(trimmed) == 0 || trimmed[0] != '[') && fastjson.Decode(raw, &s) == nil {
		if s == "" {
			return nil
		}
		return []ir.Part{{Kind: ir.Text, Text: s}}
	}
	var items []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL string `json:"image_url"`
		Detail   string `json:"detail"`
		FileData string `json:"file_data"`
		FileURL  string `json:"file_url"`
		FileID   string `json:"file_id"`
		Filename string `json:"filename"`
		File     struct {
			FileData string `json:"file_data"`
			FileID   string `json:"file_id"`
			Filename string `json:"filename"`
		} `json:"file"`
	}
	fastjson.Decode(raw, &items)
	var out []ir.Part
	for _, it := range items {
		switch it.Type {
		case "input_text", "output_text", "text":
			out = append(out, ir.Part{Kind: ir.Text, Text: it.Text})
		case "input_image":
			if it.ImageURL != "" {
				im := wire.ImagePart(it.ImageURL)
				im.Detail = it.Detail
				out = append(out, im)
			}
		case "input_file":
			// a video rides the video machinery (#6135); every other file,
			// a PDF say, is a file part, which the encoders write in their
			// own tongue (#5452) — dropped whole before, it reached the
			// model only when the request was relayed as sent
			src := cmp.Or(it.FileData, it.FileURL, it.File.FileData)
			if mt := videoFileType(src, it.Filename); mt != "" {
				if v, ok := videoPart(src, mt, it.Filename); ok {
					out = append(out, v)
				}
			} else if p, ok := wire.ChatFile(src, cmp.Or(it.FileID, it.File.FileID), cmp.Or(it.Filename, it.File.Filename)); ok {
				out = append(out, p)
			}
		}
	}
	return out
}

// buildResponses renders a request for a Responses upstream.
func buildResponses(r *Request, model, host string, rejectTemp bool) []byte {
	// A translated request's system or developer message (Claude Code's
	// environment as a {role: "system"} message) is the harness's, not an
	// instruction item of a Responses client's own: it is folded into the
	// instructions as the Chat and Anthropic builds fold it
	// (responseInstructions) — a backend that takes user, assistant and
	// developer alone refuses the role with a 400 the agent sees (#4632).
	// A Responses client's own instruction items were kept by the read
	// (#2532) and go where they stood; so do a codex account's, which its
	// send says as developer ones in place (codexBody, buildFor).
	if !r.instructionsKept {
		r = responseInstructions(r)
	}
	// A turn's reasoning goes back as a reasoning item, as a model that
	// thinks between tool calls wants it (DeepSeek: "The reasoning_text in
	// the thinking mode must be passed back", #388). Only a DeepSeek model
	// gets it: OpenAI's and those in front of it read only their own
	// sealed reasoning, and may refuse an item without it.
	replay := wire.ReplaysReasoning(model, host)
	var input []any
	// a deferred tool a result loaded goes in an additional_tools item
	// after that result and the results beside it, once, where the
	// upstream takes one (Request.LoadedInPlace, #2660)
	deferred := map[string]ir.Tool{}
	placed := map[string]bool{}
	if r.LoadedInPlace {
		for _, t := range r.Tools {
			if t.Deferred {
				deferred[t.Name] = t
			}
		}
	}
	var loaded []any
	flushLoaded := func() {
		if len(loaded) > 0 {
			input = append(input, map[string]any{"type": "additional_tools", "role": "developer", "tools": loaded})
			loaded = nil
		}
	}
	// a second answer to one call is left out, as the Chat and Messages
	// builds leave it (wire.DropSecondAnswers)
	for _, m := range wire.DropSecondAnswers(r.Messages) {
		var content []map[string]any
		flushMsg := func() {
			if len(content) == 0 {
				return
			}
			flushLoaded()
			input = append(input, map[string]any{"type": "message", "role": m.Role, "content": content})
			content = nil
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case ir.Text:
				if p.Text == "" && p.Signature != "" {
					continue // only Gemini's signature, which is Gemini's
				}
				t := "input_text"
				if m.Role == "assistant" {
					t = "output_text"
				}
				content = append(content, map[string]any{"type": t, "text": p.Text})
			case ir.File:
				if r.audioOn && isAudio(p) && p.Data != "" && m.Role == "user" {
					// a sound, to a Codex account's model that hears
					// one, in the shape Codex sends it (codex_audio.go)
					content = append(content, map[string]any{"type": "input_audio", "audio_url": wire.DataURL(p)})
				} else if m.Role != "assistant" && p.MediaType == "application/pdf" && p.Data != "" {
					// the file itself, in Responses' own tongue (#5452):
					// file_data goes with a filename, and a PDF is the
					// file every Responses model reads
					content = append(content, map[string]any{"type": "input_file", "filename": "document.pdf", "file_data": "data:" + p.MediaType + ";base64," + p.Data})
				} else {
					// a file only referenced (a Gemini fileUri, another
					// host's file id) is told of: Responses' file_id is
					// OpenAI's own, not that reference (#5452)
					t := "input_text"
					if m.Role == "assistant" {
						t = "output_text"
					}
					content = append(content, map[string]any{"type": t, "text": ir.AttachmentText(p)})
				}
			case ir.Image:
				if m.Role != "assistant" {
					content = append(content, map[string]any{"type": "input_image", "detail": wire.ResponsesDetail(p.Detail), "image_url": wire.DataURL(p)})
				}
			case ir.Thinking:
				if !replay && wire.SealedReasoning(p) {
					// a Responses API's own sealed reasoning goes back as
					// it came: id, summary and encrypted_content (#1445)
					flushMsg()
					flushLoaded()
					input = append(input, p.Sealed)
				} else if replay && p.Text != "" {
					flushMsg()
					flushLoaded()
					input = append(input, map[string]any{"type": "reasoning", "summary": []any{},
						"content": []map[string]any{{"type": "reasoning_text", "text": p.Text}}})
				}
			case ir.ToolCall:
				flushMsg()
				flushLoaded()
				id := p.ID
				if id == "" {
					id = "call_" + wire.NewID()
				}
				input = append(input, map[string]any{"type": "function_call", "call_id": id, "name": p.Name, "arguments": ir.ArgsString(p)})
			case ir.ToolResult:
				flushMsg()
				if p.Standalone != nil {
					input = append(input, p.Standalone)
					continue
				}
				text := wire.OpenAIToolResultText(p.Text, p.IsError)
				var output any = text
				if len(p.Images) > 0 {
					// an output can be a list of text and images
					var items []map[string]any
					if strings.TrimSpace(text) != "" {
						items = append(items, map[string]any{"type": "input_text", "text": text})
					}
					for _, im := range p.Images {
						items = append(items, map[string]any{"type": "input_image", "detail": wire.ResponsesDetail(im.Detail), "image_url": wire.DataURL(im)})
					}
					output = items
				}
				input = append(input, map[string]any{"type": "function_call_output", "call_id": p.CallID, "output": output})
				for _, name := range p.Loads {
					if t, ok := deferred[name]; ok && !placed[name] {
						placed[name] = true
						loaded = append(loaded, wire.ResponsesFunctionTool(t))
					}
				}
			}
		}
		flushMsg()
	}
	flushLoaded()
	if replay {
		// each step that makes a call, or follows a tool output, leads with
		// its reasoning, or with a space's (#1592, #1822)
		kinds := make([]wire.StepKind, len(input))
		for i, it := range input {
			var k struct {
				Type string `json:"type"`
				Role string `json:"role"`
			}
			switch v := it.(type) {
			case map[string]any:
				k.Type, _ = v["type"].(string)
				k.Role, _ = v["role"].(string)
			case json.RawMessage:
				fastjson.Decode(v, &k)
			}
			kinds[i] = wire.StepKindOf(k.Type, k.Role)
		}
		input, _ = wire.ReasonFirst(input, kinds, any(wire.NoReasoningItem()))
	}
	if input == nil {
		input = []any{}
	}
	out := map[string]any{"model": model, "input": input, "stream": r.Stream, "store": false}
	if len(r.ClientMetadata) > 0 {
		out["client_metadata"] = r.ClientMetadata
	}
	if len(r.AccessPrograms) > 0 {
		out["access_programs"] = r.AccessPrograms
	}
	if len(r.Text) > 0 || r.Format != nil {
		text := map[string]any{}
		fastjson.Decode(r.Text, &text)
		if r.Format != nil {
			text["format"] = r.Format.Responses()
		}
		out["text"] = text
	}
	if r.CacheKey != "" {
		out["prompt_cache_key"] = r.CacheKey
	}
	if r.System != "" && providercodex.InstructionsAfterInput(model) {
		// GPT-6.2 reads top-level instructions after the input, uncached
		// every turn: the system prompt goes first in it instead
		out["input"] = append([]any{providercodex.DeveloperMessage(r.System)}, input...)
	} else if r.System != "" {
		out["instructions"] = r.System
	}
	if r.MaxTokens > 0 {
		out["max_output_tokens"] = r.MaxTokens
	}
	if !rejectTemp {
		if r.Temp != nil {
			out["temperature"] = *r.Temp
		}
		if r.TopP != nil {
			out["top_p"] = *r.TopP
		}
	}
	// Fast goes to OpenAI's own backends; another's may not know the tier
	if r.Fast && (host == "chatgpt.com" || host == "api.openai.com") {
		out["service_tier"] = "priority"
	}
	// Ultrafast the ChatGPT backend offers, and OpenAI's API on the models
	// its Ultrafast mode names (OoopsHh on X); elsewhere it goes as Fast
	if r.Ultrafast && (host == "chatgpt.com" || host == "api.openai.com" && provider.OpenAIUltra(model)) {
		out["service_tier"] = "ultrafast"
	}
	if r.OwnTier && r.Tier != "" {
		out["service_tier"] = r.Tier
	}
	if r.Effort != "" {
		effort := r.Effort
		if effort == provider.PersistentEffort {
			effort = "disabled"
		}
		out["reasoning"] = map[string]any{"effort": effort, "summary": "auto"}
	} else if r.Thinking {
		out["reasoning"] = map[string]any{"summary": "auto"}
	}
	// the client's include goes on as the request would have without magpie.
	// Sealed reasoning is asked for only with reasoning, as Codex asks for
	// it: OpenAI refuses it of a model that doesn't reason. What comes back
	// sealed goes to a Responses client as it came, and the input's goes
	// back to a Responses upstream, as it would without magpie (#1445); an
	// account or vendor that can't read another's turns it away, and is
	// asked again without it (foreignReasoning, withoutRefusedSeals). Output
	// token replay's include is OpenAI's alone, as Codex sends it
	// (forVendor): Copilot refuses it (echo_ts).
	var include []string
	for _, v := range r.Include {
		if v == "" || slices.Contains(include, v) || (v == "reasoning.encrypted_content" && out["reasoning"] == nil) ||
			v == codex.OutputReplay && host != "chatgpt.com" && host != "api.openai.com" || !websearch.IncludeTaken(host, v) {
			continue
		}
		include = append(include, v)
	}
	if len(r.Tools) > 0 || r.WebSearch {
		var tools []map[string]any
		for _, t := range r.Tools {
			if placed[t.Name] {
				continue // offered where it was loaded
			}
			tools = append(tools, wire.ResponsesFunctionTool(t))
		}
		if r.WebSearch {
			tools = append(tools, map[string]any{"type": "web_search"})
			// the pages it found, which a client of another protocol is
			// told of (OpenAI's option; xAI's API isn't known to take it,
			// and Ark's refuses it, websearch.ArkIncludes)
			if host != "api.x.ai" && websearch.IncludeTaken(host, "web_search_call.action.sources") && !slices.Contains(include, "web_search_call.action.sources") {
				include = append(include, "web_search_call.action.sources")
			}
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
		switch {
		case r.ToolChoice == "auto" || r.ToolChoice == "none" || r.ToolChoice == "required":
			out["tool_choice"] = r.ToolChoice
		case strings.HasPrefix(r.ToolChoice, "name:"):
			out["tool_choice"] = map[string]any{"type": "function", "name": strings.TrimPrefix(r.ToolChoice, "name:")}
		}
		if r.Parallel != nil {
			out["parallel_tool_calls"] = *r.Parallel
		}
	} else if r.ToolChoice == "none" {
		// tools turned off with none declared (Chat's "none", Anthropic's
		// {"type":"none"}, Gemini's NONE) still says so here, as a
		// Responses client's own request would, for a provider plugin that
		// adds a server-side tool (Grok's x_search) to tell it from no
		// choice (#3110). Only a plugin is sent it (the gateway leaves it
		// out for a vendor, which has no use for it: xAI turns it away).
		out["tool_choice"] = "none"
	}
	if len(include) > 0 {
		out["include"] = include
	}
	b, _ := fastjson.MarshalBody(out, "input")
	// an item a steer or a notice put inside a run of calls and results
	// goes after the run, as a relayed request's does (wire.JoinToolRuns):
	// a strict upstream reads the run as ended there and refuses the
	// call's own answer "No tool output found for tool call <id>", every
	// turn of the conversation after (#7975)
	b = wire.JoinToolRuns(b)
	// a call the client left unanswered (a turn it interrupted) gets its
	// synthetic result, as buildChat's wire.PairToolMessages and
	// buildAnthropic's wire.PairToolBlocks give one: the Responses API refuses
	// the lone call, "No tool output found for function call <id>", on
	// every turn after it too (#2222)
	return wire.PairToolItems(b)
}

type rUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
		// what was written to the cache, which Codex reads too (#589)
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	// Quota: as cUsage's, read and never told
	Quota json.RawMessage `json:"quota,omitempty"`
	// MagpieDeferred: earlier calls of the turn, booked with this reply
	// and told apart from input_tokens as billable usage that never counts
	// toward context size (#9584)
	MagpieDeferred *struct {
		InputTokens      int `json:"input_tokens"`
		OutputTokens     int `json:"output_tokens"`
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"magpie_deferred,omitempty"`
}

// usage: input_tokens is the whole prompt, what was read from the cache and
// what was written to it among it.
func (u rUsage) usage() ir.Usage {
	d := u.InputTokensDetails
	out := ir.Usage{Input: max(u.InputTokens-d.CachedTokens-d.CacheWriteTokens, 0), Output: u.OutputTokens,
		CacheRead: d.CachedTokens, CacheWrite: d.CacheWriteTokens, Reasoning: u.OutputTokensDetails.ReasoningTokens, Counted: quotaModel(u.Quota)}
	if md := u.MagpieDeferred; md != nil && md.InputTokens+md.OutputTokens > 0 {
		out.Deferred = &ir.Usage{Input: max(md.InputTokens-md.CachedTokens-md.CacheWriteTokens, 0), Output: md.OutputTokens,
			CacheRead: md.CachedTokens, CacheWrite: md.CacheWriteTokens}
	}
	return out
}

// responsesDecoder turns a Responses stream into events.
//
// A function call's arguments are given as their deltas come: a model
// writing a patch or a command for minutes is seen writing it (echo_ts on
// Discord: Codex on Copilot, translated for its web_search, saw nothing
// until the call was done). The deltas can leave out what the finished
// call holds (#613: Codex's spawn_agent came back with arguments {} where
// the request was translated, though the upstream's finished call had
// them), and what was sent of a call's arguments can't be taken back. So
// the deltas that would make the arguments whole JSON wait for the call's
// done events (wire.JSONWhole), and the call is given what they add to it.
type responsesDecoder struct {
	started bool
	called  bool            // a function call was streamed
	calling bool            // a function call is open
	sent    strings.Builder // the open call's argument deltas given so far
	held    string          // its deltas since they made whole JSON, not given yet
	whole   wire.JSONWhole  // where its deltas stand in their JSON
	full    string          // the open call's arguments as its done events give them
	// waiting are the calls added but not given yet, in the order added;
	// giving, while it lasts, is the call whose lines are being given
	waiting []*wire.ResponsesCall
	giving  *wire.ResponsesCall
	// Content from other items waits behind a call whose arguments have
	// started streaming. The IR and Messages encoder take one block at a time.
	pending      []ir.Event
	pendingBytes int
	// addedID is the id each reasoning item went out added by, by its
	// output_index: an upstream whose ids change per event (Copilot's)
	// does the same item done by another (#2974)
	addedID map[int]string
	// thought: a summary part of the open reasoning item has given text,
	// so the next part is set apart from it
	thought bool
	// customs are the custom_tool_calls streaming, read as function calls
	// (asFunctionCall)
	customs []*wire.CustomCall
	// given are the calls given the client, by "id:"+item id and
	// "call:"+call_id: a call whose item is done with none of its events
	// before is given then, once
	given map[string]bool
	// gave: the client was given something (text, a call, a search);
	// dropped and unknown are the output items it wasn't, a call it had
	// to run and a kind magpie doesn't know (noteItem)
	gave             bool
	dropped, unknown []string
}

// waitingCall is the call waiting whose item an event names, by item_id
// or, when it names none waiting, by output_index. An event that names
// nothing at all goes, while no call is open, to the first waiting one: a
// stream whose events name nothing streams its calls in order. nil when
// none is, and a delta naming no call waiting then goes on to the open
// one as before, so a stream whose events name nothing still reads.
func (d *responsesDecoder) waitingCall(itemID string, index *int) *wire.ResponsesCall {
	if itemID != "" {
		for _, c := range d.waiting {
			if c.ItemID == itemID {
				return c
			}
		}
	}
	if index != nil {
		for _, c := range d.waiting {
			if c.Index == *index {
				return c
			}
		}
	}
	if itemID == "" && index == nil && !d.calling && len(d.waiting) > 0 {
		return d.waiting[0]
	}
	return nil
}

// give hands the client a waiting call: its lines as they came, read one
// call at a time through the decoder as before. A call whose item hasn't
// done is then the open one, the rest of its arguments going on as they
// come.
func (d *responsesDecoder) give(c *wire.ResponsesCall, emit func(ir.Event)) error {
	d.waiting = slices.DeleteFunc(d.waiting, func(w *wire.ResponsesCall) bool { return w == c })
	d.giving = c
	defer func() { d.giving = nil }()
	for _, line := range c.Lines {
		if err := d.decode(line, emit); err != nil {
			return err
		}
	}
	return nil
}

// giveWaiting gives the calls still waiting, in their items' order: every
// one when the reply ends, else those whose items did while another call
// was open.
func (d *responsesDecoder) giveWaiting(all bool, emit func(ir.Event)) error {
	calls := slices.Clone(d.waiting)
	slices.SortStableFunc(calls, func(a, b *wire.ResponsesCall) int { return cmp.Compare(a.Index, b.Index) })
	for _, c := range calls {
		if all || c.Ended {
			if err := d.give(c, emit); err != nil {
				return err
			}
		}
	}
	if all {
		d.endCall(emit) // the last one given may still be open
	}
	return nil
}

// argsDelta gives an open call's argument delta, or holds it when with
// it the deltas are whole JSON, which the done events may yet replace.
func (d *responsesDecoder) argsDelta(delta string, emit func(ir.Event)) {
	if d.whole.Feed(delta) {
		d.held += delta
		return
	}
	text := d.held + delta
	d.held = ""
	d.sent.WriteString(text)
	if text != "" {
		emit(ir.Event{Kind: ir.KToolArgs, Text: text})
	}
}

func (d *responsesDecoder) content(ev ir.Event, size int, emit func(ir.Event)) error {
	if !d.calling {
		emit(ev)
		return nil
	}
	// Bound both the payload and the number of queued deltas if an upstream
	// keeps sending other items without closing the active call.
	const maxPendingBytes = 4 << 20
	const maxPendingEvents = 4096
	if size > maxPendingBytes-d.pendingBytes || len(d.pending) >= maxPendingEvents {
		return fmt.Errorf("too much Responses content interleaved with a tool call")
	}
	d.pending = append(d.pending, ev)
	d.pendingBytes += size
	return nil
}

// endCall gives the rest of the open call's arguments: what was held, or
// what its done events give past what was sent where they hold more. Any
// interleaved content follows the completed call, in the order it arrived.
func (d *responsesDecoder) endCall(emit func(ir.Event)) {
	if !d.calling {
		return
	}
	d.calling = false
	sent := d.sent.String()
	rest := d.held
	if args := wire.PickArgs(sent+d.held, d.full); strings.HasPrefix(args, sent) {
		rest = args[len(sent):]
	}
	d.sent.Reset()
	d.held, d.full, d.whole = "", "", wire.JSONWhole{}
	if rest != "" {
		emit(ir.Event{Kind: ir.KToolArgs, Text: rest})
	}
	for _, ev := range d.pending {
		emit(ev)
	}
	d.pending, d.pendingBytes = nil, 0
}

func (d *responsesDecoder) decode(data string, emit func(ir.Event)) error {
	lines, ok := d.asFunctionCall(data)
	if !ok {
		return d.decodeEvent(data, emit)
	}
	for _, line := range lines {
		if err := d.decodeEvent(line, emit); err != nil {
			return err
		}
	}
	return nil
}

// noteGiven notes the call an item is as given the client.
func (d *responsesDecoder) noteGiven(it wire.ResponsesItem) {
	if d.given == nil {
		d.given = map[string]bool{}
	}
	if it.ID != "" {
		d.given["id:"+it.ID] = true
	}
	if it.CallID != "" {
		d.given["call:"+it.CallID] = true
	}
}

// wasGiven: the call an item is went to the client already.
func (d *responsesDecoder) wasGiven(it wire.ResponsesItem) bool {
	return it.ID != "" && d.given["id:"+it.ID] || it.CallID != "" && d.given["call:"+it.CallID]
}

func (d *responsesDecoder) decodeEvent(data string, emit func(ir.Event)) error {
	var ev struct {
		Type  string             `json:"type"`
		Delta string             `json:"delta"`
		Item  wire.ResponsesItem `json:"item"`
		// the item an argument delta or done names, and where it sits
		ItemID      string `json:"item_id"`
		OutputIndex *int   `json:"output_index"`
		// function_call_arguments.done's
		Arguments string `json:"arguments"`
		Response  struct {
			ID                string `json:"id"`
			Model             string `json:"model"`
			Status            string `json:"status"`
			Usage             rUsage `json:"usage"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Output    []wire.ResponsesItem `json:"output"`
			Reasoning *replyReasoning      `json:"reasoning"`
		} `json:"response"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := fastjson.Decode([]byte(data), &ev); err != nil {
		// an error in a shape of its own is still the reply's end (#1933)
		if e, ok := carriedError(data); ok {
			d.endCall(emit)
			emit(e)
		}
		return nil
	}
	switch ev.Type {
	case "response.created":
		if !d.started {
			d.started = true
			emit(ir.Event{Kind: ir.KStart, MsgID: ev.Response.ID, Model: ev.Response.Model})
		}
	case "response.output_item.added":
		if ev.Item.Type == "function_call" && d.giving == nil {
			// A parallel item can be announced while another call's
			// arguments are in flight. Wait without closing that call.
			c := &wire.ResponsesCall{ItemID: ev.Item.ID, Lines: []string{data}}
			if ev.OutputIndex != nil {
				c.Index = *ev.OutputIndex
			}
			d.waiting = append(d.waiting, c)
			return nil
		}
		if ev.Item.Type == "function_call" {
			d.endCall(emit)
			d.called, d.calling, d.gave = true, true, true
			d.noteGiven(ev.Item)
			emit(ir.Event{Kind: ir.KToolStart, ID: ev.Item.CallID, Name: ev.Item.Name})
		}
		if ev.Item.Type == "reasoning" {
			// an item of its own, by the id the upstream gave it (#1445)
			d.thought = false
			if d.addedID == nil {
				d.addedID = map[int]string{}
			}
			if ev.OutputIndex != nil {
				d.addedID[*ev.OutputIndex] = ev.Item.ID
			}
			return d.content(ir.Event{Kind: ir.KThinkStart, ID: ev.Item.ID}, len(data), emit)
		}
	case "response.output_text.delta":
		if ev.Delta != "" {
			d.gave = true
			return d.content(ir.Event{Kind: ir.KText, Text: ev.Delta}, len(data), emit)
		}
	case "response.reasoning_summary_part.added":
		// a summary comes in parts, each a heading and its paragraph; a
		// client given them as one text is given them apart, as the
		// Responses readers set them (pi-ai's adds "\n\n" a part), not
		// one part's heading run on into the last one's sentence
		if d.thought {
			d.thought = false
			return d.content(ir.Event{Kind: ir.KThink, Text: "\n\n"}, len(data), emit)
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if ev.Delta != "" && ev.Type == "response.reasoning_summary_text.delta" {
			d.thought = true
		}
		return d.content(ir.Event{Kind: ir.KThink, Text: ev.Delta}, len(data), emit)
	case "response.function_call_arguments.delta":
		if d.giving == nil {
			if c := d.waitingCall(ev.ItemID, ev.OutputIndex); c != nil {
				c.Lines = append(c.Lines, data)
				if d.calling {
					return nil // the open call keeps its own; this one waits its turn
				}
				return d.give(c, emit)
			}
		}
		if d.calling {
			d.argsDelta(ev.Delta, emit)
		} else {
			emit(ir.Event{Kind: ir.KToolArgs, Text: ev.Delta})
		}
	case "response.function_call_arguments.done":
		if d.giving == nil {
			if c := d.waitingCall(ev.ItemID, ev.OutputIndex); c != nil {
				c.Lines = append(c.Lines, data)
				return nil
			}
		}
		if d.calling && ev.Arguments != "" {
			d.full = ev.Arguments
		}
	case "response.output_item.done":
		d.noteItem(ev.Item.Type)
		if ev.Item.Type == "function_call" {
			if d.giving == nil {
				if c := d.waitingCall(ev.Item.ID, ev.OutputIndex); c != nil {
					c.Lines = append(c.Lines, data)
					c.Ended = true
					if d.calling {
						return nil // it goes when the open call is done with its own
					}
					return d.give(c, emit)
				}
			}
			if !d.calling && d.giving == nil && !d.wasGiven(ev.Item) {
				// done with none of its events before it (an upstream
				// that streams a call only whole): given now, whole
				d.called, d.gave = true, true
				d.noteGiven(ev.Item)
				emit(ir.Event{Kind: ir.KToolStart, ID: ev.Item.CallID, Name: ev.Item.Name})
				if args := cmp.Or(string(ev.Item.Arguments), "{}"); args != "" {
					emit(ir.Event{Kind: ir.KToolArgs, Text: args})
				}
				return d.giveWaiting(false, emit)
			}
			if ev.Item.Arguments != "" {
				d.full = string(ev.Item.Arguments)
			}
			d.endCall(emit)
			// the calls whose items ended while the open one streamed go
			// now — not while a call is being given, whose lines are still
			// reading; those go when the reply ends
			if d.giving == nil {
				if err := d.giveWaiting(false, emit); err != nil {
					return err
				}
			}
			return nil
		}
		if ev.Item.Type == "reasoning" && ev.Item.EncryptedContent != "" {
			// sealed: the item as the upstream wrote it, for a Responses
			// client and for its next request (#1445). An encoder knows
			// the item by the id it went out added by, so when the ids
			// change per event the done one is told by its own (#2974)
			if ev.OutputIndex != nil {
				if a := d.addedID[*ev.OutputIndex]; a != "" {
					ev.Item.ID = a
				}
			}
			var whole struct {
				Item json.RawMessage `json:"item"`
			}
			if fastjson.Decode([]byte(data), &whole) == nil && len(whole.Item) > 0 {
				return d.content(ir.Event{Kind: ir.KSealed, Name: ir.SealResponses, ID: ev.Item.ID, Text: string(whole.Item)}, len(data), emit)
			}
		}
		if a := ev.Item.Action; ev.Item.Type == "web_search_call" && a != nil && a.Query != "" {
			var hits []ir.Hit
			for _, src := range a.Sources {
				if src.URL != "" {
					hits = append(hits, ir.Hit{Title: src.URL, URL: src.URL})
				}
			}
			d.gave = true
			return d.content(ir.Event{Kind: ir.KSearch, Text: a.Query, Hits: hits}, len(data), emit)
		}
	case "response.completed", "response.incomplete", "response.failed":
		d.endCall(emit)
		if ev.Response.Error != nil || ev.Type == "response.failed" || ev.Response.Status == "failed" {
			// a failed response is an error with or without the words
			// for it, never a whole reply (#1933)
			msg := ""
			if ev.Response.Error != nil {
				msg = ev.Response.Error.Message
			}
			status, said := wire.RequestRefused(data)
			code, fs, fsaid := replyread.FilterRefused(data)
			if status == 0 {
				status, said = fs, fsaid
			}
			if status == 0 {
				// its code and words, not its message alone (#9421)
				status = eventStatus(data)
			}
			emit(ir.Event{Kind: ir.KError, Text: cmp.Or(msg, streamErrorText(data)), Code: code, Status: status, Said: said,
				Resets: saidResets(data, time.Now()), VendorCode: streamErrorCode(data, code)})
			return nil
		}
		// the reply ends: every call still waiting goes before its stop
		if err := d.giveWaiting(true, emit); err != nil {
			return err
		}
		// a reply that left out a call its client had to run is not a
		// reply with nothing more to do (wire.ResponsesItemFate)
		if why := d.unrun(); why != "" {
			emit(ir.Event{Kind: ir.KError, Text: why, Status: http.StatusBadGateway})
			return nil
		}
		stop := "stop"
		if ev.Response.Status == "incomplete" {
			stop = "length"
			if ev.Response.IncompleteDetails != nil && ev.Response.IncompleteDetails.Reason == "content_filter" {
				stop = "filter"
			}
		} else if d.called {
			// the ChatGPT backend's completed response lists no output
			stop = "tool"
		} else {
			for _, it := range ev.Response.Output {
				if it.Type == "function_call" || it.Type == "custom_tool_call" || it.Type == "tool_search_call" {
					stop = "tool"
				}
			}
		}
		emit(ir.Event{Kind: ir.KStop, Stop: stop})
		u := ev.Response.Usage.usage()
		if ev.Response.Reasoning != nil {
			u.ReasoningContext = ev.Response.Reasoning.context()
		}
		emit(ir.Event{Kind: ir.KUsage, Usage: u})
	case "error":
		d.endCall(emit)
		msg := ev.Message
		if ev.Error != nil {
			msg = cmp.Or(ev.Error.Message, msg)
		}
		status, said := wire.RequestRefused(data)
		code, fs, fsaid := replyread.FilterRefused(data)
		if status == 0 {
			status, said = fs, fsaid
		}
		if status == 0 {
			status = eventStatus(data)
		}
		emit(ir.Event{Kind: ir.KError, Text: cmp.Or(msg, streamErrorText(data)), Code: code, Status: status, Said: said,
			Resets: saidResets(data, time.Now()), VendorCode: streamErrorCode(data, code)})
	}
	return nil
}

// responsesEncoder writes events as a Responses stream. Codex reads the
// full item from output_item.done and usage from response.completed.
type responsesEncoder struct {
	w       *sseio.Writer
	model   string
	id      string
	created int64
	seq     int
	started bool
	item    int             // index of the open output item
	open    ir.Kind         // kind of the open item
	itemID  string          // id of the open item
	text    strings.Builder // text of the open message / reasoning
	// a reasoning item began upstream (KThinkStart): the next thinking
	// opens an item of its own, by thinkID when the upstream named it
	// rs_ … . thinkUp is the id it came with whatever its shape: the
	// sealed item done by it is the one that streamed, not another (#2974)
	thinkNew bool
	thinkID  string
	thinkUp  string
	// sig is Claude's signature of the open reasoning item's block, which
	// its encrypted_content carries back (claudeseal); bare is an item of
	// a block signed with no text, opened with no summary part
	sig    strings.Builder
	bare   bool
	output []any
	col    ir.Collector
	named  map[string]ir.NamespacedTool // the request's namespaced tools
	// call is the open function_call item's id and name, kept here: the
	// collector's last part isn't it once a hidden thinking block (signed
	// with no text, or redacted) has come after the call (#1786)
	call ir.Part
	// input reads a custom tool's input out of its call's arguments as
	// they come
	input customStream
	// a message's output_item.done, and the events after it, wait here
	// until its phase is known (phase.go, #2437)
	heldMsg  map[string]any
	held     []wire.HeldEvent
	searches int // web_search_call items emitted so far
}

// callTo names the tool a function_call item is to as the client knows it:
// a namespaced tool by its name and namespace, not the flat name the model
// used.
func callTo(item map[string]any, name string, named map[string]ir.NamespacedTool) map[string]any {
	if q := named[name]; q.Search {
		// Codex runs its tool search itself, from the item it knows it by
		args, _ := item["arguments"].(string)
		delete(item, "name")
		item["type"], item["execution"], item["arguments"] = "tool_search_call", "client", searchCallArgs(args)
	} else if q.Custom {
		// a custom tool's call carries its free-form input, not arguments
		args, _ := item["arguments"].(string)
		delete(item, "arguments")
		item["type"], item["name"], item["input"] = "custom_tool_call", q.Name, ""
		if args != "" {
			item["input"] = wire.CustomInput(args)
		}
		if q.Namespace != "" {
			item["namespace"] = q.Namespace
		}
	} else if q, ok := named[name]; ok {
		item["name"], item["namespace"] = q.Name, q.Namespace
		// Nothing magpie serves seals arguments. Codex reads a namespaced call
		// without this list as sealed: spawn_agent's message in MultiAgentV2
		// would reach the subagent as ciphertext, which is really plain text.
		item["encrypted_function_args"] = []any{}
	} else {
		item["name"] = name
	}
	return item
}

func (e *responsesEncoder) send(typ string, fields map[string]any) {
	if e.heldMsg != nil {
		e.held = append(e.held, wire.HeldEvent{Typ: typ, Fields: fields})
		if len(e.held) > heldMost {
			e.release("")
		}
		return
	}
	e.write(typ, fields)
}

func (e *responsesEncoder) write(typ string, fields map[string]any) {
	fields["type"] = typ
	fields["sequence_number"] = e.seq
	e.seq++
	e.w.Event(typ, fields)
}

// release sends the waiting message's events, the message given phase
// (or none, for "").
func (e *responsesEncoder) release(phase string) {
	if e.heldMsg == nil {
		return
	}
	if phase != "" {
		e.heldMsg["phase"] = phase
	}
	held := e.held
	e.heldMsg, e.held = nil, nil
	for _, h := range held {
		e.write(h.Typ, h.Fields)
	}
}

func (e *responsesEncoder) response(status string, extra map[string]any) map[string]any {
	// a list, never null, before any item: Muse Code refuses a stream whose
	// response.created has output null (its nil slice in an any isn't nil)
	output := e.output
	if output == nil {
		output = []any{}
	}
	out := map[string]any{"id": e.id, "object": "response", "created_at": e.created, "status": status,
		"model": e.model, "output": output, "parallel_tool_calls": true, "tool_choice": "auto", "tools": []any{}}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// A Chat relay may repeat the placeholder chatcmpl until the last frame.
// The ID published in response.created must identify this turn on its own.
func translatedResponseID(id string) string {
	id = strings.TrimPrefix(id, "resp_")
	if id == "" || id == "chatcmpl" {
		id = wire.NewID()
	}
	return "resp_" + id
}

func (e *responsesEncoder) start(ev ir.Event) {
	if e.started {
		return
	}
	e.started, e.item = true, -1
	e.id, e.created = translatedResponseID(ev.MsgID), time.Now().Unix()
	if ev.Model != "" {
		e.model = ev.Model
	}
	e.send("response.created", map[string]any{"response": e.response("in_progress", nil)})
	e.send("response.in_progress", map[string]any{"response": e.response("in_progress", nil)})
}

func (e *responsesEncoder) closeItem() {
	e.closeAs(nil)
}

// closeAs closes the open item, as sealed when the upstream wrote it
// whole (a reasoning item it sealed).
func (e *responsesEncoder) closeAs(sealed json.RawMessage) {
	if e.open == "" {
		return
	}
	var item any
	switch e.open {
	case ir.Text:
		t := e.text.String()
		e.send("response.output_text.done", map[string]any{"item_id": e.itemID, "output_index": e.item, "content_index": 0, "text": t, "logprobs": []any{}})
		part := map[string]any{"type": "output_text", "text": t, "annotations": []any{}, "logprobs": []any{}}
		e.send("response.content_part.done", map[string]any{"item_id": e.itemID, "output_index": e.item, "content_index": 0, "part": part})
		m := map[string]any{"id": e.itemID, "type": "message", "role": "assistant", "status": "completed", "content": []map[string]any{part}}
		// its done waits for what comes next to say its phase
		e.release(phaseCommentary)
		item, e.heldMsg = m, m
	case ir.Thinking:
		t := e.text.String()
		summary := []map[string]any{}
		if !e.bare {
			e.send("response.reasoning_summary_text.done", map[string]any{"item_id": e.itemID, "output_index": e.item, "summary_index": 0, "text": t})
			part := map[string]any{"type": "summary_text", "text": t}
			e.send("response.reasoning_summary_part.done", map[string]any{"item_id": e.itemID, "output_index": e.item, "summary_index": 0, "part": part})
			summary = append(summary, part)
		}
		m := map[string]any{"id": e.itemID, "type": "reasoning", "status": "completed", "summary": summary}
		if e.sig.Len() > 0 {
			// Claude's block, signed, for the next request to give back
			m["encrypted_content"] = claude.Thinking(t, e.sig.String())
		}
		item = m
		if sealed != nil {
			item = sealed
		}
	case ir.ToolCall:
		args := strings.TrimSpace(e.text.String())
		if args == "" {
			args = "{}"
		}
		p := e.call
		item = callTo(map[string]any{"id": e.itemID, "type": "function_call", "status": "completed", "call_id": p.ID, "arguments": args}, p.Name, e.named)
		switch q := e.named[p.Name]; {
		case q.Custom:
			// as OpenAI ends a custom tool's input deltas
			input, _ := item.(map[string]any)["input"].(string)
			e.send("response.custom_tool_call_input.done", map[string]any{"item_id": e.itemID, "output_index": e.item, "input": input})
		case !q.Search:
			e.send("response.function_call_arguments.done", callTo(map[string]any{"item_id": e.itemID, "output_index": e.item, "call_id": p.ID, "arguments": args}, p.Name, e.named))
		}
	}
	e.send("response.output_item.done", map[string]any{"output_index": e.item, "item": item})
	e.output = append(e.output, item)
	// the open item's upstream id went with it
	e.open, e.text, e.thinkUp = "", strings.Builder{}, ""
	e.sig, e.bare = strings.Builder{}, false
}

func (e *responsesEncoder) openItem(k ir.Kind, prefix string, item map[string]any) {
	e.closeItem()
	if k != ir.Thinking {
		e.release(phaseCommentary)
	}
	e.item++
	e.open, e.itemID = k, prefix+wire.NewID()
	if k == ir.Thinking && e.thinkID != "" {
		e.itemID = e.thinkID
	}
	e.thinkNew, e.thinkID = false, ""
	item["id"] = e.itemID
	item["status"] = "in_progress"
	e.send("response.output_item.added", map[string]any{"output_index": e.item, "item": item})
}

func (e *responsesEncoder) event(ev ir.Event) {
	if ev.Kind != ir.KStart && !e.started {
		e.start(ir.Event{})
	}
	switch ev.Kind {
	case ir.KStart:
		e.start(ev)
	case ir.KText:
		if ev.Text == "" {
			return
		}
		if e.open != ir.Text {
			e.openItem(ir.Text, "msg_", map[string]any{"type": "message", "role": "assistant", "content": []any{}})
			e.send("response.content_part.added", map[string]any{"item_id": e.itemID, "output_index": e.item, "content_index": 0,
				"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}, "logprobs": []any{}}})
		}
		e.text.WriteString(ev.Text)
		e.send("response.output_text.delta", map[string]any{"item_id": e.itemID, "output_index": e.item, "content_index": 0, "delta": ev.Text, "logprobs": []any{}})
	case ir.KThink:
		if ev.Text == "" {
			return
		}
		if e.open != ir.Thinking || e.thinkNew || e.bare {
			if e.open != ir.Thinking || e.thinkNew {
				e.openItem(ir.Thinking, "rs_", map[string]any{"type": "reasoning", "summary": []any{}})
			}
			e.bare = false
			e.send("response.reasoning_summary_part.added", map[string]any{"item_id": e.itemID, "output_index": e.item, "summary_index": 0,
				"part": map[string]any{"type": "summary_text", "text": ""}})
		}
		e.text.WriteString(ev.Text)
		e.send("response.reasoning_summary_text.delta", map[string]any{"item_id": e.itemID, "output_index": e.item, "summary_index": 0, "delta": ev.Text})
	case ir.KThinkStart:
		e.thinkNew, e.thinkID, e.thinkUp = true, "", ev.ID
		if strings.HasPrefix(ev.ID, "rs_") {
			e.thinkID = ev.ID
		}
	case ir.KSig:
		if ev.Name != ir.SealAnthropic || ev.Text == "" {
			break // Gemini's, which goes back on its own path
		}
		if e.open != ir.Thinking || e.thinkNew {
			// a block signed with no text in it: an item all the same,
			// with no summary, for its signature to come back
			e.openItem(ir.Thinking, "rs_", map[string]any{"type": "reasoning", "summary": []any{}})
			e.bare = true
		}
		e.sig.WriteString(ev.Text)
	case ir.KSealed:
		if ev.Name == ir.SealAnthropic {
			// Claude's redacted_thinking: an item with no summary, the
			// block whole in its encrypted_content
			e.closeItem()
			e.item++
			e.thinkNew, e.thinkID = false, ""
			id := "rs_" + wire.NewID()
			e.send("response.output_item.added", map[string]any{"output_index": e.item,
				"item": map[string]any{"id": id, "type": "reasoning", "status": "in_progress", "summary": []any{}}})
			item := map[string]any{"id": id, "type": "reasoning", "status": "completed", "summary": []any{}, "encrypted_content": claudeseal.Seal([]byte(ev.Text))}
			e.send("response.output_item.done", map[string]any{"output_index": e.item, "item": item})
			e.output = append(e.output, item)
			break
		}
		if ev.Name != ir.SealResponses {
			break // another API's, which a Responses client can't read
		}
		raw := json.RawMessage(ev.Text)
		if e.open == ir.Thinking && !e.thinkNew && (ev.ID == "" || ev.ID == e.itemID || ev.ID == e.thinkUp) {
			// the item streamed so far, done as the upstream wrote it,
			// made over when it carries its text (another vendor's,
			// #2855); its events name it by the id they already carried
			e.closeAs(magpieMadeReasoningRaw(raw, e.itemID))
			break
		}
		// none of it streamed (no summary): added and done whole, made
		// over when the item carries its text (#2855)
		raw = magpieMadeReasoningRaw(raw, "")
		e.closeItem()
		e.item++
		e.thinkNew, e.thinkID = false, ""
		e.send("response.output_item.added", map[string]any{"output_index": e.item, "item": raw})
		e.send("response.output_item.done", map[string]any{"output_index": e.item, "item": raw})
		e.output = append(e.output, raw)
	case ir.KSearch:
		// A search arrives whole, after it ran. Tell the client its query
		// and sources, as Anthropic's encoder does, without inventing
		// earlier in-progress events or citation offsets in the answer.
		e.closeItem()
		e.release(phaseCommentary)
		e.item++
		e.searches++
		item := wire.ResponsesSearchItem(ev.Text, ev.Hits)
		e.send("response.output_item.added", map[string]any{"output_index": e.item, "item": item})
		e.send("response.web_search_call.completed", map[string]any{"output_index": e.item, "item_id": item["id"]})
		e.send("response.output_item.done", map[string]any{"output_index": e.item, "item": item})
		e.output = append(e.output, item)
	case ir.KToolStart:
		if ev.ID == "" {
			ev.ID = "call_" + wire.NewID()
		}
		// Open (and so close the previous item) before recording this call:
		// closeItem reads the previous call's id and name from e.call.
		item := callTo(map[string]any{"type": "function_call", "call_id": ev.ID, "arguments": ""}, ev.Name, e.named)
		e.openItem(ir.ToolCall, wire.ItemPrefix(item), item)
		e.call = ir.Part{Kind: ir.ToolCall, ID: ev.ID, Name: ev.Name}
		e.input = customStream{}
		e.col.Add(ev)
		return
	case ir.KToolArgs:
		if e.open == ir.ToolCall && ev.Text != "" {
			e.text.WriteString(ev.Text)
			switch q := e.named[e.call.Name]; {
			case q.Custom:
				// a custom tool's input, as it is read out of the
				// arguments: what the model writes of a patch is seen as
				// it writes it, as from OpenAI
				if in := e.input.feed(ev.Text); in != "" {
					e.send("response.custom_tool_call_input.delta", map[string]any{"item_id": e.itemID, "output_index": e.item, "delta": in})
				}
			default:
				e.send("response.function_call_arguments.delta", map[string]any{"item_id": e.itemID, "output_index": e.item, "delta": ev.Text})
			}
		}
	case ir.KError:
		e.closeItem()
		e.release("")
		failed := map[string]any{"code": cmp.Or(ev.Code, ev.VendorCode, responsesCodeFor(ev.Status, ev.Text)), "message": ev.Text}
		wire.SaidError(failed, ev.Said)
		wire.ResetsSaid(failed, ev.Resets)
		e.send("response.failed", map[string]any{"response": e.response("failed", map[string]any{"error": failed})})
	}
	e.col.Add(ev)
}

// keepalive is response.in_progress again: Codex's idle timeout counts
// events only, an SSE comment never reaching it, and skips this one.
func (e *responsesEncoder) keepalive() {
	if !e.started {
		e.start(ir.Event{}) // response.created and response.in_progress
		return
	}
	// past what's waiting: a keepalive held back keeps nothing alive
	e.write("response.in_progress", map[string]any{"response": e.response("in_progress", nil)})
}

func (e *responsesEncoder) finish() {
	if !e.started {
		e.start(ir.Event{})
	}
	e.closeItem()
	res := e.col.Finish()
	status, typ := "completed", "response.completed"
	extra := map[string]any{"usage": wire.ResponsesUsage(res.Usage), "incomplete_details": nil}
	if res.Stop == "length" || res.Stop == "filter" {
		status, typ = "incomplete", "response.incomplete"
		reason := "max_output_tokens"
		if res.Stop == "filter" {
			reason = "content_filter"
		}
		extra["incomplete_details"] = map[string]any{"reason": reason}
	}
	if status == "completed" {
		e.release(phaseFinal)
	}
	e.release("")
	for range res.Usage.Searches - e.searches {
		e.item++
		item := map[string]any{"id": "ws_" + wire.NewID(), "type": "web_search_call", "status": "completed"}
		e.send("response.output_item.added", map[string]any{"output_index": e.item, "item": item})
		e.send("response.web_search_call.completed", map[string]any{"output_index": e.item, "item_id": item["id"]})
		e.send("response.output_item.done", map[string]any{"output_index": e.item, "item": item})
		e.output = append(e.output, item)
	}
	e.send(typ, map[string]any{"response": e.response(status, extra)})
}

// renderResponses is the non-streaming reply.
func renderResponses(res ir.Result, model string, named map[string]ir.NamespacedTool) []byte {
	output := []any{}
	already := 0
	for _, p := range res.Parts {
		if p.Kind == ir.Search {
			already++
		}
	}
	for range res.Usage.Searches - already {
		output = append(output, map[string]any{"id": "ws_" + wire.NewID(), "type": "web_search_call", "status": "completed"})
	}
	for _, p := range res.Parts {
		switch p.Kind {
		case ir.Text:
			if p.Text == "" && p.Signature != "" {
				continue // only Gemini's signature, which is Gemini's
			}
			output = append(output, map[string]any{"id": "msg_" + wire.NewID(), "type": "message", "role": "assistant", "status": "completed",
				"content": []map[string]any{{"type": "output_text", "text": p.Text, "annotations": []any{}}}})
		case ir.Thinking:
			if p.IsSealedBy(ir.SealResponses) {
				// as the upstream wrote it: id, summary, encrypted_content;
				// made over when it carries its text (another vendor's,
				// #2855)
				output = append(output, magpieMadeReasoningRaw(p.Sealed, ""))
				continue
			}
			if p.IsSealedBy(ir.SealAnthropic) {
				// Claude's redacted_thinking, whole, to come back (claudeseal)
				output = append(output, map[string]any{"id": "rs_" + wire.NewID(), "type": "reasoning", "status": "completed",
					"summary": []any{}, "encrypted_content": claudeseal.Seal(p.Sealed)})
				continue
			}
			fromClaude := p.SignedBy == ir.SealAnthropic && p.Signature != ""
			if p.Text == "" && !fromClaude {
				continue // another API's sealed thinking, or only its signature
			}
			summary := []map[string]any{}
			if p.Text != "" {
				summary = append(summary, map[string]any{"type": "summary_text", "text": p.Text})
			}
			item := map[string]any{"id": "rs_" + wire.NewID(), "type": "reasoning", "status": "completed", "summary": summary}
			if fromClaude {
				item["encrypted_content"] = claude.Thinking(p.Text, p.Signature)
			}
			output = append(output, item)
		case ir.ToolCall:
			id := p.ID
			if id == "" {
				id = "call_" + wire.NewID()
			}
			item := callTo(map[string]any{"type": "function_call", "status": "completed",
				"call_id": id, "arguments": ir.ArgsString(p)}, p.Name, named)
			item["id"] = wire.ItemPrefix(item) + wire.NewID()
			output = append(output, item)
		case ir.Search:
			output = append(output, wire.ResponsesSearchItem(p.Text, p.Hits))
		}
	}
	id := translatedResponseID(res.ID)
	if res.Model != "" {
		model = res.Model
	}
	status := "completed"
	var incomplete any
	switch res.Stop {
	case "length":
		status, incomplete = "incomplete", map[string]any{"reason": "max_output_tokens"}
	case "filter":
		// as the stream says it (#248)
		status, incomplete = "incomplete", map[string]any{"reason": "content_filter"}
	}
	phaseOutput(output, status == "completed")
	b, _ := json.Marshal(map[string]any{"id": id, "object": "response", "created_at": time.Now().Unix(), "status": status,
		"model": model, "output": output, "usage": wire.ResponsesUsage(res.Usage), "incomplete_details": incomplete,
		"parallel_tool_calls": true, "tool_choice": "auto", "tools": []any{}, "error": nil})
	return b
}

package gateway

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/bridge/claudeseal"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// responsesParse is one Responses request being read: the body decoded,
// and the request built from it.
type responsesParse struct {
	// what readResponsesFor was given
	body             []byte
	facts            bool
	keepInstructions bool

	// what it returns, once a step ends it (answer)
	r0 *Request
	r1 error

	// set by read
	decode func(data []byte, dst any) error
	q      wire.ResponsesRequest
	r      *Request

	// set by input
	found []wire.ResponsesTool // what Codex's tool searches found
}

// answer ends the read with what readResponsesFor returns.
func (rp *responsesParse) answer(r0 *Request, r1 error) bool {
	rp.r0, rp.r1 = r0, r1
	return true
}

// read decodes the body and takes the request's own settings: its model,
// instructions, limits, service tier and reasoning.
func (rp *responsesParse) read() bool {
	facts, keepInstructions := rp.facts, rp.keepInstructions
	rp.decode = fastjson.Decode
	if facts {
		rp.decode = fastjson.DecodeFacts
	}
	// Responses Lite's tools, sent as the first input item (#350)
	rp.body = liftAdditionalTools(rp.body)
	if err := rp.decode(rp.body, &rp.q); err != nil {
		return rp.answer(nil, fmt.Errorf("invalid request: %v", err))
	}
	rp.r = &Request{
		Request: ir.Request{
			Model:          rp.q.Model,
			System:         rp.q.Instructions,
			MaxTokens:      rp.q.MaxOutputTokens,
			Temp:           rp.q.Temperature,
			TopP:           rp.q.TopP,
			Stream:         rp.q.Stream,
			Parallel:       rp.q.ParallelToolCalls,
			Fast:           rp.q.ServiceTier == "priority" || rp.q.ServiceTier == "ultrafast",
			Ultrafast:      rp.q.ServiceTier == "ultrafast",
			Tier:           rp.q.ServiceTier,
			CacheKey:       rp.q.PromptCacheKey,
			Include:        rp.q.Include,
			ClientMetadata: wire.SentRaw(rp.q.ClientMetadata),
			AccessPrograms: rp.q.AccessPrograms,
		},
	}
	rp.r.Text, rp.r.Format = textFormat(wire.SentRaw(rp.q.Text))
	if rp.q.Instructions != "" {
		rp.r.systemParts = []string{rp.q.Instructions}
	}
	// a Responses client's turns go to Claude with hour-long cache marks,
	// unless it asked for its prompt to be kept in memory only
	rp.r.hourMarks = rp.q.PromptCacheRetention != "in_memory"
	// the instruction roles the client sent stand where they stood, and go
	// back as they came (#2532)
	rp.r.instructionsKept = keepInstructions
	if rp.q.Reasoning != nil {
		rp.r.Effort = ir.ResponsesEffort(rp.q.Reasoning.Effort)
		rp.r.Thinking = true
		rp.r.ThinkOff = strings.EqualFold(strings.TrimSpace(rp.q.Reasoning.Effort), "none")
	}
	return false
}

// input turns the input, a string or a list of items, into the
// conversation's messages, and the system and developer messages into its
// system prompt.
func (rp *responsesParse) input() bool {
	facts, keepInstructions := rp.facts, rp.keepInstructions
	r := rp.r
	var s string
	trimmedIn := fastjson.Trim(rp.q.Input)
	if (len(trimmedIn) == 0 || trimmedIn[0] != '[') && fastjson.Decode(rp.q.Input, &s) == nil {
		r.Messages = append(r.Messages, ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: s}}})
	} else {
		var items []wire.ResponsesItem
		if err := rp.decode(rp.q.Input, &items); err != nil {
			return rp.answer(nil, fmt.Errorf("invalid input: %v", err))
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
				if rp.q.Reasoning != nil && it.Reasoning != nil && it.Reasoning.Effort != "" {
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
				rp.found = append(rp.found, it.Tools...)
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
						_ = fastjson.Decode(rp.q.Input, &rawItems)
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
						_ = fastjson.Decode(rp.q.Input, &rawItems)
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
	return false
}

// tools offers the tools the request sent, then those Codex's searches
// found, and narrows them to the ones its tool choice allows.
func (rp *responsesParse) tools() bool {
	r := rp.r
	sent := len(rp.q.Tools)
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
	for i, t := range append(rp.q.Tools, rp.found...) {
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
	if fastjson.Decode(rp.q.ToolChoice, &tc) == nil {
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
		if fastjson.Decode(rp.q.ToolChoice, &o) == nil {
			switch o.Type {
			case "allowed_tools":
				if o.Mode != "auto" && o.Mode != "required" {
					return rp.answer(nil, fmt.Errorf("invalid allowed_tools mode %q", o.Mode))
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
	return false
}

package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// ---- Anthropic Messages -----------------------------------------------------

// addedMark is the mark anthropicBody puts on what it marks for the cache:
// Anthropic's default five minutes, or an hour for a request whose turns
// are often further apart (Request.hourMarks) to a Claude model. A 1h write
// costs 2x the input price where a 5m one costs 1.25x, and a read 0.1x or
// less: one turn after a pause of 5 to 60 minutes, read where it would
// have been written again, pays for the dearer writes of dozens of
// requests in quick succession. Every mark it adds has the same TTL, so
// none comes after a shorter one, which Anthropic refuses.
func addedMark(r *Request, model string) map[string]string {
	if r.hourMarks && wire.AnthropicModel.MatchString(model) {
		return claude.CacheMark1h()
	}
	return wire.Ephemeral
}

func parseAnthropic(body []byte) (*Request, error) {
	return parseAnthropicRequest(body, false)
}

func parseAnthropicRequest(body []byte, clientMarks bool) (*Request, error) {
	return readAnthropic(body, clientMarks, false)
}

// readAnthropic is parseAnthropicRequest; for facts (readFacts) it leaves
// out what they never read, as readChat does: the assistant's blocks, the
// tools' outputs, and the copies of raw values a parse kept would need.
func readAnthropic(body []byte, clientMarks, facts bool) (*Request, error) {
	return readAdvised(body, clientMarks, facts, false)
}

func readAdvised(body []byte, clientMarks, facts, advised bool) (*Request, error) {
	return readAnthropicOpts(body, clientMarks, facts, advised, false)
}

// takeFactParts advances arena only when a message's parts fit its spare
// space. A larger message gets its own backing array without copying the
// parts of earlier messages.
func takeFactParts(arena, parts []ir.Part) ([]ir.Part, []ir.Part) {
	if len(parts) == 0 {
		return nil, arena
	}
	if spare := arena[len(arena):cap(arena)]; len(spare) > 0 && &parts[0] == &spare[0] {
		arena = arena[:len(arena)+len(parts)]
	}
	return parts[:len(parts):len(parts)], arena
}

func readAnthropicOpts(body []byte, clientMarks, facts, advised, asSent bool) (*Request, error) {
	ap := &anthropicParse{body: body, clientMarks: clientMarks, facts: facts, advised: advised, asSent: asSent}
	if ap.read() {
		return ap.r0, ap.r1
	}
	if ap.messages() {
		return ap.r0, ap.r1
	}
	ap.tools()
	ap.thinking()
	return ap.r, nil
}

// anthropicParse is one Anthropic Messages request being read: the body
// decoded, and the request built from it.
type anthropicParse struct {
	// what readAnthropicOpts was given
	body        []byte
	clientMarks bool
	facts       bool
	advised     bool
	asSent      bool

	// what it returns, once a step ends it (answer)
	r0 *Request
	r1 error

	// set by read
	decode func(data []byte, dst any) error
	a      wire.AnthropicRequest
	r      *Request
}

// answer ends the read with what readAnthropicOpts returns.
func (ap *anthropicParse) answer(r0 *Request, r1 error) bool {
	ap.r0, ap.r1 = r0, r1
	return true
}

// read decodes the body and takes the request's own settings: its model,
// system prompt, limits, cache marks, safeguards, metadata and output
// format.
func (ap *anthropicParse) read() bool {
	body, clientMarks, facts := ap.body, ap.clientMarks, ap.facts
	asSent := ap.asSent
	ap.decode = fastjson.Decode
	if facts {
		ap.decode = fastjson.DecodeFacts
	}
	if err := ap.decode(body, &ap.a); err != nil {
		return ap.answer(nil, fmt.Errorf("invalid request: %v", err))
	}
	ap.r = &Request{
		Request: ir.Request{
			Model:     ap.a.Model,
			System:    stringOrText(ap.a.System),
			MaxTokens: ap.a.MaxTokens,
			Temp:      ap.a.Temperature,
			TopP:      ap.a.TopP,
			Stop:      ap.a.StopSequences,
			Stream:    ap.a.Stream,
			Fast:      ap.a.Speed == "fast",
		},
	}
	if len(ap.a.System) > 0 {
		ap.r.systemRaw = []json.RawMessage{ap.a.System}
	}
	if asSent {
		ap.r.asSent, ap.r.advisorAt = true, -1
		if sys := fastjson.Trim(ap.a.System); len(sys) > 0 && sys[0] == '[' {
			ap.r.systemAsSent, ap.r.systemSaid = sys, ap.r.System
		}
	}
	if !facts {
		ap.r.askedTTL, ap.r.bareTTL = askedCacheTTL(&ap.a)
	}
	if clientMarks {
		var err error
		ap.r.clientCache, err = readClientCache(ap.a)
		if err != nil {
			return ap.answer(nil, err)
		}
	}
	ap.r.Safeguards = ap.a.Safeguards
	if string(ap.r.Safeguards) == "null" {
		ap.r.Safeguards = nil
	}
	if len(ap.a.Metadata) > 0 && string(ap.a.Metadata) != "null" {
		ap.r.Metadata = ap.a.Metadata
	}
	if oc := ap.a.OutputConfig; oc != nil && oc.Format != nil && oc.Format.Type == "json_schema" && len(oc.Format.Schema) > 0 {
		ap.r.Format = &ir.Format{Type: "json_schema", Name: formatName, Schema: oc.Format.Schema}
	}
	ap.r.Messages = make([]ir.Message, 0, len(ap.a.Messages))
	return false
}

// messages turns each message's content, a string or a list of blocks,
// into the conversation's parts, leaving out the cards magpie showed and
// keeping the cache marks the client set.
func (ap *anthropicParse) messages() bool {
	clientMarks, facts, advised := ap.clientMarks, ap.facts, ap.advised
	asSent := ap.asSent
	r := ap.r
	var partArena []ir.Part
	if facts {
		var messagesWithParts int
		for _, m := range ap.a.Messages {
			if m.Role != "assistant" {
				messagesWithParts++
			}
		}
		if messagesWithParts > 0 {
			partArena = make([]ir.Part, 0, messagesWithParts+messagesWithParts/4+1)
		}
	}
	// the cards magpie showed, sent back as the client's own calls
	// (ownCardCall): nothing, as the cards are, with their results
	var cardsGone map[string]bool
	for mi, m := range ap.a.Messages {
		msg := ir.Message{Role: m.Role}
		cards := 0 // the blocks of such cards in this message
		if facts && m.Role == "assistant" {
			r.Messages = append(r.Messages, msg)
			continue
		}
		var s string
		trimmed := fastjson.Trim(m.Content)
		if facts && len(trimmed) > 0 && trimmed[0] == '"' {
			if sv, ok := fastjson.FactStringView(trimmed); ok {
				if sv != "" {
					parts := append(partArena[len(partArena):], ir.Part{Kind: ir.Text, Text: sv})
					msg.Parts, partArena = takeFactParts(partArena, parts)
				}
				r.Messages = append(r.Messages, msg)
				continue
			}
		}
		if facts && !clientMarks && !advised && len(trimmed) > 0 && trimmed[0] == '[' && !fastjson.BodyHas(trimmed, websearch.SrvToolPrefix) {
			if parts, ok := wire.AnthropicFactBlocksInto(partArena[len(partArena):], trimmed); ok {
				msg.Parts, partArena = takeFactParts(partArena, parts)
				r.Messages = append(r.Messages, msg)
				continue
			}
		}
		if (len(trimmed) == 0 || trimmed[0] != '[') && fastjson.Decode(m.Content, &s) == nil {
			if s != "" {
				msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Text, Text: s})
			}
		} else {
			var blocks []wire.AnthropicBlock
			if err := ap.decode(m.Content, &blocks); err != nil {
				return ap.answer(nil, fmt.Errorf("invalid message content: %v", err))
			}
			var raws []json.RawMessage // each block as the client sent it
			for i, b := range blocks {
				before := len(msg.Parts)
				switch b.Type {
				case "text":
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Text, Text: b.Text, Block: true})
				case "image":
					if b.Source != nil {
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Image, MediaType: b.Source.MediaType, Data: b.Source.Data, URL: b.Source.URL, Block: true})
					}
				case "video":
					// MiniMax's Anthropic endpoint takes a video in the image
					// block's shape (#6135): a File of the video, which every
					// builder sends on or turns away, never leaves out
					if b.Source != nil {
						if v, ok := videoPart(cmp.Or(b.Source.Data, b.Source.URL), cmp.Or(b.Source.MediaType, "video/mp4"), ""); ok {
							v.Block = true
							msg.Parts = append(msg.Parts, v)
						}
					}
				case "document":
					// a PDF, say, as the client sent it: dropped whole
					// before, it reached the model only when the request
					// was relayed as sent (#5452). A text source carries
					// the document's words, not base64: they go as text
					switch {
					case b.Source == nil:
					case b.Source.Type == "text":
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Text, Text: b.Source.Data, Block: true})
					case b.Source.Type == "base64" && b.Source.Data != "":
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.File, MediaType: b.Source.MediaType, Data: b.Source.Data, Block: true})
					case b.Source.URL != "":
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.File, MediaType: b.Source.MediaType, URL: b.Source.URL, Block: true})
					}
				case "tool_use":
					if ownCardCall(b.Name, b.ID) {
						if cardsGone == nil {
							cardsGone = map[string]bool{}
						}
						cardsGone[b.ID] = true
						cards++
						break
					}
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.ToolCall, ID: anthropicInID(b.ID), Name: b.Name, Args: b.Input, Block: true})
				case "tool_result":
					// facts never read the assistant's calls: an id of
					// magpie's is enough there
					if cardsGone[b.ToolUseID] || facts && websearch.OwnCardID(b.ToolUseID) {
						cards++
						break
					}
					if facts {
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.ToolResult, CallID: anthropicInID(b.ToolUseID)})
						break
					}
					out, images, audio := toolOutput(b.Content)
					part := ir.Part{Kind: ir.ToolResult, CallID: anthropicInID(b.ToolUseID), Text: out, Images: images, Audio: audio, IsError: b.IsError, Loads: wire.ToolRefs(b.Content), Block: true}
					if asSent && (len(part.Loads) > 0 || fastjson.BodyHas(b.Content, `"tool_definition"`)) {
						part.Sealed, part.SealedBy = b.Content, ir.SealDeferred
					}
					msg.Parts = append(msg.Parts, part)
				case "tool_addition", "tool_removal", "tool_reference":
					if asSent {
						if raws == nil {
							_ = fastjson.Decode(m.Content, &raws)
						}
						if i < len(raws) {
							msg.Parts = append(msg.Parts, ir.Part{Kind: ir.ServerBlock, Sealed: raws[i], SealedBy: ir.SealDeferred, Block: true})
						}
					}
				case "thinking":
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Thinking, Text: b.Thinking, Signature: b.Signature, Block: true})
				case "server_tool_use":
					// the advisor's call, as magpie gave it (advisor_serve.go)
					if advised && b.Name == advisorTool {
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.ToolCall, ID: adviceInID(b.ID), Name: advisorTool, Args: json.RawMessage(`{}`), Block: true})
					}
				case "advisor_tool_result", "advisor_tool_result_error":
					if advised {
						text, failed := adviceOf(b.Content)
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.ToolResult, CallID: adviceInID(b.ToolUseID), Text: text, IsError: failed, Block: true})
					}
				case "redacted_thinking":
					// Claude's reasoning its safety systems sealed: it
					// goes back to Messages whole, and is nothing to
					// another API (#1445)
					if raws == nil {
						_ = fastjson.Decode(m.Content, &raws)
					}
					if i < len(raws) {
						msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Thinking, Sealed: raws[i], SealedBy: ir.SealAnthropic, Block: true})
					}
				}
				if clientMarks && !(mi == len(ap.a.Messages)-1 && i == len(blocks)-1) {
					if ttl := claude.CacheControlTTL(b.CacheControl); ttl != "" {
						if len(msg.Parts) > before && renderedCacheBlock(b) {
							msg.Parts[len(msg.Parts)-1].Cache = ttl
						} else {
							r.clientCache.DroppedMessages++
						}
					}
				}
			}
		}
		if cards > 0 && len(msg.Parts) == 0 {
			// a message of the cards alone, as Kelivo puts their
			// results, is no message at all
			continue
		}
		if advised && msg.Role == "assistant" {
			r.Messages = append(r.Messages, adviceApart(msg)...)
			continue
		}
		r.Messages = append(r.Messages, msg)
	}
	return false
}

// tools offers the request's tools and reads its tool choice: a server
// tool noted for what it asks, the advisor run by magpie or its
// instructions taken out, the placeholder that keeps deferred loading on
// left out.
func (ap *anthropicParse) tools() {
	body, clientMarks, advised := ap.body, ap.clientMarks, ap.advised
	asSent := ap.asSent
	r := ap.r
	for i, t := range ap.a.Tools {
		if t.Type != "" && t.Type != "custom" && len(t.InputSchema) == 0 {
			// server-side tools mean nothing elsewhere; web search is
			// noted for those that can search by themselves
			if strings.HasPrefix(t.Type, "web_search") {
				r.WebSearch = true
				if len(t.AllowedDomains) > 0 || len(t.BlockedDomains) > 0 {
					r.WebSearchScoped = true
				}
			}
			if strings.HasPrefix(t.Type, "advisor_") {
				if advised {
					// run by magpie: offered as a tool of the model's
					// own when the reply is asked (advisor_serve.go)
					if asSent && r.Advisor == "" {
						r.advisorAt, r.advisorDeferred = len(r.Tools), t.DeferLoading
					}
					r.Advisor = cmp.Or(r.Advisor, advisorID(t.Model))
					continue
				}
				// Claude Code's advisor: its instructions, which would
				// have the model call a tool it hasn't got (advisor.go)
				for i := range r.Messages {
					for j, pt := range r.Messages[i].Parts {
						if pt.Kind == ir.Text {
							r.Messages[i].Parts[j].Text, _ = advisorGoneIn(pt.Text)
						}
					}
				}
			}
			continue
		}
		if t.Name == wire.PlaceholderTool {
			// only keeps Anthropic's deferred loading on; never to be called
			if asSent && r.placeholder == nil {
				tools := fastjson.TopGet(body, "tools").Array()
				if i < len(tools) {
					r.placeholder, r.placeholderAt = json.RawMessage(tools[i].Raw), len(r.Tools)
					if r.advisorAt >= 0 {
						r.placeholderAt++
					}
				}
			}
			continue
		}
		tool := ir.Tool{Name: t.Name, Description: t.Description, Schema: t.InputSchema, Strict: t.Strict, Deferred: t.DeferLoading}
		if asSent && clientMarks && len(t.CacheControl) > 0 {
			var mark map[string]string
			if json.Unmarshal(t.CacheControl, &mark) == nil {
				tool.Cache = claude.CacheControlTTL(mark)
			}
		}
		r.Tools = append(r.Tools, tool)
	}
	if tc := ap.a.ToolChoice; tc != nil {
		switch tc.Type {
		case "auto", "none":
			r.ToolChoice = tc.Type
		case "any":
			r.ToolChoice = "required"
		case "tool":
			r.ToolChoice = "name:" + tc.Name
		}
		if tc.DisableParallelToolUse {
			f := false
			r.Parallel = &f
		}
	}
}

// thinking reads whether the request asks the model to think, and how
// hard.
func (ap *anthropicParse) thinking() {
	body := ap.body
	r := ap.r
	// output_config's effort sets how hard the model thinks only when it
	// was asked to think: Claude Code's title requests carry effort but no
	// thinking, and reasoning_effort would turn it on upstream. Beside no
	// thinking, or thinking off, it is kept apart (OutputEffort), for a
	// Claude that reads it so.
	// between_tools is Sonnet 5.5's thinking off (#1454)
	if th := ap.a.Thinking; th == nil || th.Type != "enabled" && th.Type != "adaptive" {
		r.OutputEffort = outputConfigEffort(body)
	}
	if th := ap.a.Thinking; th != nil && (th.Type == "disabled" || th.Type == "between_tools") {
		r.ThinkOff = true
	} else if th != nil && (th.Type == "enabled" || th.Type == "adaptive") {
		r.Thinking = true
		r.Effort = ir.EffortOfBudget(th.BudgetTokens)
		if oc := ap.a.OutputConfig; oc != nil && ir.EffortOf(oc.Effort) != "" {
			r.Effort = ir.EffortOf(oc.Effort)
		} else if e := wire.TurnEffort(body); e != "" {
			// the level of the turn, kept in a message of its own (Claude
			// Desktop's and Claude Code's {role: "system"} message with an
			// output_config), is the one picked; the budget beside it is
			// only nearest to it (a High asked as 31999 read as Max)
			r.Effort = e
		}
	}
}

// refusesThinkingOff is an Anthropic endpoint turning away a request
// with thinking turned off (thinking.type disabled): a model that always
// thinks (wire.AlwaysThinks), OpenRouter's mandatory reasoning, a Claude that
// takes no disabled (wire.ThinkingOffRefused), or a relay reading disabled as
// reasoning effort none and turning that level away by naming the ones
// it takes: Sub2API's gpt-6.1-sol, "gpt-6.1-sol does not support reasoning
// effort \"none\"; use low, medium, high, xhigh or max" (#1465).
func refusesThinkingOff(b []byte) bool {
	// wire.AlwaysThinks' words are matched decoded, too (#1678): 思考 escaped as \uXXXX
	return wire.AlwaysThinks.Match(failwords.Of(b)) || mandatoryReasoning.Match(b) || wire.ThinkingOffRefused.Match(b) ||
		effortLevelsNamed.Match(b) && noneQuoted.Match(b)
}

// thinkingOffAsTaken is an Anthropic request that turns thinking off, as
// the model it is sent to takes that (wire.ThinkingOffOf). Claude Code turns
// thinking off for auto mode's classifier and its side queries whenever
// it can't tell the model refuses it — a model reached through a gateway
// is one — and magpie turns it off itself when fitting an effort of none
// or a budget that doesn't fit; claude-sonnet-5-5 answered every one of
// them 400 (#1454). Sonnet 5.5 is sent between_tools, alone in thinking,
// with an effort above high asked as high; Opus 5.5, Fable and Mythos are
// sent no thinking, at effort low unless one is asked, with the room a
// thinking model needs on top of a short reply, as Claude Code gives it
// (classifierRoom); Opus 5 and Haiku 5.5 are asked effort high in place
// of xhigh or max. between_tools sent to a model that doesn't take it goes
// as disabled, or as no thinking where disabled is refused too. model is
// the vendor's name of it: the body's, or, for Bedrock and Vertex, whose
// body names none, the request path's. Any other request, other vendors'
// models' and older Claudes' included, goes byte for byte as it came.
func thinkingOffAsTaken(body []byte, path string) []byte {
	t := fastjson.TopGet(body, "thinking").Get("type").String()
	if t != "disabled" && t != "between_tools" {
		return body
	}
	model := fastjson.TopGet(body, "model").String()
	if model == "" {
		model = path
	}
	rule := wire.ThinkingOffOf(model)
	effort := outputConfigEffort(body) // a turn's own level counts too
	aboveHigh := effort == "xhigh" || effort == "max"
	var thinking map[string]any // nil: left out
	effortTo := ""
	switch rule {
	case wire.OffTaken:
		if t == "disabled" {
			return body
		}
		thinking = map[string]any{"type": "disabled"}
	case wire.OffUpToHigh:
		if t == "disabled" && !aboveHigh {
			return body
		}
		thinking = map[string]any{"type": "disabled"}
		if aboveHigh {
			effortTo = "high"
		}
	case wire.OffBetweenTools:
		if th := fastjson.TopGet(body, "thinking"); t == "between_tools" && len(th.Map()) == 1 && !aboveHigh {
			return body
		}
		// between_tools takes no other field (display, budget_tokens)
		thinking = map[string]any{"type": "between_tools"}
		if aboveHigh {
			effortTo = "high"
		}
	case wire.OffNever:
		if effort == "" {
			effortTo = "low"
		}
	default:
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var q map[string]any
	if dec.Decode(&q) != nil {
		return body
	}
	if thinking != nil {
		q["thinking"] = thinking
	} else {
		delete(q, "thinking")
		if n := fastjson.TopGet(body, "max_tokens").Int(); n > 0 && n < classifierRoom {
			q["max_tokens"] = n + classifierRoom
		}
	}
	if effortTo != "" {
		oc, _ := q["output_config"].(map[string]any)
		if oc == nil {
			oc = map[string]any{}
		}
		oc["effort"] = effortTo
		q["output_config"] = oc
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false) // <, > and & as the agent wrote them
	if enc.Encode(q) != nil {
		return body
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n"))
}

// withBetweenTools is body with its thinking turned off as Sonnet 5.5
// asks it, at effort high at most; false when body doesn't turn it off.
func withBetweenTools(body []byte) ([]byte, bool) {
	if fastjson.TopGet(body, "thinking").Get("type").String() != "disabled" {
		return nil, false
	}
	fields := map[string]any{"thinking": map[string]any{"type": "between_tools"}}
	if e := outputConfigEffort(body); e == "xhigh" || e == "max" {
		oc, _ := fastjson.TopGet(body, "output_config").Value().(map[string]any)
		if oc == nil {
			oc = map[string]any{}
		}
		oc["effort"] = "high"
		fields["output_config"] = oc
	}
	return fastjson.WithFields(body, fields), true
}

// samplingAsTaken is an Anthropic request without temperature, top_p and
// top_k when the model it is sent to refuses them (wire.SamplingRefused):
// Claude Code's auto mode classifier, and magpie's own classifiers, ask at
// temperature 0. model is the vendor's name, from the body or, for
// Bedrock and Vertex, the path. Any other request goes byte for byte as it
// came.
func samplingAsTaken(body []byte, path string) []byte {
	if !wire.HasSampling(body) {
		return body
	}
	model := fastjson.TopGet(body, "model").String()
	if model == "" {
		model = path
	}
	if !wire.SamplingRefused(model) {
		return body
	}
	return withoutFields(body, "temperature", "top_p", "top_k")
}

// withoutSampling is body without temperature, top_p and top_k; false
// when it has none of them.
func withoutSampling(body []byte) ([]byte, bool) {
	if !wire.HasSampling(body) {
		return nil, false
	}
	return withoutFields(body, "temperature", "top_p", "top_k"), true
}

// AsksAdaptively is a model an agent on pi-ai (dsh's and Pi's) asks on
// Anthropic's Messages API with compat.forceAdaptiveThinking: thinking
// adaptive, its level in output_config.effort. Without the switch pi-ai
// sends a budget, and its budget path clamps xhigh and max to high's 16384
// (clampReasoning). It is one of:
//   - a Claude that thinks only adaptively (AdaptiveThinking), which turns
//     a budget away;
//   - Z.ai's GLM-5.2 and GLM-5.3 (AdaptiveWithEffort), whose Max reached
//     them as high (01huadalang on Discord, 10-24);
//   - a Gemini 3 or later (wire.GeminiGeneration), which is asked a level,
//     never a budget: geminiLevelBody turns a budget sent to a relay into
//     this same shape, and agy-cli's plugin reads output_config.effort
//     first. Its xhigh reached agy-cli/gemini-4-hydrogen as high (#6778).
//
// pi-ai still sends thinking disabled for reasoning off with the switch on,
// so a model that can stop thinking still does.
func AsksAdaptively(model string) bool {
	return wire.AdaptiveOnly(model) || wire.AdaptiveWithEffort(model) || wire.GeminiGeneration(strings.ToLower(model)) >= 3
}

// withOutputEffort is body asking, in output_config.effort, for the level
// of levels nearest the reasoning it asks for; body when it asks for none.
// Thinking asked for adaptively (DSH asks these models so, its Max not
// clamped to a high budget) stays adaptive: Z.ai takes it with the level.
func withOutputEffort(body []byte, levels []string) []byte {
	e := requestEffort(provider.Anthropic, body)
	var v struct {
		OutputConfig map[string]any `json:"output_config"`
	}
	if e == "" || fastjson.Decode(body, &v) != nil {
		return body
	}
	oc := v.OutputConfig
	if oc == nil {
		oc = map[string]any{}
	}
	oc["effort"] = ir.FitEffort(e, levels)
	return fastjson.WithFields(body, map[string]any{"output_config": oc})
}

// buildAnthropic renders a request for an Anthropic-style upstream.
func buildAnthropic(r *Request, model string) []byte {
	return anthropicBody(r, model, "", false)
}

// anthropicBody is buildAnthropic; with replay, for an upstream that wants
// a turn's thinking back (wire.AnthropicReplaysThinking), thinking with no
// signature goes as its text instead of being left out. host is the
// upstream's (wire.OutputEffortAt).
func anthropicBody(r *Request, model, host string, replay bool) []byte {
	if !r.asSent {
		r = responseInstructions(r)
	}
	if r.Format != nil && r.Format.AnswerSchema() == nil {
		// output_config.format takes a schema only: any JSON object is
		// asked for in words
		r = r.inSystem()
	}
	return anthropicBodyOf(r, model, host, replay)
}

// anthropicBodyOf is anthropicBody of a request already fitted to
// Messages: Responses' instruction items mapped as Messages takes them, and
// a format with no schema told in the system prompt.
func anthropicBodyOf(r *Request, model, host string, replay bool) []byte {
	ab := &anthropicBuild{r: r, replay: replay}
	ab.messages()
	// Anthropic caches a prompt only up to a block marked for it, which a
	// request from another API (Codex's, a Chat client's) never has: the
	// conversation so far is marked at its last block, so the next turn,
	// which only adds to it, reads it from the cache; thinking can't be
	// marked. Two marks at most, with the one Claude's sign-in adds kept
	// within Anthropic's four. A request that brought cache_control of its
	// own (parseTranslated, #4571) is rebuilt with those instead: the
	// blocks the client marked stand marked again (the parts loop), the
	// tail and the system take the client's ttl, and none of magpie's own
	// are added — a mark the client put on thinking, which Anthropic does
	// not mark, or on a block the rebuild drops is left out. A request
	// that marks nothing (one that only mentions the field in its text)
	// is magpie's to mark, as before.
	mark := addedMark(r, model)
	var tail, systemMark map[string]string
	if c := r.clientCache; c == nil || c.Count == 0 {
		tail, systemMark = mark, mark
	} else {
		if c.Tail != "" {
			tail = claude.CacheMark(c.Tail)
		}
		if n := len(c.System); n > 0 {
			// the system's blocks are one text block in the rebuild: a
			// fixed system needs only its end marked, the last mark's ttl
			systemMark = claude.CacheMark(c.System[n-1].TTL)
		}
	}
	if n := len(ab.msgs); n > 0 && tail != nil {
		c := ab.msgs[n-1].Content
		for i := len(c) - 1; i >= 0; i-- {
			if len(c[i].Sealed) > 0 && gjson.GetBytes(c[i].Sealed, "cache_control").Exists() {
				break
			}
			if len(c[i].Sealed) == 0 && c[i].Type != "thinking" && c[i].Type != "redacted_thinking" {
				c[i].CacheControl = tail
				break
			}
		}
	}
	// an assistant turn made only of unsigned thinking is nothing to Anthropic
	out := map[string]any{"model": model, "messages": ab.msgs, "stream": r.Stream}
	if sys := rebuildSystem(r, mark); sys != nil {
		out["system"] = sys
	} else if r.System != "" {
		// the tools and system prompt, the same every turn, are cached
		// apart from the conversation
		out["system"] = []wire.AnthropicBlock{{Type: "text", Text: r.System, CacheControl: systemMark}}
	}
	maxTokens := r.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens // the model's own is filled in before (askedOutput)
	}
	// a client that turned reasoning off — Codex's or a Chat client's
	// effort none, which Effort reads as low — is sent thinking off, not a
	// low budget: it was thinking at 4096 tokens while the log said none
	// (#1636). A model that won't stop thinking is asked again as before
	// (forwardTranslated); thinkingOffAsTaken fits off to each Claude
	think := (r.Thinking || r.Effort != "") && !r.ThinkOff
	if r.ThinkOff {
		out["thinking"] = map[string]any{"type": "disabled"}
	}
	if think && wire.AdaptiveOnly(model) {
		// Opus 4.7 and later leave the thinking text out unless asked
		// (display "omitted" by default), and a Chat or Responses client
		// that asked to reason would see none of it; OpenAI is asked for
		// its summary and the Claude subscription for summarized alike
		out["thinking"] = map[string]any{"type": "adaptive", "display": "summarized"}
		if e := r.Effort; e != "" {
			if e == "xhigh" && wire.NoXhigh(model) {
				e = "max"
			}
			out["output_config"] = map[string]any{"effort": e}
		}
	} else if budget := ir.BudgetOf(r.Effort); think && (r.MaxTokens <= 0 || r.MaxTokens > 2048) {
		if r.MaxTokens > 0 {
			// the client's cap is what the model can write (Pi sends the
			// model's own output limit): the budget fits under it, leaving
			// room for the answer, as a raised max_tokens past what the
			// model takes is refused with a 400
			budget = min(budget, maxTokens-1024)
		} else if maxTokens < budget+4096 {
			maxTokens = budget + 4096
		}
		out["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
		if r.Effort != "" && wire.OutputEffortAt(host, model) {
			out["output_config"] = map[string]any{"effort": r.Effort}
		}
	} else if r.Temp != nil {
		out["temperature"] = *r.Temp
	} else if r.TopP != nil {
		out["top_p"] = *r.TopP
	}
	if e := r.OutputEffort; !think && e != "" && wire.ClaudeTakesEffort(model) {
		// the effort a client sent with thinking off or not asked, which
		// such a Claude reads with or without thinking: dropped, it ran
		// at its default, and a Claude asked thinking off at low
		if e == "xhigh" && wire.NoXhigh(model) {
			e = "max"
		}
		out["output_config"] = map[string]any{"effort": e}
	}
	if s := r.Format.AnswerSchema(); len(s) > 0 {
		oc, _ := out["output_config"].(map[string]any)
		if oc == nil {
			oc = map[string]any{}
		}
		oc["format"] = map[string]any{"type": "json_schema", "schema": s}
		out["output_config"] = oc
	}
	out["max_tokens"] = maxTokens
	if len(r.Stop) > 0 {
		out["stop_sequences"] = r.Stop
	}
	if len(r.Metadata) > 0 {
		out["metadata"] = r.Metadata
	}
	if len(r.Safeguards) > 0 && wire.AnthropicModel.MatchString(model) {
		// auto mode's review, which Claude alone does (automode.go)
		out["safeguards"] = r.Safeguards
	}
	// a history of calls with no tools to go with it, which Anthropic
	// turns away ("must define tools", undeclared_tools.go): each tool
	// it called is declared, and none of them may be called
	rTools := r.Tools
	stubbed := false
	if len(rTools) == 0 && !r.WebSearch {
		for _, n := range historyCallNames(r) {
			rTools = append(rTools, ir.Tool{Name: n, Description: stubToolDescription})
			stubbed = true
		}
	}
	if len(rTools) > 0 || r.WebSearch || r.asSent && r.placeholder != nil {
		var tools []map[string]any
		addPlaceholder := func(at int) {
			if r.asSent && r.placeholder != nil && at == min(r.placeholderAt, len(rTools)) {
				var entry map[string]any
				if json.Unmarshal(r.placeholder, &entry) == nil && entry != nil {
					if r.clientCache == nil {
						delete(entry, "cache_control")
					}
					tools = append(tools, entry)
				}
			}
		}
		for i, t := range rTools {
			addPlaceholder(i)
			schema := t.Schema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			} else {
				schema = wire.ObjectSchema(schema)
			}
			tool := map[string]any{"name": t.Name, "description": t.Description, "input_schema": schema}
			if t.Strict {
				tool["strict"] = true
			}
			if r.asSent && t.Deferred {
				tool["defer_loading"] = true
			}
			if r.asSent && t.Cache != "" {
				tool["cache_control"] = claude.CacheMark(t.Cache)
			}
			tools = append(tools, tool)
		}
		addPlaceholder(len(rTools))
		if r.System == "" && systemMark != nil {
			for i := len(tools) - 1; i >= 0; i-- {
				if tools[i]["defer_loading"] != true {
					tools[i]["cache_control"] = systemMark
					break
				}
			}
		}
		if r.WebSearch {
			tools = append(tools, map[string]any{"type": "web_search_20250305", "name": "web_search", "max_uses": 5})
		}
		out["tools"] = tools
		var tc map[string]any
		switch {
		case stubbed || r.ToolChoice == "none":
			tc = map[string]any{"type": "none"}
		case r.ToolChoice == "auto" || r.ToolChoice == "":
			if r.Parallel != nil && !*r.Parallel {
				tc = map[string]any{"type": "auto"}
			}
		case r.ToolChoice == "required":
			tc = map[string]any{"type": "any"}
		case strings.HasPrefix(r.ToolChoice, "name:"):
			tc = map[string]any{"type": "tool", "name": strings.TrimPrefix(r.ToolChoice, "name:")}
		}
		if tc != nil {
			if r.Parallel != nil && !*r.Parallel && tc["type"] != "none" {
				tc["disable_parallel_tool_use"] = true
			}
			out["tool_choice"] = tc
		}
	}
	b, _ := fastjson.MarshalBody(out, "messages")
	return b
}

// anthropicBuild is one Messages body being built: the request it is
// built from, and its conversation as Anthropic's turns.
type anthropicBuild struct {
	// what anthropicBodyOf was given
	r      *Request
	replay bool

	// set by messages
	msgs []wire.AnthropicMessage
}

// messages writes the conversation as Messages' turns: each part as its
// block, a turn's tool results ahead of the rest of it, turns of one role
// merged, and an exchange the client left broken mended.
func (ab *anthropicBuild) messages() {
	r, replay := ab.r, ab.replay
	push := func(role string, blocks []wire.AnthropicBlock) {
		if len(blocks) == 0 {
			return
		}
		if n := len(ab.msgs); n > 0 && ab.msgs[n-1].Role == role && role != "system" {
			ab.msgs[n-1].Content = append(ab.msgs[n-1].Content, blocks...)
			return
		}
		ab.msgs = append(ab.msgs, wire.AnthropicMessage{Role: role, Content: blocks})
	}
	offered := deferredToolsOffered(r)
	for _, m := range r.Messages {
		var results, rest []wire.AnthropicBlock
		for _, p := range m.Parts {
			switch p.Kind {
			case ir.Text:
				if strings.TrimSpace(p.Text) != "" {
					rest = append(rest, wire.AnthropicBlock{Type: "text", Text: p.Text, CacheControl: claude.PartMark(p.Cache)})
				}
			case ir.File:
				if isVideo(p) && !r.videoOff {
					b := videoBlock(p)
					b.CacheControl = claude.PartMark(p.Cache)
					rest = append(rest, b)
					break
				}
				if isAudio(p) && p.Data != "" && r.audioOn && m.Role == "user" {
					// the video block's shape under its own type, the
					// user's and inline: agy-cli's plugin takes no sound
					// by its address, nor one in the model's turn
					b := wire.ImageBlock(p)
					b.Type, b.CacheControl = "audio", claude.PartMark(p.Cache)
					rest = append(rest, b)
					break
				}
				if p.MediaType == "application/pdf" && p.Data != "" {
					// the file itself, in Messages' own tongue (#5452): a
					// base64 document takes a PDF only, so any other file
					// is still told of rather than turned away with a 400
					rest = append(rest, wire.AnthropicBlock{Type: "document", Source: &struct {
						Type      string `json:"type"`
						MediaType string `json:"media_type,omitempty"`
						Data      string `json:"data,omitempty"`
						URL       string `json:"url,omitempty"`
					}{Type: "base64", MediaType: p.MediaType, Data: p.Data}})
				} else {
					rest = append(rest, wire.AnthropicBlock{Type: "text", Text: ir.AttachmentText(p)})
				}
			case ir.Image:
				b := wire.ImageBlock(p)
				b.CacheControl = claude.PartMark(p.Cache)
				rest = append(rest, b)
			case ir.ToolCall:
				// Anthropic takes a tool_use id only of [A-Za-z0-9_-]:
				// another vendor's call (Devin's "Bash:0#…") goes as
				// wire.AnthropicOutID makes it, its result named the same
				rest = append(rest, wire.AnthropicBlock{Type: "tool_use", ID: wire.AnthropicOutID(p.ID), Name: p.Name, Input: ir.ArgsOf(p), CacheControl: claude.PartMark(p.Cache)})
			case ir.ToolResult:
				c, _ := json.Marshal(p.Text)
				if raw := deferredResult(offered, p); raw != nil {
					c = raw
				} else if len(p.Images) > 0 {
					// a tool_result holds images beside its text
					var blocks []wire.AnthropicBlock
					if strings.TrimSpace(p.Text) != "" {
						blocks = append(blocks, wire.AnthropicBlock{Type: "text", Text: p.Text})
					}
					for _, im := range p.Images {
						blocks = append(blocks, wire.ImageBlock(im))
					}
					c, _ = json.Marshal(blocks)
				}
				results = append(results, wire.AnthropicBlock{Type: "tool_result", ToolUseID: wire.AnthropicOutID(p.CallID), Content: c, IsError: p.IsError, CacheControl: claude.PartMark(p.Cache)})
			case ir.Thinking:
				if p.IsSealedBy(ir.SealAnthropic) {
					rest = append(rest, wire.AnthropicBlock{Type: "redacted_thinking", Sealed: p.Sealed})
				} else if p.Signature != "" {
					rest = append(rest, wire.AnthropicBlock{Type: "thinking", Thinking: p.Text, Signature: p.Signature})
				} else if replay && p.Text != "" {
					rest = append(rest, wire.AnthropicBlock{Type: "thinking", Thinking: p.Text})
				}
			case ir.ServerBlock:
				if offered != nil && p.SealedBy == ir.SealDeferred {
					if name := deferredTool(p.Sealed); name == "" || offered[name] {
						raw := p.Sealed
						if r.clientCache == nil {
							raw = withoutBlockMark(raw)
						}
						rest = append(rest, wire.AnthropicBlock{Type: gjson.GetBytes(raw, "type").String(), Sealed: raw})
					}
				}
			}
		}
		role := m.Role
		if role != "assistant" && !(r.asSent && role == "system") {
			role = "user"
		}
		push(role, append(results, rest...))
	}
	// a conversation a client left with its exchange broken — a call whose
	// turn was interrupted, a result whose call it dropped — is mended, as
	// the Chat and Responses paths mend theirs, where Anthropic refuses it
	ab.msgs = wire.PairToolBlocks(ab.msgs)
}

// anthropicDecoder keeps Anthropic's own web searches as search events,
// never calls of the client's. A tool_use block whose start carries its
// whole input, as a relay in front of another vendor's model may send it
// with no input_json_delta after
// (蓝猫 on Discord), keeps that input; Anthropic's own start has an empty
// one, its deltas after.
type anthropicDecoder struct {
	server map[int]bool
	whole  map[int]bool // the blocks whose start carried their input
	// Inputs are accumulated by block index, then matched to results by
	// the server tool's id, which may arrive after another search's call
	searchInputs map[int]*strings.Builder
	searches     map[string]*strings.Builder
}

func (d *anthropicDecoder) decode(data string, emit func(ir.Event)) error {
	var ev struct {
		Type         string              `json:"type"`
		Index        int                 `json:"index"`
		ContentBlock wire.AnthropicBlock `json:"content_block"`
		Delta        struct {
			Type        string `json:"type"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
	}
	if fastjson.Decode([]byte(data), &ev) == nil {
		switch ev.Type {
		case "content_block_start":
			d.server[ev.Index] = ev.ContentBlock.Type == "server_tool_use"
			d.whole[ev.Index] = false
			delete(d.searchInputs, ev.Index)
			if b := ev.ContentBlock; b.Type == "server_tool_use" && (b.Name == "web_search" || b.Name == "deepseek_web_search") && b.ID != "" {
				track := true
				if b.Name == "deepseek_web_search" && wire.FullInput(b.Input) {
					if act := gjson.GetBytes(b.Input, "action").String(); act != "" && act != "search" {
						track = false
					}
				}
				if track {
					if d.searches == nil {
						d.searchInputs = map[int]*strings.Builder{}
						d.searches = map[string]*strings.Builder{}
					}
					input := &strings.Builder{}
					if wire.FullInput(b.Input) {
						input.Write(b.Input)
						d.whole[ev.Index] = true
					}
					d.searchInputs[ev.Index], d.searches[b.ID] = input, input
				}
			}
			if b := ev.ContentBlock; b.Type == "web_fetch_tool_result" {
				delete(d.searches, b.ToolUseID)
				return nil
			}
			if b := ev.ContentBlock; b.Type == "web_search_tool_result" {
				input := d.searches[b.ToolUseID]
				delete(d.searches, b.ToolUseID)
				if input == nil {
					return nil
				}
				var query struct {
					Action  string   `json:"action"`
					Query   string   `json:"query"`
					Queries []string `json:"queries"`
				}
				var results []struct {
					Type string `json:"type"`
					ir.Hit
				}
				if fastjson.Decode([]byte(input.String()), &query) != nil || fastjson.Decode(b.Content, &results) != nil || results == nil {
					return nil // an error result is no completed search
				}
				if query.Action != "" && query.Action != "search" {
					return nil
				}
				q := query.Query
				if q == "" && len(query.Queries) > 0 {
					q = strings.Join(query.Queries, "; ")
				}
				hits := make([]ir.Hit, 0, len(results))
				for _, r := range results {
					if r.Type == "web_search_result" && r.URL != "" {
						hits = append(hits, r.Hit)
					}
				}
				emit(ir.Event{Kind: ir.KSearch, Text: q, Hits: hits})
				return nil
			}
			if ev.ContentBlock.Type == "tool_use" && wire.FullInput(ev.ContentBlock.Input) {
				if err := decodeAnthropic(data, emit); err != nil {
					return err
				}
				d.whole[ev.Index] = true
				emit(ir.Event{Kind: ir.KToolArgs, Text: string(ev.ContentBlock.Input)})
				return nil
			}
		case "content_block_delta", "content_block_stop":
			if d.server[ev.Index] {
				if input := d.searchInputs[ev.Index]; input != nil && !d.whole[ev.Index] && ev.Delta.Type == "input_json_delta" {
					input.WriteString(ev.Delta.PartialJSON)
				}
				if ev.Type == "content_block_stop" {
					delete(d.searchInputs, ev.Index)
				}
				return nil
			}
			if d.whole[ev.Index] && ev.Delta.Type == "input_json_delta" {
				return nil // the input came whole already
			}
		}
	}
	return decodeAnthropic(data, emit)
}

// decodeAnthropic turns an Anthropic event stream into events.
func decodeAnthropic(data string, emit func(ir.Event)) error {
	var ev struct {
		Type    string `json:"type"`
		Message struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage aUsage `json:"usage"`
		} `json:"message"`
		Index        int `json:"index"`
		ContentBlock struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
			Text string `json:"text"`
			// thinking
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
		} `json:"content_block"`
		Delta struct {
			Type            string  `json:"type"`
			Text            string  `json:"text"`
			PartialJSON     string  `json:"partial_json"`
			Thinking        string  `json:"thinking"`
			EstimatedTokens *int    `json:"estimated_tokens"`
			Signature       string  `json:"signature"`
			StopReason      string  `json:"stop_reason"`
			StopSequence    *string `json:"stop_sequence"`
			// auto mode's review of the reply's calls (automode.go)
			SafeguardResults json.RawMessage `json:"safeguard_results"`
			StopDetails      json.RawMessage `json:"stop_details"`
		} `json:"delta"`
		Usage aUsage `json:"usage"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := fastjson.Decode([]byte(data), &ev); err != nil {
		// keep going: pings and unknown shapes are harmless, but an
		// error in a shape of its own is still the reply's end (#1933)
		if e, ok := carriedError(data); ok {
			emit(e)
		}
		return nil
	}
	switch ev.Type {
	case "message_start":
		emit(ir.Event{Kind: ir.KStart, MsgID: ev.Message.ID, Model: ev.Message.Model, Usage: ev.Message.Usage.usage()})
	case "content_block_start":
		switch ev.ContentBlock.Type {
		case "tool_use":
			emit(ir.Event{Kind: ir.KToolStart, ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name})
		case "text":
			if ev.ContentBlock.Text != "" {
				emit(ir.Event{Kind: ir.KText, Text: ev.ContentBlock.Text})
			}
		case "thinking":
			// a block of its own, even signed with no text in it, or
			// right after another (#1445)
			emit(ir.Event{Kind: ir.KThinkStart})
			if ev.ContentBlock.Thinking != "" {
				emit(ir.Event{Kind: ir.KThink, Text: ev.ContentBlock.Thinking})
			}
			if ev.ContentBlock.Signature != "" {
				emit(ir.Event{Kind: ir.KSig, Name: ir.SealAnthropic, Text: ev.ContentBlock.Signature})
			}
		case "redacted_thinking":
			// sealed whole: it goes on as it came, to Messages only
			var whole struct {
				Block json.RawMessage `json:"content_block"`
			}
			if fastjson.Decode([]byte(data), &whole) == nil && len(whole.Block) > 0 {
				emit(ir.Event{Kind: ir.KSealed, Name: ir.SealAnthropic, Text: string(whole.Block)})
			}
		}
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			emit(ir.Event{Kind: ir.KText, Text: ev.Delta.Text})
		case "input_json_delta":
			emit(ir.Event{Kind: ir.KToolArgs, Text: ev.Delta.PartialJSON})
		case "thinking_delta":
			emit(ir.Event{Kind: ir.KThink, Text: ev.Delta.Thinking, Estimated: ev.Delta.EstimatedTokens})
		case "signature_delta":
			emit(ir.Event{Kind: ir.KSig, Name: ir.SealAnthropic, Text: ev.Delta.Signature})
		}
	case "message_delta":
		if ev.Delta.StopReason != "" {
			emit(ir.Event{Kind: ir.KStop, Stop: wire.StopFromAnthropic(ev.Delta.StopReason), AnthropicStop: ev.Delta.StopReason, StopSequence: ev.Delta.StopSequence})
		}
		var review json.RawMessage
		if r := ev.Delta.SafeguardResults; len(r) > 0 && string(r) != "null" {
			review = r
		}
		emit(ir.Event{Kind: ir.KUsage, Usage: ev.Usage.usage(), SafeguardResults: review, StopDetails: wire.StopDetails(ev.Delta.StopDetails)})
	case "error":
		code, status, said := replyread.FilterRefused(data)
		if status == 0 {
			// its type and words, not its message alone: an
			// overloaded_error said in other words failed as a 502 (#9421)
			status = eventStatus(data)
		}
		emit(ir.Event{Kind: ir.KError, Text: cmp.Or(ev.Error.Message, ev.Error.Type, streamErrorText(data)), Code: code, Status: status, Said: said,
			Resets: saidResets(data, time.Now()), VendorCode: streamErrorCode(data, code)})
	}
	return nil
}

type aUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	// CacheCreation splits the cache writes by how long they are kept,
	// which Anthropic bills apart: 1.25× input for 5 minutes, 2× for an
	// hour
	CacheCreation *wire.AnthropicCacheCreation `json:"cache_creation,omitempty"`
	// CacheUnknown: a plugin's usage saying its vendor gave no cache
	// counts (magpie_cache_unknown), so the zero above is not a miss:
	// Kiro caches but tells only credits, never tokens (zeewell on X).
	// It is read, never told: anthropic() leaves it false.
	CacheUnknown bool `json:"magpie_cache_unknown,omitempty"`
	// OutputTokensDetails says how many of the output tokens were
	// thinking, as Copilot counts them on a message_delta: the reasoning
	// count the other protocols' usage carries (completion_tokens_details,
	// Gemini's thoughtsTokenCount) and the Claude subscription's cliUsage
	// reads from Claude Code. A vendor that leaves it out is told by its
	// stream (hidesReasoning, #4545)
	OutputTokensDetails *wire.AnthropicOutputDetails `json:"output_tokens_details,omitempty"`
	// ServerToolUse says how many web searches the reply ran with its
	// provider's own tool, as Anthropic tells them (#5448, #9584); none
	// run, no field
	ServerToolUse *wire.AnthropicServerToolUse `json:"server_tool_use,omitempty"`
	// Iterations lists the reply's sampling steps when a server-side tool
	// ran one of its own: Anthropic's advisor tool. The counts above are
	// the executor's alone; an advisor_message entry is the advisor
	// model's call, billed at its rates and in no total above (#6977).
	// It is read, never told: anthropic() leaves it out.
	Iterations []wire.AnthropicIteration `json:"iterations,omitempty"`
	// Quota: as cUsage's. It is read, never told: anthropic() leaves it
	// out.
	Quota json.RawMessage `json:"quota,omitempty"`
	// Estimated: how much of the counts above a plugin told the client
	// without its vendor counting them for this reply, as cUsage's
	// MagpieEstimated, the cache too: the agy-cli plugin's tool drained
	// from a generation that already ran is told that generation's
	// window as read, which Claude Code reads as how full its context
	// is, while no model call ran for it (plugins#1917, #8773). Told,
	// never booked (Usage.real). It is read, never told: anthropic()
	// leaves it out.
	Estimated *wire.AnthropicCounts `json:"magpie_estimated,omitempty"`
	// Deferred: what a plugin or multi-call turn counted of earlier
	// upstream calls the counts above leave out, as cUsage's
	// MagpieDeferred: agy-cli's reply that spans two native calls tells
	// the latest call's prompt, the context's size, and the earlier
	// call's comes here. Booked in Usage.billed and told apart as
	// usage.magpie_deferred (billable, never context; #9584).
	Deferred *wire.AnthropicCounts `json:"magpie_deferred,omitempty"`
	// MagpieSearches: as cUsage's, read into Usage.searches and told as
	// server_tool_use.web_search_requests; anthropic() leaves this field 0.
	MagpieSearches int `json:"magpie_searches,omitempty"`
}

func (u aUsage) usage() ir.Usage {
	out := ir.Usage{Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CacheReadInputTokens, CacheWrite: u.CacheCreationInputTokens, CacheUnknown: u.CacheUnknown,
		Counted: quotaModel(u.Quota)}
	if c := u.CacheCreation; c != nil {
		out.CacheCreationReported = true
		out.CacheCreationHasCounts = c.Ephemeral5m+c.Ephemeral1h > 0
		out.CacheWrite = max(out.CacheWrite, c.Ephemeral5m+c.Ephemeral1h)
		out.CacheWrite1h = c.Ephemeral1h
	}
	if d := u.OutputTokensDetails; d != nil {
		out.Reasoning = d.ThinkingTokens
	}
	if u.ServerToolUse != nil && u.ServerToolUse.WebSearchRequests > 0 {
		out.Searches = u.ServerToolUse.WebSearchRequests
	}
	if u.MagpieSearches > out.Searches {
		out.Searches = u.MagpieSearches
	}
	out.Estimated, out.Deferred = u.Estimated.Usage(), u.Deferred.Usage()
	// the list is cumulative, so one with no advisor call in it says
	// nothing that replaces an earlier one's
	if len(u.Iterations) > 0 {
		a := &ir.AdvisedUse{}
		for _, it := range u.Iterations {
			if it.Type != "advisor_message" {
				continue
			}
			use := aUsage{InputTokens: it.InputTokens, OutputTokens: it.OutputTokens, CacheReadInputTokens: it.CacheReadInputTokens,
				CacheCreationInputTokens: it.CacheCreationInputTokens, CacheCreation: it.CacheCreation}.usage()
			a.Calls = append(a.Calls, ir.AdvisorCall{Served: it.Model, Use: use})
		}
		if len(a.Calls) > 0 {
			out.Advised = a
		}
	}
	return out
}

// anthropicUsage is the usage as Anthropic says it, the cache writes split by
// how long they are kept when upstream reported TTLs or some were for an
// hour, and the thinking among the output tokens when the upstream counted
// its reasoning.
func anthropicUsage(u ir.Usage) aUsage {
	out := aUsage{InputTokens: u.Input, OutputTokens: u.Output, CacheReadInputTokens: u.CacheRead, CacheCreationInputTokens: u.CacheWrite}
	if h := min(u.CacheWrite1h, u.CacheWrite); u.CacheCreationReported || h > 0 {
		out.CacheCreation = &wire.AnthropicCacheCreation{Ephemeral5m: u.CacheWrite - h, Ephemeral1h: h}
	}
	if u.Reasoning > 0 {
		out.OutputTokensDetails = &wire.AnthropicOutputDetails{ThinkingTokens: u.Reasoning}
	}
	if u.Searches > 0 {
		out.ServerToolUse = &wire.AnthropicServerToolUse{WebSearchRequests: u.Searches}
	}
	out.Deferred = wire.AnthropicCountsOf(u.Deferred)
	return out
}

// anthropicEncoder writes events as an Anthropic event stream.
type anthropicEncoder struct {
	id    string
	w     *sseio.Writer
	model string
	index int
	open  ir.Kind // kind of the open content block, "" when none
	args  bool    // the open tool block got arguments
	// fresh: a thinking block began upstream (KThinkStart), to be opened
	// apart from the one open with what it says first
	fresh   bool
	started bool
	pinged  time.Time // the last ping keepalive sent
	col     ir.Collector
	// cite cuts the text said after a search into lines, each naming a
	// page found its own block with citations (search_cite.go); cited:
	// the open text block is such a line's
	cite  websearch.Citer
	cited bool
	// req is the client's request, whose estimated prompt message_start
	// tells when the upstream counted none by then (startUsage)
	req *Request
}

func anthropicInID(id string) string {
	// an id a relayed reply's was salted to (saltCallID, #4910) goes to a
	// translated upstream as the client holds it: unique, and safe as it
	// is, where decoding it would hand the upstream the salt's NUL
	if _, salted := unsaltCallID(id); salted {
		return id
	}
	return wire.RawCallID(wire.AnthropicIDMark, id)
}

func (e *anthropicEncoder) start(ev ir.Event) {
	if e.started {
		return
	}
	e.started = true
	id := wire.AnthropicID(ev.MsgID)
	e.id = id
	model := ev.Model
	if model == "" {
		model = e.model
	}
	e.w.Event("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": id, "type": "message", "role": "assistant", "model": model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": startUsage(ev.Usage, e.req)}})
}

func (e *anthropicEncoder) close() {
	if e.open == "" {
		return
	}
	if e.open == ir.ToolCall && !e.args {
		e.w.Event("content_block_delta", map[string]any{"type": "content_block_delta", "index": e.index,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": "{}"}})
	}
	e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
	e.index++
	e.open = ""
}

func (e *anthropicEncoder) openBlock(k ir.Kind, block map[string]any) {
	if e.open == k && k != ir.ToolCall {
		return
	}
	e.close()
	e.args, e.fresh = false, false
	block["type"] = map[ir.Kind]string{ir.Text: "text", ir.Thinking: "thinking", ir.ToolCall: "tool_use"}[k]
	e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index, "content_block": block})
	e.open = k
}

// thinking makes the open block a thinking block: the one open, unless a
// new one has begun since (KThinkStart).
func (e *anthropicEncoder) thinking() {
	if e.fresh {
		e.close()
		e.fresh = false
	}
	// signed empty where it starts, as Anthropic's own stream starts one:
	// its signature_delta, if any, comes before the block's stop, and a
	// client that reads the field as required (Grok Build) turns a block
	// without it away (thinking_signature.go)
	e.openBlock(ir.Thinking, map[string]any{"thinking": "", "signature": ""})
}

func (e *anthropicEncoder) delta(d map[string]any) {
	e.w.Event("content_block_delta", map[string]any{"type": "content_block_delta", "index": e.index, "delta": d})
}

// sayCited says a line of text after a search (citer): a line that cites
// a page is a text block of its own, its citations first, as Anthropic's
// stream gives them (citations_delta); one that cites none goes on in the
// open text block unless that block cites; the whitespace left at the end
// (tail) goes on whatever text block is open.
func (e *anthropicEncoder) sayCited(text string, cites []map[string]any, tail bool) {
	switch {
	case len(cites) > 0:
		e.close()
		e.openBlock(ir.Text, map[string]any{"text": ""})
		e.cited = true
		for _, c := range cites {
			e.delta(map[string]any{"type": "citations_delta", "citation": c})
		}
	case tail && e.open == ir.Text:
	default:
		if e.cited {
			e.close()
		}
		e.openBlock(ir.Text, map[string]any{"text": ""})
		e.cited = false
	}
	e.delta(map[string]any{"type": "text_delta", "text": text})
}

func (e *anthropicEncoder) event(ev ir.Event) {
	if ev.Kind != ir.KStart && !e.started {
		e.start(ir.Event{})
	}
	switch ev.Kind {
	case ir.KText, ir.KUsage, ir.KStart, ir.KTextSig, ir.KStop, ir.KAlive:
	default:
		// anything else ends the text: its last line is said
		e.cite.Flush(e.sayCited)
	}
	switch ev.Kind {
	case ir.KStart:
		e.start(ev)
	case ir.KText:
		if ev.Text == "" {
			return
		}
		if e.cite.On() {
			e.cite.Feed(ev.Text, e.sayCited)
			break
		}
		e.openBlock(ir.Text, map[string]any{"text": ""})
		e.delta(map[string]any{"type": "text_delta", "text": ev.Text})
	case ir.KThinkStart:
		// opened with what it says first: one that says nothing isn't
		e.fresh = true
		e.col.Add(ev)
		return
	case ir.KThink:
		if ev.Text == "" {
			if ev.Estimated == nil {
				return
			}
			// an empty thinking delta that carries the vendor's progress
			// count goes to the client as it came: the live beat that says
			// the think is moving, not silence (#5390)
			e.thinking()
			e.delta(map[string]any{"type": "thinking_delta", "thinking": "", "estimated_tokens": *ev.Estimated})
			return
		}
		e.thinking()
		d := map[string]any{"type": "thinking_delta", "thinking": ev.Text}
		if ev.Estimated != nil {
			d["estimated_tokens"] = *ev.Estimated
		}
		e.delta(d)
	case ir.KSig:
		// a block signed with no text goes as it came, signed (#1445)
		if e.open == ir.Thinking || e.fresh {
			e.thinking()
			e.delta(map[string]any{"type": "signature_delta", "signature": ev.Text})
		}
	case ir.KSealed:
		if ev.Name == ir.SealAnthropic {
			// a redacted_thinking block, whole as Anthropic wrote it
			e.close()
			e.fresh = false
			e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index, "content_block": json.RawMessage(ev.Text)})
			e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
			e.index++
		}
	case ir.KToolStart:
		id := ev.ID
		if id == "" {
			id = "toolu_" + wire.NewID()
		}
		e.openBlock(ir.ToolCall, map[string]any{"id": wire.AnthropicOutID(id), "name": ev.Name, "input": map[string]any{}})
	case ir.KToolArgs:
		if e.open == ir.ToolCall && ev.Text != "" {
			e.args = true
			e.delta(map[string]any{"type": "input_json_delta", "partial_json": ev.Text})
		}
	case ir.KSearch:
		// as Anthropic's own web search tells it, which Claude Code's
		// WebSearch counts and takes its links from
		e.close()
		id := "srvtoolu_" + wire.NewID()
		query, _ := json.Marshal(map[string]string{"query": ev.Text})
		e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index,
			"content_block": map[string]any{"type": "server_tool_use", "id": id, "name": "web_search", "input": map[string]any{}}})
		e.delta(map[string]any{"type": "input_json_delta", "partial_json": string(query)})
		e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
		e.index++
		e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index,
			"content_block": wire.SearchResultBlock(id, ev.Hits)})
		e.cite.Hits = append(e.cite.Hits, ev.Hits...)
		e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
		e.index++
	case ir.KFetch:
		// as Anthropic's own web_fetch tells it: its call with the URL,
		// then the page read (search_fetch_card.go)
		e.close()
		id := fetchCardID()
		e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index,
			"content_block": fetchCallBlock(id, ev.Text, false)})
		e.delta(map[string]any{"type": "input_json_delta", "partial_json": ev.Text})
		e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
		e.index++
		e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index,
			"content_block": websearch.FetchResultBlock(id, ev.Hits, ev.Code)})
		e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
		e.index++
	case ir.KAdvice:
		// as Anthropic's own advisor tells it: its call, then its result
		e.close()
		e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index,
			"content_block": map[string]any{"type": "server_tool_use", "id": ev.ID, "name": advisorTool, "input": map[string]any{}}})
		e.delta(map[string]any{"type": "input_json_delta", "partial_json": ""})
		e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
		e.index++
		e.w.Event("content_block_start", map[string]any{"type": "content_block_start", "index": e.index,
			"content_block": adviceBlock(ev.ID, ev.Text, ev.Code)})
		e.w.Event("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.index})
		e.index++
	case ir.KError:
		e.close()
		failed := map[string]any{"type": streamErrorType(ev), "message": ev.Text}
		if code := cmp.Or(ev.Code, ev.VendorCode); code != "" {
			// preserve the upstream error type, including refusals, and
			// the vendor's own code for any other: insufficient_quota is
			// an account out of credit, where its type alone said a rate
			// limit (#9421)
			failed["code"] = code
		}
		wire.SaidError(failed, ev.Said)
		wire.ResetsSaid(failed, ev.Resets)
		e.w.Event("error", map[string]any{"type": "error", "error": failed})
	}
	e.col.Add(ev)
}

// keepalive is Anthropic's own: a ping event, which its SDKs skip and
// Claude Code's stream watchdog counts, at most one each pingEvery
// (Claude Code counts 30 in a row); a comment in between. Before
// message_start it is a comment too: the SDKs' MessageStream fails on
// any event before it ("Unexpected event order, got ping before
// message_start"), and Anthropic sends none.
func (e *anthropicEncoder) keepalive() {
	if !e.started || !e.pinged.IsZero() && time.Since(e.pinged) < pingEvery {
		e.w.Comment("keepalive")
		return
	}
	e.pinged = time.Now()
	e.w.Event("ping", map[string]any{"type": "ping"})
}

func (e *anthropicEncoder) finish() {
	if !e.started {
		e.start(ir.Event{})
	}
	e.cite.Flush(e.sayCited)
	e.close()
	res := e.col.Finish()
	stop, sequence := wire.AnthropicStopOf(res)
	delta := map[string]any{"stop_reason": stop, "stop_sequence": sequence}
	if len(res.SafeguardResults) > 0 {
		delta["safeguard_results"] = res.SafeguardResults
	}
	if len(res.StopDetails) > 0 {
		delta["stop_details"] = res.StopDetails
	}
	e.w.Event("message_delta", map[string]any{"type": "message_delta",
		"delta": delta,
		"usage": anthropicUsage(res.Usage)})
	e.w.Event("message_stop", map[string]any{"type": "message_stop"})
}

// renderAnthropic is the non-streaming reply.
func renderAnthropic(res ir.Result, model string) []byte {
	content := []any{}
	var cite websearch.Citer
	for _, p := range res.Parts {
		switch p.Kind {
		case ir.Text:
			if p.Text == "" && p.Signature != "" {
				continue // only Gemini's signature, which is Gemini's
			}
			if cite.On() {
				content = append(content, wire.CitedBlocks(&cite, p.Text)...)
				continue
			}
			content = append(content, map[string]any{"type": "text", "text": p.Text})
		case ir.Thinking:
			switch {
			case p.IsSealedBy(ir.SealAnthropic):
				content = append(content, p.Sealed)
			case p.Text == "" && p.Signature == "":
				// another API's sealed reasoning, nothing to Messages
			default:
				content = append(content, map[string]any{"type": "thinking", "thinking": p.Text, "signature": p.Signature})
			}
		case ir.ToolCall:
			id := p.ID
			if id == "" {
				id = "toolu_" + wire.NewID()
			}
			content = append(content, map[string]any{"type": "tool_use", "id": wire.AnthropicOutID(id), "name": p.Name, "input": ir.ArgsOf(p)})
		case ir.Search:
			id := "srvtoolu_" + wire.NewID()
			content = append(content,
				map[string]any{"type": "server_tool_use", "id": id, "name": "web_search", "input": map[string]any{"query": p.Text}},
				wire.SearchResultBlock(id, p.Hits))
			cite.Hits = append(cite.Hits, p.Hits...)
		case ir.Fetch:
			id := fetchCardID()
			content = append(content, fetchCallBlock(id, p.Text, true), websearch.FetchResultBlock(id, p.Hits, p.Name))
		case ir.Advice:
			content = append(content,
				map[string]any{"type": "server_tool_use", "id": p.ID, "name": advisorTool, "input": map[string]any{}},
				adviceBlock(p.ID, p.Text, p.Name))
		}
	}
	id := wire.AnthropicID(res.ID)
	if res.Model != "" {
		model = res.Model
	}
	stop, sequence := wire.AnthropicStopOf(res)
	reply := map[string]any{"id": id, "type": "message", "role": "assistant", "model": model,
		"content": content, "stop_reason": stop, "stop_sequence": sequence, "usage": anthropicUsage(res.Usage)}
	if len(res.SafeguardResults) > 0 {
		reply["safeguard_results"] = res.SafeguardResults
	}
	if len(res.StopDetails) > 0 {
		reply["stop_details"] = res.StopDetails
	}
	b, _ := json.Marshal(reply)
	return b
}

package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/textcalls"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// Gemini CLI and Antigravity sign in with Google and talk to Code Assist
// (cloudcode-pa.googleapis.com), which takes a Gemini request wrapped in an
// envelope — {model, project, request} — and streams replies wrapped the
// same way, {response}. The gateway builds {model, request}; the account
// adds the project and the ids its app sends when it signs the request.

// codeAssistBody is the envelope for a request on p's account, with the
// vendor's own name for the model in its model field, over the names in
// force (wires). It is named with the id the envelope carries, which on
// Antigravity is the variant the effort picked (antigravity.SentID): a
// name given for the whole provider then asks for each level by its own
// id instead of one id for every level, so the effort keeps choosing and
// the relay is asked for the model it serves at that level.
//
// The id is worked out once here and handed to the builder, since the name
// in force is looked up against the very id the envelope is addressed to:
// asking twice reads the vendor's catalogue twice over for one answer.
func codeAssistBody(p provider.Provider, r *Request, model string, wires map[string]string) []byte {
	// a model the user lists by an id of theirs (SetModelID) is the
	// account's own model: its envelope, the variant the effort picks and
	// a name for the whole provider are of the vendor's id
	model = p.OwnModelID(model)
	sent := antigravity.SentID(model, r.Effort, p.Account.Agent)
	if p.Account.Agent == "antigravity" && !p.PromptAsWritten {
		// the lines Google turns away, and the paragraphs
		// it answers badly, reworded; the request the
		// caller holds keeps the system prompt as written, which the
		// refusal is told against (antigravity.TurnedAway)
		if cloaked := antigravity.Reword(antigravity.Cloak(r.System)); cloaked != r.System {
			rc := *r
			rc.System = cloaked
			r = &rc
		}
		if msgs, ok := antigravity.CloakMessages(r.Messages); ok {
			rc := *r
			rc.Messages = msgs
			r = &rc
		}
	}
	body := buildCodeAssistSent(r, sent, p.Account.Agent)
	if wire := provider.UpstreamNameAsIn(wires, p.ID, model, sent); wire != sent {
		body = fastjson.WithModel(body, wire)
	}
	return body
}

// buildCodeAssist builds the Code Assist envelope for a request, for the
// app the account belongs to: "gemini" or "antigravity". On Antigravity a
// model that is a family of levels is asked for as the variant the effort
// picks (antigravity.SentID).
func buildCodeAssist(r *Request, model, agent string) []byte {
	return buildCodeAssistSent(r, antigravity.SentID(model, r.Effort, agent), agent)
}

// buildCodeAssistSent is buildCodeAssist with the id the envelope is
// addressed to already worked out, for the caller that names the envelope
// with that same id and would otherwise work it out a second time. There is
// no model but that id in here: on Antigravity the two differ, and the one
// the request goes out under is the one everything below is shaped from.
// agent "vertex" is Vertex AI's request (buildVertex).
func buildCodeAssistSent(r *Request, sent, agent string) []byte {
	cb := &codeAssistBuild{}
	r = responseInstructions(r)
	cb.ag = agent == "antigravity"
	cb.vx = agent == "vertex"
	at := "" // the level the id says it thinks at
	if cb.ag {
		if _, l, ok := antigravity.BaseOf(sent); ok {
			at = l
		}
	}
	cb.claude = strings.Contains(strings.ToLower(sent), "claude")
	cb.toolID = func(id string) string {
		if !cb.ag || id == "" {
			return id
		}
		return wire.UnsafeToolID.ReplaceAllString(id, "_")
	}
	cb.names = map[string]string{}
	cb.msgs = wire.DropSecondAnswers(r.Messages)
	if cb.ag {
		// a model turn that carried its call written out in the text goes
		// as the answer it repeated (textcalls.DropPseudo)
		cb.msgs = textcalls.DropPseudo(cb.msgs, r.Tools)
	}
	cb.turns()
	cb.contents = wire.PairFunctionTurns(cb.contents, cb.ag, cb.ag && cb.claude)
	if len(cb.contents) > 0 && cb.contents[0]["role"] == "model" {
		// Gemini turns away a history that opens with the model's turn
		// (what an agent's compaction can leave): "function call turn comes
		// immediately after a user turn". Gemini CLI's hardenHistory puts
		// this user turn before it, and so does this.
		cb.contents = append([]map[string]any{{"role": "user", "parts": []map[string]any{{"text": "[Continuing from previous AI thoughts...]"}}}}, cb.contents...)
	}
	if n := len(cb.contents); n > 0 && cb.contents[n-1]["role"] == "model" {
		// nor one that ends with it: "Requests ending with a model turn
		// are not supported" on Vertex AI, Code Assist and Antigravity
		// alike (yycsyu: Codex compacting on gemini-3.8-flash). A user
		// turn goes after it, as Gemini CLI keeps its history ending
		cb.contents = append(cb.contents, map[string]any{"role": "user", "parts": []map[string]any{{"text": modelLastAsk(r)}}})
	}
	req := map[string]any{"contents": cb.contents}
	if r.System != "" {
		req["systemInstruction"] = map[string]any{"role": "user", "parts": []map[string]any{{"text": r.System}}}
	}

	if len(r.Tools) > 0 && r.ToolChoice != "none" {
		var decls []map[string]any
		w := toolschema.NewRefWork() // one bound for the request's schemas together
		for _, t := range r.Tools {
			d := map[string]any{"name": wire.GeminiFuncName(t.Name)}
			if t.Description != "" {
				d["description"] = t.Description
			}
			schema := t.Schema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			if cb.ag {
				d["parameters"] = toolschema.AntigravityPlain(schema)
			} else {
				// with the $ref loops Vertex AI turns away broken
				// (ref_loops.go, #9463)
				d["parametersJsonSchema"] = toolschema.RefLoopsRaw(schema, w)
			}
			decls = append(decls, d)
		}
		req["tools"] = []map[string]any{{"functionDeclarations": decls}}
		mode := "AUTO"
		fc := map[string]any{}
		switch {
		case r.ToolChoice == "required":
			mode = "ANY"
		case strings.HasPrefix(r.ToolChoice, "name:"):
			mode = "ANY"
			fc["allowedFunctionNames"] = []string{wire.GeminiFuncName(strings.TrimPrefix(r.ToolChoice, "name:"))}
		case cb.ag && cb.claude:
			// Antigravity's Claude wants its calls checked against the schema
			mode = "VALIDATED"
		}
		fc["mode"] = mode
		req["toolConfig"] = map[string]any{"functionCallingConfig": fc}
	} else if google := googleToolsFor(r, sent); r.WebSearch || len(google) > 0 {
		// Google's own search, which Code Assist runs on Gemini as long as
		// no function is declared beside it (codeAssistSearches), and the
		// client's other Google tools (URL context, code execution)
		var tools []any
		if r.WebSearch {
			tools = append(tools, map[string]any{"googleSearch": map[string]any{}})
		}
		for _, t := range google {
			tools = append(tools, t)
		}
		req["tools"] = tools
	}

	gen := map[string]any{}
	if r.MaxTokens > 0 && (!cb.ag || cb.claude) {
		gen["maxOutputTokens"] = r.MaxTokens
	}
	if r.Temp != nil {
		gen["temperature"] = *r.Temp
	}
	if r.TopP != nil {
		gen["topP"] = *r.TopP
	}
	if len(r.Stop) > 0 {
		gen["stopSequences"] = r.Stop
	}
	tc := thinkingConfig(r, sent, cb.claude, at)
	if cb.vx {
		tc = vertexThinking(r, sent)
	}
	if tc != nil {
		gen["thinkingConfig"] = tc
		// Claude's answer has to have room past its thinking
		if b, ok := tc["thinkingBudget"].(int); ok && cb.claude && gen["maxOutputTokens"] == nil {
			gen["maxOutputTokens"] = b + 32000
		}
	}
	if r.Format != nil {
		// the answer as JSON, of the client's schema when it gave one
		gen["responseMimeType"] = "application/json"
		if sc := r.Format.AnswerSchema(); len(sc) > 0 {
			gen["responseJsonSchema"] = sc
		}
	}
	if catalog.DrawsID(sent) || r.draws {
		// an image model draws only when asked for images too: one named
		// for them, or any asked to draw (a plugin's that says it does)
		gen["responseModalities"] = []string{"TEXT", "IMAGE"}
	}
	if len(r.ImageConfig) > 0 {
		// the size and shape a Gemini client asked its image drawn at, as
		// it asked them: left out, the model drew at its default size
		// (#3820)
		gen["imageConfig"] = r.ImageConfig
	}
	if len(gen) > 0 {
		req["generationConfig"] = gen
	}
	b, _ := json.Marshal(map[string]any{"model": sent, "request": req})
	return b
}

// codeAssistBuild is one Code Assist envelope being built: the app it is
// for, and the conversation's turns as Gemini's contents.
type codeAssistBuild struct {
	// set by buildCodeAssistSent
	ag     bool
	vx     bool
	claude bool
	toolID func(id string) string
	names  map[string]string
	msgs   []ir.Message

	// set by turns
	contents []map[string]any
}

// turns writes each message as Gemini's parts: texts, files, calls and
// their responses with the images and recordings tools returned, split
// and merged into the turns Gemini and Antigravity's Claude take.
func (cb *codeAssistBuild) turns() {
	ag, vx, claude, toolID := cb.ag, cb.vx, cb.claude, cb.toolID
	names := cb.names
	for _, m := range cb.msgs {
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		var parts, after []map[string]any // after: tools' images held back
		toolImage := map[int]bool{}       // which of parts are a tool's images
		// signed: a step Gemini signed, whose later calls go without, as
		// Gemini signs the first (#1445, as chat's #687)
		signed := false
		for _, p := range m.Parts {
			if p.Kind == ir.ToolCall && p.Signature != "" {
				signed = true
			}
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case ir.Text:
				if p.Text != "" || (p.Signature != "" && !claude) {
					part := map[string]any{"text": p.Text}
					if p.Signature != "" && !claude {
						// Gemini's signature on its text, back as it gave it
						part["thoughtSignature"] = p.Signature
					}
					parts = append(parts, part)
				}
			case ir.Image, ir.File:
				if p.Data != "" {
					parts = append(parts, picture.GeminiInline(p.MediaType, p.Data))
				} else if p.URL != "" {
					parts = append(parts, map[string]any{"fileData": map[string]any{"mimeType": p.MediaType, "fileUri": p.URL}})
				}
			case ir.ToolCall:
				name := wire.GeminiCallName(p.Name)
				names[p.ID] = name
				call := map[string]any{"name": name, "args": json.RawMessage(ir.ArgsOf(p))}
				if id := toolID(p.ID); id != "" {
					call["id"] = id
				}
				part := map[string]any{"functionCall": call}
				switch {
				case claude:
					part["thoughtSignature"] = wire.GeminiSkipSignature
				case p.Signature != "":
					// Gemini's own signature, back as it gave it (#1445)
					part["thoughtSignature"] = p.Signature
				case !signed:
					part["thoughtSignature"] = wire.GeminiSkipSignature
				}
				parts = append(parts, part)
			case ir.ToolResult:
				name := wire.GeminiCallName(names[p.CallID], p.Name)
				key := "output"
				switch {
				case ag:
					key = "result"
				case p.IsError:
					key = "error"
				}
				res := map[string]any{"name": name, "response": map[string]any{key: p.Text}}
				if id := toolID(p.CallID); id != "" {
					res["id"] = id
				}
				parts = append(parts, map[string]any{"functionResponse": res})
				// the images a tool returned follow its response, as Gemini
				// CLI sends a file it read. Antigravity hands a Claude model
				// the turn back as Anthropic blocks, where an image between
				// two responses splits them from their calls ("tool_use ids
				// were found without tool_result blocks immediately after"):
				// there the images wait until every response is in, each
				// after a line saying whose it is.
				var ims []map[string]any
				for _, im := range p.Images {
					if im.Data != "" {
						ims = append(ims, picture.GeminiInline(im.MediaType, im.Data))
					} else if im.URL != "" {
						ims = append(ims, map[string]any{"fileData": map[string]any{"mimeType": im.MediaType, "fileUri": im.URL}})
					}
				}
				if ag && claude && len(ims) > 0 {
					label := fmt.Sprintf("Image returned by tool %s (call %s):", name, toolID(p.CallID))
					if len(ims) > 1 {
						label = fmt.Sprintf("%d images returned by tool %s (call %s):", len(ims), name, toolID(p.CallID))
					}
					after = append(after, map[string]any{"text": label})
					after = append(after, ims...)
				} else {
					for _, im := range ims {
						toolImage[len(parts)] = true
						parts = append(parts, im)
					}
				}
				// the recordings it returned follow as its images do; a
				// Claude model on Antigravity hears none, and has the
				// note toolOutput ended the text with
				if !(ag && claude) {
					for _, a := range p.Audio {
						if a.Data != "" {
							toolImage[len(parts)] = true
							parts = append(parts, picture.GeminiInline(a.MediaType, a.Data))
						}
					}
				}
			}
			// thinking isn't sent back: its signatures belong to whoever
			// made them, and Google turns away ones it didn't
		}
		if len(after) > 0 {
			// the responses lead the turn, as an Anthropic tool_result
			// turn has to; what the user said and the tools' images follow
			var lead, rest []map[string]any
			for _, part := range parts {
				if part["functionResponse"] != nil {
					lead = append(lead, part)
				} else {
					rest = append(rest, part)
				}
			}
			parts = append(append(lead, after...), rest...)
		}
		// what the user said goes in a turn of its own after the tools'
		// responses: Gemini answers a turn mixing a functionResponse with
		// text "Requests ending with a model turn are not supported" (#1533,
		// yycsyu: Codex's compaction prompt after a tool's output), and takes
		// the two as separate turns. A Claude model on Antigravity keeps them
		// in one, the tool_result turn Anthropic reads them as.
		var said []map[string]any
		if role == "user" && !(ag && claude) && wire.GeminiHasResponse(parts) {
			var tools, images []map[string]any
			for i, part := range parts {
				switch {
				case part["functionResponse"] != nil:
					tools = append(tools, part)
				case toolImage[i] && !vx:
					tools = append(tools, part)
				case toolImage[i]:
					// Vertex AI turns a response turn with an image in
					// it away the same way (Codex's view_image: "Viewed
					// an image", then the 400; Voo_Ler on X): the image
					// goes in the user turn after the response
					images = append(images, part)
				default:
					said = append(said, part)
				}
			}
			said = append(images, said...)
			parts = tools
		}
		for _, ps := range [][]map[string]any{parts, said} {
			if len(ps) == 0 {
				continue
			}
			if n := len(cb.contents); n > 0 && cb.contents[n-1]["role"] == role && (role != "user" || wire.GeminiHasResponse(cb.contents[n-1]["parts"].([]map[string]any)) == wire.GeminiHasResponse(ps)) {
				cb.contents[n-1]["parts"] = append(cb.contents[n-1]["parts"].([]map[string]any), ps...)
				continue
			}
			cb.contents = append(cb.contents, map[string]any{"role": role, "parts": ps})
		}
	}
}

// googleToolsFor are the client's Google tools (GoogleTools) the model
// sent is given: Gemini's, not Claude's or GPT-OSS's on Antigravity nor an
// image model's, which turn Google's tools away (searchModel).
func googleToolsFor(r *Request, sent string) []json.RawMessage {
	if len(r.GoogleTools) == 0 || !searchModel(sent) {
		return nil
	}
	return r.GoogleTools
}

// thinkingConfig says how hard the model should think: a level for
// Gemini 3 and later (wire.GeminiGeneration), a budget for the rest. A model
// that doesn't think gets none, and one whose id already says its level,
// at (Antigravity's gemini-3.7-flash-low), is told that level and no
// other — the effort asked for picked that id. Told no level, Antigravity's variants all but
// stop thinking once the request has tools, and give none of it back
// (#636); Antigravity's own tiered ids, sent a level, don't.
//
// Gemini 3's levels: medium goes as medium to Flash, and up to high to
// Pro, which took low and high only (3 Pro). A later Gemini is sent the
// medium it was asked, already fitted to its own levels (fitFor):
// gemini-4-argon has low, medium and high (#2083). Minimal goes only to a
// Flash variant at minimal: 3.7 and 3.8 Flash have none (AI Studio
// answers 3.8's with a 400), and the id here doesn't say which Flash serves it (Gemini
// CLI's 3.5 Flash goes out as 3.8 Flash where that is rolled out).
// Reasoning off otherwise (the auto mode classifier's least level) goes at
// low, which every Gemini 3 text model takes; an image model may have no
// low (3.1 Flash Image: minimal and high), and goes at high.
func thinkingConfig(r *Request, model string, claude bool, at string) map[string]any {
	m := strings.ToLower(model)
	if strings.HasPrefix(m, "gpt-oss") || claude && !strings.Contains(m, "thinking") {
		return nil
	}
	if r.Effort == "" && !r.Thinking {
		// Claude asked to think still has to be told how much
		if !claude {
			return nil
		}
	}
	tc := map[string]any{"includeThoughts": true}
	if gen := wire.GeminiGeneration(m); gen >= 3 || strings.HasPrefix(m, "gemini-pro-agent") {
		effort := r.Effort
		if at != "" {
			effort = at
		}
		if effort != "" {
			level := "high"
			switch {
			case effort == "low", effort == "minimal" && at != "" && !strings.Contains(m, "flash"):
				level = "low"
			case effort == "minimal" && at != "":
				level = "minimal"
			case offEffort(effort) && !catalog.DrawsID(m):
				level = "low"
			case effort == "medium" && (strings.Contains(m, "flash") || gen > 3):
				level = "medium"
			case effort == "xhigh" && gen >= 4:
				// xhigh is Gemini 4's own level (Google's generateContent
				// reference lists MINIMAL, LOW, MEDIUM, HIGH, XHIGH), so a
				// custom Gemini provider's xhigh goes up as xhigh, not held
				// at high. The effort is already fitted to the model's own
				// levels (fitFor), so xhigh arrives only for a model whose
				// catalog has it (gemini-4-neon), or one whose levels aren't
				// known; every Gemini 3 turns a thinking level xhigh away.
				level = "xhigh"
			}
			// a variant at xhigh (Gemini 4 Hydrogen) is asked at xhigh, which
			// Google lists for it; a model with no such variant stays at high
			if at == "xhigh" {
				level = "xhigh"
			}
			tc["thinkingLevel"] = level
		}
		return tc
	}
	if off, _, _, ok := vertexBudgets(strings.TrimPrefix(m, "models/")); ok && r.ThinkOff && !claude {
		// reasoning turned off (a Chat client's effort none, the routing
		// classifier's ask) goes as 2.5's off budget, as on Vertex AI:
		// 0 for Flash and Flash-Lite, Pro's least, 128. It went as low's
		// 4096 (tangtang969 on X: a classifier that doesn't think is
		// faster)
		return map[string]any{"thinkingBudget": off}
	}
	budget := ir.BudgetOf(ir.EffortOf(r.Effort))
	if claude && r.MaxTokens > 0 && budget >= r.MaxTokens {
		budget = r.MaxTokens - 1
		if budget < 1024 {
			return nil
		}
	}
	tc["thinkingBudget"] = budget
	return tc
}

// antigravityRound is ask, a round of magpie's own search for p, told as
// the refusal it is when Antigravity turns the system prompt away: its 429
// or the reply's own error event gets the hint, and the attempt is marked
// so the account doesn't rest. Codex asks every turn with its web_search
// tool, which an Antigravity model is given magpie's search for, so its
// turns went this way and came back as the plain 429 that Codex retried to
// its limit (Jodiezzzzzz on X, 10-27).
func antigravityRound(w http.ResponseWriter, p provider.Provider, ask round) round {
	if accountAgent(p) != "antigravity" {
		return ask
	}
	return func(ctx context.Context, req *Request) (<-chan ir.Event, int, string) {
		in, status, msg := ask(ctx, req)
		if in == nil {
			if status == http.StatusTooManyRequests && antigravity.TurnedAway(accountAgent(p), req.System, msg) {
				markAntigravityTurnsAway(w, req.System)
				msg += " — " + antigravity.Hint(req.System)
			}
			return in, status, msg
		}
		out := make(chan ir.Event, cap(in))
		go func() {
			defer close(out)
			for ev := range in {
				if ev.Kind == ir.KError && markAntigravityRefused(w, p, req.System, ev.Text) {
					ev.Text += " — " + antigravity.Hint(req.System)
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					// in's own reader stops sending once ctx is done
					return
				}
			}
		}()
		return out, status, msg
	}
}

// accountAgent is the agent behind p's account, and "" where p is one of the
// user's own and has none: the question a rule keyed by the account has to be
// able to answer for, and one a provider's id cannot answer — a relay added
// under a built-in's id is that relay and not that account.
func accountAgent(p provider.Provider) string {
	if p.Account == nil {
		return ""
	}
	return p.Account.Agent
}

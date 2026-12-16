package gateway

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// ---- Google Gemini API (client side) ----------------------------------------
//
// Gemini CLI speaks only Google's own API, so the gateway serves it:
//   POST /v1beta/models/{model}:generateContent
//   POST /v1beta/models/{model}:streamGenerateContent?alt=sse
//   POST /v1beta/models/{model}:countTokens
//   GET  /v1beta/models
// The model is in the path, so the route handler folds it (and whether the
// call streams) into the body before the shared request path sees it.

// buildGemini is a generateContent body for an upstream that speaks Gemini
// itself (Factory's /api/llm/g). The contents are the ones Code Assist
// sends inside its envelope. systemInstruction has no role: droid sends
// {parts:[{text}]}. droid sends no stream field; Factory answers SSE either
// way, and a client that asked for JSON is given it after the fact.
func buildGemini(r *Request, model string) ([]byte, error) {
	req, err := geminiRequest(r, model, "gemini")
	if err != nil {
		return nil, err
	}
	req["model"] = model
	return fastjson.MarshalBody(req, "")
}

// geminiRequest is the request inside the Code Assist envelope that
// buildCodeAssistSent builds for agent, unwrapped, with no stream field
// and a systemInstruction with no role.
func geminiRequest(r *Request, model, agent string) (map[string]any, error) {
	var wrap struct {
		Request map[string]any `json:"request"`
	}
	if err := json.Unmarshal(buildCodeAssistSent(r, model, agent), &wrap); err != nil {
		return nil, err
	}
	if wrap.Request == nil {
		return nil, fmt.Errorf("empty Gemini request")
	}
	if si, ok := wrap.Request["systemInstruction"].(map[string]any); ok {
		delete(si, "role")
	}
	delete(wrap.Request, "stream")
	// the rest of what a Gemini client asked, as it sent it (#3937): the
	// Gemini API and Vertex AI speak the request's own shape, so their
	// generationConfig carries what magpie doesn't read beside what it
	// rebuilt — magpie's word for a field it sets stands (a draw model's
	// responseModalities).
	if len(r.GenConfig) > 0 {
		gen, ok := wrap.Request["generationConfig"].(map[string]any)
		if !ok {
			gen = map[string]any{}
			wrap.Request["generationConfig"] = gen
		}
		for k, v := range r.GenConfig {
			if _, set := gen[k]; !set {
				gen[k] = json.RawMessage(v)
			}
		}
	}
	return wrap.Request, nil
}

func parseGemini(body []byte) (*Request, error) {
	body = wire.GeminiCamel(body)
	var g wire.GeminiRequest
	if err := json.Unmarshal(body, &g); err != nil {
		return nil, fmt.Errorf("invalid request: %v", err)
	}
	r := &Request{Request: ir.Request{Model: g.Model, Stream: g.Stream}, hideThoughts: true}
	r.System = wire.GeminiText(g.SystemInstruction)
	if r.System != "" {
		r.systemParts = []string{r.System}
	}
	if gc := g.GenerationConfig; gc != nil {
		r.MaxTokens, r.Temp, r.TopP, r.Stop = gc.MaxOutputTokens, gc.Temperature, gc.TopP, gc.StopSequences
		if tc := gc.ThinkingConfig; tc != nil {
			r.Effort = tc.Effort()
			r.Thinking = r.Effort != ""
			r.hideThoughts = !tc.IncludeThoughts
		}
		// the size and shape of the image asked for, which only an
		// upstream that speaks Gemini takes (#3820)
		if ic := gc.ImageConfig; len(ic) > 0 && string(ic) != "null" {
			r.ImageConfig = ic
		}
		// structured output, asked for in the upstream's own field
		// (Format) and in words as well: a Gemini client doesn't know
		// OpenAI's rule that a json_object's prompt say "JSON"
		if strings.HasPrefix(gc.ResponseMimeType, "application/json") {
			ask := "Respond with a single JSON value and nothing else"
			// told: the ask is the format in words already, so inSystem,
			// for an upstream that can't take it in a field, doesn't add
			// "a single JSON object", and an array stays one
			r.Format = &ir.Format{Type: "json_object", Told: true}
			if s := wire.FirstJSON(gc.ResponseJSONSchema, gc.ResponseSchema); s != "" {
				ask += ", matching this JSON schema:\n" + s
				r.Format = &ir.Format{Type: "json_schema", Name: formatName, Schema: json.RawMessage(s)}
			}
			if r.System != "" {
				r.System += "\n\n"
			}
			r.System += ask + "."
		}
		// the rest of what the client asked, carried for a Gemini upstream
		// as it was sent (#3937). The body was spelled in camelCase on its
		// way in (wire.GeminiCamel).
		var raw struct {
			GenerationConfig map[string]json.RawMessage `json:"generationConfig"`
		}
		if json.Unmarshal(body, &raw) == nil {
			for k, v := range raw.GenerationConfig {
				if !wire.GenReadOrBuilt[k] && len(v) > 0 && string(v) != "null" {
					if r.GenConfig == nil {
						r.GenConfig = make(map[string]json.RawMessage, len(raw.GenerationConfig))
					}
					r.GenConfig[k] = v
				}
			}
		}
	}
	// function results carry the call's id when the client kept it; older
	// clients send only the name, matched to the first unanswered call
	// of that name in the latest model turn, then to the latest known call.
	// Keep replayed history stable when Gemini omits call IDs, avoiding
	// collisions with any explicit call or response ID in the history.
	var explicitIDs map[string]bool
	sequence := 0
	nextCallID := func() string {
		if explicitIDs == nil {
			explicitIDs = make(map[string]bool)
			for _, content := range g.Contents {
				for _, part := range content.Parts {
					if call := part.FunctionCall; call != nil && call.ID != "" {
						explicitIDs[call.ID] = true
					}
					if result := part.FunctionResponse; result != nil && result.ID != "" {
						explicitIDs[result.ID] = true
					}
				}
			}
		}
		for {
			sequence++
			id := "call_g_" + strconv.Itoa(sequence)
			if !explicitIDs[id] {
				return id
			}
		}
	}
	names := map[string]string{}
	open := map[string][]string{} // unanswered calls in the latest model turn
	var previousRole string
	for _, c := range g.Contents {
		role := "user"
		if c.Role == "model" || c.Role == "assistant" {
			role = "assistant"
		}
		msg := ir.Message{Role: role}
		responseTurn := false
		// a function's result is the user's side of the turn whatever role
		// it came under: Antigravity CLI sends its tools' results as
		// "model" (#650), and kept there the request ends with the model's
		// turn, which Antigravity turns away
		turn := func(role string) {
			if msg.Role != role {
				if len(msg.Parts) > 0 {
					r.Messages = append(r.Messages, msg)
				}
				msg = ir.Message{Role: role}
			}
		}
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				responseTurn = true
				turn("user")
			} else if responseTurn && p.FunctionCall == nil {
				// Antigravity may append the background task's status text
				// after its functionResponse while retaining role=model. The
				// whole content is the user's tool-result turn; keeping the
				// trailing text as a model turn makes Vertex reject the next
				// request (#8872). A call is still the model's.
				turn("user")
			} else {
				turn(role)
			}
			if msg.Role == "assistant" && previousRole != msg.Role {
				clear(open)
			}
			previousRole = msg.Role
			switch {
			case p.FunctionCall != nil:
				fc := p.FunctionCall
				id := fc.ID
				if id == "" {
					id = nextCallID()
				}
				names[fc.Name] = id
				open[fc.Name] = append(open[fc.Name], id)
				// its thought signature goes back to Gemini as it came (#1445)
				msg.Parts = append(msg.Parts, ir.Part{Kind: ir.ToolCall, ID: id, Name: fc.Name, Args: ir.ParseArgs(string(fc.Args)), Signature: p.Signature})
			case p.FunctionResponse != nil:
				fr := p.FunctionResponse
				id := fr.ID
				if id == "" {
					id = names[fr.Name]
					if q := open[fr.Name]; len(q) > 0 {
						id = q[0]
					}
				}
				open[fr.Name] = slices.DeleteFunc(open[fr.Name], func(c string) bool { return c == id })
				text, isErr := wire.FunctionResponseText(fr.Response)
				images, files := wire.FunctionResponseParts(fr.Parts, &text)
				msg.Parts = append(msg.Parts, ir.Part{Kind: ir.ToolResult, CallID: id, Name: fr.Name, Text: text, Images: images, IsError: isErr})
				// a file no tool result can hold follows it in the same turn
				msg.Parts = append(msg.Parts, files...)
			case p.InlineData != nil:
				if strings.HasPrefix(p.InlineData.MimeType, "image/") {
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Image, MediaType: p.InlineData.MimeType, Data: p.InlineData.Data})
				} else {
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.File, MediaType: p.InlineData.MimeType, Data: p.InlineData.Data})
				}
			case p.FileData != nil:
				if strings.HasPrefix(p.FileData.MimeType, "image/") {
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Image, MediaType: p.FileData.MimeType, URL: p.FileData.FileURI})
				} else {
					// Other protocols cannot carry Gemini file references as image URLs.
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.File, MediaType: p.FileData.MimeType, URL: p.FileData.FileURI})
				}
			case p.ExecutableCode != nil || p.CodeExecutionResult != nil:
				// code Google's codeExecution ran, an earlier turn's,
				// as the text a translated reply gave it (wire.GeminiRanCode)
				if t := wire.GeminiRanCode(p); t != "" {
					msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Text, Text: t})
				}
			case p.Thought:
				msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Thinking, Text: p.Text, Signature: p.Signature})
			case p.Text != "" || p.Signature != "":
				msg.Parts = append(msg.Parts, ir.Part{Kind: ir.Text, Text: p.Text, Signature: p.Signature})
			}
		}
		if len(msg.Parts) > 0 {
			r.Messages = append(r.Messages, msg)
		}
	}
	// ANY and VALIDATED can limit declarations to named functions. Keep
	// VALIDATED's auto choice, while ANY still requires a call.
	var allowed map[string]bool
	if g.ToolConfig != nil && g.ToolConfig.FunctionCallingConfig != nil {
		fc := g.ToolConfig.FunctionCallingConfig
		if (strings.EqualFold(fc.Mode, "ANY") || strings.EqualFold(fc.Mode, "VALIDATED")) && len(fc.AllowedFunctionNames) > 0 {
			allowed = make(map[string]bool, len(fc.AllowedFunctionNames))
			for _, name := range fc.AllowedFunctionNames {
				allowed[name] = true
			}
		}
	}
	// Google's own tools, beside the functions: googleSearch is
	// WebSearch, the rest go on as sent (GoogleTools). The body was
	// spelled in camelCase on its way in (wire.GeminiCamel).
	var rawTools struct {
		Tools []map[string]json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(body, &rawTools) == nil {
		for _, t := range rawTools.Tools {
			search, kept := wire.GoogleTools(t, false)
			r.WebSearch = r.WebSearch || search
			r.GoogleTools = append(r.GoogleTools, kept...)
		}
	}
	for _, t := range g.Tools {
		for _, f := range t.FunctionDeclarations {
			if allowed != nil && !allowed[f.Name] {
				continue
			}
			schema := f.ParametersJSONSchema
			if len(schema) == 0 {
				schema = wire.JSONSchema(f.Parameters)
			}
			r.Tools = append(r.Tools, ir.Tool{Name: f.Name, Description: f.Description, Schema: schema})
		}
	}
	if g.ToolConfig != nil && g.ToolConfig.FunctionCallingConfig != nil {
		fc := g.ToolConfig.FunctionCallingConfig
		switch strings.ToUpper(fc.Mode) {
		case "NONE":
			r.ToolChoice = "none"
		case "ANY":
			// A name is only forcible when its declaration survived filtering.
			// Otherwise retain required so translated routes reject an empty
			// callable set instead of silently returning plain text.
			if len(fc.AllowedFunctionNames) == 1 && len(r.Tools) == 1 && r.Tools[0].Name == fc.AllowedFunctionNames[0] {
				r.ToolChoice = "name:" + fc.AllowedFunctionNames[0]
			} else {
				r.ToolChoice = "required"
			}
		default:
			r.ToolChoice = "auto"
		}
	}
	return r, nil
}

// geminiEncoder writes events as a Gemini streamGenerateContent stream.
type geminiEncoder struct {
	w       *sseio.Writer
	model   string
	id      string
	started bool
	tool    *ir.Part // function call whose arguments are still arriving
	args    strings.Builder
	col     ir.Collector
}

func (e *geminiEncoder) chunk(parts []map[string]any, finish string, usage map[string]any) {
	if len(parts) == 0 && finish == "" && usage == nil {
		return
	}
	if parts == nil {
		parts = []map[string]any{}
	}
	cand := map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "index": 0}
	if finish != "" {
		cand["finishReason"] = finish
	}
	msg := map[string]any{"candidates": []map[string]any{cand}, "modelVersion": e.model, "responseId": e.id}
	if usage != nil {
		msg["usageMetadata"] = usage
	}
	e.w.Event("", msg)
}

// keepalive sends nothing: Google's SDK takes a stream's "data: " lines
// one after another from the front and gets stuck on anything else, a
// comment too, and there is no event without content to send instead.
func (e *geminiEncoder) keepalive() {}

func (e *geminiEncoder) start(ev ir.Event) {
	if e.started {
		return
	}
	e.started = true
	e.id = ev.MsgID
	if e.id == "" {
		e.id = wire.NewID()
	}
	if ev.Model != "" {
		e.model = ev.Model
	}
	e.w.Begin()
}

// flushTool sends the function call that was being assembled.
func (e *geminiEncoder) flushTool() {
	if e.tool == nil {
		return
	}
	e.tool.Args = ir.ParseArgs(e.args.String())
	e.chunk(wire.GeminiParts([]ir.Part{*e.tool}), "", nil)
	e.tool = nil
	e.args.Reset()
}

func (e *geminiEncoder) event(ev ir.Event) {
	if ev.Kind != ir.KStart && !e.started {
		e.start(ir.Event{})
	}
	switch ev.Kind {
	case ir.KStart:
		e.start(ev)
	case ir.KText:
		e.flushTool()
		e.chunk(wire.GeminiParts([]ir.Part{{Kind: ir.Text, Text: ev.Text}}), "", nil)
	case ir.KThink:
		e.flushTool()
		e.chunk(wire.GeminiParts([]ir.Part{{Kind: ir.Thinking, Text: ev.Text}}), "", nil)
	case ir.KTextSig:
		// Gemini's signature on its text, as Gemini streams it (#1445)
		e.flushTool()
		e.chunk([]map[string]any{{"text": "", "thoughtSignature": ev.Text}}, "", nil)
	case ir.KImage:
		e.flushTool()
		e.chunk(wire.GeminiParts([]ir.Part{{Kind: ir.Image, MediaType: ev.Name, Data: ev.Text}}), "", nil)
	case ir.KToolStart:
		e.flushTool()
		e.tool = &ir.Part{Kind: ir.ToolCall, ID: ev.ID, Name: ev.Name}
	case ir.KToolArgs:
		if e.tool != nil {
			e.args.WriteString(ev.Text)
		}
	case ir.KSearch:
		// what a search found, where Gemini's googleSearch tells it
		e.flushTool()
		if g := wire.Grounding([]ir.Part{{Kind: ir.Search, Text: ev.Text, Hits: ev.Hits}}); g != nil {
			e.w.Event("", map[string]any{"candidates": []map[string]any{{"content": map[string]any{"role": "model", "parts": []map[string]any{}},
				"index": 0, "groundingMetadata": g}}, "modelVersion": e.model, "responseId": e.id})
		}
	case ir.KError:
		code := cmp.Or(ev.Status, 502)
		failed := map[string]any{"code": code, "message": ev.Text, "status": geminiStatus(code)}
		if ev.VendorCode != "" {
			// the vendor's own code, as Google says its own reason
			// (google.rpc.ErrorInfo): insufficient_quota is an account out
			// of credit, where 429 alone said a rate limit (#9421)
			failed["details"] = []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": ev.VendorCode}}
		}
		e.w.Event("", map[string]any{"error": failed})
	}
	e.col.Add(ev)
}

func (e *geminiEncoder) finish() {
	if !e.started {
		e.start(ir.Event{})
	}
	e.flushTool()
	res := e.col.Finish()
	e.chunk(nil, wire.StopToGemini(res.Stop), wire.GeminiUsage(res.Usage))
}

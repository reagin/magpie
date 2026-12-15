package wire

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
)

type GeminiPart struct {
	Text       string `json:"text,omitempty"`
	Thought    bool   `json:"thought,omitempty"`
	Signature  string `json:"thoughtSignature,omitempty"`
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData,omitempty"`
	FileData *struct {
		MimeType string `json:"mimeType"`
		FileURI  string `json:"fileUri"`
	} `json:"fileData,omitempty"`
	// ExecutableCode and CodeExecutionResult are the code the model ran
	// with Google's codeExecution, and what it gave back
	ExecutableCode *struct {
		Language string `json:"language,omitempty"`
		Code     string `json:"code"`
	} `json:"executableCode,omitempty"`
	CodeExecutionResult *struct {
		Outcome string `json:"outcome,omitempty"`
		Output  string `json:"output,omitempty"`
	} `json:"codeExecutionResult,omitempty"`
	FunctionCall *struct {
		ID   string          `json:"id,omitempty"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args,omitempty"`
	} `json:"functionCall,omitempty"`
	FunctionResponse *struct {
		ID       string          `json:"id,omitempty"`
		Name     string          `json:"name"`
		Response json.RawMessage `json:"response,omitempty"`
		// Parts is what the function gave back beside its response: the
		// image agy's view_file read, as inlineData (#1038)
		Parts []GeminiPart `json:"parts,omitempty"`
	} `json:"functionResponse,omitempty"`
}

type gContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []GeminiPart `json:"parts"`
}

type GeminiRequest struct {
	Model             string          `json:"model"`
	Stream            bool            `json:"stream"`
	Contents          []gContent      `json:"contents"`
	SystemInstruction json.RawMessage `json:"systemInstruction,omitempty"`
	Tools             []struct {
		FunctionDeclarations []struct {
			Name                 string          `json:"name"`
			Description          string          `json:"description,omitempty"`
			Parameters           json.RawMessage `json:"parameters,omitempty"`
			ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema,omitempty"`
		} `json:"functionDeclarations,omitempty"`
	} `json:"tools,omitempty"`
	ToolConfig *struct {
		FunctionCallingConfig *struct {
			Mode                 string   `json:"mode"`
			AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
		} `json:"functionCallingConfig,omitempty"`
	} `json:"toolConfig,omitempty"`
	GenerationConfig *struct {
		MaxOutputTokens    int             `json:"maxOutputTokens,omitempty"`
		Temperature        *float64        `json:"temperature,omitempty"`
		TopP               *float64        `json:"topP,omitempty"`
		StopSequences      []string        `json:"stopSequences,omitempty"`
		ResponseMimeType   string          `json:"responseMimeType,omitempty"`
		ResponseSchema     json.RawMessage `json:"responseSchema,omitempty"`
		ResponseJSONSchema json.RawMessage `json:"responseJsonSchema,omitempty"`
		ThinkingConfig     *GeminiThinking `json:"thinkingConfig,omitempty"`
		ImageConfig        json.RawMessage `json:"imageConfig,omitempty"`
	} `json:"generationConfig,omitempty"`
}

// GeminiThinking is a Gemini request's generationConfig.thinkingConfig.
type GeminiThinking struct {
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
}

// Effort is the reasoning the thinkingConfig asks for: its level, else its
// budget as the level it is nearest, -1 (the model decides) as medium. ""
// when it asks for none: a budget of 0, or includeThoughts alone.
func (tc *GeminiThinking) Effort() string {
	switch {
	case tc.ThinkingLevel != "":
		return ir.EffortOf(tc.ThinkingLevel)
	case tc.ThinkingBudget != nil && *tc.ThinkingBudget < 0:
		return "medium" // -1: let the model decide
	case tc.ThinkingBudget != nil:
		return ir.EffortOfBudget(*tc.ThinkingBudget)
	}
	return ""
}

// GeminiBodyEffort is the reasoning a Gemini request's generationConfig
// asks for through its thinkingConfig, as parseGemini reads it (#4529):
// the level it names, else its budget as the level it is nearest. ""
// when it asks for none, or there is no thinkingConfig.
func GeminiBodyEffort(body []byte) string {
	var g struct {
		GenerationConfig *struct {
			ThinkingConfig *GeminiThinking `json:"thinkingConfig"`
		} `json:"generationConfig"`
	}
	if fastjson.Decode(GeminiCamel(body), &g) != nil || g.GenerationConfig == nil || g.GenerationConfig.ThinkingConfig == nil {
		return ""
	}
	return g.GenerationConfig.ThinkingConfig.Effort()
}

// GeminiCamel spells a Gemini request's fields in camelCase. Google's API
// reads proto JSON, which takes a field by either name — inline_data,
// mime_type, function_call as well as inlineData — and clients (agy, the
// Python SDK's raw calls) send the snake_case ones; read only as camelCase
// an image or a PDF was left out, and the model made up what it held
// (#934). The values that are the caller's own — a call's args, a
// result's response, the schemas — keep their keys as they are.
func GeminiCamel(body []byte) []byte {
	if !fastjson.BodyHas(body, "_") {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return body
	}
	changed := false
	v = camelKeys(v, &changed)
	if !changed {
		return body
	}
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return out
}

// geminiOwn are the fields whose values are the caller's, not Google's:
// their keys are kept as they are.
var geminiOwn = map[string]bool{"args": true, "response": true, "parameters": true, "parametersJsonSchema": true,
	"responseSchema": true, "responseJsonSchema": true, "labels": true}

func camelKeys(v any, changed *bool) any {
	switch t := v.(type) {
	case []any:
		for i := range t {
			t[i] = camelKeys(t[i], changed)
		}
	case map[string]any:
		for k, val := range t {
			nk := k
			if strings.Contains(k, "_") {
				nk = snakeToCamel(k)
			}
			if !geminiOwn[nk] {
				val = camelKeys(val, changed)
			}
			if nk == k {
				t[k] = val
				continue
			}
			*changed = true
			delete(t, k)
			if _, both := t[nk]; !both { // sent both ways, the camelCase one is kept
				t[nk] = val
			}
		}
	}
	return v
}

func snakeToCamel(s string) string {
	parts := strings.Split(s, "_")
	for i := 1; i < len(parts); i++ {
		if p := parts[i]; p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

// GenReadOrBuilt are generationConfig's keys magpie reads itself or writes
// its own of: they are rebuilt from the request when it is sent on
// (buildCodeAssistSent), not carried as they came (#3937). candidateCount
// is one too: magpie reads a reply as one answer (codeAssistDecoder runs every
// candidate's parts into it), so a second candidate would be mixed into
// the first.
var GenReadOrBuilt = map[string]bool{
	"maxOutputTokens": true, "temperature": true, "topP": true, "stopSequences": true,
	"responseMimeType": true, "responseSchema": true, "responseJsonSchema": true,
	"thinkingConfig": true, "imageConfig": true, "candidateCount": true,
}

// googleSearchTools are the names of Google's web search tool: today's
// googleSearch, and Gemini 1.5's googleSearchRetrieval, which Gemini 2 and
// later answer with googleSearch's 400 "use google_search instead".
var googleSearchTools = map[string]bool{"googleSearch": true, "googleSearchRetrieval": true}

// googleToolNames are Google's own tools beside googleSearch that a Gemini
// upstream runs itself, as the Gemini API spells them.
var googleToolNames = map[string]bool{"urlContext": true, "codeExecution": true, "googleMaps": true,
	"fileSearch": true, "enterpriseWebSearch": true, "computerUse": true, "retrieval": true}

// GoogleTools reads one tool object of a request: whether it offers
// googleSearch, and the other Google tools in it, each as a tool object of
// its own. A Gemini request's (known false) holds only Google's tools beside
// its functionDeclarations, so every other key is one, known or not; in a
// Chat request's tools only the names Google gives them count, spelled
// either way.
func GoogleTools(t map[string]json.RawMessage, known bool) (search bool, kept []json.RawMessage) {
	// in the order of their names: a map's own order changes from one
	// read to the next, and the request's bytes would with it
	for _, name := range slices.Sorted(maps.Keys(t)) {
		k, v := snakeToCamel(name), t[name]
		switch {
		case k == "functionDeclarations":
		case googleSearchTools[k]:
			search = true
		case known && !googleToolNames[k]:
		default:
			if len(v) == 0 || string(v) == "null" {
				v = json.RawMessage("{}")
			}
			b, err := json.Marshal(map[string]json.RawMessage{k: v})
			if err == nil {
				kept = append(kept, b)
			}
		}
	}
	return search, kept
}

// GeminiText joins the text parts of a Content, which may also arrive as a
// bare string.
func GeminiText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var c gContent
	if json.Unmarshal(raw, &c) != nil {
		var parts []GeminiPart
		if json.Unmarshal(raw, &parts) != nil {
			return ""
		}
		c.Parts = parts
	}
	var b strings.Builder
	for _, p := range c.Parts {
		if !p.Thought && p.Text != "" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// FunctionResponseParts reads a functionResponse's own parts (Gemini 3's
// multimodal function responses): its images go with the result, as the
// other APIs' tool results carry them, and any other file (a PDF, audio)
// is given back as a part of the turn, since a tool result holds only
// text and images. Left unread, the model never saw what the tool read and
// made it up (#1038).
func FunctionResponseParts(parts []GeminiPart, text *string) (images, files []ir.Part) {
	for _, p := range parts {
		var part ir.Part
		switch {
		case p.InlineData != nil:
			part = ir.Part{MediaType: p.InlineData.MimeType, Data: p.InlineData.Data}
		case p.FileData != nil:
			part = ir.Part{MediaType: p.FileData.MimeType, URL: p.FileData.FileURI}
		case p.Text != "" && !p.Thought:
			if strings.TrimSpace(*text) != "" {
				*text += "\n\n"
			}
			*text += p.Text
			continue
		default:
			continue
		}
		if strings.HasPrefix(part.MediaType, "image/") {
			part.Kind = ir.Image
			images = append(images, part)
		} else {
			part.Kind = ir.File
			files = append(files, part)
		}
	}
	return images, files
}

// FunctionResponseText is what a tool said, as the other APIs carry it:
// Gemini CLI wraps output in {output} or {error}; anything else is the
// response object as JSON.
func FunctionResponseText(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		if e, ok := m["error"]; ok && len(m) == 1 {
			var s string
			if json.Unmarshal(e, &s) == nil {
				return s, true
			}
			return string(e), true
		}
		if o, ok := m["output"]; ok && len(m) == 1 {
			var s string
			if json.Unmarshal(o, &s) == nil {
				return s, false
			}
			return string(o), false
		}
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, false
	}
	return string(raw), false
}

func FirstJSON(xs ...json.RawMessage) string {
	for _, x := range xs {
		if len(x) > 0 {
			return string(JSONSchema(x))
		}
	}
	return ""
}

// JSONSchema turns Gemini's OpenAPI-flavoured schema into JSON Schema:
// type names come lowercased, nullable is a "null" type beside the one
// there is (a null branch of an anyOf where there is none), and its own
// extras drop out. A schema's keywords are read only where a schema has
// them: under properties (and JSON Schema's other maps of schemas by
// name) the keys are names, so a property named type, example or
// nullable is a property like any other.
func JSONSchema(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, val := range x {
				switch k {
				case "type":
					switch t := val.(type) {
					case string:
						out[k] = strings.ToLower(t)
					case []any:
						ts := make([]any, len(t))
						for i, e := range t {
							if s, ok := e.(string); ok {
								ts[i] = strings.ToLower(s)
							} else {
								ts[i] = e
							}
						}
						out[k] = ts
					default:
						out[k] = val
					}
				case "nullable", "propertyOrdering", "example":
				case "default", "const", "enum", "examples":
					// These hold JSON data, whose keys are never keywords
					out[k] = val
				case "properties", "patternProperties", "$defs", "definitions":
					named, ok := val.(map[string]any)
					if !ok {
						out[k] = val
						break
					}
					schemas := make(map[string]any, len(named))
					for name, s := range named {
						schemas[name] = walk(s)
					}
					out[k] = schemas
				default:
					out[k] = walk(val)
				}
			}
			if x["nullable"] == true {
				if t, ok := out["type"].(string); ok && t != "null" {
					out["type"] = []any{t, "null"}
				} else if alts, ok := out["anyOf"].([]any); ok && out["type"] == nil {
					out["anyOf"] = append(alts, map[string]any{"type": "null"})
				}
			}
			return out
		case []any:
			out := make([]any, len(x))
			for i, e := range x {
				out[i] = walk(e)
			}
			return out
		}
		return v
	}
	b, err := json.Marshal(walk(v))
	if err != nil {
		return raw
	}
	return b
}

func StopToGemini(s string) string {
	switch s {
	case "length":
		return "MAX_TOKENS"
	case "filter":
		return "SAFETY"
	}
	return "STOP"
}

// GeminiUsage is a Usage as usageMetadata: the prompt count includes cached
// tokens (see prompt), and thoughts are counted apart from the answer.
func GeminiUsage(u ir.Usage) map[string]any {
	out := map[string]any{"promptTokenCount": u.Prompt(), "candidatesTokenCount": max(u.Output-u.Reasoning, 0),
		"totalTokenCount": u.Prompt() + u.Output}
	if u.CacheRead > 0 {
		out["cachedContentTokenCount"] = u.CacheRead
	}
	if u.Reasoning > 0 {
		out["thoughtsTokenCount"] = u.Reasoning
	}
	return out
}

// GeminiParts renders reply parts. Function calls go out whole, so a
// streaming encoder holds one back until its arguments have all arrived.
func GeminiParts(parts []ir.Part) []map[string]any {
	out := []map[string]any{}
	for _, p := range parts {
		switch p.Kind {
		case ir.Text:
			if p.Text != "" || p.Signature != "" {
				part := map[string]any{"text": p.Text}
				if p.Signature != "" {
					part["thoughtSignature"] = p.Signature
				}
				out = append(out, part)
			}
		case ir.Thinking:
			if p.Text != "" {
				out = append(out, map[string]any{"text": p.Text, "thought": true})
			}
		case ir.Image:
			if p.Data != "" {
				out = append(out, map[string]any{"inlineData": map[string]any{"mimeType": p.MediaType, "data": p.Data}})
			}
		case ir.ToolCall:
			// a signature that rode in the id goes where Gemini has it
			id, sig := UnsignedID(p.ID)
			if id == "" {
				id = "call_" + NewID()
			}
			part := map[string]any{"functionCall": map[string]any{"id": id, "name": cmp.Or(p.Name, "tool"), "args": ir.ArgsOf(p)}}
			if sig != "" {
				part["thoughtSignature"] = sig
			}
			out = append(out, part)
		}
	}
	return out
}

// RenderGemini is the non-streaming reply.
func RenderGemini(res ir.Result, model string) []byte {
	if res.Model != "" {
		model = res.Model
	}
	id := res.ID
	if id == "" {
		id = NewID()
	}
	cand := map[string]any{"content": map[string]any{"role": "model", "parts": GeminiParts(res.Parts)},
		"finishReason": StopToGemini(res.Stop), "index": 0}
	if g := Grounding(res.Parts); g != nil {
		cand["groundingMetadata"] = g
	}
	b, _ := json.Marshal(map[string]any{
		"candidates":    []map[string]any{cand},
		"usageMetadata": GeminiUsage(res.Usage), "modelVersion": model, "responseId": id,
	})
	return b
}

// Grounding is the searches among parts as a Gemini candidate's
// groundingMetadata: the queries, and the pages found as its web chunks,
// which a Gemini client lists as the answer's sources. A translated
// reply's searches — Code Assist's googleSearch, magpie's own — reached a
// Gemini client as nothing at all. nil with no search.
func Grounding(parts []ir.Part) map[string]any {
	var queries []string
	chunks := []map[string]any{}
	seen := map[string]bool{}
	searched := false
	for _, p := range parts {
		if p.Kind != ir.Search {
			continue
		}
		searched = true
		for _, q := range strings.Split(p.Text, "; ") {
			if q = strings.TrimSpace(q); q != "" && !slices.Contains(queries, q) {
				queries = append(queries, q)
			}
		}
		for _, h := range p.Hits {
			if h.URL == "" || seen[h.URL] {
				continue
			}
			seen[h.URL] = true
			chunks = append(chunks, map[string]any{"web": map[string]any{"uri": h.URL, "title": cmp.Or(h.Title, h.URL)}})
		}
	}
	if !searched {
		return nil
	}
	g := map[string]any{"groundingChunks": chunks}
	if len(queries) > 0 {
		g["webSearchQueries"] = queries
	}
	return g
}

// GeminiModel is a model of GET /v1beta/models, in Google's shape.
func GeminiModel(id, name, description string) map[string]any {
	return map[string]any{"name": "models/" + id, "displayName": name, "description": description,
		"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent", "countTokens"}}
}

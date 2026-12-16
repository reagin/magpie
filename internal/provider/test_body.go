package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// tiny is the smallest request for model on proto's endpoint, streamed as
// the gateway asks it unless the provider is held whole (StreamOff). A
// Gemini API whose headers for the model ctx names (WithModel) carry the
// provider part of model's name is asked for the rest of it, as the gateway
// asks it (GeminiURLModel).
func tiny(ctx context.Context, q Provider, proto Protocol, model string) (url, body string) {
	if kind := retrievalOf(model); kind != "" && proto == Chat && q.Account == nil {
		// an embedding or rerank model chats nowhere: it is asked where
		// the gateway sends it (retrieve), the OpenAI-style base's
		// /embeddings or /rerank (heatonz on Discord: a relay serving
		// only those detected nothing, asked on /chat/completions)
		return tinyRetrieval(q.OpenAIBase(), kind, model)
	}
	if proto == Gemini && !q.IsVertex() && !q.FactoryGemini() {
		model = q.GeminiURLModel(q.modelOf(ctx), model) // its URL names it, nothing else
	}
	url, body = tinyBody(q, proto, model)
	if q.Account != nil && q.Account.Stream && body != "" {
		body = strings.TrimSuffix(body, "}") + `,"stream":true}`
	}
	if q.OpenCodeShaped(model) && body != "" {
		if q.ZenFreeOnGo(model) && proto != Gemini {
			// one of Zen's free models an OpenCode Go key lists, asked at
			// Zen's free tier as the gateway asks it (forwardOnce), and
			// signed there with the user's key (probeOnce); asked at Go
			// it was refused "isn't included in OpenCode Go" (CorrectRoad
			// on X, 测试模型)
			if u := ZenFreeOnGoURL(url, proto); u != "" {
				url = u
			}
		}
		url, body = OpenCodeFreeURL(url, proto), zenFreeProbe(proto, body, q.OpenCodePrompt(model, "", time.Now()))
	}
	if q.IsCline() && body != "" {
		body = clineProbe(body)
	}
	return url, probeStreaming(q, proto, body)
}

// retrievalOf is the retrieval API model is made for, as its id says
// (catalog.ServesOf): embeddings or rerank, else "".
func retrievalOf(model string) string {
	switch s := catalog.ServesOf(model); s {
	case catalog.ServesEmbedding, catalog.ServesRerank:
		return s
	}
	return ""
}

// tinyRetrieval is the smallest request for a model of kind's at an
// OpenAI-style base: one input to embed, or one document to rank.
func tinyRetrieval(base, kind, model string) (url, body string) {
	base = strings.TrimRight(base, "/")
	if kind == catalog.ServesRerank {
		return base + "/rerank", fmt.Sprintf(`{"model":%q,"query":"hi","documents":["hi"]}`, model)
	}
	return base + "/embeddings", fmt.Sprintf(`{"model":%q,"input":"hi"}`, model)
}

// clineProbe is the smallest request asked as Cline's own clients ask:
// streamed, with room for the model to think before it answers. Cline's
// free models reason first, and asked for 16 tokens without a stream the
// Cline API answered 500 "empty response content" (ARNO on Discord) while
// an agent's request to the same model was answered. probe stops reading
// at the model's first word, so the room is not spent.
func clineProbe(body string) string {
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil {
		return body
	}
	m["stream"] = true
	for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if _, ok := m[k]; ok {
			m[k] = 1024
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return string(b)
}

// probeStreaming sets body's stream field as the gateway would send it:
// Chat, Responses and Messages are streamed by default and held whole
// when the provider's StreamOff is on. A signed-in account keeps the
// stream its own client asks for, and Gemini keeps its generateContent
// endpoint.
func probeStreaming(q Provider, proto Protocol, body string) string {
	if body == "" || proto != Chat && proto != Responses && proto != Anthropic {
		return body
	}
	if q.Account != nil {
		if q.Account.Stream {
			if node, ok := WithStream([]byte(body)); ok {
				return string(node)
			}
		}
		return body
	}
	if !q.TakesStreamOff() {
		return body
	}
	if !q.AsksWhole() {
		if node, ok := WithStream([]byte(body)); ok {
			return string(node)
		}
		return body
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &m) != nil || m == nil {
		return body
	}
	changed := false
	if _, ok := m["stream"]; ok {
		delete(m, "stream")
		changed = true
	}
	if proto == Chat {
		if _, ok := m["stream_options"]; ok {
			delete(m, "stream_options")
			changed = true
		}
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return string(out)
}

// mantleBase is base for model at the prefix Mantle serves it under
// (MantleBase), for a Mantle provider; base for any other.
func (p Provider) mantleBase(base, model string) string {
	if !p.IsBedrockMantle() {
		return base
	}
	return MantleBase(base, model, false)
}

func tinyBody(q Provider, proto Protocol, model string) (url, body string) {
	switch proto {
	case Chat:
		if q.IsBedrock() || q.IsAzure() || OpenAIHost(HostOf(q.Base(Chat))) {
			// OpenAI's own API, Azure's and Bedrock's turn max_tokens away
			// on their reasoning models (GoxxKintBlade on X: every model
			// of an OpenAI key red, "Use 'max_completion_tokens' instead")
			return q.mantleBase(q.Base(Chat), model) + "/chat/completions", fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}],"max_completion_tokens":16}`, model)
		}
		return q.Base(Chat) + "/chat/completions", fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}],"max_tokens":16}`, model)
	case Responses:
		return q.mantleBase(q.Base(Responses), model) + "/responses", fmt.Sprintf(`{"model":%q,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"max_output_tokens":16}`, model)
	case Anthropic:
		if q.IsVertex() {
			// Claude at the project, as Anthropic's Vertex SDK asks it
			// (VertexClaudeRequest)
			at, b, _ := VertexClaudeRequest("/v1/messages", fmt.Appendf(nil, `{"model":%q,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, model))
			return q.Base(Anthropic) + at, string(b)
		}
		return q.Base(Anthropic) + "/v1/messages", fmt.Sprintf(`{"model":%q,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, model)
	case Gemini:
		if q.IsVertex() {
			return vertexTest(q, model)
		}
		if q.FactoryGemini() {
			// Factory's generate route. droid sends no stream field.
			return q.Base(Gemini) + "/generate", fmt.Sprintf(`{"model":%q,"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, model)
		}
		if q.GeminiRelay() {
			// a relay's, which may need the model in the body too, as the
			// gateway sends it (gemini_relay.go, #9764)
			return q.Base(Gemini) + GeminiPath(model, false), fmt.Sprintf(`{"model":%q,"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":16}}`, model)
		}
		return q.Base(Gemini) + GeminiPath(model, false), `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":16}}`
	}
	return "", ""
}

// drawsOnImages is whether model is asked on p's images API, as the
// gateway draws with it there: chat would be turned away, or answered in
// no shape a chat test knows. OpenRouter's image-only models use its /images
// endpoint; its chat image models still use chat completions. Copilot's
// image models are the ones its own list says draw, as the gateway picks
// them. A model the user said draws (ModelKind) is one too, whatever its
// name: the gateway sends it to the images API, so a chat test of it
// failed where its drawing works.
func (p Provider) drawsOnImages(model string) bool {
	if p.Chat == "" {
		return false
	}
	if p.Account != nil {
		return p.Account.Agent == "copilot" && slices.ContainsFunc(catalog.LiveDrawersShared(p.ID), func(m catalog.Model) bool { return m.ID == model })
	}
	return catalog.ImagesAPI(model) || p.ModelKind(model) == KindImage
}

// chatGPTDraws is whether model is one of the GPT Image family a ChatGPT
// account draws with at its Codex backend's images API (the gateway's
// drawsCodex and drawsFamily): the backend takes any gpt-image-* name.
func (p Provider) chatGPTDraws(model string) bool {
	return p.Account != nil && p.Account.Agent == "codex" && p.Base(Responses) != "" && strings.HasPrefix(model, "gpt-image-")
}

// tinyDrawing is the smallest images request for model: one picture of
// next to nothing, at the lowest quality gpt-image offers, at the size
// the vendor draws by default (the smallest one takes differs by model).
func tinyDrawing(q Provider, model string) (url, body string) {
	req := map[string]any{"model": model, "prompt": "a dot", "n": 1}
	if m := strings.ToLower(model); strings.Contains(m, "gpt-image") || strings.Contains(m, "chatgpt-image") {
		req["quality"] = "low"
	}
	b, _ := json.Marshal(req)
	path := "/images/generations"
	if HostOf(q.Chat) == "openrouter.ai" {
		path = "/images"
	}
	return strings.TrimRight(q.Base(Chat), "/") + path, string(b)
}

package catalog

import (
	"bytes"
	"encoding/json"
	"strings"
)

// APIOf is the API a models.dev provider's model is served on, when the
// catalog says it's one of its own: "responses", "anthropic" or "gemini"
// for a model OpenCode serves through OpenAI's, Anthropic's or Google's
// SDK (Gemini's generateContent: Zen's Gemini models, Go's Gemini 4 Argon
// Contributor, #2168), not the OpenAI-compatible one the rest of its
// models go through.
func APIOf(providerID, modelID string) string {
	if p, ok := load()[providerID]; ok {
		if m, ok := p.Models[modelID]; ok && m.Provider != nil {
			switch m.Provider.NPM {
			case "@ai-sdk/openai":
				return "responses"
			case "@ai-sdk/anthropic":
				return "anthropic"
			case "@ai-sdk/google":
				return "gemini"
			}
		}
	}
	return ""
}

// The APIs a model Serves is made for.
const (
	ServesEmbedding     = "embedding"
	ServesRerank        = "rerank"
	ServesSpeech        = "speech"
	ServesTranscription = "transcription"
)

// ServesOf is the API a model's id says it is made for, other than chat,
// images or video: "" for any other model. Read from the id alone, as
// vendors' OpenAI-style lists say no more (text-embedding-3-small,
// bge-reranker-v2-m3, tts-1, gpt-4o-mini-tts, whisper-1,
// gpt-4o-transcribe). Voyage AI makes embedding models alone, and names
// them voyage-* (voyage-4, voyage-code-3), with no "embed" in the id.
func ServesOf(id string) string {
	id = strings.ToLower(id)
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	switch {
	case strings.Contains(id, "rerank"):
		return ServesRerank
	case strings.Contains(id, "embed") || strings.HasPrefix(id, "bge-") || strings.HasPrefix(id, "voyage-"):
		return ServesEmbedding
	case strings.Contains(id, "whisper") || strings.Contains(id, "transcribe") || IsMiMoASR(id):
		return ServesTranscription
	case strings.HasPrefix(id, "tts-") || strings.Contains(id, "-tts"):
		return ServesSpeech
	}
	return ""
}

// IsMiMoASR reports whether id names a Xiaomi MiMo speech recognizer.
func IsMiMoASR(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	id = id[strings.LastIndexByte(id, '/')+1:]
	return strings.HasPrefix(id, "mimo-") && (strings.HasSuffix(id, "-asr") || strings.Contains(id, "-asr-"))
}

// PointsToImagesAPI is whether a vendor's refusal of a chat request names
// its images API as the one the model is asked on: Agnes answers
// agnes-image-2.5-flash on chat completions with 400 "Model
// agnes-image-2.5-flash is an image model. Use /v1/images/generations"
// (#1837), a model ImagesAPI can't tell by its name from gemini's -flash
// image ones, which chat. The vendor's own words decide it then.
func PointsToImagesAPI(text string) bool {
	return strings.Contains(strings.ToLower(text), "images/generations")
}

// PointsToChat is PointsToImagesAPI the other way round: a refusal on the
// images API that names chat completions as where the model draws.
func PointsToChat(text string) bool {
	return strings.Contains(strings.ToLower(text), "chat/completions")
}

// WrongEndpoint recognizes the errors OpenAI-compatible servers give when a
// model exists but isn't served on the endpoint asked: the gateway asks the
// model on another API the provider has then, and so does a model's test.
func WrongEndpoint(status int, body []byte) bool {
	if status < 400 || status >= 500 {
		return false
	}
	// the words are matched decoded, too (#1669)
	msg := strings.ToLower(string(Words(body)))
	for _, phrase := range []string{
		"not a chat model",
		"not supported in the v1/chat/completions",
		"not supported in /v1/chat/completions",
		"not supported in the v1/responses",
		"not supported in /v1/responses",
		"only supported in v1/responses",
		"only supported in /v1/responses",
		"use v1/completions",
		"use /v1/completions",
		"use v1/responses",
		"use /v1/responses",
		"use v1/chat/completions",
		"use /v1/chat/completions",
		"not accessible via the", // Copilot
		"unsupported_api_for_model",
		// Copilot's /v1/messages, for a model it serves on other APIs
		// alone (GPT-4.1, Gemini, GPT-5.6: #754); a model it doesn't
		// serve at all is model_not_supported there
		"no model endpoints available given user constraints",
		"is not supported for format",    // OpenCode: "Model grok-4.7 is not supported for format anthropic"
		"does not support this protocol", // OpenCode, with a key: "Model does not support this protocol"
		// a relay serving a model with tools on Responses alone (#1308:
		// "gpt-6.1-sol requires Responses for tool calls; this account
		// only supports Chat Completions")
		"requires responses",
		// a relay that says it in Chinese (#3766, char1eslu: AgentRouter's
		// "模型 gpt-5.6-sol 不支持 /v1/chat/completions 接口，请改用
		// /v1/responses（OpenAI Responses API）。")
		"不支持 /v1/chat/completions 接口",
		"改用 /v1/responses",
		// a relay's refusal of a model on the API it was asked on, in
		// WandAPI's word for that API, "入口协议" (the entry protocol):
		// "模型 gpt-6.1-sol 不支持当前入口协议" and, for gpt-6.1-terra,
		// "当前没有能承接该入口协议的货源，…" (equinox0253 on X, both 404
		// to Claude Code's /v1/messages). However it is worded, a refusal
		// that names the entry protocol is about the API, which a 404 for
		// a wrong base URL or a missing model ("模型 X 不存在") never names.
		"入口协议",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return APIRefused(status, body)
}

// APIRefused is a refusal of the API itself, whatever the model: sub2api
// answers a key whose group isn't let dispatch Anthropic's Messages with
// 403 {"type":"error","error":{"type":"permission_error","message":"This
// group does not allow /v1/messages dispatch"}} (Sidrune AI, 11-20: every
// Claude Code request of a China-region key). The key serves its models on
// its other APIs; on this one it serves none of them.
func APIRefused(status int, body []byte) bool {
	if status < 400 || status >= 500 {
		return false
	}
	return strings.Contains(strings.ToLower(string(Words(body))), "does not allow /v1/messages dispatch")
}

// NoChannel recognizes a relay (New API and its forks) answering 503 that no
// channel serves the model in the caller's group: the relay holds the model on
// some of its APIs and has no channel for it on the one asked, so another API
// of the same relay may serve it (equinox0253 on X: gpt-6.1-sol asked on a
// relay's Anthropic URL, where only its Claude models have a channel).
func NoChannel(status int, body []byte) bool {
	if status != 503 && status != 404 {
		return false
	}
	msg := strings.ToLower(string(Words(body)))
	for _, phrase := range []string{"no available channel", "无可用渠道", "没有可用渠道"} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	// a relay that answers 404 for the same case (equinox0253 on X: WandAPI,
	// 503 on New API): New API gives that refusal the code model_not_found,
	// and a fork keeps the code when it changes the status. The code alone
	// is not enough: it is also what a model that does not exist is told,
	// so the message must name a channel or a group, the relay's own
	// routing, as a 404 for a wrong base URL or a missing model never does.
	if status == 404 {
		var e struct {
			Error struct {
				Code    any    `json:"code"`
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil {
			code, _ := e.Error.Code.(string)
			if code == "model_not_found" || e.Error.Type == "model_not_found" {
				m := strings.ToLower(e.Error.Message)
				return strings.Contains(m, "channel") || strings.Contains(m, "渠道") || strings.Contains(m, "分组") || strings.Contains(m, "under group")
			}
		}
	}
	return false
}

// Words is an error body as its words are matched: a JSON body that
// escapes what isn't ASCII as \uXXXX (Python's json.dumps does by default)
// has its strings decoded and put after it, one to a line, so "用量",
// "频率" or "将在 … 重置" are read whether the vendor escaped them or not
// (#1669). Any other body is matched as it is.
func Words(body []byte) []byte {
	if !bytes.Contains(body, []byte(`\u`)) {
		return body
	}
	var v any
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	out := append([]byte(nil), body...)
	var walk func(any)
	walk = func(x any) {
		switch x := x.(type) {
		case string:
			out = append(append(out, '\n'), x...)
		case map[string]any:
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(v)
	return out
}

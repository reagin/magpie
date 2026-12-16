package speech

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"path"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// xiaomiASRBase selects the native MiMo endpoint. Relays that expose a MiMo
// model through their OpenAI transcription API keep the multipart form.
func xiaomiASRBase(p provider.Provider, model string) string {
	if p.Account != nil || p.IsPlugin() || p.IsRemoteMagpie() || !catalog.IsMiMoASR(p.OwnModelID(model)) {
		return ""
	}
	base := strings.TrimRight(p.Base(provider.Chat), "/")
	host := provider.HostOf(base)
	if p.VendorPreset() == "xiaomi" || host == "xiaomimimo.com" || strings.HasSuffix(host, ".xiaomimimo.com") {
		return base
	}
	return ""
}

// xiaomiTranscription wraps the audio as a single Chat Completions input_audio
// part (mimo.mi.com/docs/zh-CN/api/audio/Speech-Recognition-post).
func xiaomiTranscription(h Hearing, base, model string) (*media.Ask, string) {
	format, refusal := h.nativeFormat("Xiaomi MiMo ASR")
	if refusal != "" {
		return nil, refusal
	}
	audio, name, ctype, err := h.nativeFile()
	if err != nil {
		return nil, err.Error()
	}
	kind, mt := xiaomiAudioFormat(name, ctype)
	if kind == "" {
		return nil, fmt.Sprintf("Xiaomi MiMo ASR accepts wav or mp3 audio (received %q with type %q)", name, ctype)
	}
	payload := map[string]any{
		"model": model,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{{
				"type": "input_audio",
				"input_audio": map[string]string{
					"data":   "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(audio),
					"format": kind,
				},
			}},
		}},
		"stream": false,
	}
	if lang := xiaomiASRLanguage(h.Language); lang != "" {
		payload["asr_options"] = map[string]string{"language": lang}
	}
	body, _ := json.Marshal(payload)
	var ask media.Ask
	ask = media.Ask{
		URL:       base + "/chat/completions",
		Body:      body,
		Proto:     provider.Chat,
		SentModel: model,
		Answer: func(_ context.Context, b []byte) ([]byte, string, int, int, error) {
			var res struct {
				Choices []struct {
					Message struct {
						Content json.RawMessage `json:"content"`
					} `json:"message"`
				} `json:"choices"`
				Usage struct {
					Input    int      `json:"prompt_tokens"`
					Output   int      `json:"completion_tokens"`
					Duration *float64 `json:"seconds"`
				} `json:"usage"`
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(b, &res) != nil {
				return nil, "", 0, 0, fmt.Errorf("the answer isn't Xiaomi MiMo ASR's transcript: %.200s", b)
			}
			if res.Error != nil && res.Error.Message != "" {
				return nil, "", 0, 0, errors.New(res.Error.Message)
			}
			if len(res.Choices) == 0 {
				return nil, "", 0, 0, errors.New("Xiaomi MiMo ASR returned no transcript")
			}
			content := res.Choices[0].Message.Content
			if len(content) == 0 || (content[0] != '"' && content[0] != '[') {
				return nil, "", 0, 0, errors.New("Xiaomi MiMo ASR returned no transcript")
			}
			ask.TranscriptionSeconds = res.Usage.Duration
			out, ctype := transcript(format, h.Language, chatContentText(content), res.Usage.Duration)
			return out, ctype, res.Usage.Input, res.Usage.Output, nil
		},
	}
	return &ask, ""
}

func xiaomiAudioFormat(name, ctype string) (kind, mimeType string) {
	kind = strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
	if kind == "" {
		mt, _, _ := mime.ParseMediaType(ctype)
		if sub, ok := strings.CutPrefix(mt, "audio/"); ok {
			kind = strings.TrimPrefix(sub, "x-")
		}
	}
	switch kind {
	case "", "wav", "wave":
		return "wav", "audio/wav"
	case "mp3", "mpeg", "mpga":
		return "mp3", "audio/mpeg"
	}
	return "", ""
}

func xiaomiASRLanguage(language string) string {
	language = strings.ToLower(strings.TrimSpace(language))
	if base, _, _ := strings.Cut(strings.ReplaceAll(language, "_", "-"), "-"); base == "zh" || base == "en" {
		return base
	}
	if language == "auto" {
		return language
	}
	return ""
}

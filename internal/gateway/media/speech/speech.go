package speech

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// SpeakAt is how p is asked for model's speech in its vendor's own shape:
// a DashScope plan's qwen-audio TTS model on DashScope's API, a Volcengine
// Agent Plan's at openspeech, a Gemini TTS model on generateContent; nil
// for any other, which is asked at OpenAI's /audio/speech, or why it can't
// be asked at all ("" when it can).
func SpeakAt(tr media.Transport, req map[string]json.RawMessage, p provider.Provider, model string) (*media.Ask, string) {
	if DashScopeAudio(p, model, catalog.ServesSpeech) {
		return dashScopeSpeech(tr, req, p, model)
	}
	if res := VolcResource(p, model, catalog.ServesSpeech); res != "" {
		return volcSpeech(req, p, res)
	}
	return geminiSpeech(req, p, model)
}

// HearAt adapts native transcription APIs. Other providers receive the
// OpenAI multipart form as sent.
func HearAt(h Hearing, p provider.Provider, model string) (*media.Ask, string) {
	if res := VolcResource(p, model, catalog.ServesTranscription); res != "" {
		return volcTranscription(h, p, res)
	}
	if DashScopeAudio(p, model, catalog.ServesTranscription) {
		return dashScopeTranscription(h, p, model)
	}
	if p.TranscribesCodex() && catalog.ServesOf(p.OwnModelID(model)) == catalog.ServesTranscription {
		return codexTranscription(h, p)
	}
	if base := xiaomiASRBase(p, model); base != "" {
		return xiaomiTranscription(h, base, p.OwnModelID(model))
	}
	return nil, ""
}

// Hearing is a transcription request as the vendors' own shapes read it:
// the API asked (transcriptions or translations), the form's language,
// response_format and stream, and its file, read only when a vendor needs
// it.
type Hearing struct {
	Op, Language, Format string
	Stream               bool
	File                 func() (audio []byte, name, ctype string, err error)
}

func (h Hearing) nativeFormat(vendor string) (format, refusal string) {
	if h.Op == "translations" {
		return "", vendor + " makes no translation: ask /v1/audio/transcriptions"
	}
	format = strings.ToLower(strings.TrimSpace(h.Format))
	switch format {
	case "", "json", "text", "verbose_json":
		return format, ""
	}
	return "", fmt.Sprintf("response_format %q isn't supported by %s: use json (the default), text or verbose_json", h.Format, vendor)
}

func (h Hearing) nativeFile() (audio []byte, name, ctype string, err error) {
	audio, name, ctype, err = h.File()
	if err == nil && len(audio) == 0 {
		err = errors.New(`the form has no "file": send the audio as its file part`)
	}
	return
}

// transcript returns the requested OpenAI response shape. The language is
// the request's hint, and duration is present when the vendor reports it.
// A request that asked for a stream gets OpenAI's events of the whole
// transcript at once: one transcript.text.delta and the
// transcript.text.done that ends it.
func (h Hearing) transcript(format, text string, duration *float64) ([]byte, string) {
	if h.Stream {
		var b []byte
		for _, ev := range []map[string]string{{"type": "transcript.text.delta", "delta": text}, {"type": "transcript.text.done", "text": text}} {
			line, _ := json.Marshal(ev)
			b = append(append(append(b, "data: "...), line...), "\n\n"...)
		}
		return b, "text/event-stream"
	}
	language := h.Language
	switch format {
	case "text":
		return []byte(text), "text/plain; charset=utf-8"
	case "verbose_json":
		out := map[string]any{"task": "transcribe", "language": language, "text": text, "segments": []any{}}
		if duration != nil {
			out["duration"] = *duration
		}
		b, _ := json.Marshal(out)
		return b, "application/json"
	}
	b, _ := json.Marshal(map[string]string{"text": text})
	return b, "application/json"
}

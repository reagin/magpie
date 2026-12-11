package speech

import (
	"encoding/json"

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

// HearAt asks a DashScope plan's qwen-audio ASR model on its own API,
// and a Volcengine Agent Plan's at openspeech (volcengine.go); any
// other is asked at OpenAI's /audio/transcriptions as the form came.
func HearAt(h Hearing, p provider.Provider, model string) (*media.Ask, string) {
	if res := VolcResource(p, model, catalog.ServesTranscription); res != "" {
		return volcTranscription(h, p, res)
	}
	if !DashScopeAudio(p, model, catalog.ServesTranscription) {
		return nil, ""
	}
	return dashScopeTranscription(h, p, model)
}

// Hearing is a transcription request as the vendors' own shapes read it:
// the API asked (transcriptions or translations), the form's language and
// response_format, and its file, read only when a vendor needs it.
type Hearing struct {
	Op, Language, Format string
	File                 func() (audio []byte, name, ctype string, err error)
}

package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"mime/multipart"
	"net/textproto"
	"path"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// codexTranscription posts audio and an optional language to ChatGPT's
// /backend-api/transcribe. The backend chooses the transcription model.
func codexTranscription(h Hearing, p provider.Provider) (*media.Ask, string) {
	format, refusal := h.nativeFormat("ChatGPT dictation")
	if refusal != "" {
		return nil, refusal
	}
	audio, name, ctype, err := h.nativeFile()
	if err != nil {
		return nil, err.Error()
	}
	mt, ext := codexAudioFormat(name, ctype)
	if mt == "" {
		return nil, fmt.Sprintf("ChatGPT dictation accepts wav, mp3, m4a, webm or ogg audio (received %q with type %q)", name, ctype)
	}
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="file"; filename="audio.`+ext+`"`)
	header.Set("Content-Type", mt)
	part, err := form.CreatePart(header)
	if err != nil {
		return nil, err.Error()
	}
	if _, err := part.Write(audio); err != nil {
		return nil, err.Error()
	}
	if h.Language != "" {
		if err := form.WriteField("language", h.Language); err != nil {
			return nil, err.Error()
		}
	}
	if err := form.Close(); err != nil {
		return nil, err.Error()
	}
	base := strings.TrimRight(p.Base(provider.Responses), "/")
	return &media.Ask{
		URL:         strings.TrimSuffix(base, "/codex") + "/transcribe",
		Body:        buf.Bytes(),
		Proto:       provider.Responses,
		ContentType: form.FormDataContentType(),
		Answer: func(_ context.Context, b []byte) ([]byte, string, int, int, error) {
			var res struct {
				Text *string `json:"text"`
			}
			if json.Unmarshal(b, &res) != nil || res.Text == nil {
				return nil, "", 0, 0, fmt.Errorf("the answer isn't ChatGPT's transcript: %.200s", b)
			}
			out, ctype := transcript(format, h.Language, *res.Text, nil)
			return out, ctype, 0, 0, nil
		},
	}, ""
}

// codexAudioFormat normalizes the MIME type, falling back to the file
// extension for generic types such as Go's application/octet-stream.
func codexAudioFormat(name, ctype string) (mimeType, ext string) {
	mt, _, _ := mime.ParseMediaType(ctype)
	switch mt {
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "audio/wav", "wav"
	case "audio/mpeg", "audio/mp3":
		return "audio/mpeg", "mp3"
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		return "audio/mp4", "m4a"
	case "audio/webm":
		return "audio/webm", "webm"
	case "audio/ogg", "audio/opus":
		return "audio/ogg", "ogg"
	}
	if strings.HasPrefix(mt, "audio/") {
		return "", ""
	}
	switch strings.ToLower(path.Ext(strings.TrimSpace(name))) {
	case ".wav", ".wave":
		return "audio/wav", "wav"
	case ".mp3", ".mpga":
		return "audio/mpeg", "mp3"
	case ".m4a", ".mp4":
		return "audio/mp4", "m4a"
	case ".webm":
		return "audio/webm", "webm"
	case ".ogg", ".oga", ".opus":
		return "audio/ogg", "ogg"
	}
	return "", ""
}

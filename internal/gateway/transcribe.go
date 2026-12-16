package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/speech"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// transcribe serves OpenAI's speech-to-text APIs (#2053):
// POST /v1/audio/transcriptions and /v1/audio/translations. The body is the
// multipart form OpenAI's take (file, model, language, prompt,
// response_format, stream…); it goes to the model's provider at its
// OpenAI-style base + path as the client sent it, boundary and all, and the
// vendor's answer comes back as it said it, in its own type (json, text,
// srt, vtt), a stream=true one's events as they come.
// Only the form's model, the provider's own id of it, and a prompt masked
// as the settings say are ever rewritten. It is routed, limited and
// recorded as an embeddings call is (serveRetrieval).
func (s *Server) transcribe(path, operation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, admitted := s.requestBody(w, r, provider.Chat)
		if !admitted {
			return
		}
		start := time.Now()
		a, err := readAudioForm(r.Header.Get("Content-Type"), body)
		if err != nil {
			writeError(w, provider.Chat, 400, err.Error())
			return
		}
		a.op = operation
		if a.model == "" {
			// a form that names no model is served by Settings › Models
			// › Speech's pick, as an image request's is by Images'
			if a.model = AudioModel(catalog.ServesTranscription); a.model == "" {
				writeError(w, provider.Chat, 400, audioUnset(catalog.ServesTranscription, "magpie has no model that turns speech into text: add a provider with one (OpenAI, Groq, DashScope, a ChatGPT subscription…), or name the model: the form's \"model\" is a magpie model id, provider/model (openai/whisper-1, groq/whisper-large-v3)"))
				return
			}
			a.unnamed = true
		}
		s.serveRetrieval(w, r, path, operation, start, a.model, a)
	}
}

// audioForm is a speech-to-text request: its multipart body as sent, and
// the fields magpie reads or may rewrite.
type audioForm struct {
	raw      []byte
	ctype    string // as sent, its boundary in it
	boundary string
	model    string
	prompt   string
	// unnamed: the form named no model, so the one Settings picks
	// (audioModel) is written into it
	unnamed bool
	// op is the API asked: transcriptions or translations
	op string
	// language and format are the form's language and response_format,
	// for a vendor asked in its own shape (DashScope's, media/speech)
	language, format string
	// stream: the form asked for the transcript's events as they come
	// (gpt-4o-transcribe's stream=true)
	stream bool
	// masked is the prompt as it goes to a vendor, when masking changed it
	masked *string
}

// readAudioForm reads the form's model and prompt; the rest of it, the
// audio among it, is left as it is.
func readAudioForm(ctype string, body []byte) (*audioForm, error) {
	mt, params, err := mime.ParseMediaType(ctype)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return nil, errors.New("send the audio as multipart/form-data, as OpenAI's /v1/audio/transcriptions takes it: a file and a model")
	}
	a := &audioForm{raw: body, ctype: ctype, boundary: params["boundary"]}
	mr := multipart.NewReader(bytes.NewReader(body), a.boundary)
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("the multipart form doesn't parse: " + err.Error())
		}
		switch p.FormName() {
		case "model", "prompt", "language", "response_format", "stream":
			if p.FileName() != "" {
				continue
			}
			v, err := io.ReadAll(io.LimitReader(p, 1<<20))
			if err != nil {
				return nil, errors.New("the multipart form doesn't parse: " + err.Error())
			}
			switch p.FormName() {
			case "model":
				a.model = strings.TrimSpace(string(v))
			case "prompt":
				a.prompt = string(v)
			case "language":
				a.language = strings.TrimSpace(string(v))
			case "stream":
				a.stream = strings.EqualFold(strings.TrimSpace(string(v)), "true")
			default:
				a.format = strings.TrimSpace(string(v))
			}
		}
	}
	return a, nil
}

// file is the form's first file part: its bytes, name and type. It is read
// only for a vendor that takes the audio in a shape of its own, so a form
// passed on as sent is never copied.
func (a *audioForm) file() (audio []byte, name, ctype string, err error) {
	mr := multipart.NewReader(bytes.NewReader(a.raw), a.boundary)
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			return nil, "", "", nil
		}
		if err != nil {
			return nil, "", "", errors.New("the multipart form doesn't parse: " + err.Error())
		}
		if p.FormName() != "file" {
			continue
		}
		v, err := io.ReadAll(p)
		if err != nil {
			return nil, "", "", errors.New("the multipart form doesn't parse: " + err.Error())
		}
		return v, p.FileName(), p.Header.Get("Content-Type"), nil
	}
}

// mask masks the prompt, the form's only text a vendor is sent; the
// audio can't be, and the transcript gets the masked values back.
func (a *audioForm) mask(ctx context.Context, w http.ResponseWriter) (http.ResponseWriter, func(), maskHits, string, error) {
	if a.prompt == "" {
		return w, func() {}, maskHits{}, "", nil
	}
	w, masked, done, hits, err := redactedPromptHits(ctx, w, a.prompt)
	if masked != a.prompt {
		a.masked = &masked
	}
	return w, done, hits, masked, err
}

// forModel is the form as sent when nothing in it changes; otherwise it is
// written again part by part, under the same boundary, with the model the
// provider's own id and the prompt masked.
func (a *audioForm) forModel(model string) ([]byte, string, error) {
	if model == a.model && a.masked == nil && !a.unnamed {
		return a.raw, a.ctype, nil
	}
	named := false
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.SetBoundary(a.boundary); err != nil {
		return nil, "", err
	}
	mr := multipart.NewReader(bytes.NewReader(a.raw), a.boundary)
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", errors.New("the multipart form doesn't parse: " + err.Error())
		}
		pw, err := mw.CreatePart(p.Header)
		if err != nil {
			return nil, "", err
		}
		switch {
		case p.FormName() == "model" && p.FileName() == "":
			named = true
			io.WriteString(pw, model)
		case p.FormName() == "prompt" && p.FileName() == "" && a.masked != nil:
			io.WriteString(pw, *a.masked)
		default:
			if _, err := io.Copy(pw, p); err != nil {
				return nil, "", err
			}
		}
	}
	if !named {
		if err := mw.WriteField("model", model); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

// nativeAt is the form in p's vendor's own shape, where it has one
// (speech.HearAt).
func (a *audioForm) nativeAt(_ media.Transport, p provider.Provider, model string) (*media.Ask, string) {
	return speech.HearAt(speech.Hearing{Op: a.op, Language: a.language, Format: a.format, Stream: a.stream, File: a.file}, p, model)
}

// streams: a form that asked for a stream has its answer copied to the
// client as it comes; a vendor asked in its own shape answers whole, as
// the same events (speech.Hearing's Stream).
func (a *audioForm) streams() bool { return a.stream }

// answerType is the vendor's own: a transcript asked as text, srt or vtt
// is no JSON.
func (a *audioForm) answerType(got string) string {
	if got == "" {
		return "application/json"
	}
	return got
}

// answeredTokens is the output tokens an answer says it counted:
// gpt-4o-transcribe's usage.output_tokens; whisper's answer counts none.
func answeredTokens(b []byte) int {
	var a struct {
		Usage struct {
			Output int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &a) != nil {
		return 0
	}
	return a.Usage.Output
}

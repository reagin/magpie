package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/speech"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// speak serves OpenAI's text-to-speech API: POST /v1/audio/speech. The
// body is JSON ({model, input, voice, response_format, speed,
// instructions, stream_format…}); it goes to the model's provider at its
// OpenAI-style base + path with only the model rewritten to the
// provider's own id, and input and instructions masked as the settings
// say. The answer is audio (mp3, opus, aac, flac, wav, pcm), SSE when
// stream_format is sse, or a vendor's own JSON (Mistral's audio_data):
// it comes back as it comes, in the vendor's own type, never held whole.
// It is routed, limited and recorded as an embeddings call is
// (serveRetrieval).
func (s *Server) speak(w http.ResponseWriter, r *http.Request) {
	body, admitted := s.requestBody(w, r, provider.Chat)
	if !admitted {
		return
	}
	start := time.Now()
	var req map[string]json.RawMessage
	if json.Unmarshal(body, &req) != nil || req == nil {
		writeError(w, provider.Chat, 400, "the body isn't a JSON object: /v1/audio/speech takes {\"model\", \"input\", \"voice\"…} as OpenAI's does")
		return
	}
	var asked string
	json.Unmarshal(req["model"], &asked)
	if asked == "" {
		// a request that names no model is served by Settings › Models ›
		// Speech's pick, as an image request's is by Images'
		if asked = AudioModel(catalog.ServesSpeech); asked == "" {
			writeError(w, provider.Chat, 400, audioUnset(catalog.ServesSpeech, "magpie has no model that reads text aloud: add a provider with one (OpenAI, Gemini, DashScope, Volcengine…), or name the model: \"model\" is a magpie model id, provider/model (openai/gpt-4o-mini-tts, groq/playai-tts)"))
			return
		}
	}
	s.serveRetrieval(w, r, "/audio/speech", "speech", start, asked, &speechRequest{req: req})
}

// speechRequest is a text-to-speech body: a JSON object, its text fields
// the only ones masked.
type speechRequest struct{ req map[string]json.RawMessage }

// spoken are the fields of a speech request that carry the user's text:
// what is read aloud, and OpenAI's instructions for how. Nothing else is
// masked: a voice, a format or a voice-cloning clip is no text of theirs.
var spoken = []string{"input", "instructions"}

// mask masks input and instructions where they are strings. The answer is
// audio, so nothing is put back: a masked value is read aloud as its
// placeholder.
func (sp *speechRequest) mask(ctx context.Context, w http.ResponseWriter) (http.ResponseWriter, func(), maskHits, string, error) {
	var all maskHits
	var sent []string
	for _, k := range spoken {
		var v string
		if json.Unmarshal(sp.req[k], &v) != nil || v == "" {
			continue
		}
		_, masked, h, err := maskTextHits(ctx, v)
		if err != nil {
			return w, func() {}, maskHits{}, "", err
		}
		all.add(h)
		sent = append(sent, masked)
		if masked != v {
			sp.req[k], _ = json.Marshal(masked)
		}
	}
	text := ""
	for i, t := range sent {
		if i > 0 {
			text += "\n\n"
		}
		text += t
	}
	return w, func() {}, all, text, nil
}

func (sp *speechRequest) forModel(model string) ([]byte, string, error) {
	sp.req["model"], _ = json.Marshal(model)
	out, err := json.Marshal(sp.req)
	return out, "application/json", err
}

// answerType is the vendor's; OpenAI's default format is mp3.
func (sp *speechRequest) answerType(got string) string {
	if got == "" {
		return "audio/mpeg"
	}
	return got
}

// streams: the answer is copied to the client as it comes.
func (sp *speechRequest) streams() bool { return true }

// nativeAt is the request in p's vendor's own shape, where it has one
// (speech.SpeakAt).
func (sp *speechRequest) nativeAt(tr media.Transport, p provider.Provider, model string) (*media.Ask, string) {
	return speech.SpeakAt(tr, sp.req, p, model)
}

// streamedRetrieval is a retrieval whose answer goes to the client as it comes,
// not read whole first (serveRetrieval).
type streamedRetrieval interface{ streams() bool }

// answerTail is how much of a streamed answer's end is kept to read its
// usage: gpt-4o-mini-tts's SSE ends with a speech.audio.done event that
// has it, gpt-4o-transcribe's with transcript.text.done.
const answerTail = 16 << 10

// copyAnswer copies an answer to w as it comes, flushing each read, and
// gives its last event that tells its usage (for its billing), the tokens
// that event counted, and the error that cut it short, if any.
func copyAnswer(w http.ResponseWriter, body io.Reader) (last []byte, in, out int, err error) {
	rc := http.NewResponseController(w)
	var tail []byte
	buf := make([]byte, 32<<10)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return nil, 0, 0, werr
			}
			rc.Flush()
			tail = append(tail, buf[:n]...)
			if len(tail) > answerTail {
				tail = append(tail[:0], tail[len(tail)-answerTail:]...)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, 0, 0, rerr
		}
	}
	last, in, out = usageEvent(tail)
	return last, in, out, nil
}

// usageEvent is an answer's last JSON line or SSE data line that tells its
// usage ({"type":"speech.audio.done","usage":{"input_tokens":…}}), and the
// tokens it counts. Audio bytes tell none.
func usageEvent(tail []byte) ([]byte, int, int) {
	lines := bytes.Split(tail, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		l := bytes.TrimSpace(lines[i])
		l = bytes.TrimSpace(bytes.TrimPrefix(l, []byte("data:")))
		if !fastjson.BodyHas(l, `"usage"`) {
			continue
		}
		var a struct {
			Usage struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(l, &a) == nil {
			return l, a.Usage.Input, a.Usage.Output
		}
	}
	return nil, 0, 0
}

package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// magpie's speech to text, the model Settings › Models › Speech turns
// speech into text with (audioModel), is also an MCP server of its own
// beside image recognition, so an agent can mount it as a
// transcribe_audio tool: Streamable HTTP at SpeechPath, served and guarded
// as VisionPath is (serveMCP). Each call is /v1/audio/transcriptions asked
// in process as the caller, so it is routed, masked, recorded and held to
// the caller's gateway key (reserveFor) as the API is.

const speechTitle = "Magpie Speech to Text"

// speechFetchMost is how long the audio at a URL may take to download.
const speechFetchMost = 2 * time.Minute

func (s *Server) speechMCP(w http.ResponseWriter, r *http.Request) {
	serveMCP(w, r, "magpie's speech to text", mcpserver.SpeechServerName, mcpserver.SpeechBody, s.speechMCPCall)
}

// speechMCPCall answers one request: its result, or its JSON-RPC error.
func (s *Server) speechMCPCall(r *http.Request, m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": mcpserver.SpeechServerName, "title": speechTitle, "version": Version},
			"instructions":    "transcribe_audio turns speech in an audio file into text with the model magpie transcribes with (Extensions → MCP → Built-in tools → Speech to text): for a recording, a voice note or a meeting an agent can't listen to.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		if !ownToolOn(mcpserver.TranscribeTool) {
			return map[string]any{"tools": []any{}}, nil
		}
		return map[string]any{"tools": []any{map[string]any{
			"name":        mcpserver.TranscribeTool,
			"title":       "Transcribe audio",
			"description": "Transcribes the speech in an audio file and answers with its text. Use it to read a recording, a voice note or a meeting you can't listen to yourself.",
			"inputSchema": mcpserver.TranscribeSchema,
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		}}}, nil
	case "tools/call":
		var p struct {
			Name      string       `json:"name"`
			Arguments transcribing `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()}
		}
		if p.Name != mcpserver.TranscribeTool {
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": this server has " + mcpserver.TranscribeTool}
		}
		said, err := s.speechMCPRun(r, p.Arguments)
		if err != nil {
			return mcpserver.ToolResult(err.Error(), true), nil
		}
		return mcpserver.ToolResult(said, false), nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// transcribing is transcribe_audio's arguments.
type transcribing struct {
	Audio    string `json:"audio"`
	Language string `json:"language"`
	Prompt   string `json:"prompt"`
}

// speechMCPRun has the audio transcribed as /v1/audio/transcriptions
// would, with the model Settings picks, held to the calling gateway key's
// limit: the transcript's text, or why there is none.
func (s *Server) speechMCPRun(r *http.Request, a transcribing) (string, error) {
	src := strings.TrimSpace(a.Audio)
	if src == "" {
		return "", mcpserver.SearchError(mcpserver.TranscribeTool + " needs audio: a file path, an http(s) URL or a data URL")
	}
	if AudioModel(catalog.ServesTranscription) == "" {
		if AudioOff(catalog.ServesTranscription) {
			return "", mcpserver.SearchError("Speech to text is off in magpie: pick a model for it in Extensions → MCP → Built-in tools → Speech to text")
		}
		return "", mcpserver.SearchError("magpie has no model that turns speech into text: add a provider with one, or pick one in Extensions → MCP → Built-in tools → Speech to text")
	}
	audio, name, ctype, err := mcpAudio(r, src)
	if err != nil {
		return "", err
	}
	body, form, err := transcribeForm(audio, name, ctype, strings.TrimSpace(a.Language), a.Prompt)
	if err != nil {
		return "", err
	}
	release, err := reserveFor(access.Caller(r.Context()), int64(len(audio)+len(a.Prompt)), "", limitClock())
	if err != nil {
		return "", err
	}
	defer release()
	in := mcpserver.InProcess(r, r.Context(), http.MethodPost, "/v1/audio/transcriptions", body)
	in.Header.Set("Content-Type", form)
	rec := mcpserver.NewReplyRecorder()
	s.transcribe("/audio/transcriptions", "transcriptions")(rec, in)
	var out struct {
		Text  *string `json:"text"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code() >= 300 || out.Text == nil {
		why := out.Error.Message
		if why == "" {
			why = fmt.Sprintf("HTTP %d: %.200s", rec.Code(), rec.Body.Bytes())
		}
		if r.Context().Err() == nil {
			log.Printf("speech MCP: %s", why)
		}
		return "", mcpserver.SearchError("magpie couldn't transcribe the audio: " + why)
	}
	if strings.TrimSpace(*out.Text) == "" {
		return "No speech was recognized in the audio.", nil
	}
	return *out.Text, nil
}

// transcribeForm is the multipart form /v1/audio/transcriptions takes, with
// no model named, so the one Settings picks serves it: its body and
// Content-Type.
func transcribeForm(audio []byte, name, ctype, language, prompt string) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": name}))
	h.Set("Content-Type", ctype)
	part, err := mw.CreatePart(h)
	if err != nil {
		return nil, "", err
	}
	part.Write(audio)
	for k, v := range map[string]string{"language": language, "prompt": prompt, "response_format": "json"} {
		if v != "" {
			if err := mw.WriteField(k, v); err != nil {
				return nil, "", err
			}
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

// mcpAudio is the audio transcribe_audio was given: its bytes, a file name
// and its type. A data URL is decoded, a URL downloaded from the open
// internet alone (publicClient), and a file read only for an agent on this
// computer, as mcpImageSrc reads an image.
func mcpAudio(r *http.Request, src string) (audio []byte, name, ctype string, err error) {
	tool := mcpserver.TranscribeTool
	low := strings.ToLower(src)
	switch {
	case strings.HasPrefix(low, "data:"):
		meta, data, ok := strings.Cut(src[len("data:"):], ",")
		mt, _, _ := strings.Cut(meta, ";")
		mt = strings.ToLower(strings.TrimSpace(mt))
		if !ok || !strings.HasSuffix(strings.ToLower(meta), ";base64") || !strings.HasPrefix(mt, "audio/") && !strings.HasPrefix(mt, "video/") {
			return nil, "", "", mcpserver.SearchError(tool + " takes a data URL of audio in base64 (data:audio/mpeg;base64,...)")
		}
		if base64.StdEncoding.DecodedLen(len(data)) > mcpserver.AudioFileMax+2 {
			return nil, "", "", audioTooLarge("the data URL")
		}
		audio, err = base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, "", "", mcpserver.SearchError(tool + " couldn't decode the data URL: " + err.Error())
		}
		return audioOf(audio, "", mt, "the data URL")
	case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"):
		return fetchAudio(r.Context(), src)
	}
	p := src
	if strings.HasPrefix(low, "file://") {
		p = src[len("file://"):]
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		return nil, "", "", mcpserver.SearchError(tool + " takes an absolute file path (the gateway doesn't know your agent's working folder), an http(s) URL or a data URL: " + src + " is none of them")
	}
	if !local(r) {
		return nil, "", "", mcpserver.SearchError(tool + " reads a file only for an agent on the computer magpie runs on: from another computer, send the audio as a data URL (data:audio/mpeg;base64,...) or an http(s) URL")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, "", "", mcpserver.SearchError(tool + " couldn't read " + p + ": " + err.Error())
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.IsDir() {
		return nil, "", "", mcpserver.SearchError(p + " is a folder, not audio")
	} else if err == nil && st.Size() > mcpserver.AudioFileMax {
		return nil, "", "", audioTooLarge(p)
	}
	audio, err = io.ReadAll(io.LimitReader(f, mcpserver.AudioFileMax+1))
	if err != nil {
		return nil, "", "", mcpserver.SearchError(tool + " couldn't read " + p + ": " + err.Error())
	}
	return audioOf(audio, filepath.Base(p), "", p)
}

// fetchAudio downloads the audio at u from the open internet.
func fetchAudio(ctx context.Context, u string) ([]byte, string, string, error) {
	tool := mcpserver.TranscribeTool
	ctx, cancel := context.WithTimeout(ctx, speechFetchMost)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", "", mcpserver.SearchError(tool + " couldn't read the URL " + u + ": " + err.Error())
	}
	res, err := publicClient.Do(req)
	if err != nil {
		return nil, "", "", mcpserver.SearchError(tool + " couldn't download " + u + ": " + err.Error())
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return nil, "", "", mcpserver.SearchError(fmt.Sprintf("%s couldn't download %s: HTTP %d", tool, u, res.StatusCode))
	}
	if res.ContentLength > mcpserver.AudioFileMax {
		return nil, "", "", audioTooLarge(u)
	}
	audio, err := io.ReadAll(io.LimitReader(res.Body, mcpserver.AudioFileMax+1))
	if err != nil {
		return nil, "", "", mcpserver.SearchError(tool + " couldn't download " + u + ": " + err.Error())
	}
	name := ""
	if pu, err := url.Parse(u); err == nil {
		name = path.Base(pu.Path)
	}
	mt, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	return audioOf(audio, name, mt, u)
}

// audioAs is each audio type the transcription APIs take, by the names
// servers and sniffing give it, as one type and its extension
var audioAs = map[string][2]string{
	"audio/flac": {"audio/flac", ".flac"}, "audio/x-flac": {"audio/flac", ".flac"},
	"audio/mp4": {"audio/mp4", ".m4a"}, "audio/m4a": {"audio/mp4", ".m4a"}, "audio/x-m4a": {"audio/mp4", ".m4a"}, "video/mp4": {"audio/mp4", ".mp4"},
	"audio/mpeg": {"audio/mpeg", ".mp3"}, "audio/mp3": {"audio/mpeg", ".mp3"},
	"audio/ogg": {"audio/ogg", ".ogg"}, "audio/opus": {"audio/ogg", ".ogg"}, "application/ogg": {"audio/ogg", ".ogg"},
	"audio/wav": {"audio/wav", ".wav"}, "audio/wave": {"audio/wav", ".wav"}, "audio/x-wav": {"audio/wav", ".wav"},
	"audio/webm": {"audio/webm", ".webm"}, "video/webm": {"audio/webm", ".webm"},
}

// audioOf is audio read from where, checked: within AudioFileMax and of a
// type the transcription APIs take, known by its name's extension, else by
// the type given or sniffed, and then named audio.<ext>.
func audioOf(audio []byte, name, mt, where string) ([]byte, string, string, error) {
	if len(audio) > mcpserver.AudioFileMax {
		return nil, "", "", audioTooLarge(where)
	}
	if len(audio) == 0 {
		return nil, "", "", mcpserver.SearchError(where + " is empty")
	}
	if t, ok := mcpserver.AudioTypes[strings.ToLower(path.Ext(name))]; ok {
		return audio, name, t, nil
	}
	if mt == "" || mt == "application/octet-stream" {
		mt, _, _ = mime.ParseMediaType(http.DetectContentType(audio))
	}
	if as, ok := audioAs[mt]; ok {
		return audio, "audio" + as[1], as[0], nil
	}
	return nil, "", "", mcpserver.SearchError(where + " isn't audio " + mcpserver.TranscribeTool + " can transcribe (flac, m4a, mp3, mp4, mpeg, ogg, wav or webm): it reads as " + mt)
}

func audioTooLarge(where string) error {
	return mcpserver.SearchError(fmt.Sprintf("%s is over %d MB: %s takes audio up to %d MB", where, mcpserver.AudioFileMax>>20, mcpserver.TranscribeTool, mcpserver.AudioFileMax>>20))
}

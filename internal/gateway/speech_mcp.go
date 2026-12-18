package gateway

import (
	"bytes"
	"cmp"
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
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// magpie's speech, the models Settings › Models › Speech turns speech
// into text and reads text aloud with (audioModel), is also an MCP server
// of its own beside image recognition, so an agent can mount it as the
// speech_to_text and text_to_speech tools: Streamable HTTP at
// SpeechPath, served and guarded as VisionPath is (serveMCP). Each call
// is /v1/audio/transcriptions or /v1/audio/speech asked in process as the
// caller, so it is routed, masked, recorded and held to the caller's
// gateway key (reserveFor) as the API is. Each runs as a job (mediaRun),
// waited on with job_result once it takes longer than
// mcpserver.JobWithin, and the audio text_to_speech reads is kept for an
// hour at a URL with its own token (mediaKeep).

const speechTitle = "Magpie Speech"

// speechFetchMost is how long the audio at a URL may take to download.
const speechFetchMost = 2 * time.Minute

func (s *Server) speechMCP(w http.ResponseWriter, r *http.Request) {
	s.serveMCP(w, r, "magpie's speech to text", mcpserver.SpeechServerName, mcpserver.SpeechBody, builtinGated(s.speechMCPCall))
}

// speechMCPCall answers one request: its result, or its JSON-RPC error.
func (s *Server) speechMCPCall(r *http.Request, m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": mcpserver.SpeechServerName, "title": speechTitle, "version": Version},
			"instructions":    "speech_to_text turns speech in an audio file into text with the model magpie transcribes with (Extensions → MCP → Built-in tools → Speech to text): for a recording, a voice note or a meeting an agent can't listen to. text_to_speech reads text aloud into an audio file with the model picked in Built-in tools → Text to speech.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := speechTools()
		if len(tools) > 0 {
			tools = append(tools, mcpserver.JobResultSpec())
		}
		return map[string]any{"tools": withUploads(r, tools)}, nil
	case "tools/call":
		name, args, rpcErr := mcpserver.CallParams(m.Params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if uploadsCall(r, name, speechTools()) {
			return s.uploadMCPCall(r, args), nil
		}
		switch name {
		case mcpserver.SpeechToTextTool:
			var a transcribing
			if err := json.Unmarshal(args, &a); err != nil {
				return mcpserver.BadArgs(err), nil
			}
			return mediaShape(r, s.mediaRun(r, name, mcpserver.JobResultTool, func(r *http.Request) mediaDone {
				said, err := s.speechMCPRun(r, a)
				if err != nil {
					return mediaDone{res: mcpserver.ErrorResult(err)}
				}
				return mediaDone{res: mcpserver.ToolResult(said, false)}
			})), nil
		case mcpserver.TextToSpeechTool:
			var a speaking
			if err := json.Unmarshal(args, &a); err != nil {
				return mcpserver.BadArgs(err), nil
			}
			return mediaShape(r, s.mediaRun(r, name, mcpserver.JobResultTool, func(r *http.Request) mediaDone {
				res, err := s.speakMCPRun(r, a)
				if err != nil {
					return mediaDone{res: mcpserver.ErrorResult(err)}
				}
				return mediaDone{res: res}
			})), nil
		case mcpserver.JobResultTool:
			var a struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return mcpserver.BadArgs(err), nil
			}
			return mediaShape(r, s.mediaResult(r, strings.TrimSpace(a.ID), mcpserver.JobResultTool)), nil
		}
		return nil, map[string]any{"code": -32602, "message": "unknown tool " + name + ": this server has " + mcpserver.SpeechToTextTool + ", " + mcpserver.TextToSpeechTool + " and " + mcpserver.JobResultTool}
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// speechTools are the speech server's tools that are on now (ownToolOn),
// as tools/list gives them.
func speechTools() []any {
	tools := []any{}
	if ownToolOn(mcpserver.SpeechToTextTool) {
		tools = append(tools, map[string]any{
			"name":         mcpserver.SpeechToTextTool,
			"title":        "Speech to text",
			"description":  "Transcribes the speech in an audio file and answers with its text. Use it to read a recording, a voice note or a meeting you can't listen to yourself. A long recording answers with an id to wait on with " + mcpserver.JobResultTool + ".",
			"inputSchema":  mcpserver.SpeechToTextSchema,
			"outputSchema": mcpserver.MediaResultSchema,
			"annotations":  map[string]any{"readOnlyHint": true, "openWorldHint": false},
		})
	}
	if ownToolOn(mcpserver.TextToSpeechTool) {
		tools = append(tools, map[string]any{
			"name":         mcpserver.TextToSpeechTool,
			"title":        "Text to speech",
			"description":  "Reads text aloud into an audio file and answers with a link to download it, kept for an hour. Use it for narration, voice replies or audio versions of text.",
			"inputSchema":  mcpserver.TextToSpeechSchema,
			"outputSchema": mcpserver.MediaResultSchema,
			"annotations":  map[string]any{"readOnlyHint": true, "openWorldHint": false},
		})
	}
	return tools
}

// transcribing is speech_to_text's arguments.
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
		return "", mcpserver.Rejected(mcpserver.SpeechToTextTool + " needs audio: a file path, an http(s) URL or a data URL")
	}
	if AudioModel(catalog.ServesTranscription) == "" {
		if AudioOff(catalog.ServesTranscription) {
			return "", mcpserver.SearchError("Speech to text is off in magpie: pick a model for it in Extensions → MCP → Built-in tools → Speech to text")
		}
		return "", mcpserver.SearchError("magpie has no model that turns speech into text: add a provider with one, or pick one in Extensions → MCP → Built-in tools → Speech to text")
	}
	audio, name, ctype, err := s.mcpAudio(r, src)
	if err != nil {
		return "", err
	}
	// the user's language when the agent names none
	body, form, err := transcribeForm(audio, name, ctype, cmp.Or(strings.TrimSpace(a.Language), settings.Shared().SpeechLanguage), a.Prompt)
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

// mcpAudio is the audio speech_to_text was given: its bytes, a file name
// and its type. A data URL is decoded, a URL downloaded from the open
// internet alone (publicClient), and a file read only for an agent on this
// computer, as mcpImageSrc reads an image, or sent to the router's upload
// URL (uploaded).
func (s *Server) mcpAudio(r *http.Request, src string) (audio []byte, name, ctype string, err error) {
	tool := mcpserver.SpeechToTextTool
	low := strings.ToLower(src)
	switch {
	case strings.HasPrefix(low, "data:"):
		meta, data, ok := strings.Cut(src[len("data:"):], ",")
		mt, _, _ := strings.Cut(meta, ";")
		mt = strings.ToLower(strings.TrimSpace(mt))
		if !ok || !strings.HasSuffix(strings.ToLower(meta), ";base64") || !strings.HasPrefix(mt, "audio/") && !strings.HasPrefix(mt, "video/") {
			return nil, "", "", mcpserver.Rejected(tool + " takes a data URL of audio in base64 (data:audio/mpeg;base64,...)")
		}
		if base64.StdEncoding.DecodedLen(len(data)) > mcpserver.AudioFileMax+2 {
			return nil, "", "", audioTooLarge("the data URL")
		}
		audio, err = base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, "", "", mcpserver.Rejected(tool + " couldn't decode the data URL: " + err.Error())
		}
		return audioOf(audio, "", mt, "the data URL")
	case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"):
		return fetchAudio(r.Context(), src)
	}
	if b, name, ctype, ok, err := s.uploaded(r, src, tool, mcpserver.AudioFileMax); ok {
		if err != nil {
			return nil, "", "", err
		}
		if !strings.HasPrefix(ctype, "audio/") && !strings.HasPrefix(ctype, "video/") {
			ctype = ""
		}
		return audioOf(b, name, ctype, src)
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
		return nil, "", "", mcpserver.Rejected(tool + " takes an absolute file path (the gateway doesn't know your agent's working folder), an http(s) URL or a data URL: " + src + " is none of them")
	}
	if !local(r) {
		return nil, "", "", mcpserver.Rejected(tool + " reads a file by its path only for an agent on the computer magpie runs on: from another computer, send the file with " + mcpserver.UploadTool + " and give its magpie-upload: reference, or give the audio as an http(s) URL or a data URL (data:audio/mpeg;base64,...)")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, "", "", mcpserver.Rejected(tool + " couldn't read " + p + ": " + err.Error())
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.IsDir() {
		return nil, "", "", mcpserver.Rejected(p + " is a folder, not audio")
	} else if err == nil && st.Size() > mcpserver.AudioFileMax {
		return nil, "", "", audioTooLarge(p)
	}
	audio, err = io.ReadAll(io.LimitReader(f, mcpserver.AudioFileMax+1))
	if err != nil {
		return nil, "", "", mcpserver.Rejected(tool + " couldn't read " + p + ": " + err.Error())
	}
	return audioOf(audio, filepath.Base(p), "", p)
}

// fetchAudio downloads the audio at u from the open internet.
func fetchAudio(ctx context.Context, u string) ([]byte, string, string, error) {
	tool := mcpserver.SpeechToTextTool
	ctx, cancel := context.WithTimeout(ctx, speechFetchMost)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", "", mcpserver.Rejected(tool + " couldn't read the URL " + u + ": " + err.Error())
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
		return nil, "", "", mcpserver.Rejected(where + " is empty")
	}
	if t, ok := mcpserver.AudioTypes[strings.ToLower(path.Ext(name))]; ok {
		return audio, name, t, nil
	}
	if mt == "" || mt == "application/octet-stream" {
		mt = mcpserver.SniffMedia(audio)
	}
	if as, ok := audioAs[mt]; ok {
		return audio, "audio" + as[1], as[0], nil
	}
	return nil, "", "", mcpserver.Rejected(where + " isn't audio " + mcpserver.SpeechToTextTool + " can transcribe (flac, m4a, mp3, mp4, mpeg, ogg, wav or webm): it reads as " + mt)
}

func audioTooLarge(where string) error {
	return mcpserver.Rejected(fmt.Sprintf("%s is over %d MB: %s takes audio up to %d MB", where, mcpserver.AudioFileMax>>20, mcpserver.SpeechToTextTool, mcpserver.AudioFileMax>>20))
}

// speaking is text_to_speech's arguments.
type speaking struct {
	Text         string   `json:"text"`
	Voice        string   `json:"voice"`
	Format       string   `json:"format"`
	Speed        *float64 `json:"speed"`
	Instructions string   `json:"instructions"`
}

// speechTypes is the audio type of each format text_to_speech reads in,
// for a reply that names none of its own.
var speechTypes = map[string]string{"mp3": "audio/mpeg", "wav": "audio/wav", "opus": "audio/ogg", "aac": "audio/aac", "flac": "audio/flac"}

// speakMCPRun has the text read aloud as /v1/audio/speech would, with the
// model Settings picks, in the voice and format asked or the user's
// defaults, held to the calling gateway key's limit, and keeps the audio
// for an hour: the tool result with its URL, or why there is none.
func (s *Server) speakMCPRun(r *http.Request, a speaking) (map[string]any, error) {
	tool := mcpserver.TextToSpeechTool
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return nil, mcpserver.Rejected(tool + " needs text to read aloud")
	}
	if n := len([]rune(text)); n > mcpserver.SpeakTextMost {
		return nil, mcpserver.Rejected(fmt.Sprintf("%s reads up to %d characters at a time, not %d: split the text and call it for each part", tool, mcpserver.SpeakTextMost, n))
	}
	model := AudioModel(catalog.ServesSpeech)
	if model == "" {
		if AudioOff(catalog.ServesSpeech) {
			return nil, mcpserver.SearchError("Text to speech is off in magpie: pick a model for it in Extensions → MCP → Built-in tools → Text to speech")
		}
		return nil, mcpserver.SearchError("magpie has no model that reads text aloud: add a provider with one (OpenAI, Gemini, DashScope, Volcengine…), or pick one in Extensions → MCP → Built-in tools → Text to speech")
	}
	set := settings.Shared()
	format := strings.ToLower(cmp.Or(strings.TrimSpace(a.Format), set.SpeechFormat, mcpserver.SpeakFormats[0]))
	if !slices.Contains(mcpserver.SpeakFormats, format) {
		return nil, mcpserver.Rejected(fmt.Sprintf("%s reads into %s, not %q", tool, strings.Join(mcpserver.SpeakFormats, ", "), format))
	}
	req := map[string]any{"input": text, "voice": cmp.Or(strings.TrimSpace(a.Voice), set.SpeechVoice, "alloy"), "response_format": format}
	if a.Speed != nil {
		if *a.Speed < 0.25 || *a.Speed > 4 {
			return nil, mcpserver.Rejected(fmt.Sprintf("%s reads at a speed from 0.25 to 4, not %g", tool, *a.Speed))
		}
		req["speed"] = *a.Speed
	}
	if v := strings.TrimSpace(a.Instructions); v != "" {
		req["instructions"] = v
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	who := access.Caller(r.Context())
	release, err := reserveFor(who, int64(len(text)+len(a.Instructions)), "", limitClock())
	if err != nil {
		return nil, err
	}
	defer release()
	rec := mcpserver.NewReplyRecorder()
	s.speak(rec, mcpserver.InProcess(r, r.Context(), http.MethodPost, "/v1/audio/speech", body))
	audio, mt, why := spokenAudio(rec, format)
	if why != "" {
		if r.Context().Err() == nil {
			log.Printf("speech MCP: %s", why)
		}
		return nil, mcpserver.SearchError("magpie couldn't read the text aloud: " + why)
	}
	_, at := s.mediaKeep(audio, mt, who.KeyID, "audio")
	u := imageMCPBase(r) + mcpserver.FilesPath + at
	said := fmt.Sprintf("Read aloud with %s as %s (%s). The audio can be downloaded for an hour from (the link opens without a header, in a browser too, until it expires; whoever has it can open it):\n- %s\n", model, format, mb(len(audio)), u)
	return mcpserver.WithMeta(mcpserver.ToolResult(said, false), mcpserver.FilesMeta, []mcpserver.MadeFile{{URL: u, Mime: mt}}), nil
}

// spokenAudio is the audio a /v1/audio/speech reply carries, and its type:
// the bytes as they came, or a vendor's JSON with the audio in base64
// (Mistral's audio_data); else why there is none.
func spokenAudio(rec *mcpserver.ReplyRecorder, format string) ([]byte, string, string) {
	b := rec.Body.Bytes()
	mt, _, _ := mime.ParseMediaType(rec.Header().Get("Content-Type"))
	if rec.Code() >= 300 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(b, &e)
		return nil, "", cmp.Or(e.Error.Message, fmt.Sprintf("HTTP %d: %.200s", rec.Code(), b))
	}
	if mt == "application/json" {
		var j struct {
			AudioData string `json:"audio_data"`
		}
		if json.Unmarshal(b, &j) != nil || j.AudioData == "" {
			return nil, "", fmt.Sprintf("the model answered without audio: %.200s", b)
		}
		raw, err := base64.StdEncoding.DecodeString(j.AudioData)
		if err != nil {
			return nil, "", "the model's audio came back broken: " + err.Error()
		}
		b, mt = raw, ""
	}
	if len(b) == 0 {
		return nil, "", "the model answered with no audio"
	}
	if !strings.HasPrefix(mt, "audio/") {
		mt = speechTypes[format]
	}
	return bytes.Clone(b), mt, ""
}

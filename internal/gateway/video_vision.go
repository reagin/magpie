package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// magpie's video recognition is the vision server's analyze_video tool:
// the model Extensions › MCP › Built-in tools › Video recognition picks
// (videoSeer) watches a video and answers in text, for an agent that
// can't. Each call is /v1/chat/completions asked in process as the
// caller, the video a video_url part, so it goes to the model in its
// API's own shape (video_input.go) and is routed, masked, recorded and
// held to the caller's gateway key (reserveFor) as a chat is.

// VideoSeers are the models a provider that is on serves whose source
// says they take video (Entry.Inputs), as provider/model in the providers'
// order: what Video recognition may pick, the first its Automatic.
func VideoSeers() []string {
	var out []string
	for _, e := range provider.Served() {
		if e.Group == "" && e.Provider != nil && e.Provider.Ready() && !e.Provider.DecideOnly() && slices.Contains(e.Inputs, "video") && !slices.Contains(out, e.ID) {
			out = append(out, e.ID)
		}
	}
	return out
}

// AutoVideoSeer is the model Video recognition's Automatic watches with:
// the first of VideoSeers, "" for none.
func AutoVideoSeer() string {
	if ms := VideoSeers(); len(ms) > 0 {
		return ms[0]
	}
	return ""
}

// videoSeer is the model analyze_video watches with: the one Settings
// picks while a provider that is on serves it and it takes video, else
// Automatic's. None when it is off or no model takes video.
func videoSeer() (string, bool) {
	switch v := settings.Shared().VideoVision; v {
	case "off":
		return "", false
	case "":
	default:
		if VideoSeerMissingOf(v) == "" {
			return v, true
		}
	}
	m := AutoVideoSeer()
	return m, m != ""
}

// VideoSeerMissing is the model Video recognition picks when magpie can't
// serve it any more, so Automatic's watches in its place; "" when none is
// picked, it is off, or it is served.
func VideoSeerMissing() string { return VideoSeerMissingOf(settings.Shared().VideoVision) }

// VideoSeerMissingOf is v, a Video recognition pick, when no provider
// that is on serves it as a model that takes video.
func VideoSeerMissingOf(v string) string {
	if v == "" || v == "off" || slices.Contains(VideoSeers(), v) {
		return ""
	}
	return v
}

// videoMCPRun has the video watched by the model asked (one the calling
// gateway key may use) else videoSeer's, at the effort asked else the one
// picked in Settings, held to the key's limit: what the model said of
// it, or why nothing.
func (s *Server) videoMCPRun(r *http.Request, video, prompt, asked, effort string) (string, error) {
	tool := mcpserver.VideoVisionTool
	if video == "" {
		return "", mcpserver.Rejected(tool + " needs a video: a file path, an http(s) URL or a data URL")
	}
	model, ok := videoSeer()
	if asked != "" {
		var err error
		if model, err = seerFor(r, tool, asked, true); err != nil {
			return "", err
		}
		ok = true
	}
	if !ok {
		if settings.Shared().VideoVision == "off" {
			return "", mcpserver.SearchError("Video recognition is off in magpie: pick a model for it in Extensions → MCP → Built-in tools → Video recognition")
		}
		return "", mcpserver.SearchError("magpie has no model that watches videos: add a provider with one that takes video (Gemini, Qwen-VL, GLM-V, Doubao Seed), or pick one in Extensions → MCP → Built-in tools → Video recognition")
	}
	src, err := s.mcpVideoSrc(r, video)
	if err != nil {
		return "", err
	}
	system, ask := mcpserver.VideoSystem, "Describe this video."
	if prompt != "" {
		system, ask = mcpserver.VideoAskSystem, prompt
	}
	req := map[string]any{
		"model":  model,
		"stream": false,
		"messages": []any{
			map[string]any{"role": "system", "content": system},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "video_url", "video_url": map[string]any{"url": src}},
				map[string]any{"type": "text", "text": ask},
			}},
		},
	}
	// the level asked, else the one picked in Settings, fitted to the
	// model's own; none sent where neither is or its levels aren't known
	if effort == "" {
		effort = settings.Shared().VideoVisionEffort
	}
	if e := sideEffort(model, effort); e != "" {
		req["reasoning_effort"] = e
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	release, err := reserveFor(access.Caller(r.Context()), int64(len(src)+len(prompt)), "", limitClock())
	if err != nil {
		return "", err
	}
	defer release()
	rec := mcpserver.NewReplyRecorder()
	s.handle(provider.Chat)(rec, mcpserver.InProcess(r, r.Context(), http.MethodPost, "/v1/chat/completions", body))
	said, why := chatReplyText(rec.Code(), rec.Body.Bytes())
	if why != "" {
		if r.Context().Err() == nil {
			log.Printf("video MCP: %s", why)
		}
		return "", mcpserver.SearchError(fmt.Sprintf("magpie couldn't watch the video with %s: %s", model, why))
	}
	if said = strings.TrimSpace(said); said == "" {
		return "", mcpserver.SearchError(model + " said nothing of the video")
	}
	return said, nil
}

// chatReplyText is the text of a Chat Completions reply: a JSON answer's
// message, or a stream's deltas joined, which a vendor that streams
// whatever it is asked passes on; else why there is none.
func chatReplyText(code int, b []byte) (string, string) {
	type choice struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	}
	var out struct {
		Choices []choice `json:"choices"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if code < 300 && bytes.HasPrefix(bytes.TrimSpace(b), []byte("data:")) {
		var said strings.Builder
		for _, line := range bytes.Split(b, []byte("\n")) {
			data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
			var chunk struct {
				Choices []choice `json:"choices"`
			}
			if !ok || json.Unmarshal(bytes.TrimSpace(data), &chunk) != nil {
				continue
			}
			for _, c := range chunk.Choices {
				said.WriteString(c.Delta.Content)
			}
		}
		return said.String(), ""
	}
	json.Unmarshal(b, &out)
	if code >= 300 || len(out.Choices) == 0 {
		if out.Error.Message != "" {
			return "", out.Error.Message
		}
		return "", fmt.Sprintf("HTTP %d: %.200s", code, b)
	}
	return out.Choices[0].Message.Content, ""
}

// mcpVideoSrc is the video analyze_video was given, as a video_url part
// takes it: a URL as it is, for the model's vendor to fetch; a data URL of
// a video as it is; a file read into a data URL, only for an agent on this
// computer, as mcpImageSrc reads an image, or one sent to the router's
// upload URL (uploaded).
func (s *Server) mcpVideoSrc(r *http.Request, video string) (string, error) {
	tool := mcpserver.VideoVisionTool
	low := strings.ToLower(video)
	switch {
	case strings.HasPrefix(low, "data:"):
		if !strings.HasPrefix(low, "data:video/") || !strings.Contains(low[:min(len(low), 64)], ";base64,") {
			return "", mcpserver.Rejected(tool + " takes a data URL of a video in base64 (data:video/mp4;base64,...)")
		}
		if _, data, _ := strings.Cut(video, ","); base64.StdEncoding.DecodedLen(len(data)) > mcpserver.VideoFileMax+2 {
			return "", videoTooLarge("the data URL")
		}
		return video, nil
	case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"):
		return video, nil
	}
	if b, name, ctype, ok, err := s.uploaded(r, video, tool, mcpserver.VideoFileMax); ok {
		if err != nil {
			return "", err
		}
		return videoDataURL(b, name, ctype, video)
	}
	p := video
	if strings.HasPrefix(low, "file://") {
		p = video[len("file://"):]
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		return "", mcpserver.Rejected(tool + " takes an absolute file path (the gateway doesn't know your agent's working folder), an http(s) URL or a data URL: " + video + " is none of them")
	}
	if !local(r) {
		return "", mcpserver.Rejected(tool + " reads a file by its path only for an agent on the computer magpie runs on: from another computer, send the file with " + mcpserver.UploadTool + " (a tool of magpie's MCP router) and give its magpie-upload: reference, or give the video as an http(s) URL or a data URL (data:video/mp4;base64,...)")
	}
	f, err := os.Open(p)
	if err != nil {
		return "", mcpserver.Rejected(tool + " couldn't read " + p + ": " + err.Error())
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.IsDir() {
		return "", mcpserver.Rejected(p + " is a folder, not a video")
	} else if err == nil && st.Size() > mcpserver.VideoFileMax {
		return "", videoTooLarge(p)
	}
	b, err := io.ReadAll(io.LimitReader(f, mcpserver.VideoFileMax+1))
	if err != nil {
		return "", mcpserver.Rejected(tool + " couldn't read " + p + ": " + err.Error())
	}
	if len(b) > mcpserver.VideoFileMax {
		return "", videoTooLarge(p)
	}
	return videoDataURL(b, p, "", p)
}

// videoDataURL is video b as a data URL: of the type its name's extension
// says, else the one it was sent as, else the one its bytes read as;
// where names it in what is said.
func videoDataURL(b []byte, name, ctype, where string) (string, error) {
	mt, ok := mcpserver.VideoTypes[strings.ToLower(path.Ext(name))]
	if !ok && strings.HasPrefix(ctype, "video/") {
		mt, ok = ctype, true
	}
	if !ok {
		if mt, _, _ = strings.Cut(http.DetectContentType(b), ";"); !strings.HasPrefix(mt, "video/") {
			return "", mcpserver.Rejected(where + " isn't a video " + mcpserver.VideoVisionTool + " can watch (mp4, mov, webm, mpeg, avi, mkv…): it reads as " + mt)
		}
	}
	return "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(b), nil
}

func videoTooLarge(where string) error {
	return mcpserver.Rejected(fmt.Sprintf("%s is over %d MB: %s sends a video up to %d MB itself; give a larger one as an http(s) URL", where, mcpserver.VideoFileMax>>20, mcpserver.VideoVisionTool, mcpserver.VideoFileMax>>20))
}

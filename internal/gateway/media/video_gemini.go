package media

// The Gemini API makes videos with Gemini Omni at its Interactions API,
// which answers only once the video is made, the MP4 in the answer
// (aistudio.google.com/docs/omni and interactions-overview, read 12-11; its
// Veo was shut down on 2026-10-22):
//
//	POST <host>/v1beta/interactions
//	{"model": "gemini-omni-1.2-flash", "input": [{"type": "text", "text"},
//	  {"type": "image", "data": <base64>, "mime_type"}…],
//	 "response_format": {"type": "video", "aspect_ratio": "16:9"|"9:16",
//	  "resolution": "720p", "duration": "8s"}, "store": false}
//
// and its steps hold the video: a content item of type video, its data in
// base64. magpie asks in the background (geminiVideoJobs), so its own
// /v1/videos answers at once, as for any vendor, and keeps the video an
// hour, in memory: after a restart it is gone.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// isGeminiAPIHost is whether host is the Gemini API's. A var so tests can
// point a provider at a fake server.
var IsGeminiAPIHost = func(host string) bool { return host == "generativelanguage.googleapis.com" }

// geminiAPIRoot is the Gemini API p's key is for, at its v1beta.
func geminiAPIRoot(p provider.Provider) string {
	if root := hostRoot(p, IsGeminiAPIHost); root != "" {
		return root + "/v1beta"
	}
	return ""
}

// filmsGeminiAPI is whether p is a Gemini API key.
func filmsGeminiAPI(p provider.Provider) bool { return apiKeyVendor(p) && geminiAPIRoot(p) != "" }

// geminiVideoBody is f as the Interactions API takes it: the prompt and
// images as input items, the ratio, resolution and length as the video
// response's, and the caller's other fields as they came.
func geminiVideoBody(model string, f Filming) ([]byte, error) {
	if f.End != nil {
		return nil, errors.New("Gemini Omni takes no last frame: send a first frame or reference images")
	}
	input := []map[string]any{{"type": "text", "text": f.Prompt}}
	pics := f.References
	if f.Start != nil {
		pics = append([]Picture{*f.Start}, pics...)
	}
	for _, pic := range pics {
		if pic.URL != "" {
			return nil, errors.New("Gemini Omni takes images as their bytes: send each as a data URL")
		}
		input = append(input, map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(pic.Data), "mime_type": pic.Mime})
	}
	format := map[string]any{"type": "video"}
	size := strings.TrimSpace(f.Size)
	if a, b, ok := strings.Cut(size, ":"); ok {
		size = a + "x" + b
	}
	if r := AspectAmong(size, []string{"16:9", "9:16"}); r != "" {
		format["aspect_ratio"] = r
	}
	if r := pixelResolution(f.Size); r == "720p" || r == "1080p" {
		format["resolution"] = r
	}
	if f.Seconds != "" {
		n, err := strconv.Atoi(strings.TrimSpace(f.Seconds))
		if err != nil {
			return nil, fmt.Errorf("seconds %q isn't a whole number of seconds, as Gemini Omni takes", f.Seconds)
		}
		format["duration"] = strconv.Itoa(n) + "s"
	}
	req := map[string]any{"model": model, "input": input, "response_format": format, "store": false}
	for k, v := range f.Extra {
		switch k {
		case "aspect_ratio", "resolution", "duration":
			format[k] = v
		default:
			req[k] = v
		}
	}
	return json.Marshal(req)
}

// geminiVideoOf is the video an Interactions answer holds: the first
// content item of type video, wherever in its steps it is.
func geminiVideoOf(b []byte) (data []byte, mime string, err error) {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, "", err
	}
	var find func(any) map[string]any
	find = func(v any) map[string]any {
		switch v := v.(type) {
		case map[string]any:
			if v["type"] == "video" && v["data"] != nil {
				return v
			}
			for _, x := range v {
				if m := find(x); m != nil {
					return m
				}
			}
		case []any:
			for _, x := range v {
				if m := find(x); m != nil {
					return m
				}
			}
		}
		return nil
	}
	item := find(v)
	if item == nil {
		return nil, "", errors.New("its answer held no video")
	}
	s, _ := item["data"].(string)
	if data, err = base64.StdEncoding.DecodeString(s); err != nil {
		return nil, "", fmt.Errorf("the video's bytes aren't base64: %v", err)
	}
	mime, _ = item["mime_type"].(string)
	return data, mime, nil
}

// geminiVideoJob is a video magpie is asking the Gemini API for, or has
type geminiVideoJob struct {
	at    time.Time
	done  bool
	data  []byte
	mime  string
	model string
	err   string
}

// geminiVideoKept is how long a made video is kept for its caller.
const geminiVideoKept = time.Hour

// geminiVideoJobs are the videos being asked for, by their id here.
var geminiVideoJobs = struct {
	sync.Mutex
	m map[string]*geminiVideoJob
}{m: map[string]*geminiVideoJob{}}

// geminiVideoWithin is how long one video is waited for.
const geminiVideoWithin = 15 * time.Minute

// runGeminiVideo asks for model's video in the background, on what ctx
// carries (the model's proxy) but not its end, and is the id it is asked
// after by.
func runGeminiVideo(ctx context.Context, tr Transport, p provider.Provider, model string, f Filming) (string, error) {
	body, err := geminiVideoBody(model, f)
	if err != nil {
		return "", err
	}
	var b [12]byte
	rand.Read(b[:])
	id := "omni" + hex.EncodeToString(b[:])
	job := &geminiVideoJob{at: time.Now(), model: model}
	geminiVideoJobs.Lock()
	for k, j := range geminiVideoJobs.m {
		if time.Since(j.at) > geminiVideoKept {
			delete(geminiVideoJobs.m, k)
		}
	}
	geminiVideoJobs.m[id] = job
	geminiVideoJobs.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), geminiVideoWithin)
	go func() {
		defer cancel()
		answer, _, err := tr.Send(ctx, p, http.MethodPost, geminiAPIRoot(p)+"/interactions", "application/json", body, false, nil)
		var data []byte
		var mime string
		if err == nil {
			data, mime, err = geminiVideoOf(answer)
		}
		geminiVideoJobs.Lock()
		defer geminiVideoJobs.Unlock()
		job.done, job.data, job.mime = true, data, mime
		if err != nil {
			job.err = err.Error()
		}
	}()
	return id, nil
}

// geminiVideoStatus is how the video id is going, as magpie asks for it.
func geminiVideoStatus(id string) (VideoState, int, error) {
	var st VideoState
	geminiVideoJobs.Lock()
	defer geminiVideoJobs.Unlock()
	job, ok := geminiVideoJobs.m[id]
	if !ok || time.Since(job.at) > geminiVideoKept {
		return st, 404, errors.New("magpie no longer has this video: it keeps a Gemini Omni video an hour, and none across a restart")
	}
	st.Model = job.model
	switch {
	case !job.done:
		st.Status = "running"
	case job.err != "":
		st.Status, st.Error.Message = "failed", "Gemini API: "+job.err
	default:
		st.Status, st.Data, st.Mime = "succeeded", job.data, job.mime
	}
	return st, 200, nil
}

// geminiAPIVideos is a Gemini API key's Gemini Omni, asked for by magpie
// in the background (runGeminiVideo)
var geminiAPIVideos = VideoAPI{
	Name:   "Gemini API",
	Makes:  planVideomaker,
	Models: PlanModels,
	Run:    runGeminiVideo,
	Status: func(_ context.Context, _ Transport, _ provider.Provider, id string) (VideoState, int, error) {
		return geminiVideoStatus(id)
	},
}

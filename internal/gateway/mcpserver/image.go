package mcpserver

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// ImagePath is where the image generation MCP server is served.
const ImagePath = "/mcp/magpie/image"

// ImageFiles is where the images it made are served from.
const ImageFiles = ImagePath + "/files/"

// Under these keys of a tool result's _meta the image server tells a
// client that saves what it made (magpie tool) what its text tells an
// agent: the id to wait on with generation_result, and each file made, at
// its URL, and whether it is in the answer itself.
const (
	PendingMeta = "usemagpie.ai/pending"
	FilesMeta   = "usemagpie.ai/files"
)

// MadeFile is one file a tool result's FilesMeta names.
type MadeFile struct {
	URL    string `json:"url"`
	Inline bool   `json:"inline,omitempty"`
}

// WithMeta is res with v under its _meta's key k, beside what its _meta
// has already.
func WithMeta(res map[string]any, k string, v any) map[string]any {
	m, _ := res["_meta"].(map[string]any)
	if m == nil {
		m = map[string]any{}
		res["_meta"] = m
	}
	m[k] = v
	return res
}

// The tools Magpie Image and the image MCP server have.
const (
	GenerateImageTool    = "generate_image"
	GenerateVideoTool    = "generate_video"
	GenerationResultTool = "generation_result"
)

// ImageToolProps is generate_image's arguments: from says how each image
// it is given may be.
func ImageToolProps(from string) map[string]any {
	return map[string]any{
		"prompt":           map[string]any{"type": "string", "description": "What to draw, or how to change the reference images."},
		"size":             map[string]any{"type": "string", "description": "WIDTHxHEIGHT (1024x1024, 1536x1024, 1024x1536, 2048x1152…) or an aspect ratio (1:1, 2:3, 3:2, 3:4, 4:3, 4:5, 5:4, 9:16, 16:9, 21:9). A size the model doesn't draw at is drawn at the nearest it does; the answer says the pixels drawn. Default: the model's."},
		"n":                map[string]any{"type": "integer", "minimum": 1, "maximum": 4, "description": "How many images (default 1)."},
		"reference_images": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Images to edit or draw from, each " + from + "."},
		"quality":          map[string]any{"type": "string", "description": "low, medium, high, xhigh, max or auto, for models that take it (xhigh and max: GPT Image 2.5 and later)."},
		"complexity":       map[string]any{"type": "string", "description": "low, medium or high: how much detail GPT Image 2.6 and later put in (default high)."},
		"background":       map[string]any{"type": "string", "description": "transparent, opaque or auto, for models that take it."},
		"resolution":       map[string]any{"type": "string", "enum": []string{"1K", "2K", "4K", "auto"}, "description": "How large to draw: 1K, 2K or 4K on the long side, with size's aspect ratio (size 16:9 at 4K is 4096x2304), for models that take it; auto for the model's own. Default: the user's setting."},
		"output_format":    map[string]any{"type": "string", "enum": []string{"png", "jpeg", "webp"}, "description": "The image file's format, for models that take it (GPT Image, Seedream, MiniMax and models on OpenRouter); others give their own. jpeg and webp are smaller; only png and webp keep a transparent background."},
		"mask":             map[string]any{"type": "string", "description": "With reference_images, a PNG the size of the first one, transparent where it is to change and opaque where it stays, for models that edit a part (GPT Image); others refuse it, so say in the prompt what to change. It is " + from + "."},
		"seed":             map[string]any{"type": "integer", "description": "The same seed with the same prompt draws much the same image, for models that take one (Seedream, MiniMax, and FLUX, Qwen-Image and others on SiliconFlow or Together); others draw anew each time."},
		"negative_prompt":  map[string]any{"type": "string", "description": "What not to draw, for models that take one (FLUX, Qwen-Image and others on SiliconFlow or Together); for others say it in the prompt."},
	}
}

// VideoToolProps is generate_video's arguments: from says how each image
// it is given may be.
func VideoToolProps(from string) map[string]any {
	return map[string]any{
		"prompt":           map[string]any{"type": "string", "description": "What happens in the video: the subject, its motion, the camera."},
		"seconds":          map[string]any{"type": "integer", "minimum": 1, "maximum": 15, "description": "Length in whole seconds (1-15). Default: the model's (about 8)."},
		"size":             map[string]any{"type": "string", "description": "An aspect ratio (16:9, 9:16, 1:1, 4:3, 3:4, 3:2, 2:3) or WIDTHxHEIGHT (1280x720; its shorter side picks 480p, 720p or 1080p). Default: the model's."},
		"image":            map[string]any{"type": "string", "description": "An image to animate, the video's first frame: " + from + "."},
		"reference_images": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Images the video's subjects are drawn from, each " + from + "."},
		"last_frame":       map[string]any{"type": "string", "description": "With image, the frame the video ends on, for models that go from a first frame to a last one (Veo, Seedance, Wan, Kling…): " + from + "."},
		"negative_prompt":  map[string]any{"type": "string", "description": "What not to show, for models that take one (Veo, Wan, and models on SiliconFlow or Together); for others say it in the prompt."},
		"seed":             map[string]any{"type": "integer", "description": "The same seed with the same prompt makes much the same video, for models that take one; others make it anew each time."},
	}
}

// ResultToolProps is generation_result's arguments.
func ResultToolProps() map[string]any {
	return map[string]any{
		"id": map[string]any{"type": "string", "description": "The id " + GenerateImageTool + " or " + GenerateVideoTool + " answered with."},
	}
}

// ImageWithin is how long a call waits for its image or video before it
// answers with an id to wait on (generation_result), as Magpie Image's
// answerWithin: agents give a tool call as little as 30 s (#575).
var ImageWithin = 20 * time.Second

const (
	// ImageKeep is how long an image's file, and a job, is kept.
	ImageKeep = time.Hour
	// ImageFilesMost is how many bytes of images are kept at once; the
	// oldest go first.
	ImageFilesMost = 256 << 20
	// ImageInline is the largest image put in the answer itself.
	ImageInline = 5 << 20
	// ImageJobMost is how long a job may draw.
	ImageJobMost = 15 * time.Minute
)

const ImageFrom = "an http(s) URL, a data URL (data:image/png;base64,...) or a file sent with the MCP router's upload_file (magpie-upload:<id>); an absolute file path only for an agent on the computer magpie runs on"

// ImageStore is what the image server keeps between calls: the jobs
// still drawing or drawn within the hour, and the images they made.
type ImageStore struct {
	Mu      sync.Mutex
	Jobs    map[string]*ImageJob
	Files   map[string]*ImageFile
	Order   []string // files, oldest first
	Bytes   int
	Running sync.WaitGroup
	// secret signs each file's URL (ImageFileToken): made at the first
	// file, never written anywhere, so a restart, which loses the files,
	// loses the URLs with them
	Secret []byte
}

// ImageJob is one generate_image call's drawing: it goes on after the call
// that started it has answered.
type ImageJob struct {
	ID, Key string
	Started time.Time
	Done    chan struct{}
	Result  map[string]any // the tool result, once done
	// use is what the call that started it used, which a
	// generation_result's row names too
	Use *Use
}

type ImageFile struct {
	Path      string // the bytes, on disk: a kept image is never held in memory
	Size      int
	Mime, Key string
	Made      time.Time
	Mem       []byte // only when the file couldn't be written
}

// ImageFilesDir is the folder kept images are written to, emptied the first
// time it is used in a run (the store is lost at a restart, and so are its URLs).
var ImageFilesDir = sync.OnceValue(func() string {
	d := filepath.Join(settings.Dir(), "image-mcp")
	os.RemoveAll(d)
	return d
})

// ImageGenOff is generate_image's answer while image generation is off.
func ImageGenOff() (map[string]any, bool) {
	if settings.Shared().ImageGen != "off" {
		return nil, false
	}
	return ToolResult("Image generation is off in magpie: pick a model for it in Extensions → MCP → Built-in tools → Image generation", true), true
}

// VideoGenOff is generate_video's answer while video generation is off.
func VideoGenOff() (map[string]any, bool) {
	if settings.Shared().VideoGen != "off" {
		return nil, false
	}
	return ToolResult("Video generation is off in magpie: pick a model for it in Extensions → MCP → Built-in tools → Video generation", true), true
}

// Drop forgets the file name and removes its bytes; under st.mu.
func (st *ImageStore) Drop(name string) {
	f := st.Files[name]
	if f == nil {
		return
	}
	st.Bytes -= f.Size
	delete(st.Files, name)
	if f.Path != "" {
		os.Remove(f.Path)
	}
}

// ImageTokenParam is the query parameter of a file's URL that holds its
// token (ImageFileToken).
const ImageTokenParam = "t"

// ImageFileToken is what opens the file name, made for key, until exp
// (Unix seconds), without a header (dhanyqaz on Discord: a model hands a
// person the URL, and a browser sends no key): "<exp>.<HMAC-SHA256 of
// name, exp and key under the store's secret>". It names neither the key
// nor its id, only proves the gateway handed the URL out; a token for one
// file, key or expiry is no other's.
func ImageFileToken(secret []byte, name, key string, exp int64) string {
	m := hmac.New(sha256.New, secret)
	fmt.Fprintf(m, "magpie image file\x00%s\x00%d\x00%s", name, exp, key)
	return strconv.FormatInt(exp, 10) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// tokenOpens: r's token is the one the gateway made for f, named name,
// and it hasn't expired; under st.mu.
func (st *ImageStore) TokenOpens(r *http.Request, name string, f *ImageFile) bool {
	t := r.URL.Query().Get(ImageTokenParam)
	exp, _, ok := strings.Cut(t, ".")
	if !ok || st.Secret == nil {
		return false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() > n {
		return false
	}
	return hmac.Equal([]byte(t), []byte(ImageFileToken(st.Secret, name, f.Key, n)))
}

// InProcess is r, an MCP request, as a request of the gateway's own API at
// path with body, carrying r's caller (its key, its agent) under ctx.
func InProcess(r *http.Request, ctx context.Context, method, path string, body []byte) *http.Request {
	in := r.Clone(ctx)
	in.Method = method
	u := *r.URL
	u.Path, u.RawPath, u.RawQuery = path, "", ""
	in.URL = &u
	in.RequestURI = path
	in.Body, in.ContentLength = http.NoBody, 0
	if body != nil {
		in.Body, in.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		in.Header.Set("Content-Type", "application/json")
	} else {
		in.Header.Del("Content-Type")
	}
	in.Header.Del("Content-Encoding")
	in.Header.Del("Content-Length")
	// a reply that comes back compressed couldn't be read here
	in.Header.Del("Accept-Encoding")
	in.Header.Del("Mcp-Session-Id")
	return in
}

// NewReplyRecorder is a ReplyRecorder with its header to write.
func NewReplyRecorder() *ReplyRecorder { return &ReplyRecorder{header: http.Header{}} }

// ReplyRecorder takes what one of the gateway's handlers answers.
type ReplyRecorder struct {
	header http.Header
	status int
	Body   bytes.Buffer
}

func (w *ReplyRecorder) Header() http.Header { return w.header }

func (w *ReplyRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *ReplyRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.Body.Len()+len(b) > 512<<20 {
		return 0, errors.New("the reply is too large")
	}
	return w.Body.Write(b)
}

func (w *ReplyRecorder) Code() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// ImageSaid is the message of an error the gateway answered with, else the
// answer itself.
func ImageSaid(data []byte) string {
	var e struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error != nil && e.Error.Message != "" {
		return e.Error.Message
	}
	s := strings.TrimSpace(string(data))
	if len(s) > 500 {
		s = s[:500] + "…"
	}
	return s
}

func RandomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

package mcpserver

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// What magpie's own media tools share (image generation, image and video
// recognition, speech): a call that takes long goes on as a job after it
// has answered, and what a tool made is kept as a file for an hour.

// FilesPath is where the files magpie's own MCP servers made are served
// from: images and read-aloud audio, each at a URL with a token of its own.
const FilesPath = "/mcp/magpie/files/"

// JobWithin is how long a call waits for its job before it answers with
// an id to wait on (JobResultTool): agents give a tool call as little as
// 30 s (#575), and a call through the router 50 s (HubCallWait).
var JobWithin = 20 * time.Second

// JobPing is how often a call waiting for its job tells the agent it is
// still working (notifications/progress), when the agent asked to be told.
var JobPing = 5 * time.Second

const (
	// FileKeep is how long a file, and a finished job, is kept.
	FileKeep = time.Hour
	// JobMost is how long a job may run.
	JobMost = 15 * time.Minute
	// FileInline is the largest image put in the answer itself.
	FileInline = 5 << 20
	// JobsPerKey is how many jobs one gateway key runs at once, and
	// JobsMost how many run at once in all.
	JobsPerKey = 4
	JobsMost   = 16
)

// FilesMost is how many bytes of each kind of file are kept at once, the
// oldest of that kind going first: read-aloud audio doesn't push the
// images out.
var FilesMost = map[string]int{"image": 256 << 20, "audio": 128 << 20}

// JobResultTool waits for a job of the speech and vision servers; the
// image server's is GenerationResultTool. Either takes any job of the key.
const JobResultTool = "job_result"

// JobResultSpec is JobResultTool as tools/list gives it.
func JobResultSpec() map[string]any {
	return map[string]any{
		"name":  JobResultTool,
		"title": "Job result",
		"description": "Wait for a result a tool of this server said it is still working on, by the id it gave, and get it. " +
			"It answers within about " + strconv.Itoa(int(JobWithin/time.Second)) + " seconds: if it is still not ready, call this again with the same id (don't call the tool again).",
		"inputSchema":  map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string", "description": "The id the tool answered with."}}, "required": []string{"id"}},
		"outputSchema": MediaResultSchema,
		"annotations":  map[string]any{"readOnlyHint": true, "openWorldHint": false},
	}
}

// MediaStore is what magpie's own media tools keep between calls: the jobs
// running or finished within the hour, and the files they made.
type MediaStore struct {
	Mu      sync.Mutex
	Jobs    map[string]*MediaJob
	Files   map[string]*MediaFile
	Order   []string       // files, oldest first
	Bytes   map[string]int // the files' bytes, by kind
	Running sync.WaitGroup
	// secret signs each file's URL (FileToken): made at the first file,
	// never written anywhere, so a restart, which loses the files, loses
	// the URLs with them
	Secret []byte
}

// MediaJob is one call's work: it goes on after the call that started it
// has answered.
type MediaJob struct {
	ID, Key, Tool string
	Started       time.Time
	Done          chan struct{}
	// Result is the tool result once done, but for the images it puts in
	// the answer: Inline names their files, read again for each answer, so
	// a job kept for its hour holds no image in memory
	Result map[string]any
	Inline []string
	// Use is what the call that started it used, which a later answer's
	// row names too
	Use *Use
}

// MediaFile is one file a tool made, kept for an hour.
type MediaFile struct {
	Path      string // the bytes, on disk: a kept file is never held in memory
	Size      int
	Mime, Key string
	Kind      string // image or audio (FilesMost)
	Made      time.Time
	Mem       []byte // only when the file couldn't be written
}

// FilesDir is the folder kept files are written to, emptied the first
// time it is used in a run (the store is lost at a restart, and so are its
// URLs).
var FilesDir = sync.OnceValue(func() string {
	d := filepath.Join(settings.Dir(), "mcp-files")
	os.RemoveAll(d)
	// where the image server kept its files before
	os.RemoveAll(filepath.Join(settings.Dir(), "image-mcp"))
	return d
})

// Drop forgets the file name and removes its bytes; under st.Mu.
func (st *MediaStore) Drop(name string) {
	f := st.Files[name]
	if f == nil {
		return
	}
	st.Bytes[f.Kind] -= f.Size
	delete(st.Files, name)
	if f.Path != "" {
		os.Remove(f.Path)
	}
}

// FileTokenParam is the query parameter of a file's URL that holds its
// token (FileToken).
const FileTokenParam = "t"

// FileToken is what opens the file name, made for key, until exp (Unix
// seconds), without a header (dhanyqaz on Discord: a model hands a person
// the URL, and a browser sends no key): "<exp>.<HMAC-SHA256 of name, exp
// and key under the store's secret>". It names neither the key nor its
// id, only proves the gateway handed the URL out; a token for one file,
// key or expiry is no other's.
func FileToken(secret []byte, name, key string, exp int64) string {
	m := hmac.New(sha256.New, secret)
	fmt.Fprintf(m, "magpie file\x00%s\x00%d\x00%s", name, exp, key)
	return strconv.FormatInt(exp, 10) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// TokenOpens: r's token is the one the gateway made for f, named name,
// and it hasn't expired; under st.Mu.
func (st *MediaStore) TokenOpens(r *http.Request, name string, f *MediaFile) bool {
	t := r.URL.Query().Get(FileTokenParam)
	exp, _, ok := strings.Cut(t, ".")
	if !ok || st.Secret == nil {
		return false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() > n {
		return false
	}
	return hmac.Equal([]byte(t), []byte(FileToken(st.Secret, name, f.Key, n)))
}

// MediaResultSchema is the outputSchema of magpie's own media tools: what
// their results' structuredContent holds (Structured).
var MediaResultSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"status": map[string]any{"type": "string", "enum": []string{"done", "running", "failed"}, "description": "done, running (wait for it with the id), or failed"},
		"id":     map[string]any{"type": "string", "description": "While running: the id to wait on"},
		"text":   map[string]any{"type": "string", "description": "What the tool said: the transcript, the description, or what it made"},
		"files": map[string]any{"type": "array", "description": "The files it made, each at a URL kept for an hour", "items": map[string]any{
			"type":       "object",
			"properties": map[string]any{"url": map[string]any{"type": "string"}, "mimeType": map[string]any{"type": "string"}},
			"required":   []string{"url"},
		}},
	},
	"required": []string{"status"},
}

// Structured is res, a media tool's result, with its structuredContent
// (MediaResultSchema) made from what it says: failed when it is an error,
// running with its id while its job goes on (PendingMeta), else done; its
// text, and the files its FilesMeta names.
func Structured(res map[string]any) map[string]any {
	if res == nil {
		return nil
	}
	sc := map[string]any{"status": "done"}
	if e, _ := res["isError"].(bool); e {
		sc["status"] = "failed"
	}
	meta, _ := res["_meta"].(map[string]any)
	if id, ok := meta[PendingMeta].(string); ok {
		sc["status"], sc["id"] = "running", id
	}
	var text []string
	if parts, ok := res["content"].([]any); ok {
		for _, p := range parts {
			if m, ok := p.(map[string]any); ok && m["type"] == "text" {
				if t, ok := m["text"].(string); ok {
					text = append(text, t)
				}
			}
		}
	}
	if len(text) > 0 {
		sc["text"] = strings.Join(text, "\n")
	}
	if fs, ok := meta[FilesMeta].([]MadeFile); ok && len(fs) > 0 {
		files := make([]any, len(fs))
		for i, f := range fs {
			files[i] = map[string]any{"url": f.URL, "mimeType": f.Mime}
		}
		sc["files"] = files
	}
	out := make(map[string]any, len(res)+1)
	for k, v := range res {
		out[k] = v
	}
	out["structuredContent"] = sc
	return out
}

// LinksFrom is the protocol version from which a result may hold
// resource_link content: a client of an earlier one may not take it.
const LinksFrom = "2025-06-18"

// Links is whether r's client takes resource_link content: one that says
// a version from LinksFrom in its requests' MCP-Protocol-Version.
func Links(r *http.Request) bool {
	v := r.Header.Get("MCP-Protocol-Version")
	return v != "" && v >= LinksFrom
}

// ResourceLink is the resource_link content of a file made at url.
func ResourceLink(url, name, mime string, size int) map[string]any {
	l := map[string]any{"type": "resource_link", "uri": url, "name": name, "mimeType": mime}
	if size > 0 {
		l["size"] = size
	}
	return l
}

type listedAsKey struct{}

// WithListedAs is ctx for a call of a tool its agent knows by prefix and
// the tool's name: the router's <server>__.
func WithListedAs(ctx context.Context, prefix string) context.Context {
	return context.WithValue(ctx, listedAsKey{}, prefix)
}

// ListedAs is tool, another tool of the server ctx's call is of, as its
// agent knows it (WithListedAs).
func ListedAs(ctx context.Context, tool string) string {
	p, _ := ctx.Value(listedAsKey{}).(string)
	return p + tool
}

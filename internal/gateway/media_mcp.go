package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
)

// The jobs and files magpie's own media tools share (mcpserver.MediaStore):
// generate_image, analyze_image, analyze_video, speech_to_text and
// text_to_speech each run as a job, answered at once when it is done
// within mcpserver.JobWithin, else with an id the agent waits on with
// generation_result or job_result while the job goes on (a long recording
// took the router's whole 50 s and failed). What they make is kept on
// disk for an hour, at a URL with a token of its own (mcpserver.FilesPath).

// mediaDone is what a job ends with: its tool result, but for the images
// it puts in the answer, by the names of their kept files.
type mediaDone struct {
	res    map[string]any
	inline []string
}

// mediaRun runs work as a job of the call r is, tool its name, and is the
// answer: work's result when it is done within mcpserver.JobWithin, else
// the job's id to wait on with result (mediaAwait).
func (s *Server) mediaRun(r *http.Request, tool, result string, work func(r *http.Request) mediaDone) map[string]any {
	j, refused := s.mediaStart(r, tool, work)
	if refused != nil {
		return refused
	}
	return s.mediaAwait(r, j, result)
}

// mediaStart starts work as a job of r's caller: it runs on after r's call
// has answered, with r's caller (its key, its agent) but not its end, for
// mcpserver.JobMost at most. A key with mcpserver.JobsPerKey jobs running,
// or a gateway with mcpserver.JobsMost, starts none.
func (s *Server) mediaStart(r *http.Request, tool string, work func(r *http.Request) mediaDone) (*mcpserver.MediaJob, map[string]any) {
	key := access.Caller(r.Context()).KeyID
	st := &s.mediaStore
	j := &mcpserver.MediaJob{ID: "job_" + mcpserver.RandomHex(12), Key: key, Tool: tool, Started: time.Now(), Done: make(chan struct{}), Use: mcpserver.UseOf(r.Context())}
	if tool == mcpserver.GenerateImageTool {
		j.ID = "img_" + mcpserver.RandomHex(12)
	}
	st.Mu.Lock()
	if st.Jobs == nil {
		st.Jobs = map[string]*mcpserver.MediaJob{}
	}
	all, mine := 0, 0
	for _, o := range st.Jobs {
		select {
		case <-o.Done:
		default:
			all++
			if o.Key == key {
				mine++
			}
		}
	}
	if mine >= mcpserver.JobsPerKey || all >= mcpserver.JobsMost {
		st.Mu.Unlock()
		return nil, mcpserver.ToolResult(fmt.Sprintf("magpie is already working on %d jobs for this key (%d in all), the most it runs at once: wait for one to finish (%s or %s with its id), then try again.", mine, all, mcpserver.JobResultTool, mcpserver.GenerationResultTool), true)
	}
	st.Jobs[j.ID] = j
	st.Running.Add(1)
	st.Mu.Unlock()
	go func() {
		defer st.Running.Done()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), mcpserver.JobMost)
		d := work(r.WithContext(ctx))
		cancel()
		j.Result, j.Inline = d.res, d.inline
		close(j.Done)
		// a finished job is kept for its hour, then forgotten
		time.AfterFunc(mcpserver.FileKeep, func() {
			st.Mu.Lock()
			delete(st.Jobs, j.ID)
			st.Mu.Unlock()
		})
	}()
	return j, nil
}

// mediaPhrases say what a job of each tool is doing, for an answer given
// while it still is.
var mediaPhrases = map[string]string{
	mcpserver.GenerateImageTool: "The image is still being made",
	mcpserver.VisionTool:        "The image is still being looked at",
	mcpserver.VideoVisionTool:   "The video is still being watched",
	mcpserver.SpeechToTextTool:  "The audio is still being transcribed",
	mcpserver.TextToSpeechTool:  "The text is still being read aloud",
}

// mediaAwait waits up to mcpserver.JobWithin for j and is its answer, or,
// still running, its id to wait on with result, the tool as r's agent
// knows it (mcpserver.ListedAs). An agent that asked for its call's
// progress is told every mcpserver.JobPing that the job goes on.
func (s *Server) mediaAwait(r *http.Request, j *mcpserver.MediaJob, result string) map[string]any {
	limit := time.NewTimer(mcpserver.JobWithin)
	defer limit.Stop()
	ping := time.NewTicker(mcpserver.JobPing)
	defer ping.Stop()
	note, progress := mcpserver.HubNoteOf(r.Context())
	phrase := mediaPhrases[j.Tool]
	if phrase == "" {
		phrase = "It is still being worked on"
	}
	for pings := 1; ; {
		select {
		case <-j.Done:
			mcpserver.UseOf(r.Context()).From(j.Use)
			return s.mediaAnswer(j)
		case <-ping.C:
			if progress {
				// progress grows with each notification, as MCP asks;
				// how long it has taken is in the message
				p, _ := json.Marshal(map[string]any{"progress": pings, "message": fmt.Sprintf("%s (%d s so far)", phrase, int(time.Since(j.Started)/time.Second))})
				note("notifications/progress", p)
				pings++
			}
			continue
		case <-limit.C:
		case <-r.Context().Done():
		}
		return mcpserver.WithMeta(mcpserver.ToolResult(fmt.Sprintf("%s (%d s so far; it can take a few minutes). It goes on without this call. "+
			"Don't ask for it again: call %s with id %q to wait for it and get it.\n", phrase, int(time.Since(j.Started)/time.Second), mcpserver.ListedAs(r.Context(), result), j.ID), false), mcpserver.PendingMeta, j.ID)
	}
}

// mediaAnswer is j's result, done, with the images it puts in the answer
// read from their files again: one gone since (more were made, or its
// hour is up) is only at its URL.
func (s *Server) mediaAnswer(j *mcpserver.MediaJob) map[string]any {
	if len(j.Inline) == 0 {
		return j.Result
	}
	res := make(map[string]any, len(j.Result))
	for k, v := range j.Result {
		res[k] = v
	}
	content, _ := j.Result["content"].([]any)
	content = append([]any(nil), content...)
	for _, name := range j.Inline {
		b, mt, ok := s.mediaFile(name)
		if !ok {
			continue
		}
		content = append(content, map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(b), "mimeType": mt})
	}
	res["content"] = content
	return res
}

// mediaFile is the bytes of the kept file name, and its type.
func (s *Server) mediaFile(name string) ([]byte, string, bool) {
	st := &s.mediaStore
	st.Mu.Lock()
	f := st.Files[name]
	st.Mu.Unlock()
	if f == nil {
		return nil, "", false
	}
	if f.Path == "" {
		return f.Mem, f.Mime, true
	}
	b, err := os.ReadFile(f.Path)
	return b, f.Mime, err == nil
}

// mediaResult is the answer of result (generation_result, job_result) for
// id: a video's, by its own id, or a job of the same key's.
func (s *Server) mediaResult(r *http.Request, id, result string) map[string]any {
	if id == "" {
		return mcpserver.Reject(result + " needs the id the tool answered with")
	}
	if strings.HasPrefix(id, "video_") {
		return s.imageMCPVideo(r, id)
	}
	st := &s.mediaStore
	st.Mu.Lock()
	j := st.Jobs[id]
	st.Mu.Unlock()
	if j == nil || j.Key != access.Caller(r.Context()).KeyID {
		return mcpserver.Reject(fmt.Sprintf("no job is %q (magpie may have been restarted, or it finished over an hour ago): call the tool again", id))
	}
	return s.mediaAwait(r, j, result)
}

// mediaShape is res, a media tool's result, as r's client is answered:
// with its structuredContent (mcpserver.Structured), and each file it made
// as resource_link content too, for a client of a version that takes it.
func mediaShape(r *http.Request, res map[string]any) map[string]any {
	res = mcpserver.Structured(res)
	meta, _ := res["_meta"].(map[string]any)
	files, _ := meta[mcpserver.FilesMeta].([]mcpserver.MadeFile)
	if len(files) == 0 || !mcpserver.Links(r) {
		return res
	}
	content, _ := res["content"].([]any)
	content = append([]any(nil), content...)
	for _, f := range files {
		name := path.Base(strings.SplitN(f.URL, "?", 2)[0])
		content = append(content, mcpserver.ResourceLink(f.URL, name, f.Mime, 0))
	}
	res["content"] = content
	return res
}

// mediaKeep keeps b, a file of kind (image, audio) of type mt made for
// key, for an hour, and is its URL's name with the token that opens it
// (?t=, mcpserver.FileToken). The oldest files of its kind go while the
// kind holds more than mcpserver.FilesMost.
func (s *Server) mediaKeep(b []byte, mt, key, kind string) (name, at string) {
	st := &s.mediaStore
	name = mcpserver.RandomHex(16) + extOf(mt)
	made := time.Now()
	st.Mu.Lock()
	defer st.Mu.Unlock()
	if st.Files == nil {
		st.Files, st.Bytes = map[string]*mcpserver.MediaFile{}, map[string]int{}
	}
	if st.Secret == nil {
		st.Secret = make([]byte, 32)
		rand.Read(st.Secret)
	}
	// on disk: files held for an hour in memory were up to 256 MB of the
	// process's, for as long as no new one pushed them out
	dir := mcpserver.FilesDir()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil || os.WriteFile(p, b, 0o600) != nil {
		p = ""
	}
	f := &mcpserver.MediaFile{Path: p, Size: len(b), Mime: mt, Key: key, Kind: kind, Made: made}
	if p == "" {
		f.Mem = b
	}
	st.Files[name] = f
	st.Order = append(st.Order, name)
	st.Bytes[kind] += len(b)
	kept := st.Order[:0]
	for _, n := range st.Order {
		o := st.Files[n]
		if o == nil {
			continue
		}
		if n != name && (time.Since(o.Made) > mcpserver.FileKeep || o.Kind == kind && st.Bytes[kind] > mcpserver.FilesMost[kind]) {
			st.Drop(n)
			continue
		}
		kept = append(kept, n)
	}
	st.Order = kept
	// and gone at its hour even when no file follows it
	time.AfterFunc(mcpserver.FileKeep+time.Minute, func() {
		st.Mu.Lock()
		defer st.Mu.Unlock()
		if st.Files[name] != nil {
			st.Drop(name)
			for i, n := range st.Order {
				if n == name {
					st.Order = append(st.Order[:i], st.Order[i+1:]...)
					break
				}
			}
		}
	})
	return name, name + "?" + mcpserver.FileTokenParam + "=" + mcpserver.FileToken(st.Secret, name, key, made.Add(mcpserver.FileKeep).Unix())
}

// fileTokenAsked: r is a GET or HEAD of one of the kept files with a token
// and no key, which lanGuard lets through to mediaServeFile for it to
// judge the token; anything else is judged as every request is.
func fileTokenAsked(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead || r.URL.RawPath != "" {
		return false
	}
	name, ok := strings.CutPrefix(r.URL.Path, mcpserver.FilesPath)
	return ok && name != "" && !strings.Contains(name, "/") && r.URL.Query().Get(mcpserver.FileTokenParam) != "" && len(callerKeys(r)) == 0
}

// mediaServeFile serves a file a tool made: to the key that had it made,
// guarded as the servers are, or to whoever has the URL it was handed out
// at, with its token, within the hour. The token is the only thing that
// lets a request without that key in: the allow list, sharing and a web
// page's Origin are judged as for every request.
func (s *Server) mediaServeFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "GET a file here", http.StatusMethodNotAllowed)
		return
	}
	name := r.PathValue("name")
	st := &s.mediaStore
	st.Mu.Lock()
	f := st.Files[name]
	if f != nil && time.Since(f.Made) > mcpserver.FileKeep {
		f = nil
	}
	tokened := f != nil && st.TokenOpens(r, name, f)
	st.Mu.Unlock()
	// the key that had it made is still on: revoking a key takes its
	// links with it (read outside the store's lock: it reads a file)
	tokened = tokened && (f.Key == "" || access.On(f.Key))
	if !local(r) && !sharedWith(r) && !(tokened && remoteKeyed()) {
		if remoteKeyed() && len(callerKeys(r)) == 0 {
			// lanGuard let a token through that opens nothing: refused
			// as a request without a key is
			writeError(w, provider.Chat, http.StatusUnauthorized, refusedKey(""))
			return
		}
		http.Error(w, "magpie's files are served to another machine only when magpie is shared on the local network and the request carries a gateway key (Authorization: Bearer <key>) or the link's own token", http.StatusForbidden)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !corsAllowed(o) {
		http.Error(w, "magpie's files are served to agents, not web pages", http.StatusForbidden)
		return
	}
	// another key's file is as good as none: its name says nothing
	if f == nil || !tokened && f.Key != access.Caller(r.Context()).KeyID {
		http.Error(w, "no such file: files are kept for an hour, and only for the key that had them made or the link they were handed out at", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", f.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if strings.HasPrefix(f.Mime, "image/svg") {
		// a vendor's SVG opened on its own runs nothing: script in it
		// would be on the gateway's own origin, which a local page may
		// ask without a key (as the GUI's SVG icons are served)
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	// ranges, which a player asks audio and video in
	if f.Path == "" {
		http.ServeContent(w, r, "", f.Made, bytes.NewReader(f.Mem))
		return
	}
	file, err := os.Open(f.Path)
	if err != nil {
		http.Error(w, "no such file", http.StatusNotFound)
		return
	}
	defer file.Close()
	http.ServeContent(w, r, "", f.Made, file)
}

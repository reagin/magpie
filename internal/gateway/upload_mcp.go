package gateway

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/settings"
)

// The router's upload_file (mcpserver/upload.go): an upload URL for an
// agent on another computer, whose file magpie's tools then read by its
// reference (uploaded), as they read a file on this computer.

// uploadStore is the upload URLs handed out and the files sent to them.
type uploadStore struct {
	mu    sync.Mutex
	files map[string]*uploadSlot
	bytes int64 // of the files on disk
}

// uploadSlot is one upload URL, and its file once sent: for the key it was
// handed to, within mcpserver.UploadKeep.
type uploadSlot struct {
	key, token string
	name, mime string // as the agent named it, and as it was sent
	made       time.Time
	taking     bool   // a file is being sent to it
	path       string // the file, once sent
	size       int64
}

// uploadsMost is how much the uploaded files may take on disk at once.
const uploadsMost = 1 << 30

// uploadsDir is the folder uploaded files are written to, emptied the
// first time it is used in a run, as the store is lost at a restart.
var uploadsDir = sync.OnceValue(func() string {
	d := filepath.Join(settings.Dir(), "mcp-uploads")
	os.RemoveAll(d)
	return d
})

// drop forgets upload id and removes its file; under st.mu.
func (st *uploadStore) drop(id string) {
	f := st.files[id]
	if f == nil {
		return
	}
	delete(st.files, id)
	if f.path != "" {
		st.bytes -= f.size
		os.Remove(f.path)
	}
}

// uploadMCPCall is upload_file: an upload URL for r's caller, and how to
// send the file to it.
func (s *Server) uploadMCPCall(r *http.Request, raw json.RawMessage) map[string]any {
	var a struct {
		Name string `json:"name"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return mcpserver.Reject("invalid arguments: " + err.Error())
		}
	}
	name := filepath.Base(strings.TrimSpace(a.Name))
	if name == "." || name == string(filepath.Separator) {
		name = ""
	}
	id, token := mcpserver.RandomHex(16), mcpserver.RandomHex(16)
	st := &s.uploads
	st.mu.Lock()
	if st.files == nil {
		st.files = map[string]*uploadSlot{}
	}
	st.files[id] = &uploadSlot{key: access.Caller(r.Context()).KeyID, token: token, name: name, made: time.Now()}
	st.mu.Unlock()
	time.AfterFunc(mcpserver.UploadKeep+time.Minute, func() {
		st.mu.Lock()
		defer st.mu.Unlock()
		st.drop(id)
	})
	at := imageMCPBase(r) + mcpserver.UploadPath + id + "?" + mcpserver.UploadTokenParam + "=" + token
	ref := mcpserver.UploadRef + id
	text := fmt.Sprintf("Send the file from the computer it is on, within an hour (up to %d MB):\n\ncurl -sS --fail-with-body -T '<path to the file>' '%s'\n\n"+
		"Then give magpie's tools %s in place of the file's path. The URL takes one file; call %s again for another.\n", mcpserver.UploadMax>>20, at, ref, mcpserver.UploadTool)
	res := mcpserver.ToolResult(text, false)
	res["structuredContent"] = map[string]any{"upload_url": at, "file": ref, "expires_in": int(mcpserver.UploadKeep / time.Second)}
	return res
}

// uploadTokenAsked: r sends a file to an upload URL, with its token and no
// key, which lanGuard lets through to uploadMCPFile for it to judge the
// token; anything else is judged as every request is.
func uploadTokenAsked(r *http.Request) bool {
	if r.Method != http.MethodPut && r.Method != http.MethodPost || r.URL.RawPath != "" {
		return false
	}
	id, ok := strings.CutPrefix(r.URL.Path, mcpserver.UploadPath)
	return ok && id != "" && !strings.Contains(id, "/") && r.URL.Query().Get(mcpserver.UploadTokenParam) != "" && len(callerKeys(r)) == 0
}

// uploadMCPFile takes the file sent to an upload URL: once, within its
// hour, with its token, which is all that lets a request without a key in.
func (s *Server) uploadMCPFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		w.Header().Set("Allow", "PUT, POST")
		http.Error(w, "send the file here with PUT (curl -T <file> '<url>')", http.StatusMethodNotAllowed)
		return
	}
	if !local(r) && !sharedWith(r) && !remoteKeyed() {
		http.Error(w, "magpie takes files from another machine only while it is shared on the network", http.StatusForbidden)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !corsAllowed(o) {
		http.Error(w, "magpie's upload URLs take files from agents, not web pages", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	token := r.URL.Query().Get(mcpserver.UploadTokenParam)
	st := &s.uploads
	st.mu.Lock()
	f := st.files[id]
	ok := f != nil && !f.taking && f.path == "" && time.Since(f.made) <= mcpserver.UploadKeep && subtle.ConstantTimeCompare([]byte(token), []byte(f.token)) == 1
	if ok {
		f.taking = true
	}
	st.mu.Unlock()
	// revoking the key it was handed to takes its URL with it (read
	// outside the store's lock: it reads a file)
	if ok && f.key != "" && !access.On(f.key) {
		st.mu.Lock()
		f.taking, ok = false, false
		st.mu.Unlock()
	}
	if !ok {
		http.Error(w, "no such upload URL: each takes one file within an hour of "+mcpserver.UploadTool+" handing it out; call it again for another", http.StatusNotFound)
		return
	}
	path, n, err := s.takeUpload(w, r, id)
	st.mu.Lock()
	defer st.mu.Unlock()
	f.taking = false
	if err == nil && st.files[id] != f {
		// gone at its hour while it was being sent
		os.Remove(path)
		err = errors.New("the upload URL expired while the file was being sent")
	}
	if err == nil && st.bytes+n > uploadsMost {
		os.Remove(path)
		err = fmt.Errorf("magpie holds %d MB of uploaded files already: send it again once some are an hour old", st.bytes>>20)
	}
	if err != nil {
		code := http.StatusInternalServerError
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			code = http.StatusRequestEntityTooLarge
			err = fmt.Errorf("the file is over %d MB, the most an upload URL takes", mcpserver.UploadMax>>20)
		}
		http.Error(w, err.Error(), code)
		return
	}
	f.path, f.size, st.bytes = path, n, st.bytes+n
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "" && ct != "application/octet-stream" && !strings.HasPrefix(ct, "application/x-www-form") {
		f.mime = ct
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": mcpserver.UploadRef + id, "size": n})
}

// takeUpload writes r's body, the file sent to upload id, to disk: its
// path and size.
func (s *Server) takeUpload(w http.ResponseWriter, r *http.Request, id string) (string, int64, error) {
	if r.ContentLength > mcpserver.UploadMax {
		return "", 0, &http.MaxBytesError{Limit: mcpserver.UploadMax}
	}
	dir := uploadsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	path := filepath.Join(dir, id)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(out, http.MaxBytesReader(w, r.Body, mcpserver.UploadMax))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n == 0 {
		err = errors.New("the file sent is empty")
	}
	if err != nil {
		os.Remove(path)
		return "", 0, err
	}
	return path, n, nil
}

// uploaded is the file ref names, when ref is an upload reference
// (mcpserver.UploadRef): its bytes, up to most, its name and the type it
// was sent as, for r's caller alone; ok is false for any other ref.
func (s *Server) uploaded(r *http.Request, ref, tool string, most int64) (b []byte, name, ctype string, ok bool, err error) {
	id, ok := strings.CutPrefix(strings.TrimSpace(ref), mcpserver.UploadRef)
	if !ok {
		return nil, "", "", false, nil
	}
	st := &s.uploads
	st.mu.Lock()
	f := st.files[id]
	if f != nil && (f.key != access.Caller(r.Context()).KeyID || time.Since(f.made) > mcpserver.UploadKeep) {
		f = nil
	}
	var path string
	var size int64
	if f != nil {
		path, size, name, ctype = f.path, f.size, f.name, f.mime
	}
	st.mu.Unlock()
	switch {
	case f == nil:
		return nil, "", "", true, mcpserver.Rejected(tool + " has no file " + ref + ": a file is kept for an hour, for the key that called " + mcpserver.UploadTool + "; call it again and send the file")
	case path == "":
		return nil, "", "", true, mcpserver.Rejected("no file was sent for " + ref + " yet: send it with the curl command " + mcpserver.UploadTool + " gave, then call " + tool + " again")
	case size > most:
		return nil, "", "", true, mcpserver.Rejected(fmt.Sprintf("%s is %d MB: %s reads a file up to %d MB", ref, size>>20, tool, most>>20))
	}
	b, err = os.ReadFile(path)
	if err != nil {
		return nil, "", "", true, mcpserver.SearchError(tool + " couldn't read " + ref + ": " + err.Error())
	}
	return b, name, ctype, true, nil
}

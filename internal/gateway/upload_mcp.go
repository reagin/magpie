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

// upload_file (mcpserver/upload.go): an upload URL for an agent on
// another computer, whose file magpie's tools then read by its reference
// (uploaded), as they read a file on this computer. The router gives it,
// and so do magpie's own servers whose tools read a file.

// uploadStore is the upload URLs handed out and the files sent to them.
type uploadStore struct {
	mu    sync.Mutex
	files map[string]*uploadSlot
	// bytes is what the files on disk take, and the room held for those
	// being sent (uploadMCPFile), so files sent at once can't pass
	// uploadsMost between them
	bytes int64
}

// uploadSlot is one upload URL, and its file once sent: for the key it was
// handed to, until until.
type uploadSlot struct {
	key, token string
	name, mime string // as the agent named it, and as it was sent
	// until is when the URL stops taking its file, and, once one is sent,
	// when the file is removed: mcpserver.UploadKeep after each
	until  time.Time
	timer  *time.Timer // drops the slot at until
	taking bool        // a file is being sent to it
	path   string      // the file, once sent
	size   int64
}

// uploadsMost is how much the uploaded files may take on disk at once.
const uploadsMost = 1 << 30

// uploadsOpen is how many upload URLs one key may hold that no file has
// been sent to yet: each holds a little memory and a timer until its
// hour is out, and an agent needs a few at a time.
const uploadsOpen = 16

// uploadsDir is the folder uploaded files are written to.
func uploadsDir() string { return filepath.Join(settings.Dir(), "mcp-uploads") }

// clearUploads empties uploadsDir once a run, as the server starts (New):
// the store of a run before is gone, and so are the files it held.
var clearUploads = sync.OnceFunc(func() { os.RemoveAll(uploadsDir()) })

// drop forgets upload id and removes its file; under st.mu.
func (st *uploadStore) drop(id string) {
	f := st.files[id]
	if f == nil {
		return
	}
	delete(st.files, id)
	f.timer.Stop()
	if f.path != "" {
		st.bytes -= f.size
		os.Remove(f.path)
	}
}

// lapse drops upload f at its time: not while a file is being sent to
// it, which uploadMCPFile then judges.
func (st *uploadStore) lapse(id string, f *uploadSlot) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.files[id] != f || f.taking || time.Now().Before(f.until) {
		return
	}
	st.drop(id)
}

// uploadMCPCall is upload_file: an upload URL for r's caller, and how to
// send the file to it.
func (s *Server) uploadMCPCall(r *http.Request, raw json.RawMessage) map[string]any {
	var a struct {
		Name string `json:"name"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return mcpserver.BadArgs(err)
		}
	}
	name := filepath.Base(strings.TrimSpace(a.Name))
	if name == "." || name == string(filepath.Separator) {
		name = ""
	}
	key := access.Caller(r.Context()).KeyID
	id, token := mcpserver.RandomHex(16), mcpserver.RandomHex(16)
	st := &s.uploads
	st.mu.Lock()
	if st.files == nil {
		st.files = map[string]*uploadSlot{}
	}
	open, now := 0, time.Now()
	for id, f := range st.files {
		switch {
		case !f.taking && now.After(f.until):
			// its timer is due
			st.drop(id)
		case f.key == key && f.path == "":
			open++
		}
	}
	if open >= uploadsOpen {
		st.mu.Unlock()
		return mcpserver.Reject(fmt.Sprintf("this key holds %d upload URLs that no file has been sent to yet, the most it may: send files to them, or call %s again once they lapse, an hour after each was handed out", open, mcpserver.UploadTool))
	}
	f := &uploadSlot{key: key, token: token, name: name, until: time.Now().Add(mcpserver.UploadKeep)}
	f.timer = time.AfterFunc(mcpserver.UploadKeep, func() { st.lapse(id, f) })
	st.files[id] = f
	st.mu.Unlock()
	at := imageMCPBase(r) + mcpserver.UploadPath + id + "?" + mcpserver.UploadTokenParam + "=" + token
	ref := mcpserver.UploadRef + id
	text := fmt.Sprintf("Send the file from the computer it is on, within an hour (%s):\n\ncurl -sS --fail-with-body -T '<path to the file>' '%s'\n\n"+
		"Then give magpie's tools %s in place of the file's path; the file is kept for an hour after it is sent. The URL takes one file; call %s again for another.\n", mcpserver.UploadLimits(), at, ref, mcpserver.UploadTool)
	res := mcpserver.ToolResult(text, false)
	res["structuredContent"] = map[string]any{"upload_url": at, "file": ref, "expires_in": int(mcpserver.UploadKeep / time.Second)}
	return res
}

// withUploads is tools, a server's tools/list, with upload_file beside
// them for a caller on another computer when one of them reads a file:
// that caller can't give one by its path.
func withUploads(r *http.Request, tools []any) []any {
	if local(r) || !mcpserver.ReadsFiles(tools) {
		return tools
	}
	return append(tools, mcpserver.UploadSpec(""))
}

// uploadsCall is whether a tools/call of name on a server whose tools are
// tools is upload_file, which that server gives r's caller (withUploads).
func uploadsCall(r *http.Request, name string, tools []any) bool {
	return name == mcpserver.UploadTool && !local(r) && mcpserver.ReadsFiles(tools)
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
// What the sender can mend is a 4xx: a file too large (413), an empty one
// (400), no such URL or one used or lapsed (404), no room for it now (507).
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
	if r.ContentLength > mcpserver.UploadMax {
		w.Header().Set("Connection", "close")
		http.Error(w, fmt.Sprintf("the file is over %d MB, the most an upload URL takes", mcpserver.UploadMax>>20), http.StatusRequestEntityTooLarge)
		return
	}
	// the room it may take, held while it is sent
	hold := r.ContentLength
	if hold <= 0 {
		hold = mcpserver.UploadMax
	}
	id := r.PathValue("id")
	token := r.URL.Query().Get(mcpserver.UploadTokenParam)
	st := &s.uploads
	st.mu.Lock()
	f := st.files[id]
	ok := f != nil && !f.taking && f.path == "" && time.Now().Before(f.until) && subtle.ConstantTimeCompare([]byte(token), []byte(f.token)) == 1
	full := ok && st.bytes+hold > uploadsMost
	if ok && !full {
		f.taking = true
		st.bytes += hold
	}
	held := st.bytes
	st.mu.Unlock()
	if !ok {
		http.Error(w, "no such upload URL: each takes one file within an hour of "+mcpserver.UploadTool+" handing it out; call it again for another", http.StatusNotFound)
		return
	}
	if full {
		http.Error(w, fmt.Sprintf("magpie holds %d MB of uploaded files already: send it again once some are an hour old", held>>20), http.StatusInsufficientStorage)
		return
	}
	// revoking the key it was handed to takes its URL with it (read
	// outside the store's lock: it reads a file)
	if f.key != "" && !access.On(f.key) {
		st.mu.Lock()
		f.taking, st.bytes = false, st.bytes-hold
		st.drop(id)
		st.mu.Unlock()
		http.Error(w, "no such upload URL: the gateway key it was handed to is off", http.StatusNotFound)
		return
	}
	path, n, err := s.takeUpload(w, r, id)
	st.mu.Lock()
	defer st.mu.Unlock()
	f.taking, st.bytes = false, st.bytes-hold
	if st.files[id] != f {
		// the store was let go of while it was being sent
		if err == nil {
			os.Remove(path)
		}
		http.Error(w, "the upload URL was dropped while the file was being sent: call "+mcpserver.UploadTool+" again", http.StatusGone)
		return
	}
	if err != nil {
		code := http.StatusInternalServerError
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			code = http.StatusRequestEntityTooLarge
			err = fmt.Errorf("the file is over %d MB, the most an upload URL takes", mcpserver.UploadMax>>20)
		case errors.Is(err, errUploadEmpty):
			code = http.StatusBadRequest
		}
		if time.Now().After(f.until) {
			// its hour ran out while it was being sent, and nothing came
			st.drop(id)
		}
		http.Error(w, err.Error(), code)
		return
	}
	// a file sent is kept its hour from now, however late in the URL's
	// hour it came
	f.path, f.size, st.bytes = path, n, st.bytes+n
	f.until = time.Now().Add(mcpserver.UploadKeep)
	f.timer.Reset(mcpserver.UploadKeep)
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "" && ct != "application/octet-stream" && !strings.HasPrefix(ct, "application/x-www-form") {
		f.mime = ct
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": mcpserver.UploadRef + id, "size": n})
}

// errUploadEmpty is a file sent to an upload URL with no bytes.
var errUploadEmpty = errors.New("the file sent is empty")

// takeUpload writes r's body, the file sent to upload id, to disk: its
// path and size.
func (s *Server) takeUpload(w http.ResponseWriter, r *http.Request, id string) (string, int64, error) {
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
		err = errUploadEmpty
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
	if f != nil && (f.key != access.Caller(r.Context()).KeyID || time.Now().After(f.until)) {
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

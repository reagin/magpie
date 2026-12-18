package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// An agent on another computer can't give magpie's tools a file by its
// path: the router hands it an upload URL its computer sends the file to,
// with no key, once, and the tools read the file by its reference, for
// that agent's key alone.
func TestUploadFileForAnotherComputer(t *testing.T) {
	s, _ := easeled(t)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	t.Cleanup(s.mediaStore.Running.Wait)
	h := lanGuard(s.Handler())
	keys, secrets := newCaller(t, "Laptop", "Phone")
	const there = "192.0.2.7:4000"
	call := func(addr string, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, mcpserver.HubAll, strings.NewReader(body))
		r.RemoteAddr, r.Host = addr, "127.0.0.1:3425"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	listed := func(addr string, hdr ...string) bool {
		w := call(addr, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, hdr...)
		return strings.Contains(w.Body.String(), `"`+mcpserver.UploadTool+`"`)
	}
	if !listed(there, "Authorization", "Bearer "+secrets[0]) {
		t.Fatal("upload_file isn't listed for an agent on another computer")
	}
	if listed("127.0.0.1:5000") {
		t.Fatal("upload_file is listed for an agent on this computer, which gives a path")
	}

	w := call(there, imageToolCall(mcpserver.UploadTool, map[string]any{"name": "pic.png"}), "Authorization", "Bearer "+secrets[0])
	var m struct {
		Result struct {
			Structured struct {
				UploadURL string `json:"upload_url"`
				File      string `json:"file"`
			} `json:"structuredContent"`
			IsError bool
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m.Result.IsError || m.Result.Structured.UploadURL == "" {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	at, ref := m.Result.Structured.UploadURL, m.Result.Structured.File
	if strings.Contains(at, secrets[0]) || !strings.HasPrefix(ref, mcpserver.UploadRef) {
		t.Fatalf("upload URL %s, file %s", at, ref)
	}
	put := func(u string, body []byte) int {
		pu, _ := url.Parse(u)
		r := httptest.NewRequest(http.MethodPut, pu.RequestURI(), bytes.NewReader(body))
		r.RemoteAddr, r.Host = there, "127.0.0.1:3425"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := put(strings.Replace(at, "t=", "t=0", 1), pngBytes); c != http.StatusNotFound {
		t.Fatalf("a wrong token: %d", c)
	}
	if c := put(at, pngBytes); c != http.StatusOK {
		t.Fatalf("sent with no key: %d", c)
	}
	if c := put(at, pngBytes); c != http.StatusNotFound {
		t.Fatalf("sent again to the same URL: %d", c)
	}

	as := func(k access.Key) *http.Request {
		r := httptest.NewRequest(http.MethodPost, mcpserver.VisionPath, nil)
		r.RemoteAddr = there
		return r.WithContext(access.WithIdentity(context.Background(), access.Identity{KeyID: k.ID}))
	}
	src, err := s.mcpImageSrc(as(keys[0]), ref, mcpserver.VisionTool)
	if err != nil || src != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pngBytes) {
		t.Fatalf("read by its key: %v %.40s", err, src)
	}
	if _, err := s.mcpImageSrc(as(keys[1]), ref, mcpserver.VisionTool); err == nil {
		t.Fatal("another key read the file")
	}
	// a path from another computer points the agent at upload_file
	if _, err := s.mcpImageSrc(as(keys[0]), "/home/me/pic.png", mcpserver.VisionTool); err == nil || !strings.Contains(err.Error(), mcpserver.UploadTool) {
		t.Fatalf("a path from another computer: %v", err)
	}
}

// An upload URL's limits answer what the sender can mend with a 4xx: an
// empty file, no room left for it, a URL whose hour is out; a key holds
// only so many URLs no file was sent to; and a file sent late in its URL's
// hour is still kept its own hour. magpie's own servers that read a file
// give upload_file too, to a caller on another computer.
func TestUploadURLLimits(t *testing.T) {
	s, _ := easeled(t)
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("MAGPIE_PUBLIC_URL", "")
	t.Cleanup(s.mediaStore.Running.Wait)
	h := lanGuard(s.Handler())
	_, secrets := newCaller(t, "Laptop")
	const there = "192.0.2.7:4000"
	auth := []string{"Authorization", "Bearer " + secrets[0]}
	call := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.RemoteAddr, r.Host = there, "127.0.0.1:3425"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set(auth[0], auth[1])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	type answer struct {
		Result struct {
			Structured struct {
				UploadURL string `json:"upload_url"`
			} `json:"structuredContent"`
			IsError bool
			Meta    map[string]any `json:"_meta"`
		}
	}
	upload := func(path string) answer {
		var a answer
		w := call(path, imageToolCall(mcpserver.UploadTool, map[string]any{"name": "clip.mov"}))
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
		return a
	}
	put := func(u string, body []byte) *httptest.ResponseRecorder {
		pu, _ := url.Parse(u)
		r := httptest.NewRequest(http.MethodPut, pu.RequestURI(), bytes.NewReader(body))
		r.RemoteAddr, r.Host = there, "127.0.0.1:3425"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	if w := call(mcpserver.ImagePath, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(w.Body.String(), `"`+mcpserver.UploadTool+`"`) {
		t.Fatalf("the image server doesn't give upload_file to another computer: %s", w.Body)
	}
	at := upload(mcpserver.ImagePath).Result.Structured.UploadURL
	if at == "" {
		t.Fatal("the image server's upload_file gave no URL")
	}
	if w := put(at, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("an empty file: %d %s", w.Code, w.Body)
	}
	s.uploads.mu.Lock()
	s.uploads.bytes = uploadsMost - 4
	s.uploads.mu.Unlock()
	if w := put(at, pngBytes); w.Code != http.StatusInsufficientStorage {
		t.Fatalf("no room for it: %d %s", w.Code, w.Body)
	}
	s.uploads.mu.Lock()
	s.uploads.bytes = 0
	for _, f := range s.uploads.files {
		f.until = time.Now().Add(time.Minute)
	}
	s.uploads.mu.Unlock()
	if w := put(at, pngBytes); w.Code != http.StatusOK {
		t.Fatalf("sent in the URL's last minute: %d %s", w.Code, w.Body)
	}
	s.uploads.mu.Lock()
	for _, f := range s.uploads.files {
		if f.path != "" && time.Until(f.until) < mcpserver.UploadKeep-time.Minute {
			t.Errorf("a file sent late is kept until %v, not its own hour", f.until)
		}
	}
	s.uploads.mu.Unlock()

	late := upload(mcpserver.HubAll).Result.Structured.UploadURL
	s.uploads.mu.Lock()
	for _, f := range s.uploads.files {
		if f.path == "" {
			f.until = time.Now().Add(-time.Second)
		}
	}
	s.uploads.mu.Unlock()
	if w := put(late, pngBytes); w.Code != http.StatusNotFound {
		t.Fatalf("a URL whose hour is out: %d %s", w.Code, w.Body)
	}

	for i := 0; i < uploadsOpen; i++ {
		if a := upload(mcpserver.HubAll); a.Result.IsError {
			t.Fatalf("upload URL %d refused", i+1)
		}
	}
	if a := upload(mcpserver.HubAll); !a.Result.IsError || a.Result.Meta[mcpserver.RejectedMeta] != true {
		t.Fatalf("a key past %d open upload URLs: %+v", uploadsOpen, a)
	}
}

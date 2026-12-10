package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
)

// archiveStore is the bucket a call is read back from: sync's S3 one, or
// a test's.
type archiveStore interface {
	Open(ctx context.Context, name string) (io.ReadCloser, int64, error)
}

// localArchive is the archive on this computer, kept while sync has no S3
// bucket (gateway/archive_local.go).
var localArchive = func() archiveStore { return gateway.LocalArchive() }

// archivePreviewBody is the most of a body the page is sent to show; a
// longer one is left out, for the file to be downloaded (#447). Its size
// is told here, so a large body never reaches the page.
const archivePreviewBody = 256 << 10

// archiveReadMost is the largest archive read here to be shown: two bodies
// of the archive's 32 MiB and their escapes. A larger one is only
// downloaded, never read into memory.
const archiveReadMost = 80 << 20

// archivePreview is an archived call as the page shows it: a body longer
// than archivePreviewBody left out (Omitted), or, for an archive over
// archiveReadMost, nothing but its size (Large).
type archivePreview struct {
	ID       string        `json:"id,omitempty"`
	Call     *gateway.Call `json:"call,omitempty"`
	Request  *previewPart  `json:"request,omitempty"`
	Response *previewPart  `json:"response,omitempty"`
	Bytes    int64         `json:"bytes"` // the archive file's, -1 when not known
	Large    bool          `json:"large,omitempty"`
}

type previewPart struct {
	gateway.ArchivePart
	Omitted bool `json:"omitted,omitempty"`
}

func preview(p gateway.ArchivePart) *previewPart {
	if p.Size == 0 {
		p.Size = int64(len(p.Body)) // archived before #447
	}
	out := &previewPart{ArchivePart: p}
	if len(p.Body) > archivePreviewBody {
		out.Body, out.Omitted = "", true
	}
	return out
}

// openArchive is the call named by r's ?date= and ?id=, as it is read from
// this computer's archive, or else the bucket, its size, and "<date>-<id>";
// the error is the page's to show. A call kept here while sync had no
// bucket is read here after one is set up, and the other way round.
func openArchive(r *http.Request) (io.ReadCloser, int64, string, error) {
	date, id := r.URL.Query().Get("date"), r.URL.Query().Get("id")
	name, ok := gateway.ArchiveName(date, id)
	if !ok {
		return nil, 0, "", fmt.Errorf("%s/%s is not a request archive's date and id", date, id)
	}
	if body, size, err := localArchive().Open(r.Context(), name); !errors.Is(err, gateway.ErrNotArchived) {
		if err != nil {
			return nil, 0, "", err
		}
		return body, size, date + "-" + id, nil
	}
	return nil, 0, "", errors.New("Not in the archive: it is saved just after the call, the oldest are removed past the archive's size, or the save failed (magpie's log says why)")
}

// archiveRoutes are the request archive: its switch on the Usage page, a
// call read back from this computer or the bucket by its date and id, for
// the Usage and Routing pages, and its file, downloaded whole
// (gateway/archive.go). With sync to an S3 bucket or an Azure Blob container the switch is
// RequestArchive, which sync carries to every computer; with none it is
// RequestArchiveLocal, this computer's own, and calls are kept on its disk.
func archiveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/settings/archive", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.RequestArchiveLocal = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, archiveState())
	})
	mux.HandleFunc("GET /api/archive", func(rw http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		body, size, name, err := openArchive(r.WithContext(ctx))
		if err != nil {
			fail(rw, err)
			return
		}
		defer body.Close()
		if size > archiveReadMost {
			writeJSON(rw, archivePreview{Bytes: size, Large: true})
			return
		}
		data, err := io.ReadAll(io.LimitReader(body, archiveReadMost+1))
		if err != nil {
			fail(rw, err)
			return
		}
		if len(data) > archiveReadMost {
			writeJSON(rw, archivePreview{Bytes: -1, Large: true})
			return
		}
		var a gateway.Archived
		if err := json.Unmarshal(data, &a); err != nil {
			fail(rw, fmt.Errorf("%s in the bucket is not a request archive: %v", name, err))
			return
		}
		writeJSON(rw, archivePreview{ID: a.ID, Call: &a.Call, Request: preview(a.Request), Response: preview(a.Response), Bytes: int64(len(data))})
	})
	// the archive's file, whole and as the bucket has it, to the browser
	// that asks: magpie web's
	mux.HandleFunc("GET /api/archive/file", func(rw http.ResponseWriter, r *http.Request) {
		body, size, name, err := openArchive(r)
		if err != nil {
			fail(rw, err)
			return
		}
		defer body.Close()
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Content-Disposition", `attachment; filename="magpie-request-`+name+`.json"`)
		if size >= 0 {
			rw.Header().Set("Content-Length", fmt.Sprint(size))
		}
		io.Copy(rw, body)
	})
}

// archiveJSON is the request archive as the Usage page shows it: on or
// off, the bucket it goes to, or, when sync isn't to S3, the folder on this
// computer, the size it is kept under in either, and why the last upload
// or save failed, if it did.
type archiveJSON struct {
	On     bool   `json:"on"`
	Folder string `json:"folder,omitempty"`
	Cap    int64  `json:"cap,omitempty"` // bytes
	Error  string `json:"error,omitempty"`
}

func archiveState() archiveJSON {
	s := settings.Load()
	var a archiveJSON
	a.On, a.Folder, a.Cap = s.RequestArchiveLocal, gateway.LocalArchive().Dir, gateway.LocalArchiveCap()
	if a.On {
		a.Error, _ = gateway.ArchiveError()
	}
	return a
}

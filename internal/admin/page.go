package admin

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// servePage serves the built page from page: a file it has as it is, and
// index.html for any other path, which the page routes itself, with the
// look (look) in its head. Vite names what it builds into assets/ by
// content, so those are kept for good; everything else is checked again
// each time, to pick up a new build or look.
func servePage(page fs.FS, look func() appearance) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, Prefix)), "/")
		if st, err := fs.Stat(page, name); name == "" || err != nil || st.IsDir() {
			name = "index.html"
		}
		f, err := page.Open(name)
		if err != nil {
			http.Error(w, "this magpie was built without its admin page: build it with npm run build in frontend/", http.StatusNotFound)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		rs, seeks := f.(io.ReadSeeker)
		if err != nil || !seeks {
			http.Error(w, "the admin page can't be read", http.StatusInternalServerError)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if name == "index.html" {
			b, err := io.ReadAll(rs)
			if err != nil {
				http.Error(w, "the admin page can't be read", http.StatusInternalServerError)
				return
			}
			// no date to revalidate by: the look changes it as much as a build
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(withAppearance(b, look())))
			return
		}
		http.ServeContent(w, r, name, st.ModTime(), rs)
	})
}

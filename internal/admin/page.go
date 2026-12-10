package admin

import (
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// servePage serves the built page from page: a file it has as it is, and
// index.html for any other path, which the page routes itself. Vite names
// what it builds into assets/ by content, so those are kept for good;
// everything else is checked again each time, to pick up a new build.
func servePage(page fs.FS) http.Handler {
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
			http.Error(w, "this magpie was built without its admin page: build it with npm run build in web/", http.StatusNotFound)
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
		http.ServeContent(w, r, name, st.ModTime(), rs)
	})
}

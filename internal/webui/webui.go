// Package webui serves the embedded SvelteKit SPA.
package webui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Handler serves files from fsys, and index.html for any other path without a file
// extension so client-side routes (/monitors/3) load the app. Hashed assets under
// _app/immutable are cached for a year; everything else is revalidated.
func Handler(fsys fs.FS) http.Handler {
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if st, err := fs.Stat(fsys, p); err != nil || st.IsDir() {
			if path.Ext(p) != "" { // a missing asset is a 404, not the app
				http.NotFound(w, r)
				return
			}
			p = "index.html"
		}
		if strings.HasPrefix(p, "_app/immutable/") {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		if p == "index.html" {
			http.ServeFileFS(w, r, fsys, "index.html")
			return
		}
		files.ServeHTTP(w, r)
	})
}

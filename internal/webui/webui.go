// Package webui serves the embedded SvelteKit SPA.
package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/web"
)

// Handler serves files from fsys, and index.html for any other path without a file
// extension so client-side routes (/monitors/3) load the app. Hashed assets under
// _app/immutable are cached for a year; everything else is revalidated.
//
// base is the sub-path the app is reached under ("/noct"), or "" at the root. The build
// assumes the root, so index.html is rewritten to load its scripts from base and to tell
// the app its base path; everything else in the build uses relative paths.
//
// publicPage reports whether the public status page is on, and whether search engines may list
// it. While it is off, /status is a client route that does not exist, like any other.
func Handler(fsys fs.FS, base string, publicPage func() (enabled, searchable bool)) (http.Handler, error) {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return nil, err
	}
	if base != "" {
		const kitBase, appPath = `base: ""`, `"/_app/`
		if !bytes.Contains(index, []byte(kitBase)) || !bytes.Contains(index, []byte(appPath)) {
			return nil, errors.New("index.html does not have the expected base path markers; the web build changed")
		}
		quoted, _ := json.Marshal(base) // a JS string literal
		index = bytes.ReplaceAll(index, []byte(kitBase), []byte("base: "+string(quoted)))
		index = bytes.ReplaceAll(index, []byte(appPath), []byte(`"`+base+`/_app/`))
	}
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		if r.URL.Path == "/status" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if enabled, searchable := publicPage(); enabled {
				if !searchable {
					h.Set("X-Robots-Tag", "noindex")
				}
				h.Set("Cache-Control", "no-cache")
				h.Set("Content-Type", "text/html; charset=utf-8")
				http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(web.StatusPage))
				return
			}
		}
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
			if slices.Contains(strings.Split(r.URL.Path, "/"), "..") { // as http.ServeFile does
				http.Error(w, "invalid URL path", http.StatusBadRequest)
				return
			}
			h.Set("Content-Type", "text/html; charset=utf-8")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(index))
			return
		}
		files.ServeHTTP(w, r)
	}), nil
}

package server

import (
	"cmp"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// portalPolicy lets the page load nothing but its own files, and talk to nobody but
// this server: whoever is signed in has a token in the browser.
const portalPolicy = "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// portal serves the web interface. Its pages only exist in the browser, so whatever is no
// file gets the app, which knows what to show.
func (s *Server) portal(files fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		top, _, _ := strings.Cut(name, "/")
		data, err := fs.ReadFile(files, name)
		cache := "public, max-age=86400"
		switch {
		case top == "api" || top == "ingest" || top == "assets" && err != nil:
			s.writeError(w, http.StatusNotFound, "not found")
			return
		case top == "assets": // their names change with their content
			cache = "public, max-age=31536000, immutable"
		case err != nil || name == "index.html":
			name, cache = "index.html", "no-store"
			if data, err = fs.ReadFile(files, name); err != nil {
				s.log.Error("portal", "error", err)
				s.writeError(w, http.StatusInternalServerError, "the portal is missing")
				return
			}
			w.Header().Set("Content-Security-Policy", portalPolicy)
		}
		w.Header().Set("Cache-Control", cache)
		w.Header().Set("Content-Type", cmp.Or(mime.TypeByExtension(path.Ext(name)), http.DetectContentType(data)))
		_, _ = w.Write(data)
	})
}

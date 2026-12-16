// Package ui serves the admin single-page application. The built SPA (web build output) is embedded with
// `go build -tags ui` from ./dist; without the tag a notice page is served, so `go build` works without node.
// Adapted from OpenConsentry (same owner, AGPL-3.0-only).
package ui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Handler serves static assets and falls back to index.html for client routes. Mount it with the /admin prefix
// stripped.
func Handler() http.Handler {
	root := assets()
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p != "" && p != "." && p != "index.html" {
			if st, err := fs.Stat(root, p); err == nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(p, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		b, err := fs.ReadFile(root, "index.html")
		if err != nil {
			http.Error(w, "admin UI not available", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	})
}

// Package web embeds the panel UI (html/css/js + brand assets) into the binary.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static
var staticFS embed.FS

// UI returns the embedded static file server for the frontend.
// HTML is always revalidated (no-store) so deploys reach browsers instantly;
// versioned assets (js/css ?v=...) may cache for an hour.
func UI() http.Handler {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" || r.URL.Path == "/login.html" {
			w.Header().Set("Cache-Control", "no-store")
		}
		http.FileServer(http.FS(sub)).ServeHTTP(w, r)
	})
}

// Page returns the raw bytes of an embedded page (e.g. "index.html") so the
// handler can gate / between login and dashboard without a fragile HTTP
// round-trip. Returns nil if the page doesn't exist.
func Page(name string) []byte {
	b, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		return nil
	}
	return b
}

// Package dashboard serves the local incident history UI.
package dashboard

import (
	"embed"
	"net/http"
)

//go:embed index.html dashboard.css dashboard.js logo.svg
var assets embed.FS

// Handler serves only the page and its fixed assets. The caller provides
// /api/incidents and enforces the loopback and Host restrictions.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")

		var contentType, name string
		switch r.URL.Path {
		case "/":
			contentType, name = "text/html; charset=utf-8", "index.html"
		case "/dashboard.css":
			contentType, name = "text/css; charset=utf-8", "dashboard.css"
		case "/dashboard.js":
			contentType, name = "text/javascript; charset=utf-8", "dashboard.js"
		case "/logo.svg":
			contentType, name = "image/svg+xml", "logo.svg"
		default:
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			h.Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		data, err := assets.ReadFile(name)
		if err != nil {
			http.Error(w, "asset unavailable", http.StatusInternalServerError)
			return
		}
		h.Set("Content-Type", contentType)
		_, _ = w.Write(data)
	})
}

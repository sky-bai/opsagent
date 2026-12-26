package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedDashboard(t *testing.T) {
	handler := Handler()
	for path, contentType := range map[string]string{
		"/":              "text/html",
		"/dashboard.css": "text/css",
		"/dashboard.js":  "text/javascript",
		"/logo.svg":      "image/svg+xml",
	} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusOK || rec.Body.Len() == 0 ||
				!strings.HasPrefix(rec.Header().Get("Content-Type"), contentType) {
				t.Fatalf("response: %d, %v, %d bytes", rec.Code, rec.Header(), rec.Body.Len())
			}
			csp := rec.Header().Get("Content-Security-Policy")
			for _, directive := range []string{"default-src 'none'", "connect-src 'self'", "frame-ancestors 'none'", "base-uri 'none'"} {
				if !strings.Contains(csp, directive) {
					t.Errorf("missing CSP directive %q", directive)
				}
			}
			if strings.Contains(csp, "unsafe") || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
				rec.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" ||
				rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("unsafe asset headers: %v", rec.Header())
			}
		})
	}
}

func TestDashboardRoutes(t *testing.T) {
	handler := Handler()
	for _, path := range []string{"/index.html", "/api/incidents", "/dashboard.go", "/../", "/%2e%2e/go.mod", "//dashboard.css", "/other"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %q: got %d", path, rec.Code)
		}
	}
	for _, method := range []string{"HEAD", "POST", "OPTIONS", "DELETE"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, "/", nil))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET" {
			t.Errorf("%s: got %d, %v", method, rec.Code, rec.Header())
		}
	}
}

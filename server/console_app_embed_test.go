package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serveConsole(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// The console page loads fine without a favicon, but Chrome still requests one
// on its own. Without a handler that request is an unconditional 404 in the
// devtools console on every page load; the SPA only ships a PNG mark.
func TestConsoleAppServesIndexAndFavicon(t *testing.T) {
	h := (&Server{}).consoleAppHandler()

	t.Run("index", func(t *testing.T) {
		rec := serveConsole(t, h, "/app/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("content-type = %q", got)
		}
		if body := rec.Body.String(); !strings.Contains(body, "/app/assets/") {
			t.Fatalf("index body does not reference built assets: %q", body[:min(len(body), 120)])
		}
	})

	t.Run("spa fallback", func(t *testing.T) {
		rec := serveConsole(t, h, "/app/conversations/42")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("SPA fallback status = %d body = %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("favicon", func(t *testing.T) {
		rec := serveConsole(t, h, "/app/favicon.ico")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "image/png" {
			t.Fatalf("content-type = %q, want image/png", got)
		}
		if rec.Body.Len() == 0 {
			t.Fatal("favicon body is empty")
		}
	})

	t.Run("icon link target", func(t *testing.T) {
		rec := serveConsole(t, h, "/app/artex-mark.png")
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("icon target status = %d, bytes = %d", rec.Code, rec.Body.Len())
		}
	})

	t.Run("missing hashed asset still 404s", func(t *testing.T) {
		rec := serveConsole(t, h, "/app/assets/does-not-exist.js")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestRootFaviconIsServedByHandler(t *testing.T) {
	h := (&Server{}).Handler()
	rec := serveConsole(t, h, "/favicon.ico")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("content-type = %q, want image/png", got)
	}
}

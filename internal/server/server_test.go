// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const indexHTML = "<!doctype html><title>hamstor</title>"

func newTestHandler(t *testing.T) http.Handler {
	t.Helper()
	spa := fstest.MapFS{
		"index.html":       {Data: []byte(indexHTML)},
		"assets/app-1.js":  {Data: []byte("console.log(1)")},
		"assets/app-1.css": {Data: []byte("body{}")},
	}
	return New(Options{Version: "1.2.3-test", SPA: spa, Log: discardLog, Auth: newTestAuth()})
}

func do(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestHealth(t *testing.T) {
	rec := do(t, newTestHandler(t), http.MethodGet, "/api/health")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var body HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if body.Status != "ok" {
		t.Errorf("status field = %q, want ok", body.Status)
	}
	if body.Version != "1.2.3-test" {
		t.Errorf("version field = %q, want 1.2.3-test", body.Version)
	}
}

func TestHealthRejectsOtherMethods(t *testing.T) {
	rec := do(t, newTestHandler(t), http.MethodPost, "/api/health")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("Allow = %q", allow)
	}
}

func TestSPA(t *testing.T) {
	h := newTestHandler(t)
	tests := []struct {
		target   string
		wantBody string
	}{
		{"/", indexHTML},
		{"/index.html", indexHTML},
		{"/pools/tank", indexHTML}, // client-side route falls back to index.html
		{"/assets", indexHTML},     // directory, not a file
		{"/assets/app-1.js", "console.log(1)"},
		{"/assets/app-1.css", "body{}"},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			rec := do(t, h, http.MethodGet, tt.target)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Body.String(); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
		})
	}
}

// The ServeMux already redirects unclean paths; the SPA handler must stay
// inside its file system on its own as well.
func TestSPAHandlerPathTraversal(t *testing.T) {
	spa := fstest.MapFS{"index.html": {Data: []byte(indexHTML)}}
	h := spaHandler(spa, slog.New(slog.NewTextHandler(io.Discard, nil)))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = "/../../etc/passwd"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != indexHTML {
		t.Fatalf("got %d %q, want index.html", rec.Code, rec.Body.String())
	}
}

func TestSPAIndexNotCached(t *testing.T) {
	rec := do(t, newTestHandler(t), http.MethodGet, "/")
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestSPARejectsPost(t *testing.T) {
	rec := do(t, newTestHandler(t), http.MethodPost, "/")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestSPAWithoutIndex(t *testing.T) {
	h := New(Options{Version: "dev", SPA: fstest.MapFS{}, Log: discardLog, Auth: newTestAuth()})
	rec := do(t, h, http.MethodGet, "/")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

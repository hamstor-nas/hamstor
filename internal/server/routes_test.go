// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/secrets"
)

var discardLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// testAuthenticator accepts only admin/correct-horse. Test code only.
type testAuthenticator struct{}

func (testAuthenticator) Authenticate(_ context.Context, user string, pw secrets.Secret) error {
	if user == "admin" && pw.Reveal() == "correct-horse" {
		return nil
	}
	return auth.ErrDenied
}

func (testAuthenticator) Available() error { return nil }

type testGroups struct{}

func (testGroups) GroupID(name string) (string, error) {
	if name == "hamstor-admin" {
		return "1500", nil
	}
	return "", auth.ErrGroupNotFound
}

func (testGroups) UserGroupIDs(string) ([]string, error) { return []string{"1500"}, nil }

func newTestAuth() *auth.Service {
	return auth.NewService(auth.Config{
		AdminGroup:      "hamstor-admin",
		SessionTimeout:  30 * time.Minute,
		MaxFailedLogins: 5,
		Lockout:         15 * time.Minute,
	}, testAuthenticator{}, testGroups{}, discardLog)
}

// testModule registers GET /api/test-module, to check that module routes
// sit behind the session middleware.
type testModule struct{}

func (testModule) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/test-module", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
}

func newRoutesHandler() http.Handler {
	spa := fstest.MapFS{"index.html": {Data: []byte(indexHTML)}}
	events := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusAccepted) })
	return New(Options{Version: "test", SPA: spa, Log: discardLog, Auth: newTestAuth(), Modules: []Module{testModule{}}, Events: events})
}

func serve(h http.Handler, method, target, body string, mod func(*http.Request)) *httptest.ResponseRecorder {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if mod != nil {
		mod(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// login logs in as admin and returns the session cookie and CSRF token.
func login(t *testing.T, h http.Handler) (*http.Cookie, string) {
	t.Helper()
	rec := serve(h, http.MethodPost, "/api/auth/login", `{"username":"admin","password":"correct-horse"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login: status %d, body %s", rec.Code, rec.Body)
	}
	var body auth.SessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected one cookie, got %d", len(cookies))
	}
	return cookies[0], body.CSRFToken
}

func TestProtectedRoutesRequireSession(t *testing.T) {
	h := newRoutesHandler()
	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, "/api/auth/me"},
		{http.MethodPost, "/api/auth/logout"},
		{http.MethodGet, "/api/does-not-exist"},
		{http.MethodGet, "/api/auth/login"}, // only POST is open
		{http.MethodPost, "/api/pools"},
		{http.MethodGet, "/api/test-module"},
		{http.MethodGet, "/api/events"},
	} {
		rec := serve(h, rt.method, rt.path, "", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: status %d, want 401", rt.method, rt.path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"unauthorized"`) {
			t.Errorf("%s %s: body %s", rt.method, rt.path, rec.Body)
		}
	}
	// Invalid cookie value.
	rec := serve(h, http.MethodGet, "/api/auth/me", "", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "forged"})
	})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("forged cookie: status %d, want 401", rec.Code)
	}
}

func TestOpenRoutes(t *testing.T) {
	h := newRoutesHandler()
	if rec := serve(h, http.MethodGet, "/api/health", "", nil); rec.Code != http.StatusOK {
		t.Errorf("health: status %d", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/", "", nil); rec.Code != http.StatusOK {
		t.Errorf("SPA: status %d", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/login", "", nil); rec.Code != http.StatusOK {
		t.Errorf("SPA route: status %d", rec.Code)
	}
}

func TestSessionFlow(t *testing.T) {
	h := newRoutesHandler()
	cookie, csrf := login(t, h)
	withCookie := func(r *http.Request) { r.AddCookie(cookie) }

	rec := serve(h, http.MethodGet, "/api/auth/me", "", withCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"admin"`) {
		t.Fatalf("me: %d %s", rec.Code, rec.Body)
	}
	if rec := serve(h, http.MethodGet, "/api/does-not-exist", "", withCookie); rec.Code != http.StatusNotFound {
		t.Errorf("unknown API path with session: status %d, want 404", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/api/test-module", "", withCookie); rec.Code != http.StatusTeapot {
		t.Errorf("module route with session: status %d, want 418", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/api/events", "", withCookie); rec.Code != http.StatusAccepted {
		t.Errorf("events with session: status %d, want 202", rec.Code)
	}

	// Logout without or with a wrong CSRF token is refused.
	if rec := serve(h, http.MethodPost, "/api/auth/logout", "", withCookie); rec.Code != http.StatusForbidden {
		t.Errorf("logout without CSRF: status %d, want 403", rec.Code)
	}
	rec = serve(h, http.MethodPost, "/api/auth/logout", "", func(r *http.Request) {
		withCookie(r)
		r.Header.Set(auth.CSRFHeader, "wrong")
	})
	if rec.Code != http.StatusForbidden {
		t.Errorf("logout with wrong CSRF: status %d, want 403", rec.Code)
	}

	rec = serve(h, http.MethodPost, "/api/auth/logout", "", func(r *http.Request) {
		withCookie(r)
		r.Header.Set(auth.CSRFHeader, csrf)
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout: status %d", rec.Code)
	}
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Error("logout does not delete the cookie")
	}
	if rec := serve(h, http.MethodGet, "/api/auth/me", "", withCookie); rec.Code != http.StatusUnauthorized {
		t.Errorf("me after logout: status %d, want 401", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := newRoutesHandler()
	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, "/"},
		{http.MethodGet, "/api/health"},
		{http.MethodGet, "/api/auth/me"},
		{http.MethodPost, "/api/auth/login"},
	} {
		rec := serve(h, rt.method, rt.path, "", nil)
		hdr := rec.Header()
		csp := hdr.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'", "object-src 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s %s: CSP lacks %q: %q", rt.method, rt.path, want, csp)
			}
		}
		if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
			t.Errorf("CSP allows unsafe sources: %q", csp)
		}
		for k, v := range map[string]string{
			"X-Content-Type-Options": "nosniff",
			"X-Frame-Options":        "DENY",
			"Referrer-Policy":        "no-referrer",
		} {
			if hdr.Get(k) != v {
				t.Errorf("%s %s: %s = %q, want %q", rt.method, rt.path, k, hdr.Get(k), v)
			}
		}
	}
}

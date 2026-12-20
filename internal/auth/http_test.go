// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/logging"
)

// Passwords used in tests. They must never show up in any log output.
const (
	goodPassword  = "dummy-correct-pw-123"
	wrongPassword = "dummy-wrong-pw-456"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testEnv struct {
	svc    *Service
	authn  *fakeAuthenticator
	groups fakeGroups
	log    *syncBuffer
	clock  *fakeClock
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	log := &syncBuffer{}
	authn := &fakeAuthenticator{users: map[string]string{
		"alice": goodPassword, // member of hamstor-admin
		"bob":   goodPassword, // not a member
	}}
	groups := fakeGroups{
		groups: map[string]string{"hamstor-admin": "1500"},
		users:  map[string][]string{"alice": {"1000", "1500"}, "bob": {"1000"}},
	}
	clock := newFakeClock()
	svc := newService(Config{
		AdminGroup:      "hamstor-admin",
		SessionTimeout:  30 * time.Minute,
		MaxFailedLogins: 3,
		Lockout:         15 * time.Minute,
	}, authn, groups, logging.New(log, slog.LevelDebug).App, clock.Now)
	svc.minFailure = 0
	t.Cleanup(func() {
		out := log.String()
		if strings.Contains(out, goodPassword) || strings.Contains(out, wrongPassword) {
			t.Error("a password appeared in the log")
		}
	})
	return &testEnv{svc: svc, authn: authn, groups: groups, log: log, clock: clock}
}

func (e *testEnv) login(body string, mod ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "192.0.2.10:54321"
	for _, m := range mod {
		m(req)
	}
	rec := httptest.NewRecorder()
	e.svc.HandleLogin(rec, req)
	return rec
}

func creds(user, pw string) string {
	b, _ := json.Marshal(map[string]string{"username": user, "password": pw})
	return string(b)
}

func TestLoginSuccessSetsSecureCookie(t *testing.T) {
	e := newTestEnv(t)
	rec := e.login(creds("alice", goodPassword))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if c.Name != "__Host-hamstor_session" || !c.HttpOnly || !c.Secure ||
		c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 0 {
		t.Errorf("cookie attributes wrong: %+v", c)
	}
	raw := rec.Header().Get("Set-Cookie")
	for _, want := range []string{"HttpOnly", "Secure", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(raw, want) {
			t.Errorf("Set-Cookie lacks %s: %s", want, raw)
		}
	}

	var body SessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Username != "alice" || body.CSRFToken == "" || body.CSRFToken == c.Value {
		t.Errorf("unexpected body %+v", body)
	}
	if !body.ExpiresAt.Equal(e.clock.Now().Add(30 * time.Minute)) {
		t.Errorf("expires_at = %v", body.ExpiresAt)
	}
	if _, ok := e.svc.sessions.Lookup(c.Value); !ok {
		t.Error("cookie value is not a valid session")
	}
}

func TestLoginFailuresAreIndistinguishable(t *testing.T) {
	tests := []struct {
		name string
		body string
		pam  error
	}{
		{"wrong password", creds("alice", wrongPassword), nil},
		{"unknown user", creds("mallory", wrongPassword), nil},
		{"not in admin group", creds("bob", goodPassword), nil},
		{"invalid user name", creds("../etc", wrongPassword), nil},
		{"empty password", creds("alice", ""), nil},
		{"PAM system error", creds("alice", goodPassword), &PAMError{Code: 4, Stage: "pam_authenticate"}},
	}
	var first []byte
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newTestEnv(t)
			e.authn.err = tt.pam
			rec := e.login(tt.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status %d, want 401", rec.Code)
			}
			if len(rec.Result().Cookies()) != 0 {
				t.Error("failed login set a cookie")
			}
			if first == nil {
				first = rec.Body.Bytes()
			} else if !bytes.Equal(rec.Body.Bytes(), first) {
				t.Errorf("body %s differs from %s", rec.Body, first)
			}
		})
	}
	if string(first) != `{"error":"invalid_credentials"}`+"\n" {
		t.Errorf("generic error body = %s", first)
	}
}

func TestLoginMissingGroupLogsWarning(t *testing.T) {
	e := newTestEnv(t)
	e.svc.cfg.AdminGroup = "no-such-group"
	if rec := e.login(creds("alice", goodPassword)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
	out := e.log.String()
	if strings.Count(out, "level=WARN") != 1 || !strings.Contains(out, "admin group does not exist") ||
		!strings.Contains(out, "group=no-such-group") || !strings.Contains(out, "log_type=app") {
		t.Errorf("expected one app WARN about the missing group:\n%s", out)
	}
}

func TestLoginPAMErrorIsLogged(t *testing.T) {
	e := newTestEnv(t)
	e.authn.err = &PAMError{Code: 4, Stage: "pam_start"}
	e.login(creds("alice", goodPassword))
	out := e.log.String()
	if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "PAM error 4 in pam_start") {
		t.Errorf("PAM error not logged:\n%s", out)
	}
}

func TestNormalFailuresAreNotLogged(t *testing.T) {
	e := newTestEnv(t)
	e.login(creds("alice", wrongPassword))
	e.login(creds("bob", goodPassword))
	e.login(creds("alice", goodPassword))
	if out := e.log.String(); out != "" {
		t.Errorf("login attempts were logged:\n%s", out)
	}
}

func TestLoginFailureMinimumDuration(t *testing.T) {
	e := newTestEnv(t)
	e.svc.minFailure = 150 * time.Millisecond

	start := time.Now()
	e.login(creds("bob", goodPassword)) // fails at the (instant) group check
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Errorf("failed login took %v, want at least 150ms", d)
	}

	start = time.Now()
	if rec := e.login(creds("alice", goodPassword)); rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if d := time.Since(start); d >= 150*time.Millisecond {
		t.Errorf("successful login was delayed (%v)", d)
	}
}

func TestLoginLockout(t *testing.T) {
	e := newTestEnv(t)
	for i := 0; i < 3; i++ {
		if rec := e.login(creds("alice", wrongPassword)); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d", i+1, rec.Code)
		}
	}
	calls := e.authn.calls

	// Even the correct password is refused now, without asking PAM.
	rec := e.login(creds("alice", goodPassword))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429", rec.Code)
	}
	if ra := rec.Header().Get("Retry-After"); ra != "900" {
		t.Errorf("Retry-After = %q, want 900", ra)
	}
	if !strings.Contains(rec.Body.String(), `"error":"too_many_attempts"`) ||
		!strings.Contains(rec.Body.String(), `"retry_after_seconds":900`) {
		t.Errorf("body %s", rec.Body)
	}
	if e.authn.calls != calls {
		t.Error("PAM was called while the source was blocked")
	}

	out := e.log.String()
	if strings.Count(out, "level=WARN") != 1 || !strings.Contains(out, "source_ip=192.0.2.10") ||
		!strings.Contains(out, "lockout_minutes=15") {
		t.Errorf("expected one WARN about the lockout:\n%s", out)
	}

	// Another source can still log in.
	other := func(r *http.Request) { r.RemoteAddr = "192.0.2.11:1234" }
	if rec := e.login(creds("alice", goodPassword), other); rec.Code != http.StatusOK {
		t.Errorf("other source: status %d", rec.Code)
	}

	// After the lockout, the source may try again.
	e.clock.Advance(15 * time.Minute)
	if rec := e.login(creds("alice", goodPassword)); rec.Code != http.StatusOK {
		t.Errorf("after lockout: status %d", rec.Code)
	}
}

func TestLoginSuccessResetsCounter(t *testing.T) {
	e := newTestEnv(t)
	e.login(creds("alice", wrongPassword))
	e.login(creds("alice", wrongPassword))
	e.login(creds("alice", goodPassword))
	e.login(creds("alice", wrongPassword))
	if rec := e.login(creds("alice", wrongPassword)); rec.Code != http.StatusUnauthorized {
		t.Errorf("status %d, want 401 (counter should have been reset)", rec.Code)
	}
}

func TestLockoutUsesPeerAddressNotForwardedFor(t *testing.T) {
	e := newTestEnv(t)
	for i := 0; i < 3; i++ {
		e.login(creds("alice", wrongPassword), func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('1'+i)))
		})
	}
	rec := e.login(creds("alice", goodPassword), func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "203.0.113.99")
	})
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status %d, want 429: X-Forwarded-For must not change the source", rec.Code)
	}
}

func TestPeerIP(t *testing.T) {
	for addr, want := range map[string]string{
		"192.0.2.1:1234":    "192.0.2.1",
		"[2001:db8::1]:443": "2001:db8::1",
		"garbage":           "garbage",
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = addr
		if got := PeerIP(r); got != want {
			t.Errorf("PeerIP(%q) = %q, want %q", addr, got, want)
		}
	}
}

func TestLoginBadRequests(t *testing.T) {
	e := newTestEnv(t)
	tests := []struct {
		name   string
		body   string
		ctype  string
		status int
	}{
		{"form post", "username=alice&password=x", "application/x-www-form-urlencoded", http.StatusUnsupportedMediaType},
		{"no content type", creds("alice", "x"), "", http.StatusUnsupportedMediaType},
		{"malformed JSON", `{"username":`, "application/json", http.StatusBadRequest},
		{"unknown field", `{"username":"alice","password":"x","admin":true}`, "application/json", http.StatusBadRequest},
		{"password not a string", `{"username":"alice","password":123}`, "application/json", http.StatusBadRequest},
		{"too large", `{"username":"` + strings.Repeat("a", 5000) + `"}`, "application/json", http.StatusBadRequest},
	}
	for _, tt := range tests {
		rec := e.login(tt.body, func(r *http.Request) { r.Header.Set("Content-Type", tt.ctype) })
		if rec.Code != tt.status {
			t.Errorf("%s: status %d, want %d", tt.name, rec.Code, tt.status)
		}
	}
	// Malformed requests do not count as failed logins.
	if rec := e.login(creds("alice", goodPassword)); rec.Code != http.StatusOK {
		t.Errorf("bad requests locked the source: status %d", rec.Code)
	}
}

func TestReloginReplacesSession(t *testing.T) {
	e := newTestEnv(t)
	first := e.login(creds("alice", goodPassword)).Result().Cookies()[0]
	rec := e.login(creds("alice", goodPassword), func(r *http.Request) { r.AddCookie(first) })
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if _, ok := e.svc.sessions.Lookup(first.Value); ok {
		t.Error("old session still valid after a new login")
	}
	if e.svc.sessions.Len() != 1 {
		t.Errorf("Len = %d, want 1", e.svc.sessions.Len())
	}
}

func TestRequireSessionExpiry(t *testing.T) {
	e := newTestEnv(t)
	c := e.login(creds("alice", goodPassword)).Result().Cookies()[0]
	h := e.svc.RequireSession(http.HandlerFunc(e.svc.HandleMe))

	get := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	e.clock.Advance(29 * time.Minute)
	if rec := get(); rec.Code != http.StatusOK {
		t.Fatalf("after 29 minutes: status %d", rec.Code)
	}
	e.clock.Advance(29 * time.Minute) // extended by the previous request
	if rec := get(); rec.Code != http.StatusOK {
		t.Fatalf("after another 29 minutes: status %d", rec.Code)
	}
	e.clock.Advance(30 * time.Minute)
	rec := get()
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("after 30 idle minutes: status %d, want 401", rec.Code)
	}
	if cs := rec.Result().Cookies(); len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Error("expired session cookie is not deleted")
	}
}

func TestRequireSessionCSRF(t *testing.T) {
	e := newTestEnv(t)
	rec := e.login(creds("alice", goodPassword))
	c := rec.Result().Cookies()[0]
	var body SessionResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)

	reached := false
	h := e.svc.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		if s, ok := SessionFrom(r.Context()); !ok || s.Username != "alice" {
			t.Error("session missing in request context")
		}
	}))
	for _, tt := range []struct {
		method, token string
		allowed       bool
	}{
		{http.MethodGet, "", true},
		{http.MethodHead, "", true},
		{http.MethodPost, "", false},
		{http.MethodPost, "wrong", false},
		{http.MethodPut, body.CSRFToken + "x", false},
		{http.MethodPost, body.CSRFToken, true},
		{http.MethodDelete, body.CSRFToken, true},
	} {
		reached = false
		req := httptest.NewRequest(tt.method, "/api/x", nil)
		req.AddCookie(c)
		if tt.token != "" {
			req.Header.Set(CSRFHeader, tt.token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if reached != tt.allowed {
			t.Errorf("%s with token %q: reached=%v, want %v", tt.method, tt.token, reached, tt.allowed)
		}
		if !tt.allowed && (rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), CodeCSRF)) {
			t.Errorf("%s with token %q: status %d body %s", tt.method, tt.token, rec.Code, rec.Body)
		}
	}
}

func TestLockedErrorMessage(t *testing.T) {
	err := error(&LockedError{RetryAfter: time.Minute})
	var le *LockedError
	if !errors.As(err, &le) || !strings.Contains(err.Error(), "1m0s") {
		t.Errorf("unexpected error %v", err)
	}
}

func TestSameOrigin(t *testing.T) {
	for _, tt := range []struct {
		site, origin string
		want         bool
	}{
		{"", "", true}, // curl and scripts
		{"same-origin", "https://nas.example:8443", true},
		{"none", "", true},
		{"", "https://NAS.example:8443", true},
		{"cross-site", "", false},
		{"same-site", "https://other.example:8443", false},
		{"", "https://other.example:8443", false},
		{"", "https://nas.example", false}, // other port
		{"", "http://nas.example:8443", false},
		{"", "null", false},
		{"same-origin", "https://evil.example", false},
	} {
		req := httptest.NewRequest(http.MethodPost, "https://nas.example:8443/api/x", nil)
		if tt.site != "" {
			req.Header.Set("Sec-Fetch-Site", tt.site)
		}
		if tt.origin != "" {
			req.Header.Set("Origin", tt.origin)
		}
		if got := SameOrigin(req); got != tt.want {
			t.Errorf("Sec-Fetch-Site %q, Origin %q: %v, want %v", tt.site, tt.origin, got, tt.want)
		}
	}
}

func TestCrossOriginRejected(t *testing.T) {
	e := newTestEnv(t)
	rec := e.login(creds("alice", goodPassword), func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), CodeCrossOrigin) {
		t.Fatalf("cross-origin login: %d %s", rec.Code, rec.Body)
	}
	e.authn.mu.Lock()
	calls := e.authn.calls
	e.authn.mu.Unlock()
	if calls != 0 {
		t.Error("cross-origin login reached PAM")
	}

	rec = e.login(creds("alice", goodPassword))
	c := rec.Result().Cookies()[0]
	var body SessionResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	reached := false
	h := e.svc.RequireSession(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	for _, tt := range []struct {
		method, header, value string
		allowed               bool
	}{
		{http.MethodPost, "Sec-Fetch-Site", "cross-site", false},
		{http.MethodPost, "Origin", "https://evil.example", false},
		{http.MethodPost, "Origin", "https://example.com", true}, // httptest's Host
		{http.MethodGet, "Sec-Fetch-Site", "cross-site", true},   // reads are not state-changing
	} {
		reached = false
		req := httptest.NewRequest(tt.method, "/api/x", nil)
		req.AddCookie(c)
		req.Header.Set(CSRFHeader, body.CSRFToken)
		req.Header.Set(tt.header, tt.value)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if reached != tt.allowed {
			t.Errorf("%s with %s %q: reached=%v, want %v", tt.method, tt.header, tt.value, reached, tt.allowed)
		}
		if !tt.allowed && (rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), CodeCrossOrigin)) {
			t.Errorf("%s with %s %q: %d %s", tt.method, tt.header, tt.value, rec.Code, rec.Body)
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// streamRequest runs RequireSession and returns the request as the
// handler behind it sees it (with the session in its context).
func (e *testEnv) streamRequest(t *testing.T, c *http.Cookie) *http.Request {
	t.Helper()
	var got *http.Request
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	e.svc.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r })).ServeHTTP(rec, req)
	if got == nil {
		t.Fatalf("RequireSession refused: %d", rec.Code)
	}
	return got
}

func TestSessionValidDoesNotExtend(t *testing.T) {
	e := newTestEnv(t)
	c := e.login(creds("alice", goodPassword)).Result().Cookies()[0]
	r := e.streamRequest(t, c)

	// Checking every few minutes must not keep the session alive.
	for i := 0; i < 5; i++ {
		e.clock.Advance(5 * time.Minute)
		if !e.svc.SessionValid(r) {
			t.Fatalf("invalid after %d min", (i+1)*5)
		}
	}
	e.clock.Advance(5 * time.Minute) // 30 min without an extending request
	if e.svc.SessionValid(r) {
		t.Error("session still valid after the idle timeout")
	}
}

func TestSessionValidAfterLogoutAndGroupRemoval(t *testing.T) {
	e := newTestEnv(t)
	c := e.login(creds("alice", goodPassword)).Result().Cookies()[0]
	r := e.streamRequest(t, c)
	e.svc.sessions.Delete(c.Value) // logout in another tab
	if e.svc.SessionValid(r) {
		t.Error("valid after logout")
	}

	c = e.login(creds("alice", goodPassword)).Result().Cookies()[0]
	r = e.streamRequest(t, c)
	e.groups.users["alice"] = []string{"1000"}
	e.clock.Advance(GroupRecheckInterval)
	if e.svc.SessionValid(r) {
		t.Error("valid after removal from the admin group")
	}
	if e.svc.sessions.Len() != 0 {
		t.Error("session not deleted")
	}

	if e.svc.SessionValid(httptest.NewRequest(http.MethodGet, "/", nil)) {
		t.Error("valid without a session in the context")
	}
}

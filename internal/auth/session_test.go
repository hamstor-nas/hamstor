// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestSessionCreateAndLookup(t *testing.T) {
	clock := newFakeClock()
	s := NewSessions(30*time.Minute, clock.Now)

	token, sess, err := s.Create("alice")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		t.Errorf("token is not 256 bits of base64url")
	}
	if sess.Username != "alice" || sess.CSRFToken == "" || sess.CSRFToken == token {
		t.Errorf("unexpected session %+v", sess)
	}
	if !sess.Expires.Equal(clock.Now().Add(30 * time.Minute)) {
		t.Errorf("expires = %v", sess.Expires)
	}

	got, ok := s.Lookup(token)
	if !ok || got.Username != "alice" || got.CSRFToken != sess.CSRFToken {
		t.Fatalf("Lookup = %+v, %v", got, ok)
	}
	if _, ok := s.Lookup("wrong"); ok {
		t.Error("unknown token accepted")
	}
	if _, ok := s.Lookup(""); ok {
		t.Error("empty token accepted")
	}
}

func TestSessionStoresOnlyHash(t *testing.T) {
	s := NewSessions(time.Minute, time.Now)
	token, _, _ := s.Create("alice")
	for h := range s.sessions {
		if string(h[:]) == token || h != hashToken(token) {
			t.Error("session map is not keyed by the token hash")
		}
	}
}

func TestSessionIdleTimeoutAndExtension(t *testing.T) {
	clock := newFakeClock()
	s := NewSessions(30*time.Minute, clock.Now)
	token, _, _ := s.Create("alice")

	// Activity every 20 minutes keeps the session alive.
	for i := 0; i < 5; i++ {
		clock.Advance(20 * time.Minute)
		sess, ok := s.Lookup(token)
		if !ok {
			t.Fatalf("session expired after %d active periods", i+1)
		}
		if !sess.Expires.Equal(clock.Now().Add(30 * time.Minute)) {
			t.Errorf("session not extended: expires %v", sess.Expires)
		}
	}

	// 30 minutes of inactivity end it.
	clock.Advance(30 * time.Minute)
	if _, ok := s.Lookup(token); ok {
		t.Fatal("session survived the idle timeout")
	}
	if s.Len() != 0 {
		t.Error("expired session was not removed")
	}
}

func TestSessionDelete(t *testing.T) {
	s := NewSessions(time.Hour, time.Now)
	a, _, _ := s.Create("alice")
	b, _, _ := s.Create("alice")
	s.Delete(a)
	if _, ok := s.Lookup(a); ok {
		t.Error("deleted session still valid")
	}
	if _, ok := s.Lookup(b); !ok {
		t.Error("other session was deleted too")
	}
}

func TestSessionSweepOnCreate(t *testing.T) {
	clock := newFakeClock()
	s := NewSessions(time.Minute, clock.Now)
	for i := 0; i < 3; i++ {
		s.Create("alice")
	}
	clock.Advance(2 * time.Minute)
	s.Create("bob")
	if s.Len() != 1 {
		t.Errorf("Len = %d, want 1 after sweeping expired sessions", s.Len())
	}
}

func TestValidCSRF(t *testing.T) {
	sess := Session{CSRFToken: "abc"}
	if !sess.ValidCSRF("abc") {
		t.Error("correct token rejected")
	}
	for _, tok := range []string{"", "abd", "ab", "abcd"} {
		if sess.ValidCSRF(tok) {
			t.Errorf("token %q accepted", tok)
		}
	}
	if (Session{}).ValidCSRF("") {
		t.Error("empty token accepted for a session without token")
	}
}

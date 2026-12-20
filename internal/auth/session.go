// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"sync"
	"time"
)

// tokenBytes is the size of session and CSRF tokens (256 bits).
const tokenBytes = 32

// Session is a logged-in user. Sessions live in memory only; a restart of
// the service ends all of them.
type Session struct {
	Username  string
	CSRFToken string
	Created   time.Time
	Expires   time.Time
	// GroupChecked is when the admin group membership was last confirmed.
	GroupChecked time.Time
}

// ValidCSRF compares the token in constant time.
func (s Session) ValidCSRF(token string) bool {
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.CSRFToken)) == 1
}

// tokenHash is the key of the session map. The server stores only the
// SHA-256 hash of a session token, never the token itself.
type tokenHash [sha256.Size]byte

func hashToken(token string) tokenHash {
	return sha256.Sum256([]byte(token))
}

// Sessions stores sessions with an idle timeout. Every successful Lookup
// extends the session. Safe for concurrent use.
type Sessions struct {
	timeout time.Duration
	now     func() time.Time

	mu       sync.Mutex
	sessions map[tokenHash]*Session
}

// NewSessions returns an empty store with the given idle timeout.
func NewSessions(timeout time.Duration, now func() time.Time) *Sessions {
	return &Sessions{timeout: timeout, now: now, sessions: map[tokenHash]*Session{}}
}

// Create starts a session for username and returns the session token for
// the cookie together with the session.
func (s *Sessions) Create(username string) (string, Session, error) {
	token, err := randomToken()
	if err != nil {
		return "", Session{}, err
	}
	csrf, err := randomToken()
	if err != nil {
		return "", Session{}, err
	}
	now := s.now()
	// The group was checked as part of the login.
	sess := &Session{Username: username, CSRFToken: csrf, Created: now, Expires: now.Add(s.timeout), GroupChecked: now}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(now)
	s.sessions[hashToken(token)] = sess
	return token, *sess, nil
}

// Lookup returns the session for token if it exists and has not expired,
// and extends it by the idle timeout.
func (s *Sessions) Lookup(token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	h := hashToken(token)
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[h]
	if !ok {
		return Session{}, false
	}
	if !now.Before(sess.Expires) {
		delete(s.sessions, h)
		return Session{}, false
	}
	sess.Expires = now.Add(s.timeout)
	return *sess, true
}

// Peek returns the session for token if it exists and has not expired,
// without extending it. Long-running requests use it to check that their
// session is still valid.
func (s *Sessions) Peek(token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[hashToken(token)]
	if !ok || !now.Before(sess.Expires) {
		return Session{}, false
	}
	return *sess, true
}

// MarkGroupChecked records a confirmed group membership for the session.
func (s *Sessions) MarkGroupChecked(token string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[hashToken(token)]; ok {
		sess.GroupChecked = at
	}
}

// Delete ends the session for token, if any.
func (s *Sessions) Delete(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, hashToken(token))
}

// Len returns the number of stored sessions (including expired ones not yet
// swept).
func (s *Sessions) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

// sweepLocked removes expired sessions. Called on every Create, so that
// abandoned sessions do not accumulate.
func (s *Sessions) sweepLocked(now time.Time) {
	for h, sess := range s.sessions {
		if !now.Before(sess.Expires) {
			delete(s.sessions, h)
		}
	}
}

func randomToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

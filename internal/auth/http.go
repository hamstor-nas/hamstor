// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// CookieName is the session cookie. The __Host- prefix makes browsers
// accept it only with Secure, Path=/ and without a Domain attribute.
const CookieName = "__Host-hamstor_session"

// CSRFHeader must carry the session's CSRF token on every state-changing
// request (anything but GET, HEAD and OPTIONS).
const CSRFHeader = "X-hamstor-CSRF"

// maxLoginBody limits the size of a login request.
const maxLoginBody = 4 << 10

// busyRetryAfterSeconds is sent with 503 when no PAM slot was free.
const busyRetryAfterSeconds = 5

// Error codes of the auth endpoints.
const (
	CodeInvalidCredentials = "invalid_credentials"
	CodeTooManyAttempts    = "too_many_attempts"
	CodeBusy               = "server_busy"
	CodePAMNotInstalled    = "pam_not_installed"
	CodeCSRF               = "csrf_token_invalid"
	CodeCrossOrigin        = "cross_origin_request"
	CodeInternal           = "internal_error"
)

// SessionResponse is returned by login and /api/auth/me.
type SessionResponse struct {
	Username  string    `json:"username"`
	ExpiresAt time.Time `json:"expires_at"`
	CSRFToken string    `json:"csrf_token"`
}

// LockedResponse is the body of a 429 response.
type LockedResponse struct {
	Error             string `json:"error"`
	RetryAfterSeconds int    `json:"retry_after_seconds"`
}

type loginRequest struct {
	Username string         `json:"username"`
	Password secrets.Secret `json:"password"`
}

// HandleLogin serves POST /api/auth/login.
func (s *Service) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		httpjson.Error(w, http.StatusForbidden, CodeCrossOrigin)
		return
	}
	// Requiring JSON blocks cross-site form posts (login CSRF): a browser
	// sends application/json cross-origin only after a CORS preflight,
	// which hamstor never allows.
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		httpjson.Error(w, http.StatusUnsupportedMediaType, httpjson.CodeBadRequest)
		return
	}
	var req loginRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}

	token, sess, err := s.Login(r.Context(), PeerIP(r), req.Username, req.Password)
	var locked *LockedError
	switch {
	case errors.As(err, &locked):
		secs := int(math.Ceil(locked.RetryAfter.Seconds()))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		httpjson.Write(w, http.StatusTooManyRequests, LockedResponse{Error: CodeTooManyAttempts, RetryAfterSeconds: secs})
		return
	case errors.Is(err, ErrUnavailable):
		httpjson.Error(w, http.StatusServiceUnavailable, CodePAMNotInstalled)
		return
	case errors.Is(err, ErrBusy):
		w.Header().Set("Retry-After", strconv.Itoa(busyRetryAfterSeconds))
		httpjson.Error(w, http.StatusServiceUnavailable, CodeBusy)
		return
	case errors.Is(err, ErrDenied):
		httpjson.Error(w, http.StatusUnauthorized, CodeInvalidCredentials)
		return
	case err != nil:
		s.log.Error("login failed", "error", err)
		httpjson.Error(w, http.StatusInternalServerError, CodeInternal)
		return
	}

	// Replace a session the browser may still hold.
	if old, err := r.Cookie(CookieName); err == nil {
		s.sessions.Delete(old.Value)
	}
	http.SetCookie(w, sessionCookie(token, 0))
	httpjson.Write(w, http.StatusOK, sessionResponse(sess))
}

// HandleLogout serves POST /api/auth/logout (behind RequireSession).
func (s *Service) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if sc, ok := r.Context().Value(sessionKey{}).(sessionContext); ok {
		s.sessions.Delete(sc.token)
	}
	http.SetCookie(w, sessionCookie("", -1))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// HandleMe serves GET /api/auth/me (behind RequireSession).
func (s *Service) HandleMe(w http.ResponseWriter, r *http.Request) {
	sess, ok := SessionFrom(r.Context())
	if !ok {
		httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
		return
	}
	httpjson.Write(w, http.StatusOK, sessionResponse(sess))
}

// RequireSession lets a request through only with a valid session cookie,
// extending the session. The admin group membership is checked again if
// the last check is older than GroupRecheckInterval; a user who left the
// group or no longer exists loses the session. State-changing requests
// additionally need the CSRF header and must not come from another origin
// (SameOrigin). Unauthenticated requests get 401, missing or wrong CSRF
// tokens and cross-origin requests 403.
func (s *Service) RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(CookieName)
		if err != nil {
			httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
			return
		}
		sess, ok := s.sessions.Lookup(c.Value)
		ok = ok && s.recheckGroup(c.Value, sess)
		if !ok {
			http.SetCookie(w, sessionCookie("", -1))
			httpjson.Error(w, http.StatusUnauthorized, httpjson.CodeUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !SameOrigin(r) {
				httpjson.Error(w, http.StatusForbidden, CodeCrossOrigin)
				return
			}
			if !sess.ValidCSRF(r.Header.Get(CSRFHeader)) {
				httpjson.Error(w, http.StatusForbidden, CodeCSRF)
				return
			}
		}
		ctx := context.WithValue(r.Context(), sessionKey{}, sessionContext{token: c.Value, session: sess})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// SessionValid reports whether the session of a request that passed
// RequireSession still exists, without extending it, and applies the
// group re-check. Long-running requests (the event stream) call it
// periodically and end when it returns false, so an open stream neither
// outlives its session nor keeps it alive.
func (s *Service) SessionValid(r *http.Request) bool {
	sc, ok := r.Context().Value(sessionKey{}).(sessionContext)
	if !ok {
		return false
	}
	sess, ok := s.sessions.Peek(sc.token)
	return ok && s.recheckGroup(sc.token, sess)
}

// recheckGroup checks the admin group membership again if the last check
// is older than GroupRecheckInterval. A user who left the group or no
// longer exists loses the session (false).
func (s *Service) recheckGroup(token string, sess Session) bool {
	if s.now().Sub(sess.GroupChecked) < GroupRecheckInterval {
		return true
	}
	if !s.adminMember(sess.Username) {
		s.sessions.Delete(token)
		return false
	}
	s.sessions.MarkGroupChecked(token, s.now())
	return true
}

type sessionKey struct{}

type sessionContext struct {
	token   string
	session Session
}

// SessionFrom returns the session that RequireSession stored in ctx.
func SessionFrom(ctx context.Context) (Session, bool) {
	sc, ok := ctx.Value(sessionKey{}).(sessionContext)
	return sc.session, ok
}

// SameOrigin reports whether a state-changing request may come from the
// hamstor page itself. It is a second line of defence next to the
// SameSite=Strict cookie and the CSRF token: browsers send Sec-Fetch-Site
// and Origin with every fetch POST, so a request they mark as coming from
// another site, or with an Origin other than https://<Host>, is refused.
// Clients that send neither header (curl, scripts) pass this check; they
// still need the session cookie and the CSRF token.
func SameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Scheme == "https" && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

// PeerIP returns the IP address of the TCP peer. Headers such as
// X-Forwarded-For are ignored on purpose: hamstor is not meant to run
// behind a proxy, and such headers can be forged.
func PeerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func sessionResponse(s Session) SessionResponse {
	return SessionResponse{Username: s.Username, ExpiresAt: s.Expires.UTC(), CSRFToken: s.CSRFToken}
}

// sessionCookie builds the session cookie. maxAge -1 deletes it; 0 makes
// it a browser-session cookie (the server enforces the idle timeout).
func sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	}
}

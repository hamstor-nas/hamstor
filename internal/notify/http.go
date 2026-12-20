// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/secrets"
)

// TestInterval is the minimum time between two test mails.
const TestInterval = 10 * time.Second

const maxBody = 16 << 10

// Error codes of the endpoints.
const (
	CodeInvalidSettings = "invalid_settings"
	CodeSaveFailed      = "save_failed"
	CodeRateLimited     = "rate_limited"
	CodeIncomplete      = "settings_incomplete"
	CodeTestFailed      = "test_failed"
)

// Audit actions.
const (
	auditUpdate = "notifications.settings.update"
	auditTest   = "notifications.test"
	auditTarget = "notifications"
)

// SettingsResponse is the body of the settings endpoints. The password is
// write-only: only whether one is stored is returned.
type SettingsResponse struct {
	Settings
	PasswordSet bool `json:"password_set"`
}

// settingsRequest is the body of PUT. Missing fields keep their value;
// an empty password removes the stored one.
type settingsRequest struct {
	Settings
	Password *secrets.Secret `json:"password"`
}

// ErrorResponse is the body of a refused request. Fields maps settings to a
// Problem* value; Reason and Message describe a failed test mail.
type ErrorResponse struct {
	Error             string            `json:"error"`
	Fields            map[string]string `json:"fields,omitempty"`
	Reason            string            `json:"reason,omitempty"`
	Message           string            `json:"message,omitempty"`
	RetryAfterSeconds int               `json:"retry_after_seconds,omitempty"`
}

// Routes registers the endpoints on mux (behind the session middleware,
// which also checks the CSRF header of state-changing requests).
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/alerts/active", s.handleAlerts)
	mux.HandleFunc("GET /api/event-log", s.handleEvents)
	mux.HandleFunc("GET /api/notifications/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/notifications/settings", s.handlePutSettings)
	mux.HandleFunc("POST /api/notifications/test", s.handleTest)
}

func (s *Service) handleAlerts(w http.ResponseWriter, r *http.Request) {
	httpjson.Write(w, http.StatusOK, map[string]any{"alerts": s.Live().Alerts})
}

// handleEvents returns the event log, newest entry first.
func (s *Service) handleEvents(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	events := append([]Event{}, s.events.Events...)
	s.mu.Unlock()
	slices.Reverse(events)
	httpjson.Write(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Service) response() SettingsResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SettingsResponse{Settings: s.settings.Settings.clone(), PasswordSet: s.settings.PasswordEncrypted != ""}
}

func (s *Service) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	httpjson.Write(w, http.StatusOK, s.response())
}

// entry starts an audit record for the request.
func entry(r *http.Request, action string) audit.Entry {
	e := audit.Entry{SourceIP: auth.PeerIP(r), Action: action, Target: auditTarget}
	if sess, ok := auth.SessionFrom(r.Context()); ok {
		e.User = sess.Username
	}
	return e
}

func (s *Service) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	e := entry(r, auditUpdate)
	defer func() { s.o.Audit.Record(e) }()
	refuse := func(status int, body ErrorResponse, reason string) {
		e.Err, e.Refused = errors.New(reason), true
		httpjson.Write(w, status, body)
	}

	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	old := s.settings
	s.mu.Unlock()

	req := settingsRequest{Settings: old.Settings.clone()}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		refuse(http.StatusUnsupportedMediaType, ErrorResponse{Error: httpjson.CodeBadRequest}, httpjson.CodeBadRequest)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		refuse(http.StatusBadRequest, ErrorResponse{Error: httpjson.CodeBadRequest}, httpjson.CodeBadRequest)
		return
	}
	next := storedSettings{Version: settingsVersion, Settings: req.Settings, PasswordEncrypted: old.PasswordEncrypted}
	if next.Recipients == nil {
		next.Recipients = []string{}
	}

	newPassword := req.Password != nil && !req.Password.IsZero()
	if req.Password != nil || next.User == "" {
		next.PasswordEncrypted = ""
	}
	set := newPassword || next.PasswordEncrypted != ""
	p := next.validate(set, next.Enabled)
	if newPassword && (len(req.Password.Reveal()) > maxPasswordLen || hasControl(req.Password.Reveal())) {
		p.add("password", ProblemInvalid)
	}
	// The stored password is only used with the server name, port and
	// encryption it was entered for: otherwise changing one of them would
	// be a way to read it.
	sameServer := strings.EqualFold(next.Host, old.Host) && next.Port == old.Port && next.Security == old.Security
	if next.PasswordEncrypted != "" && !sameServer {
		p.add("password", ProblemPasswordForServer)
	}
	if len(p) > 0 {
		refuse(http.StatusBadRequest, ErrorResponse{Error: CodeInvalidSettings, Fields: p}, CodeInvalidSettings+": "+p.String())
		return
	}
	if newPassword {
		enc, err := s.o.Secrets.Encrypt(*req.Password)
		if err != nil {
			s.log.Error("cannot encrypt the mail password", "error", err)
			e.Err = err
			httpjson.Error(w, http.StatusInternalServerError, CodeSaveFailed)
			return
		}
		next.PasswordEncrypted = enc
	}
	if err := writeJSON(s.settingsPath, next); err != nil {
		s.log.Error("cannot write the notification settings", "error", err)
		e.Err = err
		httpjson.Error(w, http.StatusInternalServerError, CodeSaveFailed)
		return
	}
	s.mu.Lock()
	s.settings = next
	s.state.settingsChanged(next.Settings)
	s.saveStateLocked()
	s.mu.Unlock()
	if next.DriveCheckIntervalSeconds != old.DriveCheckIntervalSeconds {
		select {
		case s.driveWake <- struct{}{}:
		default:
		}
	}

	e.Change = changes(old.Settings, next.Settings)
	e.Details = []slog.Attr{slog.String("login_data", loginChange(old.PasswordEncrypted != "", next.PasswordEncrypted != "", newPassword))}
	httpjson.Write(w, http.StatusOK, s.response())
}

// loginChange says in the audit log what happened to the password, never
// its value. ("password" in the field name would be redacted.)
func loginChange(before, after, entered bool) string {
	switch {
	case entered:
		return "set"
	case before && !after:
		return "removed"
	}
	return "unchanged"
}

// changes lists the settings that differ, for the audit log.
func changes(old, next Settings) *audit.Change {
	before, after := toMap(old), toMap(next)
	for k := range before {
		if reflect.DeepEqual(before[k], after[k]) {
			delete(before, k)
			delete(after, k)
		}
	}
	if len(before) == 0 {
		return nil
	}
	return &audit.Change{Old: before, New: after}
}

func toMap(s Settings) map[string]any {
	var m map[string]any
	data, _ := json.Marshal(s) // plain struct, cannot fail
	_ = json.Unmarshal(data, &m)
	return m
}

// handleTest sends a test mail with the saved settings, also while
// notifications are switched off.
func (s *Service) handleTest(w http.ResponseWriter, r *http.Request) {
	e := entry(r, auditTest)
	defer func() { s.o.Audit.Record(e) }()

	s.mu.Lock()
	set := s.settings
	now := s.now()
	wait := TestInterval - now.Sub(s.lastTest)
	limited := !s.lastTest.IsZero() && wait > 0 && wait <= TestInterval
	p := set.validate(set.PasswordEncrypted != "", true)
	if !limited && len(p) == 0 {
		s.lastTest = now
	}
	s.mu.Unlock()
	switch {
	case limited:
		e.Err, e.Refused = errors.New(CodeRateLimited), true
		secs := int(math.Ceil(wait.Seconds()))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		httpjson.Write(w, http.StatusTooManyRequests, ErrorResponse{Error: CodeRateLimited, RetryAfterSeconds: secs})
		return
	case len(p) > 0:
		e.Err, e.Refused = errors.New(CodeIncomplete+": "+p.String()), true
		httpjson.Write(w, http.StatusConflict, ErrorResponse{Error: CodeIncomplete, Fields: p})
		return
	}

	tr := translator(locales[set.Language])
	subject := "[hamstor " + s.o.Hostname + "] " + tr.t("subject.test")
	rejected, err := s.send(r.Context(), set, newMailID(), subject, tr.t("test.body", "host", s.o.Hostname)+"\n")
	if err != nil {
		e.Err = err
		httpjson.Write(w, http.StatusBadGateway, ErrorResponse{Error: CodeTestFailed, Reason: err.Code, Message: err.Message})
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]int{"recipients": len(set.Recipients) - rejected, "rejected": rejected})
}

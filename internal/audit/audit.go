// SPDX-License-Identifier: AGPL-3.0-only

// Package audit records write actions in the audit log (journald, field
// log_type=audit).
//
// Each record carries: time (slog's time field), user, source_ip, action,
// target, result ("success", "refused" with the reason, or "error" with the
// error message), and for changes old_value and new_value, or old_<field> and
// new_<field> for each field if the value has several (see values.go). Automatic
// actions use the user "system". Successful actions are logged at INFO,
// refused and failed ones at WARN.
//
// Sensitive values are redacted: secrets.Secret values, entries with keys
// containing password/secret/token/key, and old and new value as a whole
// if the action or target names such a field (e.g. "smtp.password").
// Error messages are logged as they are, so callers must not put secrets
// into them.
package audit

import (
	"context"
	"log/slog"

	"github.com/hamstor-nas/hamstor/internal/logging"
)

// SystemUser is the user for automatic actions (service start, scheduled
// snapshots, ...).
const SystemUser = "system"

// Values of the result field.
const (
	ResultSuccess = "success"
	ResultRefused = "refused"
	ResultError   = "error"
)

// Entry is one write action.
type Entry struct {
	// User is the logged-in user, or SystemUser for automatic actions.
	User string
	// SourceIP is the client address; empty for automatic actions.
	SourceIP string
	// Action names what was done, e.g. "pool.create" or "service.start".
	Action string
	// Target is the object acted on, e.g. a pool or user name.
	Target string
	// Err is nil on success, otherwise the error that occurred, or the
	// reason why the action was refused if Refused is set.
	Err error
	// Refused marks an action that was not carried out because a check
	// rejected it (confirmation, precondition, lock, ...): result
	// "refused" with the field reason instead of "error".
	Refused bool
	// Details are further fields of the action, e.g. options such as
	// readonly=true. Values under sensitive keys are redacted.
	Details []slog.Attr
	// Change optionally holds the value before and after.
	Change *Change
}

// Change is the value before and after a change, e.g. a quota from "10G"
// to "20G"; nil if there was or is none. A map with string keys holds several
// fields.
type Change struct {
	Old any
	New any
}

// Logger writes audit records.
type Logger struct {
	log *slog.Logger // log_type=audit
	app *slog.Logger // log_type=app, for problems with the records themselves
}

// New returns an audit logger. Records go to logs.Audit (log_type=audit);
// warnings about incomplete records go to logs.App (log_type=app).
func New(logs logging.Loggers) *Logger {
	return &Logger{log: logs.Audit, app: logs.App}
}

// UnknownUser is logged when the caller did not set Entry.User.
const UnknownUser = "unknown"

// Record writes one audit record: at INFO on success, at WARN on failure.
// An entry without a user is logged with UnknownUser, and a WARN in the
// application log points out the missing user.
func (a *Logger) Record(e Entry) {
	user := e.User
	if user == "" {
		user = UnknownUser
		a.app.Warn("audit entry without user; the caller did not set a user",
			"action", e.Action, "target", e.Target)
	}
	attrs := []slog.Attr{
		slog.String("user", user),
		slog.String("source_ip", e.SourceIP),
		slog.String("action", e.Action),
		slog.String("target", e.Target),
	}
	for _, d := range e.Details {
		if logging.IsSensitiveKey(d.Key) {
			d = slog.String(d.Key, logging.Redacted)
		}
		attrs = append(attrs, d)
	}
	switch {
	case e.Err == nil:
		attrs = append(attrs, slog.String("result", ResultSuccess))
	case e.Refused:
		attrs = append(attrs, slog.String("result", ResultRefused), slog.String("reason", e.Err.Error()))
	default:
		attrs = append(attrs, slog.String("result", ResultError), slog.String("error", e.Err.Error()))
	}
	if e.Change != nil {
		oldV, newV := logging.Redact(e.Change.Old), logging.Redact(e.Change.New)
		if logging.IsSensitiveKey(e.Action) || logging.IsSensitiveKey(e.Target) {
			oldV, newV = logging.Redacted, logging.Redacted
		}
		attrs = append(attrs, changeAttrs(oldV, newV)...)
	}
	level := slog.LevelInfo
	if e.Err != nil {
		level = slog.LevelWarn
	}
	a.log.LogAttrs(context.Background(), level, "audit", attrs...)
}

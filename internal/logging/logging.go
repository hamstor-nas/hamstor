// SPDX-License-Identifier: AGPL-3.0-only

// Package logging sets up structured logging via log/slog.
//
// Logs go to stderr, where journald picks them up when running as a systemd
// service. Every record carries a "log_type" field so that the application
// log and the audit log can be told apart and filtered separately.
//
// Both logs redact sensitive values: secrets.Secret values and values whose
// key contains "password", "secret", "token" or "key" appear as "***". By-id
// names and WWNs of drives, which can contain the serial number, appear as
// "[device]" (package driveid).
package logging

import (
	"io"
	"log/slog"
)

// Values of the log_type field.
const (
	TypeApp   = "app"
	TypeAudit = "audit"
)

// Loggers bundles the application log and the audit log.
type Loggers struct {
	// App receives start and stop, configuration errors, internal errors
	// and warnings.
	App *slog.Logger
	// Audit receives one record per write action; use it through
	// package audit.
	Audit *slog.Logger
}

// New creates both loggers writing to w at the given minimum level.
func New(w io.Writer, level slog.Level) Loggers {
	base := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: replaceAttr,
	}))
	return Loggers{
		App:   base.With("log_type", TypeApp),
		Audit: base.With("log_type", TypeAudit),
	}
}

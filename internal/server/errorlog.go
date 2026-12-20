// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"context"
	"log"
	"log/slog"
	"strings"
)

// untrustedCertAlerts are TLS alerts a client sends when it does not (yet)
// trust the self-signed certificate. They are expected until the user has
// accepted the certificate in the browser, so they are logged at DEBUG.
// "unknown certificate" also matches "unknown certificate authority".
var untrustedCertAlerts = []string{
	"remote error: tls: unknown certificate",
	"remote error: tls: bad certificate",
}

// NewErrorLog returns a logger for http.Server.ErrorLog that forwards the
// messages of the HTTP server to l. TLS handshake errors caused by a client
// that does not trust the certificate are logged at DEBUG, all other
// messages at WARN.
func NewErrorLog(l *slog.Logger) *log.Logger {
	return log.New(errorLogWriter{l}, "", 0)
}

type errorLogWriter struct {
	log *slog.Logger
}

func (w errorLogWriter) Write(p []byte) (int, error) {
	msg := strings.TrimRight(string(p), "\n")
	w.log.Log(context.Background(), errorLogLevel(msg), msg)
	return len(p), nil
}

func errorLogLevel(msg string) slog.Level {
	if strings.Contains(msg, "TLS handshake error") {
		for _, alert := range untrustedCertAlerts {
			if strings.Contains(msg, alert) {
				return slog.LevelDebug
			}
		}
	}
	return slog.LevelWarn
}

// SPDX-License-Identifier: AGPL-3.0-only

package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestLogTypeField(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, slog.LevelInfo)

	l.App.Info("started")
	l.Audit.Info("pool created")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 log lines, got %d: %q", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], "log_type=app") {
		t.Errorf("app line lacks log_type=app: %q", lines[0])
	}
	if !strings.Contains(lines[1], "log_type=audit") {
		t.Errorf("audit line lacks log_type=audit: %q", lines[1])
	}
}

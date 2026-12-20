// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/notify"
	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// The notification endpoints need a session, and the CSRF header to write.
func TestNotificationRoutesAuth(t *testing.T) {
	dir := t.TempDir()
	var log bytes.Buffer
	logs := logging.New(&log, slog.LevelInfo)
	svc, err := notify.New(notify.Options{
		StateDir: dir, Secrets: secrets.NewStore(dir), Hostname: "nas", Audit: audit.New(logs), Log: logs.App,
		Pools:  func(context.Context) zfs.Status { return zfs.Status{} },
		Drives: func(context.Context, time.Duration) drives.Status { return drives.Status{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Version: "test", SPA: fstest.MapFS{"index.html": {Data: []byte(indexHTML)}}, Log: discardLog,
		Auth: newTestAuth(), Modules: []Module{svc}})
	cookie, csrf := login(t, h)
	const body = `{"language":"de"}`
	for _, rt := range []struct {
		method, path, body string
		want               int // with session and CSRF header
	}{
		{"GET", "/api/alerts/active", "", 200},
		{"GET", "/api/event-log", "", 200},
		{"GET", "/api/notifications/settings", "", 200},
		{"PUT", "/api/notifications/settings", body, 200},
		{"POST", "/api/notifications/test", "", 409}, // no mail server set
	} {
		if rec := serve(h, rt.method, rt.path, rt.body, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without session: %d", rt.method, rt.path, rec.Code)
		}
		withSession := func(r *http.Request) { r.AddCookie(cookie) }
		if rt.method != "GET" {
			if rec := serve(h, rt.method, rt.path, rt.body, withSession); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s without CSRF header: %d", rt.method, rt.path, rec.Code)
			}
		}
		rec := serve(h, rt.method, rt.path, rt.body, func(r *http.Request) {
			withSession(r)
			r.Header.Set(auth.CSRFHeader, csrf)
		})
		if rec.Code != rt.want {
			t.Errorf("%s %s: %d, want %d: %s", rt.method, rt.path, rec.Code, rt.want, rec.Body)
		}
	}
	for _, want := range []string{"user=admin", "action=notifications.settings.update", "old_language=en", "new_language=de",
		"action=notifications.test", "result=refused"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("audit log lacks %q:\n%s", want, log.String())
		}
	}
	if n := strings.Count(log.String(), "log_type=audit"); n != 2 {
		t.Errorf("%d audit entries, want 2", n)
	}
}

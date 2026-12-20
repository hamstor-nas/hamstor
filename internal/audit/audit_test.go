// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/secrets"
)

const dummy = "dummy-value-0815"

func newTestLogger() (*Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return New(logging.New(&buf, slog.LevelInfo)), &buf
}

func assertContains(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("audit record lacks %q:\n%s", w, strings.ReplaceAll(out, dummy, "[LEAKED]"))
		}
	}
}

func TestRecordSuccess(t *testing.T) {
	a, buf := newTestLogger()
	a.Record(Entry{User: "alice", SourceIP: "192.0.2.7", Action: "dataset.set", Target: "tank/media",
		Change: &Change{Old: "10G", New: "20G"}})

	assertContains(t, buf.String(),
		"time=", "level=INFO msg=audit", "log_type=audit",
		"user=alice", "source_ip=192.0.2.7", "action=dataset.set", "target=tank/media",
		"result=success", "old_value=10G", "new_value=20G")
	if strings.Contains(buf.String(), "error=") {
		t.Error("successful record has an error field")
	}
}

func TestRecordError(t *testing.T) {
	a, buf := newTestLogger()
	a.Record(Entry{User: "alice", SourceIP: "192.0.2.7", Action: "pool.destroy", Target: "tank",
		Err: errors.New("pool is busy")})

	assertContains(t, buf.String(), "level=WARN msg=audit", "result=error", `error="pool is busy"`)
	if strings.Contains(buf.String(), "old_value") {
		t.Error("record without change has old_value")
	}
}

func TestRecordRefused(t *testing.T) {
	a, buf := newTestLogger()
	a.Record(Entry{User: "alice", SourceIP: "192.0.2.7", Action: "zfs.scrub.pause", Target: "tank",
		Err: errors.New("no_scrub_running"), Refused: true})
	assertContains(t, buf.String(), "level=WARN msg=audit", "result=refused", "reason=no_scrub_running")
	if strings.Contains(buf.String(), "error=") || strings.Contains(buf.String(), "result=error") {
		t.Errorf("refused record has an error: %s", buf)
	}
	// Refused without a reason is a success (nothing to refuse).
	buf.Reset()
	a.Record(Entry{User: "alice", Action: "x", Target: "y", Refused: true})
	assertContains(t, buf.String(), "result=success")
}

func TestRecordDetails(t *testing.T) {
	a, buf := newTestLogger()
	a.Record(Entry{User: "alice", Action: "zfs.pool.import", Target: "tank",
		Details: []slog.Attr{slog.String("guid", "123"), slog.Bool("readonly", true), slog.String("api_token", "s3cret")}})
	assertContains(t, buf.String(), "target=tank guid=123 readonly=true api_token=*** result=success")
	if strings.Contains(buf.String(), "s3cret") {
		t.Errorf("secret detail logged: %s", buf)
	}
}

func TestRecordSystemUser(t *testing.T) {
	a, buf := newTestLogger()
	a.Record(Entry{User: SystemUser, Action: "service.start", Target: "hamstor"})
	assertContains(t, buf.String(), "user=system", `source_ip=""`, "action=service.start")
}

func TestRecordEmptyUser(t *testing.T) {
	a, buf := newTestLogger()
	a.Record(Entry{Action: "pool.create", Target: "tank"})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected an app warning and an audit record, got:\n%s", buf.String())
	}
	assertContains(t, lines[0], "level=WARN", "log_type=app", "did not set a user", "action=pool.create", "target=tank")
	assertContains(t, lines[1], "log_type=audit", "user=unknown", "level=INFO")
}

func TestRecordWithUserHasNoAppWarning(t *testing.T) {
	a, buf := newTestLogger()
	a.Record(Entry{User: "alice", Action: "pool.create", Target: "tank"})
	if strings.Contains(buf.String(), "log_type=app") {
		t.Errorf("unexpected app log record:\n%s", buf.String())
	}
}

func TestRecordRedaction(t *testing.T) {
	a, buf := newTestLogger()

	// Secret values.
	a.Record(Entry{User: "alice", Action: "user.password", Target: "bob",
		Change: &Change{Old: secrets.NewSecret(dummy), New: secrets.NewSecret(dummy)}})
	// Sensitive target: plain old and new values are hidden as well.
	a.Record(Entry{User: "alice", Action: "settings.set", Target: "smtp.password",
		Change: &Change{Old: dummy, New: dummy}})
	// Sensitive keys inside structured values.
	a.Record(Entry{User: "alice", Action: "settings.set", Target: "smtp",
		Change: &Change{
			Old: map[string]any{"host": "old.example", "password": dummy},
			New: map[string]any{"host": "new.example", "auth": map[string]any{"token": dummy}},
		}})

	out := buf.String()
	if strings.Contains(out, dummy) {
		t.Fatalf("audit log leaks a sensitive value:\n%s", strings.ReplaceAll(out, dummy, "[LEAKED]"))
	}
	assertContains(t, out, "old_value=***", "new_value=***", "old_host=old.example", "new_host=new.example", "old_password=***", "new_auth=token:***", "old_auth=none")
}

type named struct{}

func (named) String() string { return "hourly:2,daily:0" }

// The values are readable, and not how Go prints them.
func TestRecordValues(t *testing.T) {
	var missing *int
	seven := 7
	for _, tc := range []struct {
		old, new any
		want     string
	}{
		{nil, "20G", "old_value=none new_value=20G"},
		{"", nil, `old_value="" new_value=none`},
		{true, 5, "old_value=true new_value=5"},
		{missing, &seven, "old_value=none new_value=7"},
		{[]string{}, []string{"a", "b"}, "old_value=none new_value=a,b"},
		{nil, nil, "old_value=none new_value=none"},
		{nil, map[string]any{"keep": named{}, "enabled": true}, "old_enabled=none old_keep=none new_enabled=true new_keep=hourly:2,daily:0"},
		{map[string]any{"enabled": false}, nil, "old_enabled=false new_enabled=none"},
		{map[string]any{"port": float64(25000000)}, map[string]any{"port": float64(587)}, "old_port=25000000 new_port=587"},
		{map[string]any{"groups": map[string]any{"b": true, "a": false}}, map[string]any{"groups": map[string]any{}}, "old_groups=a:false,b:true new_groups=none"},
		{"x", map[string]any{"a": 1}, "old_value=x new_value=a:1"},
	} {
		a, buf := newTestLogger()
		a.Record(Entry{User: "alice", Action: "x", Target: "y", Change: &Change{Old: tc.old, New: tc.new}})
		if out := buf.String(); !strings.Contains(out, "result=success "+tc.want+"\n") || strings.Contains(out, "map[") || strings.Contains(out, "<nil>") {
			t.Errorf("%v -> %v: %s", tc.old, tc.new, out)
		}
	}
}

func TestAppLogStillWorks(t *testing.T) {
	var buf bytes.Buffer
	logs := logging.New(&buf, slog.LevelInfo)
	New(logs).Record(Entry{User: SystemUser, Action: "service.start"})
	logs.App.Info("started")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "log_type=audit") || !strings.Contains(lines[1], "log_type=app") {
		t.Errorf("unexpected log output:\n%s", buf.String())
	}
}

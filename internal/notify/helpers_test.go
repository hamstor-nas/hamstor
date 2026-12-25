// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/drives"
	"github.com/hamstor-nas/hamstor/internal/logging"
	"github.com/hamstor-nas/hamstor/internal/secrets"
	"github.com/hamstor-nas/hamstor/internal/sysinfo"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Dummy values, checked to be absent from logs and API answers.
const (
	testPassword = "dummy-mail-pw-4711"
	testSerial   = "DUMMYSERIAL0815"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type env struct {
	t        *testing.T
	dir      string
	svc      *Service
	smtp     *fakeSMTP
	log      *syncBuffer
	clock    time.Time
	pools    zfs.Status
	drives   drives.Status
	policies []zfs.PolicyStatus
	memory   sysinfo.ECC
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), smtp: newFakeSMTP(t), log: &syncBuffer{}, clock: time.Unix(1796000000, 0).UTC()}
	e.pools = zfs.Status{Available: true, Pools: []zfs.Pool{}}
	e.drives = drives.Status{Available: true, Drives: []drives.Drive{}}
	e.memory = sysinfo.ECC{Controllers: []sysinfo.MemoryController{}}
	e.restart()
	return e
}

// restart creates the service again from the files on disk.
func (e *env) restart() {
	e.t.Helper()
	logs := logging.New(e.log, slog.LevelDebug)
	svc, err := New(Options{
		StateDir: e.dir, Secrets: secrets.NewStore(e.dir),
		Pools:    func(context.Context) zfs.Status { return e.pools },
		Drives:   func(context.Context, time.Duration) drives.Status { return e.drives },
		Policies: func() []zfs.PolicyStatus { return e.policies },
		Memory:   func() sysinfo.ECC { return e.memory },
		Hostname: "nas", Audit: audit.New(logs), Log: logs.App,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.svc = svc
	svc.now = func() time.Time { return e.clock }
	svc.state.afterLoad(e.clock)
	svc.sender.rootCAs = e.smtp.pool
	svc.sender.connectTimeout, svc.sender.sendTimeout = 5*time.Second, 5*time.Second
}

// do sends a request to the module's routes.
func (e *env) do(method, path, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	e.svc.Routes(mux)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// enable saves settings for the fake server without TLS and login; mod
// changes fields before saving.
func (e *env) enable(mod ...func(map[string]any)) *httptest.ResponseRecorder {
	e.t.Helper()
	m := map[string]any{
		"enabled": true, "host": "localhost", "port": e.smtp.port(), "security": "none",
		"from": "hamstor@example.org", "recipients": []string{"admin@example.org"},
	}
	for _, f := range mod {
		f(m)
	}
	body, _ := json.Marshal(m)
	rec := e.do(http.MethodPut, "/api/notifications/settings", string(body))
	if len(mod) == 0 && rec.Code != http.StatusOK {
		e.t.Fatalf("save settings: %d %s", rec.Code, rec.Body)
	}
	return rec
}

// after moves the clock, then checks pools and drives and sends.
func (e *env) after(d time.Duration) {
	e.clock = e.clock.Add(d)
	e.svc.checkPools(context.Background())
	e.svc.checkDrives(context.Background())
	e.svc.sendDue(context.Background())
}

// mails returns the mails received so far and fails unless there are n.
func (e *env) mails(n int) []gotMail {
	e.t.Helper()
	got := e.smtp.received()
	if len(got) != n {
		subjects := []string{}
		for _, m := range got {
			subjects = append(subjects, m.subject)
		}
		e.t.Fatalf("%d mails, want %d: %q", len(got), n, subjects)
	}
	return got
}

func (e *env) alerts() string {
	var l []string
	for _, a := range e.svc.Live().Alerts {
		l = append(l, a.Type+":"+a.Object+":"+a.Severity)
	}
	return strings.Join(l, " ")
}

// eventTypes lists the event log, oldest first.
func (e *env) eventTypes() string {
	var l []string
	for _, ev := range e.svc.events.Events {
		l = append(l, ev.Type)
	}
	return strings.Join(l, " ")
}

// noLeak fails if the password (plain or base64) or a full serial number is in
// a mail, the log, an API answer or a file.
func (e *env) noLeak() {
	e.t.Helper()
	places := map[string]string{"log": e.log.String()}
	for _, p := range []string{"/api/alerts/active", "/api/event-log", "/api/notifications/settings"} {
		places[p] = e.do(http.MethodGet, p, "").Body.String()
	}
	live, _ := json.Marshal(e.svc.Live())
	places["live"] = string(live)
	for i, m := range e.smtp.received() {
		places["mail "+strconv.Itoa(i)] = m.subject + "\n" + m.body
	}
	stateData, _ := os.ReadFile(filepath.Join(e.dir, EventDir, stateFile))
	places["state file"] = string(stateData)
	events, _ := os.ReadFile(filepath.Join(e.dir, EventDir, eventFile))
	places["event log file"] = string(events)
	for where, text := range places {
		if hasPassword(text) || strings.Contains(text, testSerial) {
			e.t.Errorf("%s contains a password or serial number", where)
		}
	}
	for _, f := range []string{SettingsFile, filepath.Join(EventDir, stateFile)} {
		data, _ := os.ReadFile(filepath.Join(e.dir, f))
		if hasPassword(string(data)) {
			e.t.Errorf("%s contains the password", f)
		}
	}
}

func (e *env) setPool(health string) {
	e.pools.Pools = []zfs.Pool{{Name: "tank", Health: health}}
}

func drive(id, state, health string, reasons ...drives.Reason) drives.Drive {
	if reasons == nil {
		reasons = []drives.Reason{}
	}
	return drives.Drive{ID: id, Model: "Model X", Serial: testSerial + id, Size: 1000,
		Smart: drives.Smart{State: state}, Health: drives.Health{State: health, Reasons: reasons}}
}

func (e *env) setDrive(d drives.Drive) { e.drives.Drives = []drives.Drive{d} }

func i64(v int64) *int64 { return &v }

func u64(v uint64) *uint64 { return &v }

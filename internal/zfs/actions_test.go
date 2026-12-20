// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/logging"
)

type actionEnv struct {
	svc     *Service
	runner  *fakeRunner
	actions *Actions
	audit   *strings.Builder
	app     *strings.Builder
	zpool   string
}

// newActionEnv returns actions on a fake system in the given fixture
// scenario (see testService).
func newActionEnv(t *testing.T, scenario string) *actionEnv {
	t.Helper()
	svc, r, app := testService(t, scenario)
	auditBuf := &strings.Builder{}
	al := audit.New(logging.Loggers{
		App:   slog.New(slog.NewTextHandler(app, nil)),
		Audit: slog.New(slog.NewTextHandler(auditBuf, nil)),
	})
	a := NewActions(svc, al, slog.New(slog.NewTextHandler(app, nil)), []string{"/srv/pools"})
	a.identify = func(*http.Request) (string, string) { return "alice", "192.0.2.10" }
	return &actionEnv{svc: svc, runner: r, actions: a, audit: auditBuf, app: app, zpool: svc.zpoolPath}
}

func (e *actionEnv) do(method, target, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	e.actions.Routes(mux)
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func (e *actionEnv) ran(args ...string) bool {
	want := commandName(e.zpool, args)
	e.runner.mu.Lock()
	defer e.runner.mu.Unlock()
	for _, c := range e.runner.calls {
		if c == want {
			return true
		}
	}
	return false
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) ActionErrorBody {
	t.Helper()
	var b ActionErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return b
}

func TestOperationTable(t *testing.T) {
	want := map[string]struct {
		audit, confirm      string
		args                []string
		readOnlyOK, guarded bool
	}{
		ActionScrubStart: {"zfs.scrub.start", ConfirmSimple, []string{"scrub", "tank"}, false, false},
		ActionScrubPause: {"zfs.scrub.pause", ConfirmSimple, []string{"scrub", "-p", "tank"}, false, false},
		ActionScrubStop:  {"zfs.scrub.stop", ConfirmSimple, []string{"scrub", "-s", "tank"}, false, false},
		ActionClear:      {"zfs.clear", ConfirmSimple, []string{"clear", "tank"}, false, false},
		ActionExport:     {"zfs.pool.export", ConfirmTyped, []string{"export", "tank"}, true, true},
	}
	if len(operations) != len(want) {
		t.Fatalf("%d operations, want %d", len(operations), len(want))
	}
	for id, w := range want {
		op, ok := operations[id]
		if !ok {
			t.Errorf("missing %s", id)
			continue
		}
		if op.audit != w.audit || op.confirm != w.confirm || op.timeout <= 0 ||
			op.readOnlyOK != w.readOnlyOK || op.guarded != w.guarded {
			t.Errorf("%s: %+v", id, op)
		}
		if got := strings.Join(op.args("tank"), " "); got != strings.Join(w.args, " ") {
			t.Errorf("%s: args %q", id, got)
		}
	}
}

func TestPreconditions(t *testing.T) {
	scan := func(fn, state string, paused bool) Pool {
		return Pool{Name: "tank", Scan: Scan{Function: fn, State: state, Paused: paused}}
	}
	for _, tc := range []struct {
		name               string
		pool               Pool
		start, pause, stop string
	}{
		{"never scanned", scan(ScanNone, ScanStateNone, false), "", CodeNoScrubRunning, CodeNoScrubRunning},
		{"scrub finished", scan(ScanScrub, ScanStateFinished, false), "", CodeNoScrubRunning, CodeNoScrubRunning},
		{"scrub canceled", scan(ScanScrub, ScanStateCanceled, false), "", CodeNoScrubRunning, CodeNoScrubRunning},
		{"scrub running", scan(ScanScrub, ScanStateScanning, false), CodeScrubRunning, "", ""},
		{"scrub paused", scan(ScanScrub, ScanStateScanning, true), "", CodeScrubPaused, ""},
		{"error scrub running", scan(ScanErrorScrub, ScanStateScanning, false), CodeScrubRunning, CodeNoScrubRunning, CodeNoScrubRunning},
		{"resilver running", scan(ScanResilver, ScanStateScanning, false), CodeResilverRunning, CodeNoScrubRunning, CodeNoScrubRunning},
		{"resilver finished", scan(ScanResilver, ScanStateFinished, false), "", CodeNoScrubRunning, CodeNoScrubRunning},
		{"unknown state", scan(ScanScrub, ScanStateUnknown, false), "", "", ""},
	} {
		if got := checkScrubStart(tc.pool); got != tc.start {
			t.Errorf("%s: start %q, want %q", tc.name, got, tc.start)
		}
		if got := checkScrubPause(tc.pool); got != tc.pause {
			t.Errorf("%s: pause %q, want %q", tc.name, got, tc.pause)
		}
		if got := checkScrubStop(tc.pool); got != tc.stop {
			t.Errorf("%s: stop %q, want %q", tc.name, got, tc.stop)
		}
		if got := operations[ActionClear].check(tc.pool); got != "" {
			t.Errorf("%s: clear %q", tc.name, got)
		}
	}
}

func TestPreview(t *testing.T) {
	for _, tc := range []struct {
		pool string
		args []string
		want string
	}{
		{"tank", []string{"scrub", "tank"}, "/usr/sbin/zpool scrub tank"},
		{"tank", []string{"scrub", "-p", "tank"}, "/usr/sbin/zpool scrub -p tank"},
		{"my pool", []string{"clear", "my pool"}, "/usr/sbin/zpool clear 'my pool'"},
		{"a.b:c_d-1", []string{"scrub", "-s", "a.b:c_d-1"}, "/usr/sbin/zpool scrub -s a.b:c_d-1"},
	} {
		if got := preview(ZpoolPath, tc.args); got != tc.want {
			t.Errorf("preview %q, want %q", got, tc.want)
		}
	}
}

func TestPreviewEndpoint(t *testing.T) {
	e := newActionEnv(t, "real/scrub-running")
	rec := e.do(http.MethodGet, "/api/pools/tank/actions/scrub-pause", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	var info ActionInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	want := ActionInfo{Action: ActionScrubPause, Pool: "tank", Confirm: ConfirmSimple, Command: e.zpool + " scrub -p tank", Allowed: true}
	if !reflect.DeepEqual(info, want) {
		t.Errorf("preview %+v, want %+v", info, want)
	}

	rec = e.do(http.MethodGet, "/api/pools/tank/actions/scrub-start", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if info.Allowed || info.Reason != CodeScrubRunning {
		t.Errorf("start while scrubbing: %+v", info)
	}
	if e.ran("scrub", "tank") || e.ran("scrub", "-p", "tank") {
		t.Error("the preview ran a write command")
	}
	if e.audit.Len() != 0 {
		t.Errorf("the preview wrote an audit entry: %s", e.audit)
	}
}

func TestRunSuccess(t *testing.T) {
	for _, tc := range []struct {
		scenario, action string
		args             []string
		audit            string
	}{
		{"real/healthy", ActionScrubStart, []string{"scrub", "tank"}, "zfs.scrub.start"},
		{"real/scrub-running", ActionScrubPause, []string{"scrub", "-p", "tank"}, "zfs.scrub.pause"},
		{"real/scrub-running", ActionScrubStop, []string{"scrub", "-s", "tank"}, "zfs.scrub.stop"},
		{"real/degraded", ActionClear, []string{"clear", "tank"}, "zfs.clear"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			e := newActionEnv(t, tc.scenario)
			e.runner.set(e.zpool, tc.args, nil, nil)
			rec := e.do(http.MethodPost, "/api/pools/tank/actions/"+tc.action, `{"confirm":true}`)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d %s", rec.Code, rec.Body)
			}
			var res ActionResult
			_ = json.Unmarshal(rec.Body.Bytes(), &res)
			if res.Result != "success" || res.Command != preview(e.zpool, tc.args) || res.Pool != "tank" {
				t.Errorf("result %+v", res)
			}
			if !e.ran(tc.args...) {
				t.Error("command not run")
			}
			for _, w := range []string{"level=INFO", "user=alice", "source_ip=192.0.2.10", "action=" + tc.audit, "target=tank", "result=success"} {
				if !strings.Contains(e.audit.String(), w) {
					t.Errorf("audit entry lacks %q: %s", w, e.audit)
				}
			}
			if strings.Contains(e.app.String(), "level=WARN") {
				t.Errorf("warning on success: %s", e.app)
			}
		})
	}
}

func TestRunRejected(t *testing.T) {
	for _, tc := range []struct {
		name, scenario, action, body string
		contentType                  string
		status                       int
		code                         string
	}{
		{"no confirmation", "real/healthy", ActionScrubStart, `{}`, "", http.StatusBadRequest, CodeConfirmationRequired},
		{"confirm false", "real/healthy", ActionScrubStart, `{"confirm":false}`, "", http.StatusBadRequest, CodeConfirmationRequired},
		{"not JSON", "real/healthy", ActionScrubStart, `confirm=true`, "application/x-www-form-urlencoded", http.StatusUnsupportedMediaType, "bad_request"},
		{"unknown field", "real/healthy", ActionScrubStart, `{"confirm":true,"args":"-f"}`, "", http.StatusBadRequest, "bad_request"},
		{"bad JSON", "real/healthy", ActionScrubStart, `{"confirm":`, "", http.StatusBadRequest, "bad_request"},
		{"unknown pool", "real/healthy", ActionScrubStart, `{"confirm":true}`, "", http.StatusNotFound, CodePoolNotFound},
		{"scrub running", "real/scrub-running", ActionScrubStart, `{"confirm":true}`, "", http.StatusConflict, CodeScrubRunning},
		{"resilver running", "real/resilver-running", ActionScrubStart, `{"confirm":true}`, "", http.StatusConflict, CodeResilverRunning},
		{"pause without scrub", "real/scrub-finished", ActionScrubPause, `{"confirm":true}`, "", http.StatusConflict, CodeNoScrubRunning},
		{"stop without scrub", "real/healthy", ActionScrubStop, `{"confirm":true}`, "", http.StatusConflict, CodeNoScrubRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newActionEnv(t, tc.scenario)
			pool := "tank"
			if tc.name == "unknown pool" {
				pool = "other"
			}
			mux := http.NewServeMux()
			e.actions.Routes(mux)
			req := httptest.NewRequest(http.MethodPost, "/api/pools/"+pool+"/actions/"+tc.action, strings.NewReader(tc.body))
			ct := tc.contentType
			if ct == "" {
				ct = "application/json"
			}
			req.Header.Set("Content-Type", ct)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.status || errorCode(t, rec).Error != tc.code {
				t.Fatalf("status %d body %s, want %d %s", rec.Code, rec.Body, tc.status, tc.code)
			}
			e.runner.mu.Lock()
			for _, c := range e.runner.calls {
				if strings.Contains(c, " scrub") || strings.Contains(c, " clear") {
					t.Errorf("ran %q", c)
				}
			}
			e.runner.mu.Unlock()
			for _, w := range []string{"level=WARN", "user=alice", "target=" + pool, "result=refused", "reason=" + tc.code} {
				if !strings.Contains(e.audit.String(), w) {
					t.Errorf("audit entry lacks %q: %s", w, e.audit)
				}
			}
			if strings.Contains(e.app.String(), "pool action") {
				t.Errorf("refusal in the application log: %s", e.app)
			}
		})
	}
}

func TestRunMalformedNotAudited(t *testing.T) {
	e := newActionEnv(t, "real/healthy")
	for _, tc := range []struct {
		method, target string
		status         int
		code           string
	}{
		{http.MethodPost, "/api/pools/tank/actions/destroy", http.StatusNotFound, CodeUnknownAction},
		{http.MethodGet, "/api/pools/tank/actions/destroy", http.StatusNotFound, CodeUnknownAction},
		{http.MethodPost, "/api/pools/-f/actions/scrub-start", http.StatusBadRequest, CodeInvalidPoolName},
		{http.MethodPost, "/api/pools/mirror1/actions/clear", http.StatusBadRequest, CodeInvalidPoolName},
		{http.MethodGet, "/api/pools/c0d0/actions/clear", http.StatusBadRequest, CodeInvalidPoolName},
		{http.MethodDelete, "/api/pools/tank/actions/clear", http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.MethodPut, "/api/pools/tank/actions/scrub-start", http.StatusMethodNotAllowed, "method_not_allowed"},
	} {
		rec := e.do(tc.method, tc.target, `{"confirm":true}`)
		if rec.Code != tc.status || errorCode(t, rec).Error != tc.code {
			t.Errorf("%s %s: %d %s", tc.method, tc.target, rec.Code, rec.Body)
		}
	}
	if rec := e.do(http.MethodDelete, "/api/pools/tank/actions/clear", ""); rec.Header().Get("Allow") != "GET, HEAD, POST" {
		t.Errorf("Allow %q", rec.Header().Get("Allow"))
	}
	if e.audit.Len() != 0 {
		t.Errorf("audit entries for malformed requests: %s", e.audit)
	}
	if n := e.runner.callCount(); n != 0 {
		t.Errorf("%d commands for malformed requests", n)
	}
}

func TestStaleStateIsNotUsed(t *testing.T) {
	e := newActionEnv(t, "real/healthy")
	e.svc.Status(context.Background()) // remember a good result
	e.runner.set(e.zpool, listArgs, nil, &CommandError{Command: "zpool list", ExitCode: 1, Err: errors.New("exit status 1")})
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/scrub-start", `{"confirm":true}`)
	if rec.Code != http.StatusInternalServerError || errorCode(t, rec).Error != CodeCommandFailed {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	if e.ran("scrub", "tank") {
		t.Error("scrub ran on stale data")
	}
}

func TestTypedConfirmation(t *testing.T) {
	for _, tc := range []struct {
		req  actionRequest
		want string
	}{
		{actionRequest{Confirm: true, ConfirmName: "tank"}, ""},
		{actionRequest{Confirm: true}, CodeConfirmationRequired},
		{actionRequest{ConfirmName: "tank"}, CodeConfirmationRequired},
		{actionRequest{Confirm: true, ConfirmName: "Tank"}, CodeConfirmationMismatch},
		{actionRequest{Confirm: true, ConfirmName: "tank "}, CodeConfirmationMismatch},
		{actionRequest{Confirm: true, ConfirmName: "other"}, CodeConfirmationMismatch},
	} {
		err := checkConfirmation(ConfirmTyped, tc.req, "tank")
		got := ""
		var ae *actionError
		if errors.As(err, &ae) {
			got = ae.code
		}
		if got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.req, got, tc.want)
		}
	}
	// The simple level ignores the name.
	if err := checkConfirmation(ConfirmSimple, actionRequest{Confirm: true, ConfirmName: "other"}, "tank"); err != nil {
		t.Errorf("simple: %v", err)
	}

	// Through the endpoint, with a typed operation registered for the test.
	operations["test-typed"] = operation{
		audit: "zfs.test", confirm: ConfirmTyped, timeout: ActionTimeout,
		args:  func(pool string) []string { return []string{"clear", pool} },
		check: func(Pool) string { return "" },
	}
	t.Cleanup(func() { delete(operations, "test-typed") })
	e := newActionEnv(t, "real/healthy")
	e.runner.set(e.zpool, []string{"clear", "tank"}, nil, nil)
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/test-typed", `{"confirm":true,"confirm_name":"tanks"}`)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec).Error != CodeConfirmationMismatch || e.ran("clear", "tank") {
		t.Fatalf("mismatch: %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/pools/tank/actions/test-typed", "")
	if !strings.Contains(rec.Body.String(), `"confirm":"typed"`) {
		t.Errorf("preview %s", rec.Body)
	}
	rec = e.do(http.MethodPost, "/api/pools/tank/actions/test-typed", `{"confirm":true,"confirm_name":"tank"}`)
	if rec.Code != http.StatusOK || !e.ran("clear", "tank") {
		t.Fatalf("match: %d %s", rec.Code, rec.Body)
	}
}

// blockingRunner holds zpool scrub until released.
type blockingRunner struct {
	*fakeRunner
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingRunner) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	if len(args) > 0 && args[0] == "scrub" {
		b.once.Do(func() { close(b.started) })
		<-b.release
	}
	return b.fakeRunner.Run(ctx, path, args...)
}

func TestOneActionPerPool(t *testing.T) {
	e := newActionEnv(t, "real/healthy")
	e.runner.set(e.zpool, []string{"scrub", "tank"}, nil, nil)
	e.runner.set(e.zpool, []string{"clear", "tank"}, nil, nil)
	br := &blockingRunner{fakeRunner: e.runner, started: make(chan struct{}), release: make(chan struct{})}
	e.svc.runner = br

	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- e.do(http.MethodPost, "/api/pools/tank/actions/scrub-start", `{"confirm":true}`) }()
	<-br.started

	rec := e.do(http.MethodPost, "/api/pools/tank/actions/clear", `{"confirm":true}`)
	if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeActionInProgress {
		t.Errorf("second action: %d %s", rec.Code, rec.Body)
	}
	close(br.release)
	if rec := <-done; rec.Code != http.StatusOK {
		t.Errorf("first action: %d %s", rec.Code, rec.Body)
	}
	// The lock is released afterwards.
	if rec := e.do(http.MethodPost, "/api/pools/tank/actions/clear", `{"confirm":true}`); rec.Code != http.StatusOK {
		t.Errorf("after the first action: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(e.audit.String(), "result=refused reason="+CodeActionInProgress) {
		t.Errorf("conflict not audited: %s", e.audit)
	}
}

func TestZpoolErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		stderr string
		status int
		code   string
	}{
		// Real messages of OpenZFS 2.3.9 (Debian 13), C locale.
		{"cannot scrub tank: currently scrubbing; use 'zpool scrub -s' to cancel scrub", http.StatusConflict, CodeScrubRunning},
		{"cannot scrub tank: currently resilvering", http.StatusConflict, CodeResilverRunning},
		{"cannot cancel scrubbing tank: there is no active scrub", http.StatusConflict, CodeNoScrubRunning},
		{"cannot pause scrubbing tank: there is no active scrub", http.StatusConflict, CodeNoScrubRunning},
		{"cannot pause scrubbing tank: scrub is paused; use 'zpool scrub' to resume scrub", http.StatusConflict, CodeScrubPaused},
		{"cannot open 'tank': no such pool", http.StatusNotFound, CodePoolNotFound},
		{"cannot clear errors for tank: pool I/O is currently suspended", http.StatusConflict, CodePoolSuspended},
		{"cannot scrub tank: permission denied", http.StatusInternalServerError, CodeActionFailed},
		{"", http.StatusInternalServerError, CodeActionFailed},
	} {
		ae := mapZpoolError(&CommandError{Command: "zpool", ExitCode: 1, Stderr: tc.stderr, Err: errors.New("exit status 1")})
		if ae.status != tc.status || ae.code != tc.code {
			t.Errorf("%q: %d %s", tc.stderr, ae.status, ae.code)
		}
		if tc.stderr != "" && ae.message != tc.stderr {
			t.Errorf("%q: message %q", tc.stderr, ae.message)
		}
		if tc.stderr == "" && ae.message != "exit status 1" {
			t.Errorf("empty stderr: message %q", ae.message)
		}
	}
	// Timeouts and start failures are no CommandError with stderr.
	if ae := mapZpoolError(errors.New("boom")); ae.code != CodeActionFailed || ae.message != "boom" {
		t.Errorf("plain error: %+v", ae)
	}
	long := strings.Repeat("x", 500) + "\nsecond line"
	if ae := mapZpoolError(&CommandError{Stderr: long, Err: errors.New("x")}); len(ae.message) > maxErrorMessage+len("…") || strings.Contains(ae.message, "second") {
		t.Errorf("long message %d bytes", len(ae.message))
	}
	if ae := mapZpoolError(&CommandError{Stderr: "bad \x1b[31mcolor", Err: errors.New("x")}); strings.ContainsRune(ae.message, 0x1b) {
		t.Errorf("control character kept: %q", ae.message)
	}
}

func TestRunZpoolRefused(t *testing.T) {
	// zpool refuses for a known state reason (e.g. a race with the
	// precondition): a refusal, not an unexpected failure.
	e := newActionEnv(t, "real/scrub-running")
	e.runner.set(e.zpool, []string{"scrub", "-p", "tank"}, nil, &CommandError{
		Command: "zpool scrub -p tank", ExitCode: 1, Err: errors.New("exit status 1"),
		Stderr: "cannot pause scrubbing tank: there is no active scrub",
	})
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/scrub-pause", `{"confirm":true}`)
	b := errorCode(t, rec)
	if rec.Code != http.StatusConflict || b.Error != CodeNoScrubRunning || b.Message != "cannot pause scrubbing tank: there is no active scrub" {
		t.Fatalf("%d %+v", rec.Code, b)
	}
	if !strings.Contains(e.audit.String(), "result=refused") || !strings.Contains(e.audit.String(), "there is no active scrub") {
		t.Errorf("audit %s", e.audit)
	}
	if strings.Contains(e.app.String(), "pool action failed") {
		t.Errorf("refusal in the application log: %s", e.app)
	}
}

func TestRunCommandFailure(t *testing.T) {
	e := newActionEnv(t, "real/healthy")
	e.runner.set(e.zpool, []string{"clear", "tank"}, nil, &CommandError{
		Command: "zpool clear tank", ExitCode: 1, Err: errors.New("exit status 1"),
		Stderr: "cannot clear errors for tank: permission denied",
	})
	rec := e.do(http.MethodPost, "/api/pools/tank/actions/clear", `{"confirm":true}`)
	b := errorCode(t, rec)
	if rec.Code != http.StatusInternalServerError || b.Error != CodeActionFailed || b.Message != "cannot clear errors for tank: permission denied" {
		t.Fatalf("%d %+v", rec.Code, b)
	}
	for _, w := range []string{"level=WARN", "action=zfs.clear", "result=error", "permission denied"} {
		if !strings.Contains(e.audit.String(), w) {
			t.Errorf("audit lacks %q: %s", w, e.audit)
		}
	}
	if !strings.Contains(e.app.String(), "level=WARN") || !strings.Contains(e.app.String(), "pool action failed") {
		t.Errorf("no app warning: %s", e.app)
	}
}

// readOnlyList returns real/list-healthy.json with readonly=on for tank.
func readOnlyList(t *testing.T) []byte {
	t.Helper()
	return listWith(t, "readonly", "on")
}

// listWith returns real/list-healthy.json with a property of tank changed.
func listWith(t *testing.T, property, value string) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(fixture(t, "real/list-healthy.json"), &doc); err != nil {
		t.Fatal(err)
	}
	props := doc["pools"].(map[string]any)["tank"].(map[string]any)["properties"].(map[string]any)
	props[property] = map[string]any{"value": value, "source": map[string]any{"type": "NONE", "data": "-"}}
	b, _ := json.Marshal(doc)
	return b
}

func TestReadOnlyPool(t *testing.T) {
	e := newActionEnv(t, "real/healthy")
	e.runner.set(e.zpool, listArgs, readOnlyList(t), nil)
	st := e.svc.Status(context.Background())
	for _, p := range st.Pools {
		if p.Name == "tank" && !p.ReadOnly {
			t.Fatal("readonly=on not parsed")
		}
	}
	for _, action := range []string{ActionScrubStart, ActionClear} {
		rec := e.do(http.MethodPost, "/api/pools/tank/actions/"+action, `{"confirm":true}`)
		if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodePoolReadOnly {
			t.Errorf("%s: %d %s", action, rec.Code, rec.Body)
		}
	}
	rec := e.do(http.MethodGet, "/api/pools/tank/actions/scrub-start", "")
	if !strings.Contains(rec.Body.String(), `"reason":"pool_read_only"`) {
		t.Errorf("preview %s", rec.Body)
	}
	if e.ran("scrub", "tank") || e.ran("clear", "tank") {
		t.Error("ran a write command on a read-only pool")
	}
}

// stuckRunner never returns from zpool scrub until released, ignoring the
// context (like a process stuck in the kernel).
type stuckRunner struct {
	*fakeRunner
	release chan struct{}
}

func (s *stuckRunner) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	if len(args) > 0 && args[0] == "scrub" {
		<-s.release
		return nil, nil
	}
	return s.fakeRunner.Run(ctx, path, args...)
}

func TestStuckCommand(t *testing.T) {
	operations["test-stuck"] = operation{
		audit: "zfs.test", confirm: ConfirmSimple, timeout: 20 * time.Millisecond,
		args:  func(pool string) []string { return []string{"scrub", pool} },
		check: func(Pool) string { return "" },
	}
	oldGrace := actionGrace
	actionGrace = 20 * time.Millisecond
	t.Cleanup(func() { delete(operations, "test-stuck"); actionGrace = oldGrace })

	e := newActionEnv(t, "real/healthy")
	e.runner.set(e.zpool, []string{"clear", "tank"}, nil, nil)
	sr := &stuckRunner{fakeRunner: e.runner, release: make(chan struct{})}
	e.svc.runner = sr

	rec := e.do(http.MethodPost, "/api/pools/tank/actions/test-stuck", `{"confirm":true}`)
	if rec.Code != http.StatusGatewayTimeout || errorCode(t, rec).Error != CodeActionTimeout {
		t.Fatalf("stuck action: %d %s", rec.Code, rec.Body)
	}
	// The pool stays locked while zpool has not ended.
	if rec := e.do(http.MethodPost, "/api/pools/tank/actions/clear", `{"confirm":true}`); rec.Code != http.StatusConflict {
		t.Errorf("while stuck: %d %s", rec.Code, rec.Body)
	}
	close(sr.release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		rec := e.do(http.MethodPost, "/api/pools/tank/actions/clear", `{"confirm":true}`)
		if rec.Code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lock not released: %d %s", rec.Code, rec.Body)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(e.audit.String(), "error=\"zfs_action_timeout") && !strings.Contains(e.audit.String(), "error=zfs_action_timeout") {
		t.Errorf("timeout not audited: %s", e.audit)
	}
	for _, w := range []string{"did not end in time", "ended after its timeout"} {
		if !strings.Contains(e.app.String(), w) {
			t.Errorf("app log lacks %q: %s", w, e.app)
		}
	}
}

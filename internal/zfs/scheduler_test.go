// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/logging"
)

// simZFS is a small simulation of the pool "tank" with its snapshots. It runs
// the commands of the scheduler and reports every option that is not allowed.
type simZFS struct {
	t        *testing.T
	now      time.Time
	datasets []string
	volume   string // the one that is no file system
	snaps    []*simSnap
	txg      int

	health   string
	free     uint64 // percent
	readonly bool
	gone     bool // the pool is not imported
	readErr  bool
	hangs    bool              // only the pools can be read
	fail     map[string]string // a command that starts with the key fails with this message
	during   func(args []string)
	writes   []string
}

type simSnap struct {
	name            string
	txg             int
	creation        time.Time
	holds           int
	clones          string
	auto, classes   string
	inherited, recv bool // the source of the properties, instead of local
}

func (z *simZFS) Run(_ context.Context, path string, args ...string) ([]byte, error) {
	failed := func(msg string) ([]byte, error) {
		return nil, &CommandError{Command: commandName(path, args), ExitCode: 1, Stderr: msg, Err: io.ErrUnexpectedEOF}
	}
	prop := func(v, source string) map[string]any {
		return map[string]any{"value": v, "source": map[string]string{"type": source, "data": "-"}}
	}
	out := func(v any) ([]byte, error) {
		b, err := json.Marshal(v)
		return b, err
	}
	switch {
	case path == FindmntPath:
		return nil, &CommandError{Command: "findmnt", ExitCode: 1}
	case z.readErr:
		return failed("internal error")
	case reflect.DeepEqual(args, listArgs), reflect.DeepEqual(args, statusArgs):
		if z.gone {
			return out(map[string]any{"pools": map[string]any{}})
		}
		const size = 1000000
		ro := map[bool]string{true: "on", false: "off"}[z.readonly]
		return out(map[string]any{"pools": map[string]any{"tank": map[string]any{"name": "tank", "state": z.health, "properties": map[string]any{
			"size": prop(strconv.Itoa(size), "NONE"), "allocated": prop("0", "NONE"), "free": prop(strconv.FormatUint(size/100*z.free, 10), "NONE"),
			"fragmentation": prop("0", "NONE"), "capacity": prop("0", "NONE"), "health": prop(z.health, "NONE"), "readonly": prop(ro, "NONE")}}}})
	case z.hangs:
		return failed("internal error")
	case reflect.DeepEqual(args, datasetArgs):
		m := map[string]any{}
		for _, d := range z.datasets {
			kind := "FILESYSTEM"
			if d == z.volume {
				kind = "VOLUME"
			}
			m[d] = map[string]any{"name": d, "type": kind, "properties": map[string]any{}}
		}
		return out(map[string]any{"datasets": m})
	case reflect.DeepEqual(args, snapshotArgs):
		m := map[string]any{}
		for _, s := range z.snaps {
			source := "LOCAL"
			if s.inherited {
				source = "INHERITED"
			} else if s.recv {
				source = "RECEIVED"
			}
			dash := func(v string) string {
				if v == "" {
					return "-"
				}
				return v
			}
			m[s.name] = map[string]any{"name": s.name, "type": "SNAPSHOT", "createtxg": strconv.Itoa(s.txg), "properties": map[string]any{
				"used": prop("0", "NONE"), "referenced": prop("0", "NONE"), "creation": prop(strconv.FormatInt(s.creation.Unix(), 10), "NONE"),
				"userrefs": prop(strconv.Itoa(s.holds), "NONE"), "clones": prop(dash(s.clones), "NONE"),
				autoProp: prop(dash(s.auto), source), autoClassesProp: prop(dash(s.classes), source)}}
		}
		return out(map[string]any{"datasets": m})
	}

	// Everything else is a write command.
	z.writes = append(z.writes, strings.Join(args, " "))
	if z.during != nil {
		z.during(args)
	}
	name := args[len(args)-1]
	if !ValidSnapshotName(name) {
		z.t.Errorf("target %q", name)
	}
	options := args[1 : len(args)-1]
	switch args[0] {
	case "snapshot":
		if len(options) != 4 || options[0] != "-o" || options[2] != "-o" || !strings.HasPrefix(options[1], autoProp+"=") || !strings.HasPrefix(options[3], autoClassesProp+"=") {
			z.t.Errorf("options %q", options)
		}
	case "destroy":
		if len(options) != 0 {
			z.t.Errorf("options %q", options)
		}
	case "set":
		if id, ok := strings.CutPrefix(strings.Join(options, " "), autoProp+"="); !ok || !policyID.MatchString(id) {
			z.t.Errorf("options %q", options)
		}
	default:
		z.t.Errorf("command %q", args)
	}
	for start, msg := range z.fail {
		if strings.HasPrefix(strings.Join(args, " "), start) {
			return failed(msg)
		}
	}
	i := slices.IndexFunc(z.snaps, func(s *simSnap) bool { return s.name == name })
	if args[0] == "destroy" {
		switch {
		case i < 0:
			return failed("could not find any snapshots to destroy; check snapshot names.")
		case z.snaps[i].holds > 0 || z.snaps[i].clones != "":
			z.t.Errorf("tried to destroy %s, which has holds or clones", name)
			return failed("cannot destroy snapshot " + name + ": it's being held.")
		}
		z.snaps = slices.Delete(z.snaps, i, i+1)
		return nil, nil
	}
	if args[0] == "set" {
		if i < 0 {
			return failed("cannot open '" + name + "': dataset does not exist")
		}
		_, z.snaps[i].auto, _ = strings.Cut(options[0], "=")
		return nil, nil
	}
	if i >= 0 {
		return failed("cannot create snapshot '" + name + "': dataset already exists")
	}
	_, id, _ := strings.Cut(options[1], "=")
	_, classes, _ := strings.Cut(options[3], "=")
	z.add(&simSnap{name: name, auto: id, classes: classes, creation: z.now})
	return nil, nil
}

func (z *simZFS) add(s *simSnap) *simSnap {
	z.txg++
	s.txg = z.txg
	if s.creation.IsZero() {
		s.creation = z.now
	}
	z.snaps = append(z.snaps, s)
	return s
}

// names are the snapshots, oldest first, without the dataset if it is tank/a.
func (z *simZFS) names() []string {
	out := []string{}
	for _, s := range z.snaps {
		out = append(out, strings.TrimPrefix(s.name, "tank/a@"))
	}
	return out
}

type schedEnv struct {
	*Policies
	z          *simZFS
	dir        string
	auditLog   *strings.Builder
	appLog     *strings.Builder
	configured *Actions
}

func newSchedEnv(t *testing.T, now time.Time) *schedEnv {
	t.Helper()
	svc, _, app := testService(t, "")
	z := &simZFS{t: t, now: now, datasets: []string{"tank", "tank/a", "tank/a/child", "tank/b"}, health: HealthOnline, free: 50}
	svc.runner = z
	auditLog := &strings.Builder{}
	log := slog.New(slog.NewTextHandler(app, nil))
	a := NewActions(svc, audit.New(logging.Loggers{App: log, Audit: slog.New(slog.NewTextHandler(auditLog, nil))}), log, nil)
	a.identify = func(*http.Request) (string, string) { return "alice", "192.0.2.10" }
	e := &schedEnv{z: z, dir: t.TempDir(), auditLog: auditLog, appLog: app, configured: a}
	e.restart()
	return e
}

// restart loads everything from disk again, as a new start of the service.
func (e *schedEnv) restart() {
	e.Policies = NewPolicies(e.configured, e.dir)
	e.Policies.now = func() time.Time { return e.z.now }
}

// set stores a policy as PUT does.
func (e *schedEnv) set(t *testing.T, dataset string, k Keep) Policy {
	t.Helper()
	rec := e.put(dataset, fmt.Sprintf(`{"enabled":true,"keep":{"hourly":%d,"daily":%d,"weekly":%d,"monthly":%d},"confirm":true}`, k.Hourly, k.Daily, k.Weekly, k.Monthly))
	var s PolicyStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return s.Policy
}

func (e *schedEnv) do(method, dataset, body string) *httptest.ResponseRecorder {
	target := "/api/snapshot-policies"
	if dataset != "" {
		target += "/" + dataset
	}
	return e.request(method, target, body)
}

func (e *schedEnv) request(method, target, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	e.Routes(mux)
	e.configured.snapshotRoutes(mux)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func (e *schedEnv) put(dataset, body string) *httptest.ResponseRecorder {
	return e.do(http.MethodPut, dataset, body)
}

// until lets the scheduler run as Run does, until the time is reached.
func (e *schedEnv) until(end time.Time) {
	for {
		wait := e.tick(context.Background())
		if !e.z.now.Add(wait).Before(end) {
			e.z.now = end
			return
		}
		e.z.now = e.z.now.Add(wait)
	}
}

// status is what the scheduler found out.
func (e *schedEnv) status(dataset string) PolicyStatus {
	for _, s := range e.Statuses() {
		if s.Dataset == dataset {
			return s
		}
	}
	return PolicyStatus{}
}

func berlin(t *testing.T, s string) time.Time { return at(t, s, zone(t, "Europe/Berlin")) }

func (e *schedEnv) want(t *testing.T, names ...string) {
	t.Helper()
	if got := e.z.names(); !slices.Equal(got, names) {
		t.Fatalf("snapshots\n got %q\nwant %q", got, names)
	}
}

func TestSchedulerSlots(t *testing.T) {
	// A Monday is the 1st: all classes at once.
	e := newSchedEnv(t, berlin(t, "2027-01-31T22:30:00+01:00"))
	pol := e.set(t, "tank/a", Keep{24, 7, 4, 12})
	e.until(berlin(t, "2027-01-31T22:59:59+01:00"))
	e.want(t) // only with the next slot, and nothing for those already over
	e.until(berlin(t, "2027-02-01T02:00:01+01:00"))
	e.want(t, "hamstor-auto-hourly-20270131-230000", "hamstor-auto-monthly-20270201-000000",
		"hamstor-auto-hourly-20270201-010000", "hamstor-auto-hourly-20270201-020000")
	if got := e.z.snaps[1]; got.classes != "monthly,weekly,daily,hourly" || got.auto != pol.ID {
		t.Errorf("%+v", got)
	}
	if want := "snapshot -o org.hamstor:auto=" + pol.ID + " -o org.hamstor:auto-classes=monthly,weekly,daily,hourly tank/a@hamstor-auto-monthly-20270201-000000"; e.z.writes[1] != want {
		t.Errorf("%s\nwant %s", e.z.writes[1], want)
	}
	s := e.status("tank/a")
	if s.LastRun == nil || s.LastRun.Result != RunCreated || s.LastRun.Snapshot != "tank/a@hamstor-auto-hourly-20270201-020000" || s.Missing || s.Orphaned {
		t.Errorf("%+v", s)
	}
	if !s.Next[ClassHourly].Equal(berlin(t, "2027-02-01T03:00:00+01:00")) || !s.Next[ClassMonthly].Equal(berlin(t, "2027-03-01T00:00:00+01:00")) {
		t.Errorf("next %v", s.Next)
	}
	if n := strings.Count(e.auditLog.String(), AuditAutoCreate); n != 4 || strings.Count(e.auditLog.String(), "user=system source_ip=\"\" action=zfs.snapshot.auto.create") != 4 ||
		!strings.Contains(e.auditLog.String(), "target=tank/a@hamstor-auto-monthly-20270201-000000 actor=scheduler classes=monthly,weekly,daily,hourly result=success") {
		t.Errorf("audit %s", e.auditLog)
	}
}

// Two weeks of all classes: exactly one snapshot per slot, and at any time
// those that are to be kept.
func TestSchedulerTwoWeeks(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.set(t, "tank/a", Keep{Hourly: 3, Daily: 2, Weekly: 1, Monthly: 1})
	e.until(berlin(t, "2027-01-02T12:30:00+01:00"))
	e.want(t, "hamstor-auto-weekly-20261228-000000", "hamstor-auto-monthly-20270101-000000", "hamstor-auto-daily-20270102-000000",
		"hamstor-auto-hourly-20270102-100000", "hamstor-auto-hourly-20270102-110000", "hamstor-auto-hourly-20270102-120000")
	creates := 0
	for _, w := range e.z.writes {
		if strings.HasPrefix(w, "snapshot ") {
			creates++
		}
	}
	if want := 20*24 + 2; creates != want {
		t.Errorf("%d snapshots made, want %d", creates, want)
	}
}

func TestSchedulerDST(t *testing.T) {
	// Forward: no 02:00.
	e := newSchedEnv(t, berlin(t, "2026-03-28T23:30:00+01:00"))
	e.set(t, "tank/a", Keep{Hourly: 99, Daily: 9})
	e.until(berlin(t, "2026-03-29T04:00:01+02:00"))
	e.want(t, "hamstor-auto-daily-20260329-000000", "hamstor-auto-hourly-20260329-010000", "hamstor-auto-hourly-20260329-030000", "hamstor-auto-hourly-20260329-040000")
	// Back: 02:00 twice, an hour apart; the second one needs another name.
	e = newSchedEnv(t, berlin(t, "2026-10-24T23:30:00+02:00"))
	e.set(t, "tank/a", Keep{Hourly: 99, Daily: 9})
	e.until(berlin(t, "2026-10-25T03:00:01+01:00"))
	e.want(t, "hamstor-auto-daily-20261025-000000", "hamstor-auto-hourly-20261025-010000", "hamstor-auto-hourly-20261025-020000",
		"hamstor-auto-hourly-20261025-020001", "hamstor-auto-hourly-20261025-030000")
	if d := e.z.snaps[3].creation.Sub(e.z.snaps[2].creation); d != time.Hour {
		t.Errorf("%s apart", d)
	}
	// Midnight does not exist: the day still gets its snapshot.
	loc := zone(t, "America/Santiago")
	e = newSchedEnv(t, at(t, "2026-09-05T22:30:00-04:00", loc))
	e.set(t, "tank/a", Keep{Daily: 9})
	e.until(at(t, "2026-09-07T10:00:00-03:00", loc))
	e.want(t, "hamstor-auto-daily-20260906-010000", "hamstor-auto-daily-20260907-000000")
	// Midnight exists twice: one snapshot.
	loc = zone(t, "America/Havana")
	e = newSchedEnv(t, at(t, "2024-11-02T22:30:00-04:00", loc))
	e.set(t, "tank/a", Keep{Daily: 9})
	e.until(at(t, "2024-11-03T10:00:00-05:00", loc))
	e.want(t, "hamstor-auto-daily-20241103-000000")
	e.restart()
	e.until(at(t, "2024-11-03T11:00:00-05:00", loc))
	e.want(t, "hamstor-auto-daily-20241103-000000")
}

func TestSchedulerCatchUp(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00")) // a Sunday
	e.set(t, "tank/a", Keep{24, 7, 4, 12})
	e.until(berlin(t, "2026-12-13T11:00:01+01:00"))
	e.want(t, "hamstor-auto-hourly-20261213-110000")

	// Down until Thursday: one snapshot, for all classes that missed a slot.
	e.z.now = berlin(t, "2026-12-17T15:20:00+01:00")
	e.restart()
	e.until(berlin(t, "2026-12-17T15:50:00+01:00"))
	e.want(t, "hamstor-auto-hourly-20261213-110000", "hamstor-auto-monthly-20261217-152000")
	if c := e.z.snaps[1].classes; c != "monthly,weekly,daily,hourly" {
		t.Errorf("classes %s", c)
	}
	// A restart right after it: nothing to catch up.
	e.restart()
	e.until(berlin(t, "2026-12-17T15:55:00+01:00"))
	if len(e.z.snaps) != 2 {
		t.Errorf("%q", e.z.names())
	}
	// Down over midnight only: a daily one.
	e.z.now = berlin(t, "2026-12-18T00:10:00+01:00")
	e.restart()
	e.until(berlin(t, "2026-12-18T00:30:00+01:00"))
	if n := e.z.names(); len(n) != 3 || n[2] != "hamstor-auto-daily-20261218-001000" || e.z.snaps[2].classes != "daily,hourly" {
		t.Errorf("%q", n)
	}
	// Only automatic snapshots of this policy count.
	e.z.snaps = nil
	e.z.add(&simSnap{name: "tank/a@manual-1"})
	e.z.add(&simSnap{name: "tank/a@hamstor-auto-daily-x", auto: "0123456789abcdef", classes: "monthly,weekly,daily,hourly"})
	e.restart()
	e.tick(context.Background())
	if len(e.z.snaps) != 3 {
		t.Errorf("%q", e.z.names())
	}
}

func TestSchedulerClockJump(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.set(t, "tank/a", Keep{Hourly: 24, Daily: 7})
	e.until(berlin(t, "2026-12-13T12:30:00+01:00"))
	two := []string{"hamstor-auto-hourly-20261213-110000", "hamstor-auto-hourly-20261213-120000"}
	e.want(t, two...)

	// Forward by three days: one snapshot, noticed within a minute.
	if w := e.tick(context.Background()); w > time.Minute {
		t.Errorf("sleeps for %s", w)
	}
	e.z.now = berlin(t, "2026-12-16T09:15:00+01:00")
	e.tick(context.Background())
	e.want(t, append(two, "hamstor-auto-daily-20261216-091500")...)

	// Back to where it was: slots that have a snapshot get no second one.
	e.z.now = berlin(t, "2026-12-13T11:10:00+01:00")
	e.until(berlin(t, "2026-12-13T12:59:00+01:00"))
	e.z.snaps = slices.DeleteFunc(e.z.snaps, func(s *simSnap) bool { return strings.Contains(s.name, "20261216") })
	if n := e.z.names(); len(n) != 3 || n[2] != "hamstor-auto-daily-20261213-111000" { // the day itself had none
		t.Errorf("%q", n)
	}
	e.until(berlin(t, "2026-12-13T13:00:01+01:00"))
	if n := e.z.names(); len(n) != 4 || n[3] != "hamstor-auto-hourly-20261213-130000" {
		t.Errorf("%q", n)
	}

	// A snapshot from a clock that was years ahead must not stop everything.
	e = newSchedEnv(t, berlin(t, "2036-01-01T10:30:00+01:00"))
	e.set(t, "tank/a", Keep{Hourly: 5})
	e.until(berlin(t, "2036-01-01T11:00:01+01:00"))
	e.z.now = berlin(t, "2026-12-13T10:30:00+01:00")
	e.restart()
	e.until(berlin(t, "2026-12-13T11:00:01+01:00"))
	e.want(t, "hamstor-auto-hourly-20360101-110000", "hamstor-auto-hourly-20261213-103000", "hamstor-auto-hourly-20261213-110000")
}

func TestSchedulerGuards(t *testing.T) {
	for _, tc := range []struct {
		name         string
		break_, heal func(*simZFS)
		result, code string
		detail       string
	}{
		{"read-only", func(z *simZFS) { z.readonly = true }, func(z *simZFS) { z.readonly = false }, RunSkipped, CodePoolReadOnly, ""},
		{"suspended", func(z *simZFS) { z.health = HealthSuspended }, func(z *simZFS) { z.health = HealthDegraded }, RunSkipped, CodePoolNotOnline, HealthSuspended},
		{"suspended and hanging", func(z *simZFS) { z.health, z.hangs = HealthSuspended, true }, func(z *simZFS) { z.health, z.hangs = HealthOnline, false },
			RunSkipped, CodePoolNotOnline, HealthSuspended},
		{"unreadable datasets", func(z *simZFS) { z.hangs = true }, func(z *simZFS) { z.hangs = false }, RunFailed, CodeCommandFailed, ""},
		{"faulted", func(z *simZFS) { z.health = HealthFaulted }, func(z *simZFS) { z.health = HealthOnline }, RunSkipped, CodePoolNotOnline, HealthFaulted},
		{"unknown state", func(z *simZFS) { z.health = "NEW" }, func(z *simZFS) { z.health = HealthOnline }, RunSkipped, CodePoolNotOnline, HealthUnknown},
		{"low space", func(z *simZFS) { z.free = 4 }, func(z *simZFS) { z.free = 5 }, RunSkipped, CodeLowSpace, "4"},
		{"not imported", func(z *simZFS) { z.gone = true }, func(z *simZFS) { z.gone = false }, RunSkipped, CodePoolNotFound, ""},
		{"unreadable", func(z *simZFS) { z.readErr = true }, func(z *simZFS) { z.readErr = false }, RunFailed, CodeCommandFailed, ""},
		{"zfs refuses", func(z *simZFS) { z.fail = map[string]string{"snapshot": "cannot create snapshot: out of space"} }, func(z *simZFS) { z.fail = nil },
			RunFailed, CodeNoSpace, "cannot create snapshot: out of space"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSchedEnv(t, berlin(t, "2026-12-13T22:30:00+01:00"))
			e.set(t, "tank/a", Keep{Hourly: 24, Daily: 7})
			e.until(berlin(t, "2026-12-13T23:30:00+01:00"))
			tc.break_(e.z)
			e.until(berlin(t, "2026-12-14T02:30:00+01:00"))
			if len(e.z.snaps) != 1 {
				t.Fatalf("made %q", e.z.names())
			}
			s := e.status("tank/a")
			if r := s.LastRun; !s.Missing || r == nil || r.Result != tc.result || r.Code != tc.code || r.Detail != tc.detail || !slices.Equal(r.Classes, []string{ClassDaily, ClassHourly}) {
				t.Errorf("%+v %+v", s, r)
			}
			// A lasting problem is audited once; only a command that ran counts every time.
			want := 1
			if tc.name == "zfs refuses" {
				want = 3
			}
			if n := strings.Count(e.auditLog.String(), AuditAutoCreate) - 1; n != want {
				t.Errorf("%d audit entries, want %d: %s", n, want, e.auditLog)
			}
			// Tried again at the next full hour: one snapshot for all.
			tc.heal(e.z)
			e.until(berlin(t, "2026-12-14T03:30:00+01:00"))
			e.want(t, "hamstor-auto-hourly-20261213-230000", "hamstor-auto-daily-20261214-030000")
			if s := e.status("tank/a"); s.Missing || s.LastRun.Result != RunCreated || e.z.snaps[1].classes != "daily,hourly" {
				t.Errorf("%+v", s)
			}
		})
	}
}

// A DEGRADED pool is written to as any other.
func TestSchedulerDegraded(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.z.health = HealthDegraded
	e.set(t, "tank/a", Keep{Hourly: 1})
	e.until(berlin(t, "2026-12-13T12:00:01+01:00"))
	e.want(t, "hamstor-auto-hourly-20261213-120000")
}

func TestSchedulerPoolLocked(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.set(t, "tank/a", Keep{Hourly: 24})
	e.until(berlin(t, "2026-12-13T10:59:00+01:00"))
	if !e.a.lock("tank") {
		t.Fatal("locked")
	}
	e.until(berlin(t, "2026-12-13T11:05:00+01:00"))
	if s := e.status("tank/a"); len(e.z.writes) != 0 || s.Missing {
		t.Errorf("ran %q, %+v", e.z.writes, s)
	}
	e.a.unlock("tank")
	e.until(berlin(t, "2026-12-13T11:06:00+01:00"))
	e.want(t, "hamstor-auto-hourly-20261213-110500")

	// Locked for longer: reported, and tried again at the next full hour.
	e.until(berlin(t, "2026-12-13T11:59:00+01:00"))
	e.a.lock("tank")
	e.until(berlin(t, "2026-12-13T12:20:00+01:00"))
	if s := e.status("tank/a"); !s.Missing || s.LastRun.Code != CodeActionInProgress || s.LastRun.Result != RunSkipped {
		t.Errorf("%+v", s)
	}
	e.a.unlock("tank")
	e.until(berlin(t, "2026-12-13T13:00:01+01:00"))
	e.want(t, "hamstor-auto-hourly-20261213-110500", "hamstor-auto-hourly-20261213-130000")
	if e.a.busy["tank"] {
		t.Error("the pool is still locked")
	}
}

func TestSchedulerOrphaned(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.set(t, "tank/a", Keep{Hourly: 24})
	e.set(t, "tank/b", Keep{Hourly: 24})
	e.z.datasets = []string{"tank", "tank/b"}
	e.until(berlin(t, "2026-12-13T14:30:00+01:00"))
	if len(e.z.snaps) != 4 || !e.status("tank/a").Orphaned || e.status("tank/b").Orphaned {
		t.Errorf("%q %+v", e.z.names(), e.Statuses())
	}
	if n := strings.Count(e.appLog.String(), "does not exist any more"); n != 1 {
		t.Errorf("logged %d times", n)
	}
	// The policy survives a restart, and goes on when the dataset is back.
	e.restart()
	e.z.datasets = []string{"tank", "tank/a", "tank/b"}
	e.until(berlin(t, "2026-12-13T15:00:01+01:00"))
	if s := e.status("tank/a"); s.Orphaned || s.LastRun == nil {
		t.Errorf("%+v", s)
	}
}

// Nothing is made for a policy that is off, or for datasets below.
func TestSchedulerOff(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.set(t, "tank/a", Keep{Hourly: 2})
	e.until(berlin(t, "2026-12-13T13:30:00+01:00"))
	for _, s := range e.z.snaps {
		if !strings.HasPrefix(s.name, "tank/a@") {
			t.Errorf("made %s", s.name)
		}
	}
	e.z.writes = nil
	if rec := e.put("tank/a", `{"enabled":false,"keep":{"hourly":1,"daily":0,"weekly":0,"monthly":0}}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	e.until(berlin(t, "2026-12-14T13:30:00+01:00"))
	if len(e.z.writes) != 0 || len(e.z.snaps) != 2 {
		t.Errorf("ran %q", e.z.writes)
	}
	if rec := e.do(http.MethodDelete, "tank/a", ""); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	// A new policy does not take over the old snapshots.
	e.set(t, "tank/a", Keep{Hourly: 1})
	e.until(berlin(t, "2026-12-14T15:30:00+01:00"))
	e.want(t, "hamstor-auto-hourly-20261213-120000", "hamstor-auto-hourly-20261213-130000", "hamstor-auto-hourly-20261214-150000")
}

// autoSnap is an old automatic snapshot of a policy.
func (e *schedEnv) autoSnap(pol Policy, name, classes string) *simSnap {
	return e.z.add(&simSnap{name: pol.Dataset + "@" + name, auto: pol.ID, classes: classes, creation: e.z.now.Add(-time.Hour)})
}

func TestRetentionPerClass(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	pol := e.set(t, "tank/a", Keep{Hourly: 999})
	for i, c := range []string{"monthly,weekly,daily,hourly", "daily,hourly", "hourly", "weekly,daily,hourly", "hourly", "daily,hourly", "hourly", "hourly"} {
		e.autoSnap(pol, fmt.Sprintf("hamstor-auto-%d", i), c)
	}
	// Newest first: 7 6 5 4 3 2 1 0. Hourly keeps 7 and 6, daily 5 and 3,
	// weekly 3, monthly 0.
	e.set(t, "tank/a", Keep{Hourly: 2, Daily: 2, Weekly: 1, Monthly: 1})
	e.z.writes = nil
	e.tick(context.Background())
	e.want(t, "hamstor-auto-0", "hamstor-auto-3", "hamstor-auto-5", "hamstor-auto-6", "hamstor-auto-7")
	if want := []string{"destroy tank/a@hamstor-auto-1", "destroy tank/a@hamstor-auto-2", "destroy tank/a@hamstor-auto-4"}; !slices.Equal(e.z.writes, want) {
		t.Errorf("ran %q", e.z.writes)
	}
	if !strings.Contains(e.auditLog.String(), "user=system source_ip=\"\" action=zfs.snapshot.auto.destroy target=tank/a@hamstor-auto-1 actor=scheduler classes=daily,hourly result=success") {
		t.Errorf("audit %s", e.auditLog)
	}
	// Classes that are off keep nothing.
	e.set(t, "tank/a", Keep{Monthly: 1})
	e.tick(context.Background())
	e.want(t, "hamstor-auto-0")
}

// Everything that is not certainly an automatic snapshot of this very policy
// stays, however old it is.
func TestRetentionNeverTouches(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	pol := e.set(t, "tank/a", Keep{Hourly: 1})
	id := pol.ID
	keep := []*simSnap{
		{name: "tank/a@manual-20261201-000000"},
		{name: "tank/a@hamstor-auto-hourly-no-property"},
		{name: "tank/a@hamstor-auto-hourly-inherited", auto: id, classes: "hourly", inherited: true},
		{name: "tank/a@hamstor-auto-hourly-received", auto: id, classes: "hourly", recv: true},
		{name: "tank/a@by-hand", auto: id, classes: "hourly"},
		{name: "tank/a@hamstor-automatic", auto: id, classes: "hourly"},
		{name: "tank/a@Hamstor-auto-x", auto: id, classes: "hourly"}, // the prefix is case-sensitive
		{name: "tank/a@x-hamstor-auto-x", auto: id, classes: "hourly"},
		{name: "tank/a@hamstor-auto-hourly-other-policy", auto: "0123456789abcdef", classes: "hourly"},
		{name: "tank/a@hamstor-auto-hourly-no-classes", auto: id},
		{name: "tank/a@hamstor-auto-yearly-unknown-class", auto: id, classes: "yearly,hourly"},
		{name: "tank/a/child@hamstor-auto-hourly-1", auto: id, classes: "hourly"},
		{name: "tank/b@hamstor-auto-hourly-1", auto: id, classes: "hourly"},
		{name: "tank@hamstor-auto-hourly-1", auto: id, classes: "hourly"},
	}
	for _, s := range keep {
		s.creation = e.z.now.Add(-100 * time.Hour)
		e.z.add(s)
	}
	for i := range 3 {
		e.autoSnap(pol, fmt.Sprintf("hamstor-auto-hourly-%d", i), "hourly")
	}
	e.until(berlin(t, "2026-12-14T10:30:00+01:00"))
	if len(e.z.snaps) != len(keep)+1 {
		t.Errorf("left %q", e.z.names())
	}
	for _, s := range keep {
		if !slices.Contains(e.z.snaps, s) {
			t.Errorf("%s was destroyed", s.name)
		}
	}
}

func TestRetentionBlocked(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	pol := e.set(t, "tank/a", Keep{Hourly: 1})
	e.autoSnap(pol, "hamstor-auto-held", "hourly").holds = 1
	e.autoSnap(pol, "hamstor-auto-cloned", "hourly").clones = "tank/c"
	e.autoSnap(pol, "hamstor-auto-failing", "hourly")
	e.autoSnap(pol, "hamstor-auto-free", "hourly")
	e.z.fail = map[string]string{"destroy tank/a@hamstor-auto-failing": "cannot destroy snapshot: something"}
	e.until(berlin(t, "2026-12-13T12:30:00+01:00"))
	e.want(t, "hamstor-auto-held", "hamstor-auto-cloned", "hamstor-auto-failing", "hamstor-auto-hourly-20261213-120000")
	want := []BlockedSnapshot{{"tank/a@hamstor-auto-held", CodeSnapshotHasHolds, ""}, {"tank/a@hamstor-auto-cloned", CodeSnapshotHasClones, ""},
		{"tank/a@hamstor-auto-failing", CodeActionFailed, "cannot destroy snapshot: something"}}
	if s := e.status("tank/a"); !reflect.DeepEqual(s.Blocked, want) || s.Missing {
		t.Errorf("%+v", s)
	}
	// Blocked ones do not use up the counts, and go as soon as they can.
	e.z.snaps[0].holds, e.z.snaps[1].clones, e.z.fail = 0, "", nil
	e.until(berlin(t, "2026-12-13T13:30:00+01:00"))
	e.want(t, "hamstor-auto-hourly-20261213-130000")
	if s := e.status("tank/a"); len(s.Blocked) != 0 {
		t.Errorf("%+v", s.Blocked)
	}
}

// Deleting goes on, and helps, when there is too little space for a new one.
func TestRetentionLowSpace(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	pol := e.set(t, "tank/a", Keep{Hourly: 1})
	e.autoSnap(pol, "hamstor-auto-1", "hourly")
	e.autoSnap(pol, "hamstor-auto-2", "hourly")
	e.z.free = 1
	e.until(berlin(t, "2026-12-13T12:30:00+01:00"))
	e.want(t, "hamstor-auto-2")
	// Not so while the pool is read-only.
	e.autoSnap(pol, "hamstor-auto-3", "hourly")
	e.z.readonly = true
	e.until(berlin(t, "2026-12-13T14:30:00+01:00"))
	e.want(t, "hamstor-auto-2", "hamstor-auto-3")
}

// A clone takes the snapshots over when it is promoted.
func TestManagedByDataset(t *testing.T) {
	pol := Policy{ID: "0123456789abcdef", Dataset: "tank/a"}
	s := Snapshot{Name: "tank/a@hamstor-auto-x", Dataset: "tank/a", Automatic: true, Policy: pol.ID, Classes: []string{ClassHourly}}
	if !s.managedBy(pol) {
		t.Error("own snapshot")
	}
	if s.Name, s.Dataset = "tank/clone@hamstor-auto-x", "tank/clone"; s.managedBy(pol) {
		t.Error("snapshot of another dataset")
	}
}

// A change while retention runs counts at once.
func TestRetentionPolicyChanges(t *testing.T) {
	for _, change := range []struct{ method, body string }{
		{http.MethodDelete, ""},
		{http.MethodPut, `{"enabled":false,"keep":{"hourly":1,"daily":0,"weekly":0,"monthly":0}}`},
		{http.MethodPut, `{"enabled":true,"keep":{"hourly":100,"daily":0,"weekly":0,"monthly":0}}`},
	} {
		e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
		pol := e.set(t, "tank/a", Keep{Hourly: 1})
		for i := range 10 {
			e.autoSnap(pol, fmt.Sprintf("hamstor-auto-%d", i), "hourly")
		}
		e.z.during = func([]string) {
			if len(e.z.writes) == 2 {
				if rec := e.do(change.method, "tank/a", change.body); rec.Code != http.StatusOK {
					t.Errorf("%d %s", rec.Code, rec.Body)
				}
			}
		}
		e.until(berlin(t, "2026-12-13T10:50:00+01:00"))
		if len(e.z.writes) != 2 || len(e.z.snaps) != 8 {
			t.Errorf("%s %s: ran %q", change.method, change.body, e.z.writes)
		}
	}
}

// Many expired snapshots: the pool is unlocked in between.
func TestRetentionInParts(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	pol := e.set(t, "tank/a", Keep{Hourly: 1})
	for i := range 2*maxDeletes + 11 {
		e.autoSnap(pol, fmt.Sprintf("hamstor-auto-%d", i), "hourly")
	}
	for i, want := range []int{maxDeletes + 11, 11, 1} {
		wait := e.tick(context.Background())
		if len(e.z.snaps) != want || (wait == time.Second) != (i < 2) || e.a.busy["tank"] {
			t.Errorf("go %d: %d left, sleeps for %s", i, len(e.z.snaps), wait)
		}
	}
}

func TestPolicyFiles(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	pol := e.set(t, "tank/a", Keep{1, 2, 3, 4})
	path := filepath.Join(e.dir, PolicyFile)
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
	e.restart()
	if s := e.status("tank/a"); s.Policy != pol {
		t.Errorf("%+v, want %+v", s.Policy, pol)
	}
	good, _ := os.ReadFile(path)
	for _, r := range [][2]string{{`"version": 1`, `"version": 2`}, {`"hourly": 1`, `"hourly": 1000`}, {`"hourly": 1`, `"hourly": -1`}, {`"hourly": 1`, `"yearly": 1`},
		{"tank/a", "-r"}, {"tank/a", "tank/a@x"}, {pol.ID, "x"}, {"{", ""}} {
		bad := strings.Replace(string(good), r[0], r[1], 1)
		if bad == string(good) {
			t.Fatalf("%q not found", r[0])
		}
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		e.restart()
		if _, err := os.Stat(path + ".invalid"); len(e.Statuses()) != 0 || err != nil {
			t.Errorf("%v: %+v, %v", r, e.Statuses(), err)
		}
	}
	if !strings.Contains(e.appLog.String(), "snapshot policy file is not usable") {
		t.Error("not logged")
	}
}

func TestPolicyAPI(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	keep := func(h, d, w, m string) string {
		return `"keep":{"hourly":` + h + `,"daily":` + d + `,"weekly":` + w + `,"monthly":` + m + `}`
	}
	for _, tc := range []struct {
		dataset, body  string
		status         int
		code, property string
	}{
		{"tank/a", `{"enabled":true,` + keep("1000", "0", "0", "0") + `}`, 400, CodeInvalidKeep, ClassHourly},
		{"tank/a", `{"enabled":true,` + keep("1", "0", "-1", "0") + `}`, 400, CodeInvalidKeep, ClassWeekly},
		{"tank/a", `{"enabled":true,` + keep("1.5", "0", "0", "0") + `}`, 400, "bad_request", ""},
		{"tank/a", `{"enabled":true,` + keep(`"1"`, "0", "0", "0") + `}`, 400, "bad_request", ""},
		{"tank/a", `{"enabled":true,` + keep("0", "0", "0", "0") + `}`, 400, CodePolicyEmpty, ""},
		{"tank/a", `{"enabled":true,"keep":{"hourly":1}}`, 400, CodeInvalidKeep, ClassMonthly}, // a missing one is no 0
		{"tank/a", `{"enabled":true,"keep":{"hourly":1,"daily":0,"weekly":0,"monthly":0,"yearly":1}}`, 400, CodeUnknownClass, ""},
		{"tank/a", `{` + keep("1", "0", "0", "0") + `}`, 400, "bad_request", ""},
		{"tank/a", `{"enabled":true,"recursive":true,` + keep("1", "0", "0", "0") + `}`, 400, "bad_request", ""},
		{"tank/nope", `{"enabled":true,` + keep("1", "0", "0", "0") + `}`, 404, CodeDatasetNotFound, ""},
		{"tank/a@x", `{"enabled":true,` + keep("1", "0", "0", "0") + `}`, 400, CodeInvalidDatasetName, ""},
		{"-r", `{"enabled":true,` + keep("1", "0", "0", "0") + `}`, 400, CodeInvalidDatasetName, ""},
		{"tank/" + strings.Repeat("a", 220), `{"enabled":true,` + keep("1", "0", "0", "0") + `}`, 400, CodeInvalidDatasetName, ""}, // no room for the snapshot name
	} {
		for _, dry := range []bool{false, true} {
			body := tc.body
			if dry {
				body = `{"dry_run":true,` + body[1:]
			}
			rec := e.put(tc.dataset, body)
			var b DatasetErrorBody
			_ = json.Unmarshal(rec.Body.Bytes(), &b)
			if rec.Code != tc.status || b.Error != tc.code || b.Property != tc.property {
				t.Errorf("%s %s: %d %s", tc.dataset, body, rec.Code, rec.Body)
			}
		}
	}
	if len(e.Statuses()) != 0 {
		t.Errorf("stored %+v", e.Statuses())
	}
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		if rec := e.do(m, "tank/a", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), CodePolicyNotFound) {
			t.Errorf("%s: %d %s", m, rec.Code, rec.Body)
		}
	}

	// Lower counts: the preview names what goes, and saving needs a
	// confirmation then.
	pol := e.set(t, "tank/a", Keep{Hourly: 5})
	for i := range 4 {
		e.autoSnap(pol, fmt.Sprintf("hamstor-auto-%d", i), "hourly")
	}
	e.z.snaps[0].holds = 1
	lower := `{"enabled":true,` + keep("1", "0", "0", "0")
	e.auditLog.Reset()
	rec := e.put("tank/a", lower+`,"dry_run":true}`)
	var p PolicyPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || !slices.Equal(p.Delete, []string{"tank/a@hamstor-auto-1", "tank/a@hamstor-auto-2"}) ||
		!reflect.DeepEqual(p.Blocked, []BlockedSnapshot{{Snapshot: "tank/a@hamstor-auto-0", Code: CodeSnapshotHasHolds}}) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if e.status("tank/a").Keep.Hourly != 5 || e.auditLog.Len() != 0 || len(e.z.writes) != 0 {
		t.Errorf("the dry run changed something: %s", e.auditLog)
	}
	if rec = e.put("tank/a", lower+`}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), CodeConfirmationRequired) || e.status("tank/a").Keep.Hourly != 5 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if rec = e.put("tank/a", lower+`,"confirm":true}`); rec.Code != http.StatusOK || e.status("tank/a").ID != pol.ID {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if n := strings.Count(e.auditLog.String(), "user=alice source_ip=192.0.2.10 action=zfs.snapshot.policy.set target=tank/a"); n != 2 || !strings.Contains(e.auditLog.String(), "result=refused reason=confirmation_required") ||
		!strings.Contains(e.auditLog.String(), "old_enabled=true old_keep=hourly:5,daily:0,weekly:0,monthly:0 new_enabled=true new_keep=hourly:1,daily:0,weekly:0,monthly:0") {
		t.Errorf("audit %s", e.auditLog)
	}
	// Switched off: nothing would be deleted, and zfs is not needed.
	e.z.readErr = true
	if rec = e.put("tank/a", `{"enabled":false,`+keep("0", "0", "0", "0")+`}`); rec.Code != http.StatusOK {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if rec = e.put("tank/a", lower+`,"confirm":true}`); rec.Code != http.StatusInternalServerError {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	e.z.readErr = false

	// The list, with a dataset that is gone; also for a policy that is off.
	e.z.datasets = []string{"tank"}
	var list PolicyList
	rec = e.do(http.MethodGet, "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Policies) != 1 || !list.Policies[0].Orphaned || list.Policies[0].Next == nil {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	before := len(e.z.snaps)
	if rec = e.do(http.MethodDelete, "tank/a", ""); rec.Code != http.StatusOK || len(e.Statuses()) != 0 || len(e.z.snaps) != before || !strings.Contains(e.auditLog.String(), AuditPolicyDelete) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// The policies can be read and changed while the scheduler runs.
func TestPoliciesRun(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	for range 50 {
		if rec := e.put("tank/a", `{"enabled":false,"keep":{"hourly":1,"daily":0,"weekly":0,"monthly":0}}`); rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		e.Live()
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("does not stop")
	}
}

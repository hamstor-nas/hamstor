// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const oldPolicy = "0123456789abcdef"

// call sends a request and decodes the answer into v, or returns the error
// code.
func (e *schedEnv) call(t *testing.T, action string, req map[string]any, v any) (int, string) {
	t.Helper()
	body, _ := json.Marshal(req)
	rec := e.request(http.MethodPost, "/api/snapshots/"+action, string(body))
	if rec.Code != http.StatusOK {
		var b ActionErrorBody
		_ = json.Unmarshal(rec.Body.Bytes(), &b)
		return rec.Code, b.Error
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return rec.Code, ""
}

// old adds snapshots of a removed policy, each an hour after the one before.
func (e *schedEnv) old(classes string, names ...string) {
	for _, n := range names {
		e.z.add(&simSnap{name: "tank/a@hamstor-auto-" + n, auto: oldPolicy, classes: classes,
			creation: e.z.now.Add(time.Duration(len(e.z.snaps)-100) * time.Hour)})
	}
}

func (e *schedEnv) adoptPreview(t *testing.T) AdoptPreview {
	t.Helper()
	var v AdoptPreview
	if status, code := e.call(t, "adopt", map[string]any{"dataset": "tank/a", "dry_run": true}, &v); status != http.StatusOK {
		t.Fatalf("%d %s", status, code)
	}
	return v
}

func adoptRequest(v AdoptPreview) map[string]any {
	return map[string]any{"dataset": v.Dataset, "snapshots": v.Adopt, "policy": v.Policy, "delete": v.Delete, "confirm": true}
}

func full(names ...string) []string {
	out := []string{}
	for _, n := range names {
		out = append(out, "tank/a@hamstor-auto-"+n)
	}
	return out
}

// checkAudit checks that the audit log is readable and has each of the parts.
func (e *schedEnv) checkAudit(t *testing.T, want ...string) {
	t.Helper()
	log := e.auditLog.String()
	for _, w := range want {
		if strings.Count(log, w) != 1 {
			t.Errorf("not once in the audit log: %s\n%s", w, log)
		}
	}
	for _, bad := range []string{"map[", "<nil>", "{"} {
		if strings.Contains(log, bad) {
			t.Errorf("%q in the audit log: %s", bad, log)
		}
	}
}

func TestUnmanagedDetection(t *testing.T) {
	for _, policy := range []string{"none", "on", "off"} {
		e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
		id := "ffffffffffffffff"
		if policy != "none" {
			id = e.set(t, "tank/a", Keep{Hourly: 5}).ID
		}
		if policy == "off" {
			e.put("tank/a", `{"enabled":false,"keep":{"hourly":5,"daily":0,"weekly":0,"monthly":0}}`)
		}
		e.old("hourly", "1", "2")
		e.old("", "no-classes")
		for _, s := range []*simSnap{
			{name: "tank/a@manual-20261201-000000"},
			{name: "tank/a@hamstor-auto-no-property"},
			{name: "tank/a@hamstor-auto-inherited", auto: oldPolicy, classes: "hourly", inherited: true},
			{name: "tank/a@hamstor-auto-received", auto: oldPolicy, classes: "hourly", recv: true},
			{name: "tank/a@by-hand", auto: oldPolicy, classes: "hourly"},
			{name: "tank/b@hamstor-auto-1", auto: oldPolicy, classes: "hourly"},
			{name: "tank/a/child@hamstor-auto-1", auto: oldPolicy, classes: "hourly"},
		} {
			e.z.add(s)
		}
		want := full("no-classes", "2", "1")
		own := "tank/a@hamstor-auto-own"
		e.z.add(&simSnap{name: own, auto: id, classes: "hourly"})
		if policy == "none" { // then it belongs to nobody, either
			want = append([]string{own}, want...)
		}
		var v UnmanagedPreview
		if status, code := e.call(t, "destroy-unmanaged", map[string]any{"dataset": "tank/a", "dry_run": true}, &v); status != http.StatusOK {
			t.Fatalf("%d %s", status, code)
		}
		var got []string
		for _, s := range v.Snapshots {
			got = append(got, s.Snapshot)
			if s.Command != e.configured.svc.zfsPath+" destroy "+s.Snapshot || s.Code != "" {
				t.Errorf("%+v", s)
			}
		}
		if !slices.Equal(got, want) || v.Confirm != ConfirmTyped {
			t.Errorf("policy %s: got %q, want %q", policy, got, want)
		}

		var a AdoptPreview
		status, code := e.call(t, "adopt", map[string]any{"dataset": "tank/a", "dry_run": true}, &a)
		switch policy {
		case "none":
			if status != http.StatusNotFound || code != CodePolicyNotFound {
				t.Errorf("%d %s", status, code)
			}
		case "off":
			if status != http.StatusConflict || code != CodePolicyDisabled {
				t.Errorf("%d %s", status, code)
			}
		default:
			if !slices.Equal(a.Adopt, full("2", "1")) || !reflect.DeepEqual(a.Refused, []BlockedSnapshot{{Snapshot: full("no-classes")[0], Code: CodeClassesInvalid}}) ||
				len(a.Delete)+len(a.Blocked) != 0 || a.Policy.ID != id {
				t.Errorf("%+v", a)
			}
		}

		// Whatever the client names, only those are ever touched.
		all := []string{}
		for _, s := range e.z.snaps {
			if strings.HasPrefix(s.name, "tank/a@") {
				all = append(all, s.name)
			}
		}
		e.z.writes = nil
		var res UnmanagedResult
		e.call(t, "destroy-unmanaged", map[string]any{"dataset": "tank/a", "snapshots": all, "confirm": true, "confirm_name": "tank/a"}, &res)
		slices.Sort(want)
		slices.Sort(res.Done)
		if !slices.Equal(res.Done, want) || len(e.z.writes) != len(want) || len(res.Skipped) != len(all)-len(want) || res.Result != ResultPartly {
			t.Errorf("policy %s: %+v, ran %q", policy, res, e.z.writes)
		}
		for _, s := range res.Skipped {
			if s.Code != CodeNotUnmanaged {
				t.Errorf("%+v", s)
			}
		}
	}
}

func TestAdopt(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.old("hourly", "1", "2", "3", "4")
	e.old("yearly,hourly", "odd")
	e.old("daily,hourly", "5")
	e.z.snaps[1].holds = 1 // "2"
	pol := e.set(t, "tank/a", Keep{Hourly: 3, Daily: 1})
	e.autoSnap(pol, "hamstor-auto-own", "hourly")

	// Newest first: own, 5 (daily, too), 4 are kept; 3 and 1 go, 2 is held.
	v := e.adoptPreview(t)
	if !slices.Equal(v.Adopt, full("5", "4", "3", "2", "1")) || !slices.Equal(v.Delete, full("1", "3")) ||
		!reflect.DeepEqual(v.Blocked, []BlockedSnapshot{{Snapshot: full("2")[0], Code: CodeSnapshotHasHolds}}) ||
		!reflect.DeepEqual(v.Refused, []BlockedSnapshot{{Snapshot: full("odd")[0], Code: CodeClassesInvalid}}) || v.Policy != pol {
		t.Fatalf("%+v", v)
	}
	if len(e.z.writes) != 0 || v.Commands[0] != e.configured.svc.zfsPath+" set org.hamstor:auto="+pol.ID+" tank/a@hamstor-auto-5" || len(v.Commands) != 5 {
		t.Errorf("ran %q, preview %q", e.z.writes, v.Commands)
	}

	e.auditLog.Reset()
	var res UnmanagedResult
	if status, code := e.call(t, "adopt", adoptRequest(v), &res); status != http.StatusOK || res.Result != "success" || !slices.Equal(res.Done, v.Adopt) {
		t.Fatalf("%d %s %+v", status, code, res)
	}
	var want []string
	for _, n := range v.Adopt {
		want = append(want, "set org.hamstor:auto="+pol.ID+" "+n)
	}
	if !slices.Equal(e.z.writes, want) {
		t.Errorf("ran %q, want %q", e.z.writes, want)
	}
	e.checkAudit(t, "user=alice source_ip=192.0.2.10 action=zfs.snapshot.adopt target=tank/a@hamstor-auto-5 result=success old_value="+oldPolicy+" new_value="+pol.ID,
		"action=zfs.snapshot.adopt target=tank/a done=5 skipped=0 failed=0 result=success")

	// Retention follows, with exactly the list of the preview.
	e.z.writes = nil
	e.until(e.z.now.Add(time.Minute))
	if !slices.Equal(e.z.writes, []string{"destroy tank/a@hamstor-auto-1", "destroy tank/a@hamstor-auto-3"}) {
		t.Errorf("retention ran %q", e.z.writes)
	}
	e.want(t, "hamstor-auto-2", "hamstor-auto-4", "hamstor-auto-odd", "hamstor-auto-5", "hamstor-auto-own")
	if v = e.adoptPreview(t); len(v.Adopt) != 0 || len(v.Refused) != 1 {
		t.Errorf("%+v", v)
	}
}

// Whatever changed since the preview: either it is still what the user
// confirmed, or nothing happens.
func TestAdoptRaces(t *testing.T) {
	put := func(e *schedEnv, body string) {
		if rec := e.put("tank/a", body); rec.Code != http.StatusOK {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	}
	for name, tc := range map[string]struct {
		change func(e *schedEnv)
		status int
		code   string
	}{
		"policy removed":  {func(e *schedEnv) { e.do(http.MethodDelete, "tank/a", "") }, 404, CodePolicyNotFound},
		"policy off":      {func(e *schedEnv) { put(e, `{"enabled":false,"keep":{"hourly":2,"daily":0,"weekly":0,"monthly":0}}`) }, 409, CodePolicyDisabled},
		"keeps less":      {func(e *schedEnv) { put(e, `{"enabled":true,"keep":{"hourly":1,"daily":0,"weekly":0,"monthly":0}}`) }, 409, CodePolicyChanged},
		"keeps more":      {func(e *schedEnv) { put(e, `{"enabled":true,"keep":{"hourly":9,"daily":0,"weekly":0,"monthly":0}}`) }, 409, CodePolicyChanged},
		"new policy":      {func(e *schedEnv) { e.do(http.MethodDelete, "tank/a", ""); e.set(t, "tank/a", Keep{Hourly: 2}) }, 409, CodePolicyChanged},
		"new snapshot":    {func(e *schedEnv) { e.autoSnap(e.status("tank/a").Policy, "hamstor-auto-new", "hourly") }, 409, CodePreviewOutdated},
		"hold released":   {func(e *schedEnv) { e.z.snaps[0].holds = 0 }, 409, CodePreviewOutdated},
		"pool read-only":  {func(e *schedEnv) { e.z.readonly = true }, 409, CodePoolReadOnly},
		"pool gone":       {func(e *schedEnv) { e.z.gone = true }, 404, CodePoolNotFound},
		"dataset gone":    {func(e *schedEnv) { e.z.datasets = []string{"tank"} }, 404, CodeDatasetNotFound},
		"unreadable":      {func(e *schedEnv) { e.z.hangs = true }, 500, CodeCommandFailed},
		"pool is busy":    {func(e *schedEnv) { e.a.lock("tank") }, 409, CodeActionInProgress},
		"pool suspended":  {func(e *schedEnv) { e.z.health = HealthSuspended }, 409, CodePoolSuspended},
		"snapshot gone":   {func(e *schedEnv) { e.z.snaps = e.z.snaps[1:] }, 200, ""},
		"snapshot manual": {func(e *schedEnv) { e.z.snaps[2].auto = "" }, 200, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
			e.old("hourly", "1", "2", "3", "4")
			e.z.snaps[0].holds = 1
			e.set(t, "tank/a", Keep{Hourly: 2})
			v := e.adoptPreview(t)
			tc.change(e)
			e.z.writes = nil
			e.auditLog.Reset()
			var res UnmanagedResult
			status, code := e.call(t, "adopt", adoptRequest(v), &res)
			if status != tc.status || code != tc.code {
				t.Fatalf("%d %s", status, code)
			}
			if code != "" {
				if len(e.z.writes) != 0 {
					t.Errorf("ran %q", e.z.writes)
				}
				e.checkAudit(t, "action=zfs.snapshot.adopt target=tank/a result=")
				return
			}
			if len(res.Done) != 3 || len(res.Skipped) != 1 || res.Result != ResultPartly {
				t.Errorf("%+v", res)
			}
			e.checkAudit(t, "result=refused reason="+res.Skipped[0].Code, "target=tank/a done=3 skipped=1 failed=0 result=success")
			// Retention only deletes what was confirmed.
			e.z.writes = nil
			e.until(e.z.now.Add(time.Minute))
			for _, w := range e.z.writes {
				if n, ok := strings.CutPrefix(w, "destroy "); !ok || !slices.Contains(v.Delete, n) {
					t.Errorf("ran %q", w)
				}
			}
		})
	}
}

// The policy changes while the snapshots are taken over: it stops there.
func TestAdoptPolicyChangesMeanwhile(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.old("hourly", "1", "2", "3", "4")
	e.set(t, "tank/a", Keep{Hourly: 2})
	v := e.adoptPreview(t)
	e.z.during = func([]string) {
		if len(e.z.writes) == 2 {
			e.do(http.MethodDelete, "tank/a", "")
		}
	}
	var res UnmanagedResult
	e.call(t, "adopt", adoptRequest(v), &res)
	if len(e.z.writes) != 2 || len(res.Done) != 2 || len(res.Skipped) != 2 || res.Skipped[0].Code != CodePolicyChanged {
		t.Errorf("%+v, ran %q", res, e.z.writes)
	}
	e.until(e.z.now.Add(2 * time.Hour))
	if len(e.z.snaps) != 4 {
		t.Errorf("left %q", e.z.names())
	}
}

// Whichever of the snapshots could not be taken over, retention never deletes
// one that was not in the preview.
func TestAdoptPartly(t *testing.T) {
	const n = 7
	classes := []string{"hourly", "daily,hourly", "hourly", "weekly,daily", "hourly", "daily", "hourly"}
	for mask := range 1 << n {
		pol := Policy{ID: "ffffffffffffffff", Dataset: "tank/a", Enabled: true, Keep: Keep{Hourly: 2, Daily: 1, Weekly: 1}}
		var snaps []Snapshot
		for i := range n {
			snaps = append(snaps, Snapshot{Name: fmt.Sprintf("tank/a@hamstor-auto-%d", i), Dataset: "tank/a", Automatic: true, Policy: oldPolicy, Classes: strings.Split(classes[i], ",")})
		}
		all := planAdopt(pol, snaps, func(Snapshot) bool { return true }).Delete
		some := planAdopt(pol, snaps, func(s Snapshot) bool {
			return mask>>slices.IndexFunc(snaps, func(o Snapshot) bool { return o.Name == s.Name })&1 == 1
		}).Delete
		for _, s := range some {
			if !slices.Contains(all, s) {
				t.Errorf("mask %b: %s", mask, s)
			}
		}
		if snaps[0].Policy != oldPolicy {
			t.Fatal("the preview changed its input")
		}
	}
}

func TestDestroyUnmanaged(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.old("hourly", "1", "held", "cloned", "failing", "raced", "stays", "2")
	e.z.snaps[1].holds, e.z.snaps[2].clones = 1, "tank/c"
	e.z.fail = map[string]string{"destroy tank/a@hamstor-auto-failing": "cannot destroy snapshot: something",
		"destroy tank/a@hamstor-auto-raced": "cannot destroy snapshot tank/a@hamstor-auto-raced: it's being held. Run 'zfs holds -r' to see holders."}
	e.autoSnap(e.set(t, "tank/a", Keep{Hourly: 5}), "hamstor-auto-own", "hourly")

	var v UnmanagedPreview
	e.call(t, "destroy-unmanaged", map[string]any{"dataset": "tank/a", "dry_run": true}, &v)
	codes := map[string]string{}
	for _, s := range v.Snapshots {
		codes[strings.TrimPrefix(s.Snapshot, "tank/a@hamstor-auto-")] = s.Code
	}
	if !reflect.DeepEqual(codes, map[string]string{"1": "", "held": CodeSnapshotHasHolds, "cloned": CodeSnapshotHasClones, "failing": "", "raced": "", "stays": "", "2": ""}) || len(e.z.writes) != 0 {
		t.Errorf("%v", codes)
	}

	req := map[string]any{"dataset": "tank/a", "snapshots": full("1", "held", "cloned", "failing", "raced", "gone", "own", "2"), "confirm": true, "confirm_name": "tank/a"}
	e.auditLog.Reset()
	var res UnmanagedResult
	if status, code := e.call(t, "destroy-unmanaged", req, &res); status != http.StatusOK {
		t.Fatalf("%d %s", status, code)
	}
	want := UnmanagedResult{Dataset: "tank/a", Result: ResultPartly, Done: full("1", "2"),
		Skipped: []BlockedSnapshot{{full("held")[0], CodeSnapshotHasHolds, ""}, {full("cloned")[0], CodeSnapshotHasClones, ""},
			{full("raced")[0], CodeSnapshotHasHolds, res.Skipped[2].Message}, {full("gone")[0], CodeSnapshotNotFound, ""}, {full("own")[0], CodeNotUnmanaged, ""}},
		Failed: []BlockedSnapshot{{full("failing")[0], CodeActionFailed, "cannot destroy snapshot: something"}}}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("got  %+v\nwant %+v", res, want)
	}
	if !slices.Equal(e.z.writes, []string{"destroy tank/a@hamstor-auto-1", "destroy tank/a@hamstor-auto-failing", "destroy tank/a@hamstor-auto-raced", "destroy tank/a@hamstor-auto-2"}) {
		t.Errorf("ran %q", e.z.writes)
	}
	e.checkAudit(t, "action=zfs.snapshot.destroy target=tank/a@hamstor-auto-1 result=success", "target=tank/a@hamstor-auto-held result=refused reason="+CodeSnapshotHasHolds,
		"action=zfs.snapshot.destroy target=tank/a done=2 skipped=5 failed=1 result=error error="+codeSomeFailed)
	if e.a.busy["tank"] {
		t.Error("the pool is still locked")
	}

	// Taken over by the current policy since the preview: not touched.
	e.z.fail, e.z.writes = nil, nil
	e.z.snaps[4].auto = e.status("tank/a").ID
	req["snapshots"] = full("stays")
	e.auditLog.Reset()
	e.call(t, "destroy-unmanaged", req, &res)
	if len(e.z.writes) != 0 || len(res.Skipped) == 0 || res.Skipped[0].Code != CodeNotUnmanaged {
		t.Errorf("%+v, ran %q", res, e.z.writes)
	}
	e.checkAudit(t, "target=tank/a done=0 skipped=1 failed=0 result=refused reason="+codeNothingWasDone)
}

// After a few failures it gives up.
func TestUnmanagedFailures(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.old("hourly", "1", "2", "3", "4", "5", "6", "7")
	e.z.fail = map[string]string{"destroy": "cannot destroy snapshot: something"}
	var res UnmanagedResult
	e.call(t, "destroy-unmanaged", map[string]any{"dataset": "tank/a", "snapshots": full("1", "2", "3", "4", "5", "6", "7"), "confirm": true, "confirm_name": "tank/a"}, &res)
	if len(res.Failed) != maxUnmanagedFailures || len(res.Skipped) != 2 || res.Skipped[0].Code != CodeNotAttempted || len(e.z.writes) != maxUnmanagedFailures {
		t.Errorf("%+v", res)
	}
}

func TestUnmanagedRequests(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.old("hourly", "1")
	pol := e.set(t, "tank/a", Keep{Hourly: 5})
	one := full("1")
	type m = map[string]any
	for _, tc := range []struct {
		action string
		req    m
		status int
		code   string
	}{
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": one}, 400, CodeConfirmationRequired},
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": one, "confirm": true}, 400, CodeConfirmationRequired},
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": one, "confirm": true, "confirm_name": "tank"}, 400, CodeConfirmationMismatch},
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": one, "confirm_name": "tank/a"}, 400, CodeConfirmationRequired},
		{"destroy-unmanaged", m{"dataset": "tank/a", "confirm": true, "confirm_name": "tank/a"}, 400, CodeNoSnapshots},
		{"destroy-unmanaged", m{"dataset": "tank/b", "snapshots": one, "confirm": true, "confirm_name": "tank/b"}, 400, CodeInvalidSnapshotName},
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": []string{one[0], one[0]}, "confirm": true, "confirm_name": "tank/a"}, 400, CodeInvalidSnapshotName},
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": []string{"tank/a@hamstor-auto-1,hamstor-auto-2"}, "confirm": true, "confirm_name": "tank/a"}, 400, CodeInvalidSnapshotName},
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": []string{"tank/a@a%b"}, "confirm": true, "confirm_name": "tank/a"}, 400, CodeInvalidSnapshotName},
		{"destroy-unmanaged", m{"dataset": "tank/a", "snapshots": []string{"-r"}, "confirm": true, "confirm_name": "tank/a"}, 400, CodeInvalidSnapshotName},
		{"destroy-unmanaged", m{"dataset": "-r", "dry_run": true}, 400, CodeInvalidDatasetName},
		{"destroy-unmanaged", m{"dataset": "tank/a@x", "dry_run": true}, 400, CodeInvalidDatasetName},
		{"destroy-unmanaged", m{"dataset": "tank/nope", "dry_run": true}, 404, CodeDatasetNotFound},
		{"destroy-unmanaged", m{"dataset": "tank/a", "recursive": true, "dry_run": true}, 400, "bad_request"},
		{"adopt", m{"dataset": "tank/a", "snapshots": one, "policy": pol}, 400, CodeConfirmationRequired},
		{"adopt", m{"dataset": "tank/a", "snapshots": one, "confirm": true}, 400, "bad_request"},
		{"adopt", m{"dataset": "tank/a", "snapshots": []string{}, "policy": pol, "confirm": true}, 400, CodeNoSnapshots},
		{"adopt", m{"dataset": "tank/b", "dry_run": true}, 404, CodePolicyNotFound},
	} {
		if status, code := e.call(t, tc.action, tc.req, nil); status != tc.status || code != tc.code {
			t.Errorf("%s %v: %d %s, want %d %s", tc.action, tc.req, status, code, tc.status, tc.code)
		}
	}
	if len(e.z.writes) != 0 || len(e.z.snaps) != 1 {
		t.Errorf("ran %q", e.z.writes)
	}
	e.checkAudit(t)
}

// A volume is refused; its automatic snapshots can only come from elsewhere.
func TestUnmanagedVolume(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.z.volume = "tank/a"
	e.old("hourly", "1")
	for _, req := range []map[string]any{{"dataset": "tank/a", "dry_run": true},
		{"dataset": "tank/a", "snapshots": full("1"), "confirm": true, "confirm_name": "tank/a"}} {
		if status, code := e.call(t, "destroy-unmanaged", req, nil); status != http.StatusConflict || code != CodeVolumeNotSupported {
			t.Errorf("%d %s", status, code)
		}
	}
}

// A client can name anything: only snapshots the preview would list are taken
// over, and a part of them is fine.
func TestAdoptChecksEverySnapshot(t *testing.T) {
	e := newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.old("hourly", "1", "2", "3", "4")
	e.old("", "no-classes")
	e.old("hourly,yearly", "odd")
	pol := e.set(t, "tank/a", Keep{Hourly: 1})
	e.until(e.z.now.Add(time.Minute)) // nothing is left to do for the scheduler
	for _, s := range []*simSnap{
		{name: "tank/a@manual-1"}, {name: "tank/a@hamstor-auto-plain"},
		{name: "tank/a@hamstor-auto-inherited", auto: oldPolicy, classes: "hourly", inherited: true},
	} {
		e.z.add(s)
	}
	v := e.adoptPreview(t)
	req := adoptRequest(v)
	req["snapshots"] = append(full("3", "4", "no-classes", "odd", "plain", "inherited"), "tank/a@manual-1")
	var res UnmanagedResult
	if status, code := e.call(t, "adopt", req, &res); status != http.StatusOK || !slices.Equal(res.Done, full("3", "4")) || len(e.z.writes) != 2 {
		t.Fatalf("%d %s %+v, ran %q", status, code, res, e.z.writes)
	}
	codes := []string{}
	for _, s := range res.Skipped {
		codes = append(codes, s.Code)
	}
	if !slices.Equal(codes, []string{CodeClassesInvalid, CodeClassesInvalid, CodeNotUnmanaged, CodeNotUnmanaged, CodeNotUnmanaged}) {
		t.Errorf("%q", codes)
	}
	// Retention follows at once, not only at the next full hour.
	e.tick(t.Context())
	if want := "destroy tank/a@hamstor-auto-3"; len(e.z.writes) != 3 || e.z.writes[2] != want {
		t.Errorf("ran %q", e.z.writes)
	}

	// One that is not taken over does not count: nothing would be deleted.
	e = newSchedEnv(t, berlin(t, "2026-12-13T10:30:00+01:00"))
	e.old("hourly", "1", "2")
	pol = e.set(t, "tank/a", Keep{Hourly: 1})
	if status, code := e.call(t, "adopt", map[string]any{"dataset": "tank/a", "snapshots": full("1"), "policy": pol, "confirm": true}, &res); status != http.StatusOK {
		t.Errorf("%d %s", status, code)
	}
}

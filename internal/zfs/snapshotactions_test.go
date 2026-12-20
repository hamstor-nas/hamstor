// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// In datasetEnv, tank/docs has the snapshot s1, and tank/media has a-newest,
// held (two holds), both (a hold and a clone) and z-oldest (two clones).

// snapshotEnv has the datasets and snapshots of the real sample.
func snapshotEnv(t *testing.T) *actionEnv {
	t.Helper()
	e := datasetEnv(t)
	setDatasets(t, e.svc, e.runner, "real/zfs-get-snapshots.json", "real/zfs-snapshots-details.json")
	return e
}

func (e *actionEnv) snapshot(action, body string) *httptest.ResponseRecorder {
	return e.do(http.MethodPost, "/api/snapshots/"+action, body)
}

func typedSnapshot(name string) string {
	return `{"snapshot":"` + name + `","confirm":true,"confirm_name":"` + name + `"}`
}

func TestValidSnapshotName(t *testing.T) {
	long := strings.Repeat("a", MaxDatasetNameLen-len("tank@"))
	for _, ok := range []string{"tank@a", "tank/a/b@hamstor-20261213-101500", "tank@A_z.0:9-", "tank@1", "tank@.", "tank@" + long} {
		if !ValidSnapshotName(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{
		"", "tank", "@", "@a", "tank@", "tank/@a", "-r@a", "tank/a@-r", "tank@-", "tank@-f", "tank@a@b", "tank@@a", "tank@a#b", "tank#a", "tank@a/b", "tank@/",
		"tank@a b", "tank@ a", "tank@a ", "my pool@a", "tank@a\n", "tank@\na", "tank@a\x00", "tank@a\tb", "tank@a\x7f", "tank@" + long + "a",
		"tank@a;rm", "tank@$(id)", "tank@`id`", "tank@a|b", "tank@a&b", "tank@a>b", "tank@a*", "tank@a?", "tank@'a'", `tank@"a"`, `tank@a\b`, "tank@a{b,c}", "tank@~", "tank@!a",
		"tank@a,b", "tank@a%b", "tank@%", "tank@ä", "tank@a ", "tank@a\xff", "tank/../x@a", "tank//x@a", "/tank@a",
	} {
		if ValidSnapshotName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Invalid names have no target to audit; nothing runs at all.
func TestSnapshotInvalidNames(t *testing.T) {
	e := datasetEnv(t)
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	for _, name := range []string{"", "-r", "a@b", "@", "#", "a#b", "a/b", "/", " ", "a b", "a\nb", "\n", "a\x00", strings.Repeat("a", 250), "a;reboot", "$(id)", "`id`", "a|b", "a,b", "a%b", "a&&b"} {
		rec := e.snapshot("create", `{"dataset":"tank/docs","name":`+quote(name)+`,"confirm":true}`)
		if rec.Code != http.StatusBadRequest || datasetError(t, rec).Error != CodeInvalidSnapshotName {
			t.Errorf("create %q: %d %s", name, rec.Code, rec.Body)
		}
		for _, action := range []string{"destroy", "rollback"} {
			full := quote("tank/docs@" + name)
			rec := e.snapshot(action, `{"snapshot":`+full+`,"confirm":true,"confirm_name":`+full+`}`)
			if rec.Code != http.StatusBadRequest || datasetError(t, rec).Error != CodeInvalidSnapshotName {
				t.Errorf("%s %q: %d %s", action, name, rec.Code, rec.Body)
			}
		}
	}
	for _, r := range [][2]string{
		{"destroy", typedSnapshot("tank/docs")}, // a dataset
		{"destroy", typedSnapshot("-r")},
		{"rollback", typedSnapshot("tank/docs")},
		{"create", `{"dataset":"tank/docs@s1","name":"x","confirm":true}`},
		{"create", `{"dataset":"","name":"x","confirm":true}`},
		{"create", `{"dataset":"-r","name":"x","confirm":true}`},
		{"create", `{"dataset":"tank/docs","name":"x","snapshot":"tank/docs@y","confirm":true}`},
		{"destroy", `{"snapshot":"tank/docs@s1","dataset":"tank","confirm":true,"confirm_name":"tank/docs@s1"}`},
	} {
		if rec := e.snapshot(r[0], r[1]); rec.Code != http.StatusBadRequest || datasetError(t, rec).Error != CodeInvalidSnapshotName {
			t.Errorf("%s: %d %s", r[1], rec.Code, rec.Body)
		}
	}
	for _, body := range []string{`{"snapshot":"tank/docs@s1","recursive":true}`, `[]`, `x`, ``} {
		if rec := e.snapshot("destroy", body); rec.Code < 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if e.runner.callCount() != 0 || auditCount(e) != 0 {
		t.Errorf("ran %v, audit %s", e.runner.calls, e.audit)
	}
}

// The three commands, exactly, as preview and for real.
func TestSnapshotCommands(t *testing.T) {
	for _, tc := range []struct {
		action, dry, body, target, command, confirm string
	}{
		{"create", `{"dataset":"tank/docs","name":"new","dry_run":true}`, `{"dataset":"tank/docs","name":"new","confirm":true}`,
			"tank/docs@new", "snapshot tank/docs@new", ConfirmSimple},
		{"destroy", `{"snapshot":"tank/docs@s1","dry_run":true}`, typedSnapshot("tank/docs@s1"), "tank/docs@s1", "destroy tank/docs@s1", ConfirmTyped},
		{"rollback", `{"snapshot":"tank/media@a-newest","dry_run":true}`, typedSnapshot("tank/media@a-newest"),
			"tank/media@a-newest", "rollback tank/media@a-newest", ConfirmTyped},
	} {
		t.Run(tc.action, func(t *testing.T) {
			e := datasetEnv(t)
			refreshed := 0
			e.actions.SetRefresh(func() { refreshed++ })
			rec := e.snapshot(tc.action, tc.dry)
			var p SnapshotPreview
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK || p.Snapshot != tc.target || p.Confirm != tc.confirm ||
				!reflect.DeepEqual(p.Commands, []string{e.svc.zfsPath + " " + tc.command}) || (p.Creation != nil) != (tc.action != "create") {
				t.Errorf("preview: %d %s", rec.Code, rec.Body)
			}
			if w := e.zfsWrites(); len(w) != 0 || auditCount(e) != 0 || refreshed != 0 {
				t.Errorf("the dry run ran %v, audit %s", w, e.audit)
			}

			e.allow(nil, strings.Fields(tc.command)...)
			rec = e.snapshot(tc.action, tc.body)
			if w := e.zfsWrites(); rec.Code != http.StatusOK || !reflect.DeepEqual(w, []string{tc.command}) || refreshed != 1 {
				t.Fatalf("%d %s, ran %v", rec.Code, rec.Body, w)
			}
			for _, w := range strings.Fields(e.zfsWrites()[0]) {
				if strings.HasPrefix(w, "-") { // -r, -R, -f, -d or any other option
					t.Errorf("option %q", w)
				}
			}
			wantAudit(t, e, "action=zfs.snapshot."+tc.action, "target="+tc.target, "user=alice", "result=success")
			if len(e.actions.busy) != 0 {
				t.Errorf("locks left: %v", e.actions.busy)
			}
		})
	}
}

func TestSnapshotActionTable(t *testing.T) {
	if len(snapshotActions) != 3 {
		t.Errorf("%d actions", len(snapshotActions))
	}
	for id, act := range snapshotActions {
		if *act.timeout != 15*time.Second {
			t.Errorf("%s: timeout %s", id, *act.timeout)
		}
		if want := map[bool]string{true: ConfirmSimple, false: ConfirmTyped}[id == "create"]; act.confirm != want {
			t.Errorf("%s: confirm %s", id, act.confirm)
		}
	}
}

func TestSnapshotSuggestedName(t *testing.T) {
	e := datasetEnv(t)
	rec := e.snapshot("create", `{"dataset":"tank/docs","dry_run":true}`)
	want := "tank/docs@manual-" + testClock.Local().Format("20060102-150405")
	var p SnapshotPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Snapshot != want || !ValidSnapshotName(p.Snapshot) {
		t.Errorf("%d %s, want %s", rec.Code, rec.Body, want)
	}
	if rec := e.snapshot("create", `{"dataset":"tank/docs","confirm":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("without a name: %d", rec.Code)
	}
}

// The names of automatic snapshots are not for manual ones.
func TestSnapshotReservedName(t *testing.T) {
	e := datasetEnv(t)
	for i, name := range []string{"hamstor-auto-hourly-20261213-100000", "hamstor-auto-", "hamstor-auto-x"} {
		for _, more := range []string{`"dry_run":true`, `"confirm":true`} {
			rec := e.snapshot("create", `{"dataset":"tank/docs","name":"`+name+`",`+more+`}`)
			if rec.Code != http.StatusBadRequest || datasetError(t, rec).Error != CodeSnapshotNameReserved {
				t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
			}
		}
		if auditCount(e) != i+1 {
			t.Errorf("audit %s", e.audit)
		}
	}
	if w := e.zfsWrites(); len(w) != 0 {
		t.Errorf("ran %v", w)
	}
	for _, name := range []string{"hamstor-automatic", "hamstor-20261213", "my-hamstor-auto-x"} {
		if rec := e.snapshot("create", `{"dataset":"tank/docs","name":"`+name+`","dry_run":true}`); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

// A refused request runs nothing and is audited once; the preview says the
// same.
func TestSnapshotRefused(t *testing.T) {
	create := func(ds, name string) string { return `{"dataset":"` + ds + `","name":"` + name + `","confirm":true}` }
	holds := func(target, ds string) func(*testing.T, *actionEnv) {
		return func(_ *testing.T, e *actionEnv) {
			e.runner.set(FindmntPath, protectArgs(target), []byte(`{"filesystems":[{"target":"`+target+`","source":"`+ds+`","fstype":"zfs"}]}`), nil)
		}
	}
	listFails := func(args []string) func(*testing.T, *actionEnv) {
		return func(_ *testing.T, e *actionEnv) {
			e.svc.Datasets(context.Background()) // a good copy exists, but must not be used
			e.runner.set(e.svc.zfsPath, args, nil, errors.New("broken"))
		}
	}
	type tcase struct {
		name, action, body string
		env                func(*testing.T) *actionEnv
		prepare            func(*testing.T, *actionEnv)
		status             int
		code, message      string
	}
	cases := []tcase{
		{"exists", "create", create("tank/docs", "s1"), datasetEnv, nil, 409, CodeSnapshotExists, ""},
		{"no dataset", "create", create("tank/nope", "x"), datasetEnv, nil, 404, CodeDatasetNotFound, ""},
		{"no pool", "create", create("nope", "x"), datasetEnv, nil, 404, CodePoolNotFound, ""},
		{"volume", "create", create("tank/vol", "x"), snapshotEnv, nil, 409, CodeVolumeNotSupported, ""},
		{"not confirmed", "create", `{"dataset":"tank/docs","name":"x"}`, datasetEnv, nil, 400, CodeConfirmationRequired, ""},
		{"list unknown", "create", create("tank/docs", "x"), datasetEnv, listFails(datasetArgs), 500, CodeCommandFailed, ""},

		{"missing", "destroy", typedSnapshot("tank/docs@nope"), datasetEnv, nil, 404, CodeSnapshotNotFound, ""},
		{"holds", "destroy", typedSnapshot("tank/media@held"), datasetEnv, nil, 409, CodeSnapshotHasHolds, "holds: 2"},
		{"clones", "destroy", typedSnapshot("tank/media@z-oldest"), datasetEnv, nil, 409, CodeSnapshotHasClones, "tank/clone1, tank/clone2"},
		{"holds and clones", "destroy", typedSnapshot("tank/media@both"), datasetEnv, nil, 409, CodeSnapshotHasHolds, ""},
		{"real holds", "destroy", typedSnapshot("tank/a/b@two"), snapshotEnv, nil, 409, CodeSnapshotHasHolds, "holds: 2"},
		{"real clones", "destroy", typedSnapshot("tank/a@base"), snapshotEnv, nil, 409, CodeSnapshotHasClones, "tank/clone1, tank/clone2"},
		{"volume", "destroy", typedSnapshot("tank/vol@v"), snapshotEnv, nil, 409, CodeVolumeNotSupported, ""},
		{"snapshots unknown", "destroy", typedSnapshot("tank/docs@s1"), datasetEnv, listFails(snapshotArgs), 500, CodeCommandFailed, ""},
		{"not confirmed", "destroy", `{"snapshot":"tank/docs@s1"}`, datasetEnv, nil, 400, CodeConfirmationRequired, ""},
		{"no typed name", "destroy", `{"snapshot":"tank/docs@s1","confirm":true}`, datasetEnv, nil, 400, CodeConfirmationRequired, ""},
		{"short typed name", "destroy", `{"snapshot":"tank/docs@s1","confirm":true,"confirm_name":"s1"}`, datasetEnv, nil, 400, CodeConfirmationMismatch, ""},

		{"missing", "rollback", typedSnapshot("tank/docs@nope"), datasetEnv, nil, 404, CodeSnapshotNotFound, ""},
		{"not the newest", "rollback", typedSnapshot("tank/media@both"), datasetEnv, nil, 409, CodeSnapshotNotNewest, "tank/media@a-newest, tank/media@held"},
		{"real, not the newest", "rollback", typedSnapshot("tank/a/b@two"), snapshotEnv, nil, 409, CodeSnapshotNotNewest, "tank/a/b@one"},
		{"volume", "rollback", typedSnapshot("tank/vol@v"), snapshotEnv, nil, 409, CodeVolumeNotSupported, ""},
		{"protection unknown", "rollback", typedSnapshot("tank/docs@s1"), datasetEnv, func(_ *testing.T, e *actionEnv) {
			e.runner.set(FindmntPath, protectArgs("/var"), nil, errors.New("broken"))
		}, 409, CodeProtectionUnknown, ""},
		{"snapshots unknown", "rollback", typedSnapshot("tank/docs@s1"), datasetEnv, listFails(snapshotArgs), 500, CodeCommandFailed, ""},
		{"not confirmed", "rollback", `{"snapshot":"tank/docs@s1"}`, datasetEnv, nil, 400, CodeConfirmationRequired, ""},
		{"wrong typed name", "rollback", `{"snapshot":"tank/docs@s1","confirm":true,"confirm_name":"tank/docs@s2"}`, datasetEnv, nil, 400, CodeConfirmationMismatch, ""},
	}
	for _, target := range ProtectedTargets {
		cases = append(cases, tcase{"holds " + target, "rollback", typedSnapshot("tank/docs@s1"), datasetEnv, holds(target, "tank/docs"),
			409, CodeDatasetProtected, "tank/docs: " + target})
	}
	for _, tc := range cases {
		t.Run(tc.action+"/"+tc.name, func(t *testing.T) {
			e := tc.env(t)
			if tc.prepare != nil {
				tc.prepare(t, e)
			}
			check := func(rec *httptest.ResponseRecorder) {
				t.Helper()
				if b := datasetError(t, rec); rec.Code != tc.status || b.Error != tc.code || tc.message != "" && b.Message != tc.message {
					t.Errorf("%d %s, want %d %s %s", rec.Code, rec.Body, tc.status, tc.code, tc.message)
				}
			}
			if tc.status != 400 {
				check(e.snapshot(tc.action, `{"dry_run":true,`+tc.body[1:]))
				if auditCount(e) != 0 {
					t.Errorf("the dry run was audited: %s", e.audit)
				}
			}
			check(e.snapshot(tc.action, tc.body))
			if w := e.zfsWrites(); len(w) != 0 {
				t.Errorf("ran %v", w)
			}
			if auditCount(e) != 1 || strings.Contains(e.audit.String(), "result=success") || len(e.actions.busy) != 0 {
				t.Errorf("audit %s, locks %v", e.audit, e.actions.busy)
			}
		})
	}
}

// A protected dataset elsewhere, also below, does not matter: a rollback
// changes only the one file system. Creating and destroying are harmless.
func TestSnapshotGuardScope(t *testing.T) {
	e := datasetEnv(t)
	e.runner.set(FindmntPath, protectArgs("/"), []byte(`{"filesystems":[{"target":"/","source":"tank/media/video","fstype":"zfs"}]}`), nil)
	e.runner.set(FindmntPath, protectArgs("/var"), []byte(`{"filesystems":[{"target":"/var","source":"tank/docs","fstype":"zfs"}]}`), nil)
	for _, r := range [][2]string{
		{"rollback", `{"snapshot":"tank/media@a-newest","dry_run":true}`},
		{"create", `{"dataset":"tank/docs","name":"x","dry_run":true}`},
		{"destroy", `{"snapshot":"tank/docs@s1","dry_run":true}`},
	} {
		if rec := e.snapshot(r[0], r[1]); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", r[1], rec.Code, rec.Body)
		}
	}
}

func TestSnapshotPoolState(t *testing.T) {
	e := datasetEnv(t)
	e.runner.set(e.zpool, listArgs, listWith(t, "readonly", "on"), nil)
	for _, r := range [][2]string{
		{"create", `{"dataset":"tank/docs","name":"x","confirm":true}`},
		{"destroy", typedSnapshot("tank/docs@s1")},
		{"rollback", typedSnapshot("tank/docs@s1")},
	} {
		if rec := e.snapshot(r[0], r[1]); rec.Code != http.StatusConflict || datasetError(t, rec).Error != CodePoolReadOnly {
			t.Errorf("%s: %d %s", r[0], rec.Code, rec.Body)
		}
	}
	if w := e.zfsWrites(); len(w) != 0 {
		t.Errorf("ran %v", w)
	}
}

// A newer snapshot appears between the preview and the confirmed request. The
// check that counts runs under the lock.
func TestSnapshotRollbackRace(t *testing.T) {
	e := datasetEnv(t)
	if rec := e.snapshot("rollback", `{"snapshot":"tank/docs@s1","dry_run":true}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	e.allow(nil, "rollback", "tank/docs@s1")
	before := fixture(t, "zfs-snapshots-tank.json")
	after := []byte(strings.Replace(string(before), `"tank/media@held": {
   "name": "tank/media@held"`, `"tank/docs@s2": {
   "name": "tank/docs@s2"`, 1))
	var locked bool
	e.svc.runner = runnerFunc(func(ctx context.Context, path string, args ...string) ([]byte, error) {
		if path == e.svc.zfsPath && slices.Equal(args, snapshotArgs) {
			locked = e.actions.busy["tank"]
			return after, nil
		}
		return e.runner.Run(ctx, path, args...)
	})
	rec := e.snapshot("rollback", typedSnapshot("tank/docs@s1"))
	if b := datasetError(t, rec); rec.Code != http.StatusConflict || b.Error != CodeSnapshotNotNewest || b.Message != "tank/docs@s2" {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if w := e.zfsWrites(); len(w) != 0 || !locked {
		t.Errorf("ran %v, locked %v", w, locked)
	}
	wantAudit(t, e, "result=refused", "snapshot_not_newest")

	// Even later, zfs itself refuses.
	e = datasetEnv(t)
	e.allow(zfsFailure("cannot rollback to 'tank/docs@s1': more recent snapshots or bookmarks exist\nuse '-r' to force deletion of the following snapshots and bookmarks:\ntank/docs@s2\n"),
		"rollback", "tank/docs@s1")
	rec = e.snapshot("rollback", typedSnapshot("tank/docs@s1"))
	if b := datasetError(t, rec); rec.Code != http.StatusConflict || b.Error != CodeNewerBookmarks {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "result=refused")
}

type runnerFunc func(ctx context.Context, path string, args ...string) ([]byte, error)

func (f runnerFunc) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	return f(ctx, path, args...)
}

func TestSnapshotErrors(t *testing.T) {
	// Messages as printed by OpenZFS 2.3.9.
	for msg, code := range map[string]string{
		"cannot create snapshot 'tank/a/b@one': dataset already exists\n":                                                                   CodeSnapshotExists,
		"cannot open 'tank/nope': dataset does not exist\nusage:\n\tsnapshot [-r] [-o property=value] ... <filesystem|volume>@<snap> ...\n": CodeDatasetNotFound,
		"could not find any snapshots to destroy; check snapshot names.\n":                                                                  CodeSnapshotNotFound,
		"cannot open 'tank/a/b@nope': dataset does not exist\n":                                                                             CodeSnapshotNotFound,
		"cannot destroy snapshot tank/a/b@two: it's being held. Run 'zfs holds -r tank/a/b@two' to see holders.\n":                          CodeSnapshotHasHolds,
		"cannot destroy 'tank/a@base': snapshot has dependent clones\nuse '-R' to destroy the following datasets:\ntank/clone1\n":           CodeSnapshotHasClones,
		"cannot rollback to 'tank/a/b@two': more recent snapshots or bookmarks exist\n":                                                     CodeNewerBookmarks,
		"cannot create snapshots : pool is read-only\n":                                                                                     CodePoolReadOnly,
		"cannot create snapshots : out of space\n":                                                                                          CodeNoSpace,
		"something new\n": CodeActionFailed,
	} {
		ae := mapSnapshotError(zfsFailure(msg))
		if ae.code != code || ae.message == "" || strings.Contains(ae.message, "\n") {
			t.Errorf("%q: %+v", msg, ae)
		}
	}
}

func TestSnapshotStuck(t *testing.T) {
	old, oldGrace := snapshotTimeout, actionGrace
	snapshotTimeout, actionGrace = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { snapshotTimeout, actionGrace = old, oldGrace })
	for _, r := range [][2]string{
		{"create", `{"dataset":"tank/docs","name":"x","confirm":true}`},
		{"destroy", typedSnapshot("tank/docs@s1")},
		{"rollback", typedSnapshot("tank/docs@s1")},
	} {
		t.Run(r[0], func(t *testing.T) {
			e := datasetEnv(t)
			release := make(chan struct{})
			deadline := make(chan bool, 1)
			e.svc.runner = runnerFunc(func(ctx context.Context, path string, args ...string) ([]byte, error) {
				if path == e.svc.zfsPath && (args[0] == "snapshot" || args[0] == "destroy" || args[0] == "rollback") {
					_, ok := ctx.Deadline()
					deadline <- ok
					<-release // ignores the context, like a process stuck in the kernel
					return nil, nil
				}
				return e.runner.Run(ctx, path, args...)
			})
			rec := e.snapshot(r[0], r[1])
			if rec.Code != http.StatusGatewayTimeout || datasetError(t, rec).Error != CodeActionTimeout || !<-deadline {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
			wantAudit(t, e, "action=zfs.snapshot."+r[0], "result=error")
			// All actions on the pool share the lock.
			for _, rec := range []*httptest.ResponseRecorder{
				e.snapshot("create", `{"dataset":"tank/docs","name":"y","confirm":true}`),
				e.dataset("set", `{"dataset":"tank/docs","properties":{"atime":"on"},"confirm":true}`),
				e.do(http.MethodPost, "/api/pools/tank/actions/clear", `{"confirm":true}`),
			} {
				if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodeActionInProgress {
					t.Errorf("while stuck: %d %s", rec.Code, rec.Body)
				}
			}
			close(release)
			for end := time.Now().Add(2 * time.Second); !e.actions.lock("tank"); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("lock not released")
				}
			}
		})
	}
}

// Neither log ever names a device.
func TestSnapshotLogsNoDevices(t *testing.T) {
	e := datasetEnv(t)
	e.allow(nil, "snapshot", "tank/docs@x")
	e.allow(zfsFailure("something new\n"), "rollback", "tank/docs@s1")
	e.snapshot("create", `{"dataset":"tank/docs","name":"x","confirm":true}`)
	e.snapshot("rollback", typedSnapshot("tank/docs@s1"))
	e.snapshot("destroy", typedSnapshot("tank/media@held"))
	if auditCount(e) != 3 {
		t.Errorf("audit %s", e.audit)
	}
	for _, word := range []string{"/dev/", "by-id", "ata-", "nvme-", "wwn", "serial", "guid"} {
		if s := e.audit.String() + e.app.String(); strings.Contains(strings.ToLower(s), word) {
			t.Errorf("%q in the log: %s", word, s)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(e.audit.String()), "\n") {
		for _, m := range regexp.MustCompile(`(?:^| )([a-z_]+)=`).FindAllStringSubmatch(line, -1) {
			f := m[1]
			if !slices.Contains([]string{"time", "level", "msg", "log_type", "user", "source_ip", "action", "target", "result", "reason", "error"}, f) {
				t.Errorf("field %q: %s", f, line)
			}
		}
	}
}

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
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// datasetEnv: the pools tank and scratch, the datasets of the owner's sample
// (tank, tank/archive, tank/backup, tank/docs with a snapshot, tank/media,
// tank/media/video), everything protected on ext4, every mountpoint free.
func datasetEnv(t *testing.T) *actionEnv {
	t.Helper()
	e := newActionEnv(t, "real/healthy")
	setTargets(t, e.runner, nil)
	setDatasets(t, e.svc, e.runner, "real/zfs-get-all.json", "zfs-snapshots-tank.json")
	e.actions.mountState = func(string) string { return "" }
	return e
}

func volumeEnv(t *testing.T) *actionEnv {
	t.Helper()
	e := datasetEnv(t)
	setDatasets(t, e.svc, e.runner, "real/zfs-get-volume-encrypted.json", "real/zfs-snapshots-details.json")
	return e
}

func (e *actionEnv) dataset(action, body string) *httptest.ResponseRecorder {
	return e.do(http.MethodPost, "/api/datasets/"+action, body)
}

// allow answers a zfs write command.
func (e *actionEnv) allow(err error, args ...string) {
	e.runner.set(e.svc.zfsPath, args, nil, err)
}

// zfsWrites returns the zfs commands that were run, without the reads.
func (e *actionEnv) zfsWrites() []string {
	e.runner.mu.Lock()
	defer e.runner.mu.Unlock()
	var out []string
	for _, c := range e.runner.calls {
		if rest, ok := strings.CutPrefix(c, commandName(e.svc.zfsPath, nil)+" "); ok &&
			!strings.HasPrefix(rest, "get ") && !strings.HasPrefix(rest, "list ") {
			out = append(out, rest)
		}
	}
	return out
}

func datasetError(t *testing.T, rec *httptest.ResponseRecorder) DatasetErrorBody {
	t.Helper()
	var b DatasetErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return b
}

func zfsFailure(msg string) error {
	return &CommandError{Command: "zfs", ExitCode: 1, Stderr: msg, Err: errors.New("exit status 1")}
}

func auditCount(e *actionEnv) int { return strings.Count(e.audit.String(), "msg=audit") }

func TestDatasetDryRun(t *testing.T) {
	for _, tc := range []struct {
		action, body, confirm string
		commands, warnings    []string
	}{
		{"create", `{"parent":"tank","name":"new","dry_run":true}`, ConfirmSimple, []string{"create tank/new"}, []string{}},
		{"create", `{"parent":"tank/media","name":"new","properties":{"compression":"zstd","quota":"10G","atime":"inherit"},"dry_run":true}`,
			ConfirmSimple, []string{"create -o compression=zstd -o quota=10737418240 tank/media/new"}, []string{}},
		{"set", `{"dataset":"tank/docs","properties":{"compression":"inherit","recordsize":"1M"},"dry_run":true}`,
			ConfirmSimple, []string{"inherit compression tank/docs", "set recordsize=1048576 tank/docs"}, []string{}},
		{"set", `{"dataset":"tank/docs","properties":{"mountpoint":"/srv/docs","readonly":"on"},"dry_run":true}`,
			ConfirmSimple, []string{"set mountpoint=/srv/docs tank/docs", "set readonly=on tank/docs"}, []string{WarnMountpointChange, WarnReadOnly}},
		{"set", `{"dataset":"tank/docs","properties":{"mountpoint":"none","canmount":"off","quota":"1K"},"dry_run":true}`,
			ConfirmSimple, []string{"set quota=1024 tank/docs", "set canmount=off tank/docs", "set mountpoint=none tank/docs"},
			[]string{WarnQuotaBelowUsed, WarnCanmountOff, WarnMountpointNone}},
		{"destroy", `{"dataset":"tank/archive","dry_run":true}`, ConfirmTyped, []string{"destroy tank/archive"}, []string{}},
	} {
		e := datasetEnv(t)
		rec := e.dataset(tc.action, tc.body)
		var p DatasetPreview
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", tc.body, rec.Code, rec.Body)
			continue
		}
		for i := range p.Commands {
			p.Commands[i] = strings.TrimPrefix(p.Commands[i], e.svc.zfsPath+" ")
		}
		if p.Confirm != tc.confirm || !reflect.DeepEqual(p.Commands, tc.commands) || !reflect.DeepEqual(p.Warnings, tc.warnings) {
			t.Errorf("%s: %+v", tc.body, p)
		}
		if w := e.zfsWrites(); len(w) != 0 || auditCount(e) != 0 {
			t.Errorf("%s: a dry run ran %v, audit %s", tc.body, w, e.audit)
		}
	}
}

func TestDatasetCreate(t *testing.T) {
	e := datasetEnv(t)
	args := []string{"create", "-o", "compression=zstd", "-o", "quota=10737418240", "-o", "mountpoint=/srv/new", "tank/docs/new"}
	e.allow(nil, args...)
	refreshed := 0
	e.actions.SetRefresh(func() { refreshed++ })
	rec := e.dataset("create", `{"parent":"tank/docs","name":"new","properties":{"quota":"10G","compression":"zstd","mountpoint":"/srv/new"},"confirm":true}`)
	if rec.Code != http.StatusOK || !reflect.DeepEqual(e.zfsWrites(), []string{strings.Join(args, " ")}) || refreshed != 1 {
		t.Fatalf("%d %s, ran %v, refreshed %d", rec.Code, rec.Body, e.zfsWrites(), refreshed)
	}
	wantAudit(t, e, "action=zfs.dataset.create", "target=tank/docs/new", "user=alice", "result=success",
		"compression=zstd", "quota=10737418240", "mountpoint=/srv/new")
	if len(e.actions.busy) != 0 {
		t.Errorf("locks left: %v", e.actions.busy)
	}
}

func TestDatasetSet(t *testing.T) {
	e := datasetEnv(t)
	e.allow(nil, "set", "compression=lz4", "tank/docs")
	e.allow(nil, "inherit", "atime", "tank/docs")
	e.allow(nil, "set", "reservation=none", "tank/docs")
	rec := e.dataset("set", `{"dataset":"tank/docs","properties":{"reservation":"none","atime":"inherit","compression":"lz4"},"confirm":true}`)
	want := []string{"set compression=lz4 tank/docs", "inherit atime tank/docs", "set reservation=none tank/docs"}
	if rec.Code != http.StatusOK || !reflect.DeepEqual(e.zfsWrites(), want) {
		t.Fatalf("%d %s, ran %v", rec.Code, rec.Body, e.zfsWrites())
	}
	// One entry per command.
	lines := strings.Split(strings.TrimSpace(e.audit.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("audit: %s", e.audit)
	}
	for i, parts := range [][]string{
		{"action=zfs.dataset.set", "compression=lz4", "old_compression=zstd"},
		{"action=zfs.dataset.inherit", "atime=inherit", "old_atime=off"},
		{"action=zfs.dataset.set", "reservation=none", "old_reservation=1073741824"},
	} {
		for _, p := range append(parts, "target=tank/docs", "result=success") {
			if !strings.Contains(lines[i], p) {
				t.Errorf("audit line %d lacks %q: %s", i, p, lines[i])
			}
		}
	}
}

// Changing another property leaves a compression value alone that hamstor
// cannot set itself.
func TestDatasetSetKeepsCompression(t *testing.T) {
	list := fixture(t, "real/list-lz4-feature.json")
	for name := range compressionValues {
		e := datasetEnv(t)
		e.runner.set(e.zpool, listArgs, list, nil)
		setDatasets(t, e.svc, e.runner, "real/zfs-get-compression.json", "real/zfs-snapshots-details.json")
		e.allow(nil, "set", "atime=off", name)
		rec := e.dataset("set", `{"dataset":"`+name+`","properties":{"atime":"off"},"confirm":true}`)
		if rec.Code != http.StatusOK || !reflect.DeepEqual(e.zfsWrites(), []string{"set atime=off " + name}) {
			t.Errorf("%s: %d %s, ran %v", name, rec.Code, rec.Body, e.zfsWrites())
		}
		if strings.Contains(e.audit.String(), "compression") {
			t.Errorf("audit %s", e.audit)
		}
	}
}

// The first failure stops; the answer names what was already changed.
func TestDatasetSetPartly(t *testing.T) {
	e := datasetEnv(t)
	e.allow(nil, "set", "compression=lz4", "tank/docs")
	e.allow(zfsFailure("cannot set property for 'tank/docs': size is less than current used or reserved space\n"), "set", "quota=1073741824", "tank/docs")
	rec := e.dataset("set", `{"dataset":"tank/docs","properties":{"compression":"lz4","quota":"1G","readonly":"on"},"confirm":true}`)
	b := datasetError(t, rec)
	if rec.Code != http.StatusConflict || b.Error != CodeQuotaBelowUsed || b.Property != "quota" || !reflect.DeepEqual(b.Applied, []string{"compression"}) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if w := e.zfsWrites(); len(w) != 2 {
		t.Errorf("ran %v", w)
	}
	if auditCount(e) != 2 || len(e.actions.busy) != 0 {
		t.Errorf("audit %s, locks %v", e.audit, e.actions.busy)
	}
}

func TestDatasetDestroy(t *testing.T) {
	e := datasetEnv(t)
	e.allow(nil, "destroy", "tank/media/video")
	rec := e.dataset("destroy", `{"dataset":"tank/media/video","confirm":true,"confirm_name":"tank/media/video"}`)
	if rec.Code != http.StatusOK || !reflect.DeepEqual(e.zfsWrites(), []string{"destroy tank/media/video"}) {
		t.Fatalf("%d %s, ran %v", rec.Code, rec.Body, e.zfsWrites())
	}
	wantAudit(t, e, "action=zfs.dataset.destroy", "target=tank/media/video", "result=success")
}

// A refused request runs nothing and is audited once.
func TestDatasetRefused(t *testing.T) {
	confirmed := func(ds string) string { return `{"dataset":"` + ds + `","confirm":true,"confirm_name":"` + ds + `"}` }
	rootOn := func(ds string) func(*testing.T, *actionEnv) {
		return func(t *testing.T, e *actionEnv) {
			e.runner.set(FindmntPath, protectArgs("/"), []byte(`{"filesystems":[{"target":"/","source":"`+ds+`","fstype":"zfs"}]}`), nil)
		}
	}
	guardFails := func(t *testing.T, e *actionEnv) {
		e.runner.set(FindmntPath, protectArgs("/"), nil, errors.New("broken"))
	}
	mount := func(code string) func(*testing.T, *actionEnv) {
		return func(_ *testing.T, e *actionEnv) { e.actions.mountState = func(string) string { return code } }
	}
	for _, tc := range []struct {
		name, action, body string
		env                func(*testing.T) *actionEnv
		prepare            func(*testing.T, *actionEnv)
		status             int
		code, message      string
	}{
		{"root dataset", "destroy", confirmed("tank"), datasetEnv, nil, 409, CodeDatasetIsPoolRoot, ""},
		{"children", "destroy", confirmed("tank/media"), datasetEnv, nil, 409, CodeDatasetHasChildren, "tank/media/video"},
		{"snapshots", "destroy", confirmed("tank/docs"), datasetEnv, nil, 409, CodeDatasetHasSnapshots, "tank/docs@s1"},
		{"volume", "destroy", confirmed("tank/vol"), volumeEnv, nil, 409, CodeVolumeNotSupported, ""},
		{"missing", "destroy", confirmed("tank/nope"), datasetEnv, nil, 404, CodeDatasetNotFound, ""},
		{"other pool", "destroy", confirmed("nope/a"), datasetEnv, nil, 404, CodePoolNotFound, ""},
		{"no typed name", "destroy", `{"dataset":"tank/archive","confirm":true}`, datasetEnv, nil, 400, "", ""},
		{"wrong typed name", "destroy", `{"dataset":"tank/archive","confirm":true,"confirm_name":"tank"}`, datasetEnv, nil, 400, "", ""},
		{"holds /", "destroy", confirmed("tank/archive"), datasetEnv, rootOn("tank/archive"), 409, CodeDatasetProtected, "tank/archive: /"},
		{"protection unknown", "destroy", confirmed("tank/archive"), datasetEnv, guardFails, 409, CodeProtectionUnknown, ""},
		{"snapshots unknown", "destroy", confirmed("tank/archive"), datasetEnv, func(_ *testing.T, e *actionEnv) {
			e.runner.set(e.svc.zfsPath, snapshotArgs, nil, errors.New("broken"))
		}, 500, CodeCommandFailed, ""},
		{"list unknown", "destroy", confirmed("tank/archive"), datasetEnv, func(_ *testing.T, e *actionEnv) {
			e.svc.Datasets(context.Background()) // a good copy exists, but must not be used
			e.runner.set(e.svc.zfsPath, datasetArgs, nil, errors.New("broken"))
		}, 500, CodeCommandFailed, ""},
		{"destroy with properties", "destroy", `{"dataset":"tank/archive","properties":{"atime":"on"},"confirm":true,"confirm_name":"tank/archive"}`,
			datasetEnv, nil, 400, "", ""},

		{"exists", "create", `{"parent":"tank","name":"docs","confirm":true}`, datasetEnv, nil, 409, CodeDatasetExists, ""},
		{"no parent", "create", `{"parent":"tank/nope","name":"a","confirm":true}`, datasetEnv, nil, 404, CodeParentNotFound, ""},
		{"parent is a volume", "create", `{"parent":"tank/vol","name":"a","confirm":true}`, volumeEnv, nil, 409, CodeVolumeNotSupported, ""},
		{"parent locked", "create", `{"parent":"tank/enc","name":"a","confirm":true}`, volumeEnv, nil, 409, CodeKeyNotLoaded, ""},
		{"not confirmed", "create", `{"parent":"tank","name":"a"}`, datasetEnv, nil, 400, "", ""},
		{"unknown property", "create", `{"parent":"tank","name":"a","properties":{"exec":"off"},"confirm":true}`, datasetEnv, nil, 400, CodeInvalidProperty, ""},
		{"bad value", "create", `{"parent":"tank","name":"a","properties":{"quota":"1"},"confirm":true}`, datasetEnv, nil, 400, CodeInvalidPropertyValue, ""},
		{"files at the mountpoint", "create", `{"parent":"tank","name":"a","confirm":true}`, datasetEnv, mount(CodeMountpointNotEmpty),
			409, CodeMountpointNotEmpty, "/tank/a"},

		{"nothing to change", "set", `{"dataset":"tank/docs","properties":{},"confirm":true}`, datasetEnv, nil, 400, CodeNoChanges, ""},
		{"quota below used", "set", `{"dataset":"tank/docs","properties":{"compression":"lz4","quota":"1K"},"confirm":true}`,
			datasetEnv, nil, 409, CodeQuotaBelowUsed, ""},
		{"refquota below used", "set", `{"dataset":"tank/docs","properties":{"refquota":"1K"},"confirm":true}`, datasetEnv, nil, 409, CodeQuotaBelowUsed, ""},
		{"shown only", "set", `{"dataset":"tank/docs","properties":{"sync":"disabled"},"confirm":true}`, datasetEnv, nil, 400, CodeInvalidProperty, ""},
		{"not inheritable", "set", `{"dataset":"tank/docs","properties":{"quota":"inherit"},"confirm":true}`, datasetEnv, nil, 400, CodeInvalidPropertyValue, ""},
		{"mountpoint in the system", "set", `{"dataset":"tank/docs","properties":{"mountpoint":"/usr"},"confirm":true}`, datasetEnv, nil, 400, CodeInvalidMountpoint, ""},
		{"mountpoint in use", "set", `{"dataset":"tank/docs","properties":{"mountpoint":"/srv/x"},"confirm":true}`, datasetEnv, mount(CodeMountpointInUse),
			409, CodeMountpointInUse, "/srv/x"},
		{"a dataset below holds /", "set", `{"dataset":"tank/media","properties":{"readonly":"on"},"confirm":true}`, datasetEnv, rootOn("tank/media/video"),
			409, CodeDatasetProtected, "tank/media/video: /"},
		{"set, protection unknown", "set", `{"dataset":"tank/docs","properties":{"canmount":"off"},"confirm":true}`, datasetEnv, guardFails,
			409, CodeProtectionUnknown, ""},
		{"volume", "set", `{"dataset":"tank/vol","properties":{"compression":"lz4"},"confirm":true}`, volumeEnv, nil, 409, CodeVolumeNotSupported, ""},
	} {
		t.Run(tc.action+"/"+tc.name, func(t *testing.T) {
			e := tc.env(t)
			if tc.prepare != nil {
				tc.prepare(t, e)
			}
			rec := e.dataset(tc.action, tc.body)
			b := datasetError(t, rec)
			if rec.Code != tc.status || tc.code != "" && b.Error != tc.code || tc.message != "" && b.Message != tc.message {
				t.Errorf("%d %s, want %d %s", rec.Code, rec.Body, tc.status, tc.code)
			}
			if w := e.zfsWrites(); len(w) != 0 {
				t.Errorf("ran %v", w)
			}
			if auditCount(e) != 1 || strings.Contains(e.audit.String(), "result=success") || len(e.actions.busy) != 0 {
				t.Errorf("audit %s, locks %v", e.audit, e.actions.busy)
			}
		})
	}
}

// A dataset that holds a part of the system may still get harmless changes,
// and its neighbours all of them.
func TestDatasetGuardScope(t *testing.T) {
	e := datasetEnv(t)
	e.runner.set(FindmntPath, protectArgs("/"), []byte(`{"filesystems":[{"target":"/","source":"tank/media/video","fstype":"zfs"}]}`), nil)
	for _, body := range []string{
		`{"dataset":"tank/media/video","properties":{"compression":"zstd"},"dry_run":true}`,
		`{"dataset":"tank/docs","properties":{"readonly":"on","mountpoint":"/srv/d"},"dry_run":true}`,
	} {
		if rec := e.dataset("set", body); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
}

// zfs does not mount a file system when canmount becomes "on" (seen with
// OpenZFS 2.3.9), so the preview says it.
func TestDatasetCanmountOn(t *testing.T) {
	for _, tc := range []struct {
		mountpoint string
		want       []string
	}{{"/srv/q", []string{WarnCanmountOn}}, {"none", []string{}}} {
		e := volumeEnv(t)
		// tank/q is the only one with canmount=noauto and mountpoint=none.
		out := strings.Replace(string(fixture(t, "real/zfs-get-volume-encrypted.json")), `"mountpoint":{"value":"none"`, `"mountpoint":{"value":"`+tc.mountpoint+`"`, 1)
		e.runner.set(e.svc.zfsPath, datasetArgs, []byte(out), nil)
		rec := e.dataset("set", `{"dataset":"tank/q","properties":{"canmount":"on"},"dry_run":true}`)
		var p DatasetPreview
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || !reflect.DeepEqual(p.Warnings, tc.want) {
			t.Errorf("%s: %d %s", tc.mountpoint, rec.Code, rec.Body)
		}
	}
}

func TestDatasetPoolState(t *testing.T) {
	for _, tc := range []struct{ property, value, code string }{
		{"readonly", "on", CodePoolReadOnly},
		{"health", HealthSuspended, CodePoolSuspended},
	} {
		e := datasetEnv(t)
		e.runner.set(e.zpool, listArgs, listWith(t, tc.property, tc.value), nil)
		if tc.property == "health" { // zpool status says it, too, and wins
			st := regexp.MustCompile(`"state": ?"ONLINE"`).ReplaceAll(fixture(t, "real/status-healthy.json"), []byte(`"state":"SUSPENDED"`))
			e.runner.set(e.zpool, statusArgs, st, nil)
		}
		for _, r := range [][2]string{
			{"create", `{"parent":"tank","name":"a","confirm":true}`},
			{"set", `{"dataset":"tank/docs","properties":{"atime":"on"},"confirm":true}`},
			{"destroy", `{"dataset":"tank/archive","confirm":true,"confirm_name":"tank/archive"}`},
		} {
			if rec := e.dataset(r[0], r[1]); rec.Code != http.StatusConflict || datasetError(t, rec).Error != tc.code {
				t.Errorf("%s: %d %s, want %s", r[0], rec.Code, rec.Body, tc.code)
			}
		}
		if w := e.zfsWrites(); len(w) != 0 {
			t.Errorf("ran %v", w)
		}
	}
}

// Names that are not valid have no target to audit; nothing runs at all.
func TestDatasetInvalidNames(t *testing.T) {
	e := datasetEnv(t)
	for _, r := range [][2]string{
		{"create", `{"parent":"tank","name":"a/b","confirm":true}`},
		{"create", `{"parent":"tank","name":"..","confirm":true}`},
		{"create", `{"parent":"","name":"tank","confirm":true}`},
		{"create", `{"parent":"-o","name":"x","confirm":true}`},
		{"create", `{"parent":"tank/","name":"x","confirm":true}`},
		{"create", `{"parent":"tank","name":"x","dataset":"tank/y","confirm":true}`},
		{"set", `{"dataset":"tank/a b","properties":{"atime":"on"},"confirm":true}`},
		{"set", `{"dataset":"-r","properties":{"atime":"on"},"confirm":true}`},
		{"destroy", `{"dataset":"tank/docs@s1","confirm":true,"confirm_name":"tank/docs@s1"}`},
		{"destroy", `{"dataset":"tank/archive\n","confirm":true,"confirm_name":"tank/archive\n"}`},
		{"destroy", `{"dataset":"","confirm":true,"confirm_name":""}`},
	} {
		if rec := e.dataset(r[0], r[1]); rec.Code != http.StatusBadRequest || datasetError(t, rec).Error != CodeInvalidDatasetName {
			t.Errorf("%s: %d %s", r[1], rec.Code, rec.Body)
		}
	}
	if e.runner.callCount() != 0 || auditCount(e) != 0 {
		t.Errorf("ran %v, audit %s", e.runner.calls, e.audit)
	}
	if rec := e.dataset("create", `{"parent":"tank","name":"`+strings.Repeat("a", maxDatasetBody)+`"}`); rec.Code < 400 {
		t.Errorf("too large: %d", rec.Code)
	}
}

// A value that failed its check is not written to the audit log.
func TestDatasetAuditHasNoUncheckedValues(t *testing.T) {
	e := datasetEnv(t)
	e.dataset("set", `{"dataset":"tank/docs","properties":{"atime":"on","compression":"EVIL","evilprop":"EVIL"},"confirm":true}`)
	wantAudit(t, e, "atime=on")
	if s := e.audit.String() + e.app.String(); strings.Contains(strings.ToLower(s), "evil") {
		t.Errorf("logged: %s", s)
	}
}

func TestZfsErrors(t *testing.T) {
	// Messages as printed by OpenZFS 2.3.9.
	for msg, code := range map[string]string{
		"cannot create 'tank/a': dataset already exists\n":                                              CodeDatasetExists,
		"cannot create 'tank/nope/x': parent does not exist\n":                                          CodeParentNotFound,
		"cannot create 'tank/vol/x': parent is not a filesystem\n":                                      CodeVolumeNotSupported,
		"cannot create 'tank/r': out of space\n":                                                        CodeNoSpace,
		"cannot create 'tank/enc/x': encryption root's key is not loaded or provided\n":                 CodeKeyNotLoaded,
		"cannot open 'tank/nope': dataset does not exist\n":                                             CodeDatasetNotFound,
		"cannot set property for 'tank/a': size is less than current used or reserved space\n":          CodeQuotaBelowUsed,
		"cannot set property for 'tank/a': size is greater than available space\n":                      CodeNoSpace,
		"cannot set property for 'tank/a': pool is read-only\n":                                         CodePoolReadOnly,
		"cannot unmount '/srv/m/a/b': pool or dataset is busy\n":                                        CodeDatasetBusy,
		"cannot destroy 'tank/a': filesystem has children\nuse '-r' to destroy the following datasets:": CodeDatasetHasChildren,
		"something new\n": CodeActionFailed,
	} {
		ae := mapZfsError(zfsFailure(msg))
		if ae.code != code || ae.message == "" || strings.Contains(ae.message, "\n") {
			t.Errorf("%q: %+v", msg, ae)
		}
	}
}

// lateRunner answers the write commands with a function.
type lateRunner struct {
	*fakeRunner
	write func(ctx context.Context, args []string) ([]byte, error)
}

func (l *lateRunner) Run(ctx context.Context, path string, args ...string) ([]byte, error) {
	if len(args) > 0 && (args[0] == "create" || args[0] == "set" || args[0] == "inherit" || args[0] == "destroy") {
		return l.write(ctx, args)
	}
	return l.fakeRunner.Run(ctx, path, args...)
}

// zfs create fails if the new file system cannot be mounted, but it exists.
func TestDatasetCreatedNotMounted(t *testing.T) {
	const msg = "cannot mount '/tank/archive': failed to create mountpoint: Read-only file system\nfilesystem successfully created, but not mounted\n"
	e := datasetEnv(t)
	withNew := fixture(t, "real/zfs-get-all.json")
	// Before: the sample without tank/archive.
	e.runner.set(e.svc.zfsPath, datasetArgs, []byte(strings.ReplaceAll(string(withNew), "tank/archive", "tank/other")), nil)
	e.svc.runner = &lateRunner{fakeRunner: e.runner, write: func(context.Context, []string) ([]byte, error) {
		e.runner.set(e.svc.zfsPath, datasetArgs, withNew, nil)
		return nil, zfsFailure(msg)
	}}
	rec := e.dataset("create", `{"parent":"tank","name":"archive","confirm":true}`)
	var res DatasetResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != http.StatusOK || !strings.HasPrefix(res.Warning, "cannot mount") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "result=success", "warning=")

	// If it does not exist, it is an error.
	e = datasetEnv(t)
	e.allow(zfsFailure("something new\n"), "create", "tank/new")
	if rec := e.dataset("create", `{"parent":"tank","name":"new","confirm":true}`); rec.Code != http.StatusInternalServerError {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "result=error")
}

// A busy file system keeps its mountpoint: an error, not a success.
func TestDatasetBusy(t *testing.T) {
	e := datasetEnv(t)
	e.allow(zfsFailure("cannot unmount '/tank/docs': pool or dataset is busy\n"), "set", "mountpoint=/srv/d", "tank/docs")
	rec := e.dataset("set", `{"dataset":"tank/docs","properties":{"mountpoint":"/srv/d"},"confirm":true}`)
	if rec.Code != http.StatusConflict || datasetError(t, rec).Error != CodeDatasetBusy {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "reason=")
}

// The checks run again under the lock, on datasets read just then.
func TestDatasetRechecksUnderLock(t *testing.T) {
	e := datasetEnv(t)
	var locked bool
	e.actions.mountState = func(string) string { locked = e.actions.busy["tank"]; return "" }
	if rec := e.dataset("create", `{"parent":"tank","name":"new","dry_run":true}`); rec.Code != http.StatusOK || locked {
		t.Fatalf("dry run: %d, locked %v", rec.Code, locked)
	}
	e.allow(nil, "create", "tank/new")
	if rec := e.dataset("create", `{"parent":"tank","name":"new","confirm":true}`); rec.Code != http.StatusOK || !locked {
		t.Errorf("%d %s, locked %v", rec.Code, rec.Body, locked)
	}
}

func TestDatasetStuck(t *testing.T) {
	old, oldGrace := datasetTimeout, actionGrace
	datasetTimeout, actionGrace = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { datasetTimeout, actionGrace = old, oldGrace })
	e := datasetEnv(t)
	release := make(chan struct{})
	var ran atomic.Int32
	e.svc.runner = &lateRunner{fakeRunner: e.runner, write: func(_ context.Context, args []string) ([]byte, error) {
		ran.Add(1)
		if strings.HasPrefix(args[1], "recordsize=") {
			<-release // ignores the context, like a process stuck in the kernel
		}
		return nil, nil
	}}
	rec := e.dataset("set", `{"dataset":"tank/docs","properties":{"compression":"lz4","recordsize":"1M","atime":"on"},"confirm":true}`)
	b := datasetError(t, rec)
	if rec.Code != http.StatusGatewayTimeout || b.Error != CodeActionTimeout || b.Property != "recordsize" || !reflect.DeepEqual(b.Applied, []string{"compression"}) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if n := ran.Load(); n != 2 {
		t.Errorf("ran %d commands", n)
	}
	// Datasets and the pool itself share the lock.
	const next = `{"dataset":"tank/docs","properties":{"atime":"on"},"confirm":true}`
	if rec := e.dataset("set", next); rec.Code != http.StatusConflict || datasetError(t, rec).Error != CodeActionInProgress {
		t.Errorf("while stuck: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(http.MethodPost, "/api/pools/tank/actions/clear", `{"confirm":true}`); rec.Code != http.StatusConflict {
		t.Errorf("pool action while stuck: %d %s", rec.Code, rec.Body)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		rec := e.dataset("set", next)
		if rec.Code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lock not released: %d %s", rec.Code, rec.Body)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestHandover(t *testing.T) {
	n := 0
	h := &handover{unlock: func() { n++ }}
	h.running()
	h.ended()
	h.running()
	h.ended()
	if n != 0 {
		t.Fatal("released between commands")
	}
	h.release()
	if n != 1 {
		t.Fatalf("released %d times", n)
	}
	h = &handover{unlock: func() { n++ }}
	h.running()
	h.release()
	if n != 1 {
		t.Fatal("released while a command runs")
	}
	h.ended()
	if n != 2 {
		t.Fatalf("released %d times", n)
	}
}

func TestSomeNames(t *testing.T) {
	if got := someNames([]string{"a", "b"}); got != "a, b" {
		t.Error(got)
	}
	if got := someNames(strings.Split("a b c d e f g", " ")); got != "a, b, c, d, e, … (7)" {
		t.Error(got)
	}
}

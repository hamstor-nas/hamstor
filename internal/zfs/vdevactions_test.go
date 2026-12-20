// SPDX-License-Identifier: AGPL-3.0-only

package zfs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// GUIDs of tank in real/status-healthy.json and real/status-degraded.json.
const (
	guidMirror = "16174927821431815838"
	guidDisk1  = "16461475750842205220" // ONLINE
	guidDisk3  = "17667269841535063665" // OFFLINE in status-degraded
)

const (
	fakeByID   = "/dev/disk/by-id/ata-FAKE_MODEL_FAKE-SERIAL-9"
	fakeSerial = "FAKE-SERIAL-9"
	tankVdevs  = "/api/pools/tank/vdevs/"
)

// vdevEnv: tank in a real state, ext4 system, one clean disk (id "good")
// and one that is not eligible (id "bad").
func vdevEnv(t *testing.T, scenario string) *actionEnv {
	t.Helper()
	e := newActionEnv(t, scenario)
	setTargets(t, e.runner, nil)
	e.actions.eval = func(p string) (string, error) {
		switch {
		case strings.HasSuffix(p, "drive-scsi1-part1"):
			return "/dev/sdb1", nil
		case strings.HasSuffix(p, "drive-scsi3-part1"):
			return "/dev/sdc1", nil
		}
		return "", errors.New("no such link")
	}
	e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) {
		return []Disk{
			{Name: "sdb", Model: "OLD MODEL", Serial: "OLD-SERIAL", Size: 5, Members: []string{"/dev/sdb", "/dev/sdb1"}, ID: "old", ByID: "/dev/disk/by-id/ata-OLD", Reason: "in_pool", Detail: "tank"},
			{Name: "sdx", Model: "FAKE MODEL", Serial: fakeSerial, Size: 6e9, Members: []string{"/dev/sdx"}, ID: "good", ByID: fakeByID},
			{Name: "sdy", Members: []string{"/dev/sdy"}, Reason: "no_by_id"},
		}, nil
	})
	return e
}

// noDeviceIDs fails if a log contains a by-id name or a serial number.
func noDeviceIDs(t *testing.T, e *actionEnv) {
	t.Helper()
	for _, s := range []string{e.audit.String(), e.app.String()} {
		for _, bad := range []string{"by-id", "ata-", "scsi-", fakeSerial, "OLD-SERIAL"} {
			if strings.Contains(s, bad) {
				t.Errorf("log contains %q: %s", bad, s)
			}
		}
	}
}

func wantAudit(t *testing.T, e *actionEnv, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(e.audit.String(), p) {
			t.Errorf("audit lacks %q: %s", p, e.audit)
		}
	}
	if n := strings.Count(e.audit.String(), "msg=audit"); n != 1 {
		t.Errorf("%d audit entries, want 1: %s", n, e.audit)
	}
}

func TestVdevGUIDs(t *testing.T) {
	e := vdevEnv(t, "real/healthy")
	p := poolNamed(t, e.svc.Status(context.Background()).Pools, "tank")
	if d, ok := findVdev(p, guidDisk1); !ok || d.vdev.Type != "disk" || d.class != ClassData || d.parent != "mirror" {
		t.Errorf("disk: %+v %v", d, ok)
	}
	if _, ok := findVdev(p, "42"); ok {
		t.Error("found an unknown GUID")
	}
	for raw, want := range map[string]string{"18446744073709551615": "18446744073709551615", `"42"`: "42", "": "", "null": "", "1.5": "", `"-f"`: ""} {
		if got := vdevGUID(json.RawMessage(raw)); got != want {
			t.Errorf("vdevGUID(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestVdevOffline(t *testing.T) {
	for _, tc := range []struct {
		body, query, audit string
		args               []string
	}{
		{`{"confirm":true}`, "", "temporary=false", []string{"offline", "tank", guidDisk1}},
		{`{"confirm":true,"temporary":true}`, "?temporary=true", "temporary=true", []string{"offline", "-t", "tank", guidDisk1}},
	} {
		e := vdevEnv(t, "real/healthy")
		e.runner.set(e.zpool, tc.args, nil, nil)
		rec := e.do(http.MethodGet, tankVdevs+guidDisk1+"/actions/offline"+tc.query, "")
		if !strings.Contains(rec.Body.String(), "zpool "+strings.Join(tc.args, " ")+`"`) || !strings.Contains(rec.Body.String(), `"allowed":true`) ||
			!strings.Contains(rec.Body.String(), `"confirm":"simple"`) || e.ran(tc.args...) {
			t.Errorf("preview %s", rec.Body)
		}
		rec = e.do(http.MethodPost, tankVdevs+guidDisk1+"/actions/offline", tc.body)
		if rec.Code != http.StatusOK || !e.ran(tc.args...) {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		wantAudit(t, e, "action=zfs.vdev.offline target=tank vdev_guid="+guidDisk1+" device=sdb1 "+tc.audit+" result=success")
		noDeviceIDs(t, e)
	}
}

func TestVdevOnline(t *testing.T) {
	e := vdevEnv(t, "real/degraded")
	args := []string{"online", "tank", guidDisk3}
	e.runner.set(e.zpool, args, []byte("warning: device '"+guidDisk3+"' onlined, but remains in faulted state\nuse 'zpool replace' ...\n"), nil)
	rec := e.do(http.MethodPost, tankVdevs+guidDisk3+"/actions/online", `{"confirm":true}`)
	if rec.Code != http.StatusOK || !e.ran(args...) || !strings.Contains(rec.Body.String(), "remains in faulted state") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "action=zfs.vdev.online target=tank vdev_guid="+guidDisk3+" device=sdc1 result=success")
}

func TestVdevReplace(t *testing.T) {
	e := vdevEnv(t, "real/healthy")
	args := []string{"replace", "tank", guidDisk1, fakeByID}
	e.runner.set(e.zpool, args, nil, nil)
	url := tankVdevs + guidDisk1 + "/actions/replace"
	rec := e.do(http.MethodGet, url+"?new_device=good", "")
	if !strings.Contains(rec.Body.String(), `"confirm":"typed"`) || !strings.Contains(rec.Body.String(), "replace tank "+guidDisk1+" "+fakeByID) {
		t.Errorf("preview %s", rec.Body)
	}
	rec = e.do(http.MethodPost, url, `{"confirm":true,"confirm_name":"tank","new_device":"good"}`)
	if rec.Code != http.StatusOK || !e.ran(args...) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "action=zfs.vdev.replace target=tank vdev_guid="+guidDisk1+" device=sdb1 new_device=sdx result=success")
	noDeviceIDs(t, e)
}

func TestVdevRefusals(t *testing.T) {
	typed := func(dev string) string { return `{"confirm":true,"confirm_name":"tank","new_device":"` + dev + `"}` }
	for _, tc := range []struct {
		name, scenario, pool, guid, action, body string
		status                                   int
		code                                     string
		audited                                  bool
	}{
		{"unknown guid", "healthy", "tank", "42", "offline", `{"confirm":true}`, 404, CodeVdevNotFound, true},
		{"guid of another pool", "healthy", "scratch", guidDisk1, "offline", `{"confirm":true}`, 404, CodeVdevNotFound, true},
		{"unknown pool", "healthy", "nosuch", guidDisk1, "offline", `{"confirm":true}`, 404, CodePoolNotFound, true},
		{"invalid guid", "healthy", "tank", "012", "offline", `{"confirm":true}`, 400, CodeInvalidGUID, false},
		{"device name as guid", "healthy", "tank", "sdb", "offline", `{"confirm":true}`, 400, CodeInvalidGUID, false},
		{"invalid pool", "healthy", "-f", guidDisk1, "offline", `{"confirm":true}`, 400, CodeInvalidPoolName, false},
		{"unknown action", "healthy", "tank", guidDisk1, "detach", `{"confirm":true}`, 404, CodeUnknownAction, false},
		{"mirror, not a device", "healthy", "tank", guidMirror, "offline", `{"confirm":true}`, 409, CodeVdevNotDevice, true},
		{"not confirmed", "healthy", "tank", guidDisk1, "offline", `{}`, 400, CodeConfirmationRequired, true},
		{"already online", "healthy", "tank", guidDisk1, "online", `{"confirm":true}`, 409, CodeVdevOnline, true},
		{"already offline", "degraded", "tank", guidDisk3, "offline", `{"confirm":true}`, 409, CodeVdevOffline, true},
		{"temporary online", "healthy", "tank", guidDisk1, "online", `{"confirm":true,"temporary":true}`, 400, "bad_request", true},
		{"new device for offline", "healthy", "tank", guidDisk1, "offline", `{"confirm":true,"new_device":"good"}`, 400, "bad_request", true},
		{"replace without name", "healthy", "tank", guidDisk1, "replace", `{"confirm":true,"new_device":"good"}`, 400, CodeConfirmationRequired, true},
		{"replace with wrong name", "healthy", "tank", guidDisk1, "replace", `{"confirm":true,"confirm_name":"Tank","new_device":"good"}`, 400, CodeConfirmationMismatch, true},
		{"replace without device", "healthy", "tank", guidDisk1, "replace", typed(""), 400, CodeDeviceRequired, true},
		{"replace by a path", "healthy", "tank", guidDisk1, "replace", typed(fakeByID), 404, CodeDeviceNotFound, true},
		{"replace by a kernel name", "healthy", "tank", guidDisk1, "replace", typed("sdx"), 404, CodeDeviceNotFound, true},
		{"replace by a disk in a pool", "healthy", "tank", guidDisk1, "replace", typed("old"), 409, CodeDeviceNotEligible, true},
		{"replace during a replace", "replacing-running", "tank", guidDisk3, "replace", typed("good"), 409, CodeVdevReplacing, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := vdevEnv(t, "real/"+tc.scenario)
			rec := e.do(http.MethodPost, "/api/pools/"+tc.pool+"/vdevs/"+tc.guid+"/actions/"+tc.action, tc.body)
			if rec.Code != tc.status || errorCode(t, rec).Error != tc.code {
				t.Errorf("%d %s, want %d %s", rec.Code, rec.Body, tc.status, tc.code)
			}
			if tc.audited {
				wantAudit(t, e, "target="+tc.pool, "vdev_guid="+tc.guid, "result=refused", tc.code)
			} else if e.audit.Len() != 0 {
				t.Errorf("audited: %s", e.audit)
			}
			for _, c := range e.runner.calls {
				for _, w := range []string{" offline ", " online ", " replace "} {
					if strings.Contains(c, w) {
						t.Errorf("ran %s", c)
					}
				}
			}
			noDeviceIDs(t, e)
		})
	}
}

func TestVdevReadOnlyPool(t *testing.T) {
	e := vdevEnv(t, "real/healthy")
	e.runner.set(e.zpool, listArgs, readOnlyList(t), nil)
	for action, body := range map[string]string{
		"offline": `{"confirm":true}`, "online": `{"confirm":true}`, "replace": `{"confirm":true,"confirm_name":"tank","new_device":"good"}`,
	} {
		rec := e.do(http.MethodPost, tankVdevs+guidDisk1+"/actions/"+action, body)
		if rec.Code != http.StatusConflict || errorCode(t, rec).Error != CodePoolReadOnly {
			t.Errorf("%s: %d %s", action, rec.Code, rec.Body)
		}
	}
}

func TestVdevProtectedPool(t *testing.T) {
	replace := `{"confirm":true,"confirm_name":"tank","new_device":"good"}`
	for name, tc := range map[string]struct {
		garbage bool
		code    string
	}{"protected": {false, CodeProtected}, "unknown": {true, CodeProtectionUnknown}} {
		t.Run(name, func(t *testing.T) {
			e := vdevEnv(t, "real/healthy")
			setTargets(t, e.runner, map[string]string{"/var/lib/hamstor": "findmnt-zfs-state.json"})
			if tc.garbage {
				e.runner.set(FindmntPath, protectArgs("/boot"), []byte("garbage"), nil)
			}
			rec := e.do(http.MethodPost, tankVdevs+guidDisk1+"/actions/replace", replace)
			if rec.Code != http.StatusConflict || errorCode(t, rec).Error != tc.code {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			wantAudit(t, e, "action=zfs.vdev.replace", "result=refused", tc.code)
			rec = e.do(http.MethodGet, tankVdevs+guidDisk1+"/candidates", "")
			if !strings.Contains(rec.Body.String(), `"allowed":false,"reason":"`+tc.code+`"`) {
				t.Errorf("candidates %s", rec.Body)
			}
			// Offline stays allowed.
			e.runner.set(e.zpool, []string{"offline", "tank", guidDisk1}, nil, nil)
			if rec := e.do(http.MethodPost, tankVdevs+guidDisk1+"/actions/offline", `{"confirm":true}`); rec.Code != http.StatusOK {
				t.Errorf("offline: %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestCandidateList(t *testing.T) {
	e := vdevEnv(t, "real/healthy")
	rec := e.do(http.MethodGet, tankVdevs+guidDisk1+"/candidates", "")
	var l CandidateList
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !l.Allowed || l.Old.Device != "sdb1" || l.Old.Model != "OLD MODEL" || l.Old.Serial != "OLD-SERIAL" || l.Old.Size != 5 {
		t.Errorf("old device %+v", l)
	}
	if len(l.Candidates) != 3 || l.Candidates[0].Eligible || !l.Candidates[1].Eligible || l.Candidates[2].Eligible {
		t.Errorf("candidates %+v", l.Candidates)
	}
	e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) {
		return nil, errors.New("lsblk: " + fakeByID + " unreadable")
	})
	rec = e.do(http.MethodGet, tankVdevs+guidDisk1+"/candidates", "")
	if rec.Code != http.StatusInternalServerError || errorCode(t, rec).Error != CodeDevicesUnavailable {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	noDeviceIDs(t, e)
}

// The disk is checked again for the command: one that was clean in the
// preview and is not any more is refused.
func TestReplaceRechecksDisk(t *testing.T) {
	e := vdevEnv(t, "real/healthy")
	disk := Disk{Name: "sdx", Size: 6e9, ID: "good", ByID: fakeByID}
	e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) { return []Disk{disk}, nil })
	url := tankVdevs + guidDisk1 + "/actions/replace"
	if rec := e.do(http.MethodGet, url+"?new_device=good", ""); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	disk.Reason = "mounted"
	rec := e.do(http.MethodPost, url, `{"confirm":true,"confirm_name":"tank","new_device":"good"}`)
	if b := errorCode(t, rec); rec.Code != http.StatusConflict || b.Error != CodeDeviceNotEligible || b.Message != "mounted" {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "new_device=sdx", `reason="device_not_eligible: mounted"`)
}

func TestVdevLock(t *testing.T) {
	e := vdevEnv(t, "real/healthy")
	e.runner.set(e.zpool, []string{"offline", "tank", guidDisk1}, nil, nil)
	replace := `{"confirm":true,"confirm_name":"tank","new_device":"good"}`
	try := func(action, body string) int {
		return e.do(http.MethodPost, tankVdevs+guidDisk1+"/actions/"+action, body).Code
	}
	e.actions.lock("tank")
	if c := try("offline", `{"confirm":true}`); c != http.StatusConflict {
		t.Errorf("pool lock: %d", c)
	}
	e.actions.unlock("tank")
	// A replace on another pool holds the disks.
	e.actions.lock(diskLock)
	if c := try("replace", replace); c != http.StatusConflict {
		t.Errorf("disk lock: %d", c)
	}
	if c := try("offline", `{"confirm":true}`); c != http.StatusOK {
		t.Errorf("offline while disks are locked: %d", c)
	}
	e.actions.unlock(diskLock)
	if try("replace", replace); len(e.actions.busy) != 0 {
		t.Errorf("locks left: %v", e.actions.busy)
	}
}

// Messages as printed by OpenZFS 2.3.9 (file names replaced by a by-id
// path); "already in replacing/spare config" and the hot spare message are
// from the OpenZFS source.
func TestVdevErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		stderr, code, message string
		refused               bool
	}{
		{"cannot offline 42: no valid replicas", CodeNoReplicas, "cannot offline 42: no valid replicas", true},
		{"cannot offline 42: no such device in pool", CodeVdevNotFound, "cannot offline 42: no such device in pool", true},
		{"cannot replace 42 with " + fakeByID + ": device is too small", CodeDeviceTooSmall, "cannot replace 42 with /dev/sdx: device is too small", true},
		{"invalid vdev specification\nuse '-f' to override the following errors:\n" + fakeByID + "-part1 is part of active pool 'po'", CodeDeviceInUse, "/dev/sdx-part1 is part of active pool 'po'", true},
		{fakeByID + " is in use and contains a unknown filesystem.", CodeDeviceInUse, "/dev/sdx is in use and contains a unknown filesystem.", true},
		{"cannot replace 42 with " + fakeByID + ": already in replacing/spare config; wait for completion", CodeVdevReplacing, "cannot replace 42 with /dev/sdx: already in replacing/spare config; wait for completion", true},
		{"cannot offline 42: device is reserved as a hot spare", CodeVdevSpare, "cannot offline 42: device is reserved as a hot spare", true},
		{"cannot open 'wwn-0x5000': permission denied", CodeActionFailed, "cannot open '[device]': permission denied", false},
		{"cannot label 'sdx' " + fakeSerial + ": failed", CodeActionFailed, "cannot label 'sdx' ...AL-9: failed", false},
	} {
		ae := mapVdevError(&CommandError{Command: "zpool replace tank 42 " + fakeByID, ExitCode: 1, Stderr: tc.stderr, Err: errors.New("exit status 1")},
			Disk{Name: "sdx", ByID: fakeByID, Serial: fakeSerial})
		if ae.code != tc.code || ae.message != tc.message || ae.refused != tc.refused {
			t.Errorf("%q: %s %q refused=%v", tc.stderr, ae.code, ae.message, ae.refused)
		}
	}
}

func TestVdevUnexpectedFailureLogs(t *testing.T) {
	e := vdevEnv(t, "real/healthy")
	e.runner.set(e.zpool, []string{"replace", "tank", guidDisk1, fakeByID}, nil, &CommandError{
		Command: "zpool replace tank " + guidDisk1 + " " + fakeByID, ExitCode: 1, Stderr: "cannot open '" + fakeByID + "': I/O error", Err: errors.New("exit status 1")})
	rec := e.do(http.MethodPost, tankVdevs+guidDisk1+"/actions/replace", `{"confirm":true,"confirm_name":"tank","new_device":"good"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	wantAudit(t, e, "result=error", "cannot open '/dev/sdx': I/O error")
	if !strings.Contains(e.app.String(), "pool action failed") {
		t.Errorf("app log %s", e.app)
	}
	noDeviceIDs(t, e)
}

// rep_dev_size of the disks in real/status-healthy.json: the size zpool
// requires, smaller than the disk itself.
func TestReplaceDiskSize(t *testing.T) {
	const need = 4836556800
	for _, tc := range []struct {
		name    string
		size    uint64
		missing uint64
	}{{"one byte too small", need - 1, 1}, {"1 GiB too small", need - 1<<30, 1 << 30}, {"exactly enough", need, 0}, {"larger", need + 1, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			e := vdevEnv(t, "real/healthy")
			e.actions.SetDisks(func(context.Context, Status) ([]Disk, error) {
				return []Disk{{Name: "sdx", Size: tc.size, ID: "good", ByID: fakeByID}}, nil
			})
			args := []string{"replace", "tank", guidDisk1, fakeByID}
			e.runner.set(e.zpool, args, nil, nil)
			var l CandidateList
			if err := json.Unmarshal(e.do(http.MethodGet, tankVdevs+guidDisk1+"/candidates", "").Body.Bytes(), &l); err != nil {
				t.Fatal(err)
			}
			if c := l.Candidates[0]; c.Eligible != (tc.missing == 0) || c.MissingBytes != tc.missing || (c.Reason == ReasonTooSmall) != (tc.missing > 0) {
				t.Errorf("candidate %+v", c)
			}
			rec := e.do(http.MethodPost, tankVdevs+guidDisk1+"/actions/replace", `{"confirm":true,"confirm_name":"tank","new_device":"good"}`)
			if e.ran(args...) != (tc.missing == 0) {
				t.Errorf("ran: %d %s", rec.Code, rec.Body)
			}
			if tc.missing > 0 {
				if b := errorCode(t, rec); rec.Code != http.StatusConflict || b.Error != CodeDeviceNotEligible || b.Message != ReasonTooSmall {
					t.Errorf("%d %s", rec.Code, rec.Body)
				}
			}
		})
	}
	// Size unknown: zpool decides. Another reason is kept.
	if d := markTooSmall([]Disk{{Size: 1}}, Vdev{}); d[0].Reason != "" {
		t.Errorf("unknown size: %+v", d)
	}
	min := uint64(10)
	if d := markTooSmall([]Disk{{Size: 1, Reason: "mounted"}}, Vdev{MinReplaceSize: &min}); d[0].Reason != "mounted" || d[0].MissingBytes != 0 {
		t.Errorf("other reason: %+v", d)
	}
}
